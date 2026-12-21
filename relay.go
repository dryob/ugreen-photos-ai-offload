package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/gabriel-vasile/mimetype"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var resultName = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\.log$`)

const fileAck = `{"data":null,"err":""}`

type relay struct {
	backend *grpc.ClientConn
	worker  worker
	roots   rootList
	results string
}

func (r relay) register(server *grpc.Server) {
	register(server, stockService, []grpc.MethodDesc{unary(stockService, "Ping", r.ping), unary(stockService, "Execute", r.execute)}, nil)
}

func (r relay) ping(ctx context.Context, msg []byte) ([]byte, error) {
	return sendRPC(ctx, r.backend, bridgeService, "Ping", msg)
}

func mediaPath(roots rootList, path string) (string, string) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", ""
	}
	for _, root := range roots {
		if tail, ok := strings.CutPrefix(path, root.prefix+"/"); ok {
			return root.resolved, tail
		}
	}
	return "", ""
}

func openMedia(root, tail string) (*os.File, error) {
	dir, err := unix.Openat2(unix.AT_FDCWD, root, &unix.OpenHow{
		Flags:   unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	if err != nil {
		return nil, err
	}
	defer unix.Close(dir)
	fd, err := unix.Openat2(dir, tail, &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_NONBLOCK | unix.O_CLOEXEC, Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_MAGICLINKS})
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), "media")
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, errors.New("media is not a regular file")
	}
	return file, nil
}

func (r relay) execute(ctx context.Context, msg []byte) ([]byte, error) {
	req, err := parseWorkerRequest(r.worker, msg)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request for configured worker")
	}
	for _, path := range req.paths {
		if root, _ := mediaPath(r.roots, path); root == "" {
			return nil, status.Error(codes.PermissionDenied, "image is outside the configured media roots")
		}
	}
	var leaf string
	var dir int
	if req.result != "" {
		var ok bool
		leaf, ok = strings.CutPrefix(req.result, r.results+"/")
		if !ok || !resultName.MatchString(leaf) {
			return nil, status.Error(codes.InvalidArgument, "invalid ITM result destination")
		}
		dir, err = openResultDir(r.results)
		if err != nil {
			return nil, status.Error(codes.FailedPrecondition, "ITM result directory unavailable")
		}
		defer unix.Close(dir)
	}
	// Keep filenames and NAS paths off the backend. Only the extension is needed
	// for staging; the remaining fields stay intact for the SDK and native writer.
	for i, path := range req.paths {
		req.files[i]["file_path"], _ = json.Marshal("image" + filepath.Ext(path))
	}
	header, err := req.encode()
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "cannot encode ITM request")
	}
	response, err := r.transfer(ctx, header, req.paths)
	if err != nil || leaf == "" {
		return response, err
	}
	out, err := readEnvelope(response)
	if err != nil {
		return nil, status.Error(codes.DataLoss, "invalid ITM response")
	}
	if out.code != 200 {
		return response, nil
	}
	var body struct {
		Data json.RawMessage `json:"data"`
		Err  *string         `json:"err"`
	}
	if json.Unmarshal(out.data, &body) != nil || len(body.Data) == 0 || bytes.Equal(body.Data, []byte("null")) || body.Err == nil || *body.Err != "" {
		return nil, status.Error(codes.DataLoss, "ITM inline result missing or failed")
	}
	if err := publish(ctx, dir, r.results, leaf, out.data); err != nil {
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		if errors.Is(err, unix.EEXIST) {
			return nil, status.Error(codes.AlreadyExists, "ITM result already exists")
		}
		return nil, status.Error(codes.Internal, "cannot publish ITM result")
	}
	return out.withData([]byte(fileAck)), nil
}

func (r relay) transfer(ctx context.Context, header []byte, paths []string) ([]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := r.backend.NewStream(ctx, &grpc.StreamDesc{ClientStreams: true}, "/"+bridgeService+"/Execute")
	if err != nil {
		return nil, err
	}
	finish := func() ([]byte, error) { var out []byte; err := stream.RecvMsg(&out); return out, err }
	send := func(frame []byte) error { return stream.SendMsg(&frame) }
	if err = send(header); err == nil {
		for _, p := range paths {
			root, tail := mediaPath(r.roots, p)
			if err = sendFile(ctx, send, root, tail); err != nil {
				break
			}
		}
	}
	if err == nil {
		err = stream.CloseSend()
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return finish()
}

func sendFile(ctx context.Context, send func([]byte) error, root, tail string) error {
	file, err := openMedia(root, tail)
	if err != nil {
		if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EINVAL) {
			return status.Error(codes.FailedPrecondition, "kernel does not support confined image lookup")
		}
		if errors.Is(err, unix.EXDEV) || errors.Is(err, unix.ELOOP) {
			return status.Error(codes.PermissionDenied, "image symlink leaves its configured root")
		}
		return send([]byte{'M'})
	}
	defer file.Close()
	var prefix bytes.Buffer
	kind, err := mimetype.DetectReader(io.TeeReader(file, &prefix))
	if err != nil || !strings.HasPrefix(kind.String(), "image/") {
		return send([]byte{'M'})
	}
	if err := send([]byte{'B'}); err != nil {
		return err
	}
	image := io.MultiReader(&prefix, file)
	buf := make([]byte, 256*1024+1)
	buf[0] = 'D'
	for {
		if err := ctx.Err(); err != nil {
			return status.FromContextError(err).Err()
		}
		n, err := image.Read(buf[1:])
		if n > 0 {
			// A gRPC encoder can hold onto the frame after SendMsg returns.
			if err := send(bytes.Clone(buf[:n+1])); err != nil {
				return err
			}
		}
		if err == io.EOF {
			return send([]byte{'E'})
		}
		if err != nil {
			return send([]byte{'M'})
		}
	}
}
