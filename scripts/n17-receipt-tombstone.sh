#!/usr/bin/env sh
set -eu

receipt_dir=${1:-"${SHARED_DATA_DIR:-./data/shared}/writer-authority"}

python3 - "$receipt_dir" <<'PY'
import datetime
import hashlib
import json
import os
import pathlib
import sys
import tempfile

root = pathlib.Path(sys.argv[1])
body_path = root / "writer-receipt.body.json"
envelope_path = root / "writer-receipt.json"
body = body_path.read_bytes()
with envelope_path.open("r", encoding="utf-8") as handle:
    envelope = json.load(handle)

envelope["outcome"] = "retired_by_rollback"
envelope["body_file"] = body_path.name
envelope["receipt"]["shared_file_sha256"] = hashlib.sha256(body).hexdigest()
envelope["receipt"]["whole_byte_count"] = len(body)
envelope["heartbeat_at"] = datetime.datetime.now(datetime.timezone.utc).isoformat().replace("+00:00", "Z")
payload = (json.dumps(envelope, separators=(",", ":"), ensure_ascii=False) + "\n").encode("utf-8")

fd, temp_name = tempfile.mkstemp(prefix=".writer-receipt.json.", suffix=".tmp", dir=root)
try:
    os.fchmod(fd, 0o644)
    with os.fdopen(fd, "wb", closefd=True) as handle:
        handle.write(payload)
        handle.flush()
        os.fsync(handle.fileno())
    os.replace(temp_name, envelope_path)
    directory_fd = os.open(root, os.O_RDONLY | getattr(os, "O_DIRECTORY", 0))
    try:
        os.fsync(directory_fd)
    finally:
        os.close(directory_fd)
except BaseException:
    try:
        os.unlink(temp_name)
    except FileNotFoundError:
        pass
    raise
PY
