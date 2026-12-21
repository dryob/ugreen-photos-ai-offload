# Import the stock runtime

Use a matching stock worker and model workspace from an installation you administer, **only where you have permission to copy and run them on the target host**. If you cannot lawfully copy or run the installed worker separately, do not use that installation as an offload source. Owning the NAS isn't a license for external execution or redistribution. You can also use a separately authorized copy that the administrator provides. The importer does not enable models, access accounts, fetch vendor packages, extract protected data, edit executables, or change license/entitlement checks. The original worker opens its own model files normally.

## Prepare a read-only export

1. Install the intended model using the NAS's Model Manager. Export only the files you are allowed to use, using the NAS's ordinary file-sharing or administrator export workflow. Do not export a whole system volume, photo share, credentials, application database or account directory.
2. On the Linux worker, mount that narrowly scoped share read-only using regular NAS authentication, or use a local copy of the same approved export. The example below assumes it is mounted at `/mnt/stock-export`; `findmnt -T /mnt/stock-export` should show `ro` for a mounted share. The importer does not take or store login credentials.
   For example, to mount an SMB export from the worker host (enter the NAS password only at the mount prompt, or use your existing SMB credential manager):

   ```sh
   sudo mkdir -p /mnt/stock-export
   sudo mount -t cifs //nas-host/stock-export /mnt/stock-export \
     -o "ro,nosuid,nodev,noexec,username=nas-export-user,uid=$(id -u),gid=$(id -g)"
   findmnt -T /mnt/stock-export -o TARGET,OPTIONS
   ```

3. In a private TSV file, put one `source<TAB>destination` pair per real file. Source names are relative to the export root. Destinations are relative to the new runtime directory. Keep the selected worker under `sbin/` (see [CPU workers](workers.md)) and the model's exact `workspace/` names. Put library files in `libs/`. For an approved library alias, list the real exported file with the required SONAME as destination; symbolic links are not followed by the importer. Preserve any separate license notices in the administrator's export; do not publish the export or runtime.

```text
# Example layout only; extend with the matching workspace and library files.
image/sbin/itm_image_ai_sdk_server	sbin/itm_image_ai_sdk_server
image/libs/libugreen_infer.so	libs/libugreen_infer.so
image/workspace/ugreen_img_enc_ml_v6.ugi	workspace/ugreen_img_enc_ml_v6.ugi
image/workspace/ugreen_img_enc_ml_v6.ugo	workspace/ugreen_img_enc_ml_v6.ugo
```

The two model rows above are examples, not a complete v6 workspace. List the installed model's config and all companion models it needs. Do not select weights by filenames alone or mix workspace files from different installed versions. For semantic search, keep ITM Image and ITM Text from a matching installation.

```sh
install -d -m 700 "$HOME/photos-offload-local"
python3 tools/import_runtime.py \
  --source /mnt/stock-export \
  --allowlist "$HOME/photos-offload-local/runtime.tsv" \
  --output "$HOME/photos-offload-local/runtime"
```

For another worker, add `--worker` followed by the corresponding key from the [worker table](workers.md). The output must be a new directory. The importer copies the listed regular files byte-for-byte and places no files back on the NAS. Do not point it at the repository. If a file isn't directly readable, ask the export administrator to supply it through their normal authorized workflow; do not relax NAS protections. Unmount the export when no longer needed. The runtime, including all model and library files, stays local to each worker host.

## Linux dependencies

Use a Linux x86-64 host or VM with compatible glibc and C++ runtime, running as a dedicated non-root user with no access to the NAS photo share. The reference worker with `libopenvino.so.2530` used the [OpenVINO 2025.3 C++ runtime archive](https://storage.openvinotoolkit.org/repositories/openvino/packages/2025.3/linux/) for Ubuntu 22 x86-64, including its TBB libraries, plus compatible system libraries (`libpng16`, `libgomp`, `libstdc++`, `libcrypto`) and the matching codecs and vendor SDK libraries from the approved export. The OpenVINO Python wheel is **not** a substitute for that C++ ABI. Some workers instead load `libopenvino.so.2410` and need the matching OpenVINO 2024.1 C++ runtime; do not relabel one runtime version as another. Include the installed SDK's compatible dependencies, such as OpenCV 4.5 and codecs where required. Obtain OpenVINO and system dependencies from their original distributors. The importer intentionally does not guess which dependencies are needed or fetch them.

Pass extra runtime directories with repeated `--library-dir` flags to [`tools/run_sdk.py`](../tools/run_sdk.py). If the loader reports a missing library, check the SDK version and its shared-library dependencies with your system package and loader tools. Use the stock worker's normal device mode; don't patch the process to force a device or disable licensing. The bridge doesn't manage acceleration or install graphics drivers. See [OCR](workers.md#ocr) for a stock worker that may require Intel graphics.
