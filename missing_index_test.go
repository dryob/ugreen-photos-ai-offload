package main

import (
	"context"
	"io"
	"testing"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
)

type missingIndexOutput struct{ frames [][]byte }

func (m *missingIndexOutput) RecvMsg(v any) error {
	if len(m.frames) == 0 {
		return io.EOF
	}
	*v.(*[]byte) = m.frames[0]
	m.frames = m.frames[1:]
	return nil
}

func TestMissingNewSimilarIndex(t *testing.T) {
	response := protowire.AppendVarint(protowire.AppendTag(nil, 1, protowire.VarintType), 200)
	response = protowire.AppendString(protowire.AppendTag(response, 3, protowire.BytesType), `{"err":""}`)
	stream := &missingIndexOutput{frames: [][]byte{response, []byte("N")}}
	r := &similarRelay{}
	if _, err := r.receive(context.Background(), stream, nil, "", "", unix.Stat_t{}); status.Code(err) != codes.DataLoss {
		t.Fatalf("success with missing first index: got %v, want DataLoss", err)
	}
}
