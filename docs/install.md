# Install and roll back

Use a compatible **administrator-controlled** UGOS installation, not a hosted device or an unrelated network. The bridge expects to serve only the NAS. Build on Linux x86-64 (or cross-compile for it) and stage the executable and tools separately on each machine. Verify that the NAS kernel supports `openat2` and its result filesystem supports atomic no-replace `renameat2`. Linux 5.6+ provides `openat2`; actual filesystem support matters for `renameat2`.

## Start the worker and bridge

On a dedicated Linux worker/VM, use the **same unprivileged account** for the stock SDK and bridge. Provision `/run/ugreen/grpc` for that account on the worker only (an administrator may create it or configure a systemd runtime directory there); do not change this directory's ownership on the NAS. Give the worker no GPU device access and no NAS photo share. Keep staging on a filesystem with room for a full batch. As the worker account, in separate terminals:

```sh
install -d -m 700 "$HOME/photos-offload-local/stage"
python3 tools/run_sdk.py "$HOME/photos-offload-local/runtime" \
  --library-dir /opt/openvino/runtime/lib/intel64 \
  --library-dir /opt/openvino/runtime/3rdparty/tbb/lib
```

```sh
bin/photos-offload backend --listen 127.0.0.1:18430 \
  --stage "$HOME/photos-offload-local/stage"
```

The bridge listens only on loopback by default. It does not implement network authentication or encryption. From the NAS, use an SSH local forward to the trusted worker (its host key must be known). Keep that session running or manage it with your existing supervisor:

```sh
ssh -N -T -o ExitOnForwardFailure=yes \
  -L 127.0.0.1:18430:127.0.0.1:18430 worker-host
```

Use a trusted, isolated LAN with a NAS-only source firewall if running without SSH; that mode sends image contents in cleartext. Never expose the bridge to the Internet or an untrusted subnet. Restrict access to both hosts and use private transient staging storage; files can remain after a hard crash. While the bridge is stopped, inspect and remove only its abandoned `batch-*` directories. Do not grant the bridge access to a NAS share or database.

## Test before installing an overlay

Use a separate result directory and Unix socket; use a self-created JPEG or PNG, not an actual photo library. For a local smoke test, start a second relay in the worker's isolated environment, pointed at the bridge's loopback TCP address:

```sh
testdir=$(mktemp -d)
mkdir "$testdir/input" "$testdir/results"
bin/photos-offload relay --backend 127.0.0.1:18430 \
  --socket "$testdir/relay.sock" --media-root "$testdir/input" \
  --result-root "$testdir/results"
```

In a separate terminal set `testdir` to the directory printed by `mktemp -d` (or print it before launching the relay). Put a self-created image in `$testdir/input`, then run:

```sh
bin/photos-offload probe --socket "$testdir/relay.sock" \
  --image "$testdir/input/example.png" --result-root "$testdir/results"
```

Observe the SDK log for CPU mode and the probe for a finite 768-dimensional vector read back from the result file. Stop the isolated relay and remove only its temporary test directory after the call. A passing probe establishes the relay/worker/write-back path, not that a Photos application version uses this path or has indexed the result.

## NAS overlay

Only activate this on an authorized installation after checking a compatible worker path, matching app versions, socket permissions, authorized media roots and the actual `result_path` directory for your build. Do not use an entire data volume as a media root. The relay reads under the explicitly named roots; allow all libraries this Photos worker may dispatch **only if** you're authorized to process them on the worker. Configure the absolute path as Photos sends it; an administrator-managed root symlink is resolved once when the relay starts. The relay resolves media paths beneath those roots and won't follow a symlink outside them. The relay must run as the stock worker's normal user with access to those images and to the Photos result directory. Keep the installation directory root-owned and not writable by the worker or other users. The relay checks the file signature, not the filename extension, before streaming; an unrecognized format is treated as an unavailable item. The stock SDK still decides which image variants it can decode.

Example values on a compatible NAS (adjust them to your installation). Copy [`examples/nas-launcher.sh`](../examples/nas-launcher.sh) to `/opt/photos-offload/launch-itm`, edit its variables and media roots, and set mode `0755`. Copy the compiled binary to `/opt/photos-offload/photos-offload`, also mode `0755`. The app's worker manager will invoke the launcher at its next stock ITM Image worker start; don't run a second instance against the stock socket.

```sh
worker=/volume1/@aiconsole/cvModels/v2/itm_image_ai_sdk_server/sbin/itm_image_ai_sdk_server
launcher=/opt/photos-offload/launch-itm

# In an idle window, with no active ITM worker or existing overlay at this path:
findmnt --mountpoint "$worker"   # expect no exact mount for a stock file
mount --bind "$launcher" "$worker"
mount --make-private "$worker"
findmnt --mountpoint "$worker"
```

Run these mount commands on the NAS with normal administrative authority. If you cannot confirm it's idle with no stock ITM worker still using the socket, wait for its normal idle exit instead of restarting Photos. Inspect the verified relay-to-worker return path before driving a Photos job. On a dedicated test library you control, add one cleared image, let Photos schedule it, and check that **Photos** indexed it; the relay itself has no database credentials. Don't toggle app settings that enable unrelated libraries or assume a folder view limits dispatch.

## Roll back

Let the ITM call drain and wait for the app-managed relay to exit, or stop only that relay instance after identifying its actual PID and confirming it is idle. Do not stop shared Photos or Model Manager services. On the NAS, confirm that the mount at `$worker` is the launcher you installed; then `umount "$worker"` and verify that `findmnt --mountpoint "$worker"` shows no exact mount and the original executable is visible. Don't unmount some other overlay or remove the original binary. The next ITM worker launch then uses the stock executable. Stop the worker-side bridge and SDK and close the SSH tunnel once no requests use them.

If either backend process becomes unavailable, calls can fail; this release does not replay failed batches or repair the Photos queue. Some Photos builds may mark failed work complete. Don't start by enabling offload on a library that cannot tolerate that behavior. After an update or a NAS reboot, check the installed version and repeat the isolated probe before reapplying the overlay.
