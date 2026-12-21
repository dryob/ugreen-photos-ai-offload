package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	similarKind   = "imgfeature_extract"
	similarMethod = "Similar"
	stagedIndex   = "snapshot.index"
	indexChunk    = 256 << 10
)

var numericID = regexp.MustCompile(`^[0-9]+$`)

type similarRequest struct {
	workerRequest
	uid  string
	args []string
}

func parseSimilar(msg []byte) (similarRequest, error) {
	var r similarRequest
	var err error
	r.env, err = readWire(msg, similarKind)
	if err != nil || json.Unmarshal(r.env.data, &r.body) != nil {
		return r, status.Error(codes.InvalidArgument, "invalid similar envelope")
	}
	var kind string
	var result *string
	if json.Unmarshal(r.body["type"], &kind) != nil || kind != similarKind ||
		json.Unmarshal(r.body["usr_id"], &r.uid) != nil || !numericID.MatchString(r.uid) ||
		json.Unmarshal(r.body["args"], &r.args) != nil || len(r.args) == 0 || r.args[0] == "" ||
		json.Unmarshal(r.body["FileList"], &r.files) != nil {
		return r, status.Error(codes.InvalidArgument, "invalid similar request")
	}
	if raw, ok := r.body["result_path"]; ok && (json.Unmarshal(raw, &result) != nil || result != nil && *result != "") {
		return r, status.Error(codes.InvalidArgument, "similar requires an inline result")
	}
	delete(r.body, "result_path")
	for _, item := range r.files {
		var p string
		if json.Unmarshal(item["file_path"], &p) != nil || p == "" {
			return r, status.Error(codes.InvalidArgument, "missing similar image path")
		}
		r.paths = append(r.paths, p)
	}
	return r, nil
}

func (r similarRequest) withIndex(path string) ([]byte, error) {
	r.args[0] = path
	r.body["args"], _ = json.Marshal(r.args)
	return r.encode()
}

func (s *similarRelay) execute(ctx context.Context, r relay, msg []byte) ([]byte, error) {
	req, err := parseSimilar(msg)
	if err != nil {
		return nil, err
	}
	parent, leaf, err := s.authorize(req.uid, req.args[0])
	if err != nil {
		return nil, err
	}
	for i, path := range req.paths {
		if root, _ := mediaPath(r.roots, path); root == "" {
			return nil, status.Error(codes.PermissionDenied, "image is outside the configured media roots")
		}
		req.files[i]["file_path"], _ = json.Marshal("image" + filepath.Ext(path))
	}
	select {
	case s.active <- struct{}{}:
		defer func() { <-s.active }()
	case <-ctx.Done():
		return nil, status.FromContextError(ctx.Err()).Err()
	}
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	dir, err := openSimilarDir(s.root, parent)
	if err != nil {
		return nil, status.Error(codes.PermissionDenied, "cannot open confined similar index directory")
	}
	defer dir.Close()
	base, before, err := openIndex(dir, leaf)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "cannot open regular similar input index")
	}
	if base != nil {
		defer base.Close()
	}
	header, err := req.withIndex(stagedIndex)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "cannot encode similar request")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := r.backend.NewStream(ctx, &grpc.StreamDesc{ClientStreams: true, ServerStreams: true}, "/"+bridgeService+"/"+similarMethod)
	if err != nil {
		return nil, err
	}
	send := func(b []byte) error { return stream.SendMsg(&b) }
	if err := send(header); err != nil {
		return nil, similarSendError(stream, err)
	}
	if err := sendSnapshot(ctx, send, base, before.Size); err != nil {
		return nil, similarSendError(stream, err)
	}
	for _, path := range req.paths {
		root, tail := mediaPath(r.roots, path)
		if err := sendFile(ctx, send, root, tail); err != nil {
			return nil, similarSendError(stream, err)
		}
	}
	if err := stream.CloseSend(); err != nil {
		return nil, similarSendError(stream, err)
	}
	return s.receive(ctx, stream, dir, parent, leaf, before)
}

func similarSendError(stream grpc.ClientStream, err error) error {
	if errors.Is(err, io.EOF) {
		var b []byte
		if recvErr := stream.RecvMsg(&b); recvErr != nil && !errors.Is(recvErr, io.EOF) {
			return recvErr
		}
		return status.Error(codes.DataLoss, "similar bridge ended during upload")
	}
	return err
}

func similarSuccess(out []byte) (bool, error) {
	env, err := readEnvelope(out)
	if err != nil || env.code == 0 {
		return false, status.Error(codes.DataLoss, "invalid similar worker response")
	}
	if env.code != 200 {
		return false, nil
	}
	var body struct {
		Err *string `json:"err"`
	}
	if json.Unmarshal(env.data, &body) != nil || body.Err == nil {
		return false, status.Error(codes.DataLoss, "invalid similar worker response body")
	}
	return *body.Err == "", nil
}

