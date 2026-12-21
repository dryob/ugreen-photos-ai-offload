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
	var out envelope
	for len(msg) != 0 {
		num, typ, n := protowire.ConsumeField(msg)
		if n < 0 {
			return envelope{}, protowire.ParseError(n)
		}
		_, _, tag := protowire.ConsumeTag(msg)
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
	return out, nil
}

func (e envelope) withData(data []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(e.other[:len(e.other):len(e.other)], 3, protowire.BytesType), data)
}

type imageRequest struct {
	env    envelope
	body   map[string]json.RawMessage
	files  []map[string]json.RawMessage
	paths  []string
	result string
}

func parseRequest(msg []byte) (imageRequest, error) {
	var r imageRequest
	var err error
	r.env, err = readEnvelope(msg)
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(r.env.data, &r.body); err != nil {
		return r, err
	}
	var kind string
	if err := json.Unmarshal(r.body["type"], &kind); err != nil || kind != "itm_image" {
		return r, errors.New("not an ITM image request")
	}
	if err := json.Unmarshal(r.body["FileList"], &r.files); err != nil {
		return r, err
	}
	for _, item := range r.files {
		var path string
		if err := json.Unmarshal(item["file_path"], &path); err != nil || path == "" {
			return r, errors.New("ITM image entry has no file path")
		}
		r.paths = append(r.paths, path)
	}
	if raw, ok := r.body["result_path"]; ok {
		if err := json.Unmarshal(raw, &r.result); err != nil {
			return r, err
		}
		delete(r.body, "result_path")
	}
	return r, nil
}

func (r imageRequest) encode() ([]byte, error) {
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
