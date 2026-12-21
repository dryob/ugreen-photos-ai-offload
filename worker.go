package main

import (
	"errors"
	"fmt"
)

// A process serves exactly one stock worker. The NSFW request name differs
// from the stock executable basename; neither is supplied by an RPC caller.
type worker string

const imageWorker worker = "itm_image"

const workerChoices = "itm_image, itm_text, ocr, mainbody_recognition, save_head, nsfw, similar_cluster"

func selectWorker(name string) (worker, error) {
	w := worker(name)
	switch w {
	case imageWorker, "itm_text", "ocr", "mainbody_recognition", "save_head", "nsfw", "similar_cluster":
		return w, nil
	}
	return "", fmt.Errorf("--worker must be one of %s", workerChoices)
}

func (w worker) hasMedia() bool { return w != "itm_text" }

func (w worker) endpoint(configured string) (string, error) {
	if configured != "" {
		return configured, nil
	}
	if w == imageWorker {
		return stockSocket, nil
	}
	return "", errors.New("non-default workers require an explicitly configured socket")
}
