#!/bin/sh
# Copy to a root-owned path on the NAS and replace the example values.
set -eu
exec /opt/photos-offload/photos-offload relay \
  --backend 127.0.0.1:18430 \
  --media-root /path/to/authorized/Photos \
  --result-root /volume1/@appstore/com.ugreen.photo/data/tmp/ai_result_path
