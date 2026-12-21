package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"

	"google.golang.org/protobuf/encoding/protowire"
)

func probe(args []string) error {
	flags := flag.NewFlagSet("probe", flag.ContinueOnError)
	socket := flags.String("socket", "", "isolated relay Unix socket")
	image := flags.String("image", "", "absolute path of a self-created JPEG or PNG")
	resultRoot := flags.String("result-root", "", "isolated result directory")
	deadline := flags.Duration("deadline", 0, "optional caller deadline (e.g. 2m)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if !filepath.IsAbs(*socket) || !filepath.IsAbs(*image) || !filepath.IsAbs(*resultRoot) || flags.NArg() != 0 {
		return errors.New("set absolute --socket, --image and --result-root paths for an isolated synthetic image probe")
	}
	conn, err := client(*socket, dial("unix"))
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx := context.Background()
	if *deadline != 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *deadline)
		defer cancel()
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return err
	}
	name := fmt.Sprintf("%x-%x-%x-%x-%x.log", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
	result := filepath.Join(*resultRoot, name)
	body, err := json.Marshal(map[string]any{
		"type": "itm_image", "subType": "", "device": "CPU", "args": []string{}, "usr_id": "1",
		"FileList":    []map[string]any{{"id": 1, "picture_id": 1, "file_path": *image, "file_type": 1}},
		"result_path": result,
	})
	if err != nil {
		return err
	}
	var msg []byte
	msg = protowire.AppendString(protowire.AppendTag(msg, 1, protowire.BytesType), "itm_image")
	msg = protowire.AppendString(protowire.AppendTag(msg, 2, protowire.BytesType), name)
	msg = protowire.AppendBytes(protowire.AppendTag(msg, 3, protowire.BytesType), body)
	msg = protowire.AppendVarint(protowire.AppendTag(msg, 4, protowire.VarintType), 1)
	response, err := sendRPC(ctx, conn, stockService, "Execute", msg)
	if err != nil {
		return err
	}
	out, err := readEnvelope(response)
	if err != nil {
		return err
	}
	if out.code != 200 || string(out.data) != fileAck {
		return fmt.Errorf("expected a file acknowledgment, received app status %d", out.code)
	}
	data, err := os.ReadFile(result)
	if err != nil {
		return err
	}
	if err := probeVector(data); err != nil {
		return err
	}
	fmt.Printf("ITM result: one finite 768-dimensional vector read back (%d bytes)\n", len(data))
	return nil
}

func probeVector(data []byte) error {
	type item struct {
		PictureID int        `json:"picture_id"`
		Vector    []*float64 `json:"vector"`
	}
	var doc struct {
		Data json.RawMessage `json:"data"`
		Err  *string         `json:"err"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return err
	}
	if doc.Err == nil || *doc.Err != "" {
		return errors.New("SDK reported a result error")
	}
	var items []item
	if err := json.Unmarshal(doc.Data, &items); err != nil {
		var wrapped struct {
			Items []item `json:"common_list"`
		}
		if err := json.Unmarshal(doc.Data, &wrapped); err != nil {
			return err
		}
		items = wrapped.Items
	}
	if len(items) != 1 || items[0].PictureID != 1 || len(items[0].Vector) != 768 {
		return errors.New("expected one 768-dimensional result for the probe image")
	}
	for _, x := range items[0].Vector {
		if x == nil || math.IsNaN(*x) || math.IsInf(*x, 0) {
			return errors.New("result component is not a finite number")
		}
	}
	return nil
}
