# UGREEN Photos AI Offload

Run [supported stock AI workers](docs/workers.md) for UGREEN Photos on a separate Linux x86-64 machine you administer. The NAS still selects photos, dispatches work, writes the index and serves search. This project only moves the inference step. It includes no UGREEN binaries, model weights, photos or runtime libraries.

```text
Photos / Model Manager on NAS
    → local Unix gRPC relay → private network → bridge → stock worker's Unix socket
    ← result-file acknowledgment ← inline SDK response ← stock ITM image CPU
    → Photos reads the result file and owns its index
```

For image inputs, the relay sends only the regular image files named in each request and checks their signatures first. In similarity mode it also sends the full existing index to the compute host when one exists, and receives the full replacement. Missing files and unrecognized formats are passed to the SDK as unavailable, not sent as arbitrary files. The bridge needs no photo share. It stages those images for the request and removes them when the call ends. File-mode results are published atomically on the NAS before the relay acknowledges success. The bridge never writes the Photos database. Inline jobs keep the original SDK response. This is not a replacement for the Photos search UI.

## Build

On Linux, with Go 1.26 or later and Python 3.10 or later:

```sh
git clone https://github.com/dryob/ugreen-photos-ai-offload.git
cd ugreen-photos-ai-offload
mkdir -p bin
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o bin/photos-offload .
```

## Install

1. Read [Runtime import](docs/runtime.md). Use a read-only NAS export or a local copy of the **matching** stock worker, model workspace and libraries that you may copy and run on the worker host. The importer consumes only an explicit file list. Keep the export and imported copy outside the checkout.
2. Follow [Worker setup, NAS activation and rollback](docs/install.md). First make an isolated call with a non-personal image, then enable the NAS overlay on a compatible, idle installation. For workers other than the default ITM Image, see [Stock workers](docs/workers.md). The overlay does not replace the file on disk and is not persistent across a NAS reboot.
3. If anything fails, remove the single overlay as documented. Do not use a reindex or database edit to recover from a setup error.

**Compatibility:** the wire reference is Photos `2.7.0.0208` / Model Manager `1.22.1.0090` and the corresponding stock workers. Updates can change the private interface. The project has not been exercised against a live Photos index writer.

**Independent project.** Not affiliated with or supported by UGREEN. UGREEN software and models remain under their respective terms. This project grants no permission to copy, move, or run those assets on a different device; use only components and integration modes you have rights to use. See [Model Manager notice](https://ai.ugreen.com/pages/notice-on-model-manager) and your applicable [UGREEN NAS agreement](https://terms.ugnas.com/pages/user-agreement).

[MIT license](LICENSE) applies to this project's original code and documentation, not to vendor components or dependencies.
