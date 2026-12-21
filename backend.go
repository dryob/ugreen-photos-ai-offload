package main

import (
	"context"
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

var extension = regexp.MustCompile(`^\.[A-Za-z0-9_-]+$`)

type bridge struct {
	sdk    *grpc.ClientConn
	worker worker
	stage  string
}

func (b bridge) register(server *grpc.Server) {
	register(server, bridgeService, []grpc.MethodDesc{unary(bridgeService, "Ping", b.ping)}, []grpc.StreamDesc{{StreamName: "Execute", ClientStreams: true, Handler: b.execute}})
}

func (b bridge) ping(ctx context.Context, msg []byte) ([]byte, error) {
	return sendRPC(ctx, b.sdk, stockService, "Ping", msg)
}

func frame(stream grpc.ServerStream) ([]byte, error) {
	var msg []byte
	if err := stream.RecvMsg(&msg); err != nil {
		return nil, err
	}
	return msg, nil
}

func expect(stream grpc.ServerStream) ([]byte, error) {
	msg, err := frame(stream)
	if errors.Is(err, io.EOF) {
		return nil, status.Error(codes.InvalidArgument, "truncated image stream")
	}
	return msg, err
}

func stageFile(stream grpc.ServerStream, path string) (bool, error) {
	first, err := expect(stream)
	if err != nil {
		return false, err
	}
	switch string(first) {
	case "M":
		return false, nil
	case "B":
	default:
		return false, status.Error(codes.InvalidArgument, "invalid image start frame")
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return false, status.Error(codes.Internal, "cannot create staged image")
	}
	defer file.Close()
	for {
		chunk, err := expect(stream)
		if err != nil {
			return false, err
		}
		switch {
		case string(chunk) == "M":
			if err := os.Remove(path); err != nil {
				return false, status.Error(codes.Internal, "cannot remove partial image")
			}
			return false, nil
		case string(chunk) == "E":
			if err := file.Close(); err != nil {
				return false, status.Error(codes.Internal, "cannot close staged image")
			}
			return true, nil
		case len(chunk) > 1 && chunk[0] == 'D':
			if _, err := file.Write(chunk[1:]); err != nil {
				return false, status.Error(codes.Internal, "cannot write staged image")
			}
		default:
			return false, status.Error(codes.InvalidArgument, "invalid image data frame")
		}
	}
}

func (b bridge) execute(_ any, stream grpc.ServerStream) error {
	header, err := expect(stream)
	if err != nil {
		return err
	}
	req, err := parseWorkerRequest(b.worker, header)
	if err != nil || req.result != "" {
		return status.Error(codes.InvalidArgument, "invalid inline request for configured worker")
	}
	if len(req.paths) != 0 {
		dir, err := os.MkdirTemp(b.stage, "batch-")
		if err != nil {
			return status.Error(codes.Internal, "cannot create staging directory")
		}
		defer os.RemoveAll(dir)
		for i, path := range req.paths {
			ext := filepath.Ext(path)
			if !extension.MatchString(ext) {
				ext = ""
			}
			staged := filepath.Join(dir, strconv.Itoa(i)+ext)
			if _, err := stageFile(stream, staged); err != nil {
				return err
			}
			req.files[i]["file_path"], _ = json.Marshal(staged)
		}
	}
	if _, err := frame(stream); !errors.Is(err, io.EOF) {
		if err != nil {
			return err
		}
		return status.Error(codes.InvalidArgument, "extra image frames")
	}
	msg, err := req.encode()
	if err != nil {
		return status.Error(codes.InvalidArgument, "cannot encode worker request")
	}
	out, err := sendRPC(stream.Context(), b.sdk, stockService, "Execute", msg)
	if err != nil {
		return status.Error(status.Code(err), "stock worker RPC failed")
	}
	return stream.SendMsg(&out)
}
