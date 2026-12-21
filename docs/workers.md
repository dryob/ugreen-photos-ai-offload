# CPU workers

Use one SDK process, one bridge listener and one NAS relay per worker. Keep the stock executable and all model files in a private authorized runtime; see [Runtime import](runtime.md). API and worker names are different for sensitive content and similarity.

| `--worker` | Stock executable basename | Native result |
| --- | --- | --- |
| `itm_image` (default) | `itm_image_ai_sdk_server` | NAS result file, or inline when no result path is supplied |
| `itm_text` | `itm_text_ai_sdk_server` | Inline text embedding, no image transfer |
| `mainbody_recognition` | `mainbody_recognition_ai_sdk_server` | Inline object boxes |
| `save_head` | `save_head_ai_sdk_server` | Inline face detections, landmarks and embeddings |
| `nsfw` | `porn_ai_sdk_server` | Inline sensitive-content classification |
| `similar_cluster` | `similar_cluster_ai_sdk_server` | Inline similarity result and NAS index replacement |

The relay/bridge paths were checked in isolation against unmodified stock CPU workers on Linux x86-64. The similarity check continued after restarting the bridge and relay; a new stock process then read back the returned index. The project does not claim compatibility with every Photos firmware or verification against a live Photos database writer. OCR is not supported by this build: the tested stock OCR worker selected an unavailable GPU despite a CPU request. Custom learning and GPU execution are not supported. ITM embeddings need not be identical across different batching contexts.

## Configure another worker

The following example adds ITM Text next to the default [ITM Image setup](install.md). On the compute host, start the SDK in the foreground with ELF dependency directories appropriate to that worker, and start the bridge in a separate terminal:

```sh
worker=itm_text
sdk_socket=/run/ugreen/grpc/com.ugreen.aiconsole.itm_text_ai_sdk_server.sock
python3 tools/run_sdk.py --worker "$worker" "$HOME/photos-offload-local/itm-text" \
  --library-dir /opt/openvino/runtime/lib/intel64 \
  --library-dir /opt/openvino/runtime/3rdparty/tbb/lib
```

```sh
bin/photos-offload backend --worker itm_text --listen 127.0.0.1:18431 \
  --sdk-socket /run/ugreen/grpc/com.ugreen.aiconsole.itm_text_ai_sdk_server.sock
```

Use a separate [SSH forward](install.md#start-the-worker-and-bridge) for that listener. On the NAS, use the worker's normal socket in its launcher:

```sh
exec /opt/photos-offload/photos-offload relay --worker itm_text \
  --backend 127.0.0.1:18431 \
  --socket /run/ugreen/grpc/com.ugreen.aiconsole.itm_text_ai_sdk_server.sock
```

For each image-based worker, add `--stage` to its bridge and one or more `--media-root` values to its NAS launcher. Use a private, separate staging directory. `--result-root` is only for `itm_image`; other workers return their regular SDK response, not an ITM result file. ITM Text accepts no image paths. Use the NAS worker's actual binary path for the reversible bind mount, adapting [the ITM Image example](install.md#nas-overlay) without changing original files. Smoke test separately from any existing library before applying the mount.

## Similarity and duplicate detection

The worker is `similar_cluster`; its native operation name is `imgfeature_extract`. Add `--index-root /path/to/private/ai_index --index-uid <authorized-numeric-uid>` to its NAS relay, in addition to `--media-root`. The index root must be an existing private directory owned by the relay user. The native caller must use `<index-root>/<uid>/imgfeature_extract/<numeric-id>.index`, with that account's parent directory already present. Do not share the same index with a parallel local writer or a second relay. Other accounts and index paths are rejected instead of routed elsewhere.

The bridge stores no index cache. Each request streams the existing index (if any) to a private directory and streams the complete replacement back. Budget LAN bandwidth and temporary disk for the current and replacement indexes on both sides. The NAS relay replaces the index only after receiving a successful stock response and complete snapshot; an unavailable bridge or incomplete stream does not publish a partial index. No automatic retry or fallback occurs. For rollback, drain the relay, remove only this worker's overlay and leave the original Photos software and index outside the bridge's staging directory.

For any worker, treat RPC failure as a failed job, even if your Photos version marks it done. The relay cannot requeue it. Stopping the SDK is not an application-level success, and a successful small face batch does not prove that a larger batch fits in RAM.
