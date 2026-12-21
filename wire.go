package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/encoding/protowire"
)

type rawCodec struct{}

func (rawCodec) Name() string { return "proto" }
func (rawCodec) Marshal(v any) ([]byte, error) {
	if b, ok := v.(*[]byte); ok {
		return *b, nil
	}
	return nil, fmt.Errorf("raw codec: expected bytes, got %T", v)
}
func (rawCodec) Unmarshal(b []byte, v any) error {
	if out, ok := v.(*[]byte); ok {
		*out = append((*out)[:0], b...)
		return nil
	}
	return fmt.Errorf("raw codec: expected bytes, got %T", v)
}

type envelope struct {
	other []byte
	data  []byte
	code  uint64
}

// Interpret only the observed scalar status and JSON field. No vendor descriptors
// or generated messages are needed; fields not replaced are forwarded as received.
func readEnvelope(msg []byte) (envelope, error) {
	return readWire(msg, "")
}

// For requests, check the observed worker tag in field 1 and a single body in
// field 3. Do not interpret task IDs, device flags, or other opaque fields.
func readWire(msg []byte, kind string) (envelope, error) {
	var out envelope
	var seenKind, seenBody bool
	for len(msg) != 0 {
		num, typ, n := protowire.ConsumeField(msg)
		if n < 0 {
			return envelope{}, protowire.ParseError(n)
		}
		_, _, tag := protowire.ConsumeTag(msg)
		if kind != "" {
			switch num {
			case 1:
				value, _ := protowire.ConsumeString(msg[tag:n])
				if seenKind || typ != protowire.BytesType || value != kind {
					return envelope{}, errors.New("wrong request kind")
				}
				seenKind = true
			case 3:
				if seenBody || typ != protowire.BytesType {
					return envelope{}, errors.New("ambiguous request body")
				}
				seenBody = true
			}
		}
		switch {
		case num == 3 && typ == protowire.BytesType:
			out.data, _ = protowire.ConsumeBytes(msg[tag:n])
		default:
			out.other = append(out.other, msg[:n]...)
			if num == 1 && typ == protowire.VarintType {
				out.code, _ = protowire.ConsumeVarint(msg[tag:n])
			}
		}
		msg = msg[n:]
	}
	if kind != "" && (!seenKind || !seenBody) {
		return envelope{}, errors.New("missing request kind or body")
	}
	return out, nil
}

func (e envelope) withData(data []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(e.other[:len(e.other):len(e.other)], 3, protowire.BytesType), data)
}

type workerRequest struct {
	env      envelope
	body     map[string]json.RawMessage
	files    []map[string]json.RawMessage
	paths    []string
	result   string
	original []byte
}

func parseWorkerRequest(w worker, msg []byte) (workerRequest, error) {
	var r workerRequest
	var err error
	r.env, err = readWire(msg, string(w))
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(r.env.data, &r.body); err != nil {
		return r, err
	}
	var kind string
	if err := json.Unmarshal(r.body["type"], &kind); err != nil || kind != string(w) {
		return r, errors.New("wrong request type")
	}
	if err := json.Unmarshal(r.body["FileList"], &r.files); err != nil {
		return r, err
	}
	for _, item := range r.files {
		var path *string
		raw, hasPath := item["file_path"]
		if hasPath {
			if err := json.Unmarshal(raw, &path); err != nil || path == nil {
				return r, errors.New("file_path must be a string")
			}
		}
		if w.hasMedia() {
			if path == nil || *path == "" {
				return r, errors.New("image entry has no file path")
			}
			r.paths = append(r.paths, *path)
		} else if item == nil || (path != nil && *path != "") {
			return r, errors.New("text entries cannot reference a file")
		}
	}
	if raw, ok := r.body["result_path"]; ok {
		if err := json.Unmarshal(raw, &r.result); err != nil {
			return r, err
		}
		if w != imageWorker && r.result != "" {
			return r, errors.New("file results are only supported for ITM Image")
		}
		delete(r.body, "result_path")
	}
	if !w.hasMedia() {
		r.original = msg
	}
	return r, nil
}

func (r workerRequest) encode() ([]byte, error) {
	if r.original != nil {
		return r.original, nil
	}
	files, err := json.Marshal(r.files)
	if err != nil {
		return nil, err
	}
	r.body["FileList"] = files
	body, err := json.Marshal(r.body)
	return r.env.withData(body), err
}

func sendRPC(ctx context.Context, conn *grpc.ClientConn, service, method string, msg []byte) ([]byte, error) {
	var out []byte
	err := conn.Invoke(ctx, "/"+service+"/"+method, &msg, &out)
	return out, err
}

type rpc func(context.Context, []byte) ([]byte, error)

func unary(service, method string, handler rpc) grpc.MethodDesc {
	return grpc.MethodDesc{MethodName: method, Handler: func(_ any, ctx context.Context, dec func(any) error, intercept grpc.UnaryServerInterceptor) (any, error) {
		var msg []byte
		if err := dec(&msg); err != nil {
			return nil, err
		}
		apply := func(ctx context.Context, in any) (any, error) {
			out, err := handler(ctx, *in.(*[]byte))
			return &out, err
		}
		if intercept != nil {
			return intercept(ctx, &msg, &grpc.UnaryServerInfo{FullMethod: "/" + service + "/" + method}, apply)
		}
		return apply(ctx, &msg)
	}}
}

func register(server *grpc.Server, service string, methods []grpc.MethodDesc, streams []grpc.StreamDesc) {
	server.RegisterService(&grpc.ServiceDesc{ServiceName: service, HandlerType: (*interface{})(nil), Methods: methods, Streams: streams}, struct{}{})
}
