package main

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

func TestRelayDoesNotStreamNonImage(t *testing.T) {
	root := t.TempDir()
	name := "not-an-image.jpg"
	if err := os.WriteFile(filepath.Join(root, name), []byte("plain text, not an image"), 0600); err != nil {
		t.Fatal(err)
	}
	var sent [][]byte
	send := func(b []byte) error { sent = append(sent, b); return nil }
	if err := sendFile(context.Background(), send, root, name); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || string(sent[0]) != "M" {
		t.Fatalf("expected only an unavailable frame, got %d frames", len(sent))
	}
	pic := image.NewRGBA(image.Rect(0, 0, 2, 2))
	pic.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, pic, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, name), buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	sent = nil
	if err := sendFile(context.Background(), send, root, name); err != nil {
		t.Fatal(err)
	}
	if len(sent) < 3 || string(sent[0]) != "B" || string(sent[len(sent)-1]) != "E" {
		t.Fatal("valid image was not framed")
	}
	var received bytes.Buffer
	for _, f := range sent[1 : len(sent)-1] {
		if len(f) < 2 || f[0] != 'D' {
			t.Fatal("invalid payload frame")
		}
		received.Write(f[1:])
	}
	if !bytes.Equal(received.Bytes(), buf.Bytes()) {
		t.Fatal("valid image was not sent byte-for-byte")
	}
}

func TestProbeRejectsNullVectorComponent(t *testing.T) {
	vector := make([]any, 768)
	for i := range vector {
		vector[i] = 0.1
	}
	response := func() []byte {
		b, err := json.Marshal(map[string]any{"err": "", "data": []map[string]any{{"picture_id": 1, "vector": vector}}})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if err := probeVector(response()); err != nil {
		t.Fatal(err)
	}
	vector[1] = nil
	if err := probeVector(response()); err == nil {
		t.Fatal("accepted null as a numeric vector component")
	}
}
