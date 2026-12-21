package main

import (
	"bytes"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

func requestBytes(kind, body string) []byte {
	var msg []byte
	msg = protowire.AppendString(protowire.AppendTag(msg, 1, protowire.BytesType), kind)
	msg = protowire.AppendString(protowire.AppendTag(msg, 2, protowire.BytesType), "synthetic")
	msg = protowire.AppendString(protowire.AppendTag(msg, 3, protowire.BytesType), body)
	msg = protowire.AppendVarint(protowire.AppendTag(msg, 4, protowire.VarintType), 1)
	return protowire.AppendVarint(protowire.AppendTag(msg, 17, protowire.VarintType), 27)
}

func TestWorkerRequestContracts(t *testing.T) {
	const image = `,"FileList":[{"file_path":"/synthetic/example.png"}]}`
	for _, tt := range []struct {
		worker, kind, body string
		valid              bool
	}{
		{"itm_image", "itm_image", `{"type":"itm_image"` + image, true},
		{"ocr", "ocr", `{"type":"ocr"` + image, true},
		{"mainbody_recognition", "mainbody_recognition", `{"type":"mainbody_recognition"` + image, true},
		{"save_head", "save_head", `{"type":"save_head"` + image, true},
		{"nsfw", "nsfw", `{"type":"nsfw"` + image, true},
		{"nsfw", "porn", `{"type":"nsfw"` + image, false},
		{"ocr", "ocr", `{"type":"nsfw"` + image, false},
		{"ocr", "ocr", `{"type":null` + image, false},
		{"ocr", "ocr", `{"type":"ocr","FileList":[{"file_path":""}]}`, false},
		{"ocr", "ocr", `{"type":"ocr","FileList":[],"result_path":"/synthetic/result.log"}`, false},
		{"itm_text", "itm_text", `{"type":"itm_text","args":["example"],"FileList":[{"file_path":"","to_vec_text":"example"}]}`, true},
		{"itm_text", "itm_text", `{"type":"itm_text","args":[],"FileList":[{"file_path":"/synthetic/file"}]}`, false},
		{"itm_text", "itm_text", `{"type":"itm_text","FileList":[{"file_path":null}]}`, false},
		{"itm_text", "itm_text", `{"type":"itm_text","FileList":[{"file_path":""}],"result_path":"/synthetic/result.log"}`, false},
	} {
		t.Run(tt.worker+"/"+tt.body, func(t *testing.T) {
			msg := requestBytes(tt.kind, tt.body)
			req, err := parseWorkerRequest(worker(tt.worker), msg)
			if (err == nil) != tt.valid {
				t.Fatalf("parse gave %v, want success=%t", err, tt.valid)
			}
			if tt.valid && tt.worker == "itm_text" && (len(req.paths) != 0 || !bytes.Equal(req.original, msg)) {
				t.Fatal("text request must have no media and preserve its original envelope")
			}
		})
	}
}