// Snapshot: N (absent), or S+uint64 byte count, D+payload frames, E.
// Each data frame owns its buffer; SendMsg may retain it after returning.
func sendSnapshot(ctx context.Context, send func([]byte) error, file *os.File, size int64) error {
	if file == nil {
		return send([]byte{'N'})
	}
	if err := send(binary.BigEndian.AppendUint64([]byte{'S'}, uint64(size))); err != nil {
		return err
	}
	for size > 0 {
		if err := ctx.Err(); err != nil {
			return status.FromContextError(err).Err()
		}
		n := min(size, indexChunk)
		b := make([]byte, n+1)
		b[0] = 'D'
		if _, err := io.ReadFull(file, b[1:]); err != nil {
			return status.Error(codes.DataLoss, "similar index shortened during transfer")
		}
		if err := send(b); err != nil {
			return err
		}
		size -= n
	}
	return send([]byte{'E'})
}

type messageReceiver interface{ RecvMsg(any) error }

func snapshotError() error {
	return status.Error(codes.DataLoss, "invalid or incomplete similar index snapshot")
}

func snapshotFrame(recv messageReceiver) ([]byte, error) {
	var b []byte
	err := recv.RecvMsg(&b)
	if errors.Is(err, io.EOF) {
		return nil, snapshotError()
	}
	return b, err
}

func receiveSnapshot(recv messageReceiver, create func() (*os.File, error)) (bool, error) {
	b, err := snapshotFrame(recv)
	if err != nil {
		return false, err
	}
	if string(b) == "N" {
		return false, nil
	}
	if len(b) != 9 || b[0] != 'S' {
		return false, snapshotError()
	}
	left := binary.BigEndian.Uint64(b[1:])
	file, err := create()
	if err != nil {
		return false, status.Error(codes.Internal, "cannot create temporary similar index")
	}
	defer file.Close()
	for left > 0 {
		b, err = snapshotFrame(recv)
		if err != nil {
			return false, err
		}
		if len(b) < 2 || b[0] != 'D' || len(b)-1 > indexChunk || uint64(len(b)-1) > left {
			return false, snapshotError()
		}
		if _, err := file.Write(b[1:]); err != nil {
			return false, status.Error(codes.Internal, "cannot write temporary similar index")
		}
		left -= uint64(len(b) - 1)
	}
	b, err = snapshotFrame(recv)
	if err != nil {
		return false, err
	}
	if string(b) != "E" {
		return false, snapshotError()
	}
	if err := file.Sync(); err != nil {
		return false, status.Error(codes.Internal, "cannot sync temporary similar index")
	}
	if err := file.Close(); err != nil {
		return false, status.Error(codes.Internal, "cannot close temporary similar index")
	}
	return true, nil
}

func similarEnd(recv messageReceiver) error {
	var b []byte
	err := recv.RecvMsg(&b)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return err
	}
	return status.Error(codes.DataLoss, "unexpected trailing similar stream messages")
}

func similarBridge(b bridge) grpc.StreamDesc {
	active := make(chan struct{}, 1)
	return grpc.StreamDesc{StreamName: similarMethod, ClientStreams: true, ServerStreams: true,
		Handler: func(_ any, stream grpc.ServerStream) error {
			select {
			case active <- struct{}{}:
				defer func() { <-active }()
			case <-stream.Context().Done():
				return status.FromContextError(stream.Context().Err()).Err()
			}
			return b.executeSimilar(stream)
		}}
}

func (b bridge) executeSimilar(stream grpc.ServerStream) error {
	header, err := snapshotFrame(stream)
	if err != nil {
		return err
	}
	req, err := parseSimilar(header)
	if err != nil {
		return err
	}
	if req.args[0] != stagedIndex {
		return status.Error(codes.InvalidArgument, "invalid similar staging placeholder")
	}
	dir, err := os.MkdirTemp(b.stage, "similar-")
	if err != nil {
		return status.Error(codes.Internal, "cannot create similar staging directory")
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, stagedIndex)
	if _, err := receiveSnapshot(stream, func() (*os.File, error) {
		return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	}); err != nil {
		return err
	}
	for i, p := range req.paths {
		ext := filepath.Ext(p)
		if !extension.MatchString(ext) {
			ext = ""
		}
		image := filepath.Join(dir, strconv.Itoa(i)+ext)
		if _, err := stageFile(stream, image); err != nil {
			return err
		}
		req.files[i]["file_path"], _ = json.Marshal(image)
	}
	if err := similarEnd(stream); err != nil {
		return err
	}
	msg, err := req.withIndex(path)
	if err != nil {
		return status.Error(codes.InvalidArgument, "cannot encode staged similar request")
	}
	out, err := sendRPC(stream.Context(), b.sdk, stockService, "Execute", msg)
	if err != nil {
		return status.Error(status.Code(err), "stock similar worker RPC failed")
	}
	ok, err := similarSuccess(out)
	if err != nil {
		return err
	}
	if err := stream.SendMsg(&out); err != nil || !ok {
		return err
	}
	local, err := os.Open(dir)
	if err != nil {
		return status.Error(codes.Internal, "cannot open similar staging directory")
	}
	defer local.Close()
	index, st, err := openIndex(local, stagedIndex)
	if err != nil {
		return status.Error(codes.DataLoss, "cannot open regular similar output index")
	}
	if index != nil {
		defer index.Close()
	}
	return sendSnapshot(stream.Context(), func(b []byte) error { return stream.SendMsg(&b) }, index, st.Size)
}
