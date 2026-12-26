#!/usr/bin/env python3
"""Prepare the startup-loaded WTS operator secret locally, without displaying it.

Access mode (lan/domain) is configured separately in data/web-access/access.conf.
This tool does not read .env, inspect existing secret contents, configure Docker,
or restart services.
"""
from __future__ import annotations

import argparse
import fcntl
import os
from pathlib import Path
import secrets
import stat
import sys

SCRIPT_DIR = Path(__file__).resolve().parent
if str(SCRIPT_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPT_DIR))

from _mtd_common.secret_materializer import atomic_write_secret  # noqa: E402

DEFAULT_FILE = Path(__file__).resolve().parents[1] / "data/secrets/api-gateway/operator-token"


def prepare(target: Path, *, reset: bool = False) -> None:
    target = target.expanduser().absolute()
    # Never follow a secret symlink or a symlinked parent into another domain.
    if target.parent.resolve() != target.parent:
        raise ValueError("symlinked or noncanonical parent refused")
    target.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    directory = os.open(target.parent, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        # Serialize cooperating create/reset invocations for this private directory.
        fcntl.flock(directory, fcntl.LOCK_EX)
        try:
            previous = target.lstat()
        except FileNotFoundError:
            previous = None
        if previous is not None:
            if not stat.S_ISREG(previous.st_mode):
                raise ValueError("nonregular secret refused")
            if not reset:
                raise ValueError("existing secret refused; use --reset explicitly")
        elif reset:
            raise ValueError("--reset requires an existing secret; omit it for first setup")

        payload = secrets.token_hex(32) + "\n"
        os.fchmod(directory, 0o700)
        # Root-operated recovery must preserve the container-readable owner.
        owner = (previous.st_uid, previous.st_gid) if previous is not None else None
        # Existing target is replaced only on explicit reset; first creation uses
        # exclusive publication so a concurrently created file is never overwritten.
        atomic_write_secret(
            target, payload, owner=owner, exclusive=previous is None
        )
        os.fsync(directory)
    finally:
        os.close(directory)


def main() -> int:
    parser = argparse.ArgumentParser(
        description="Create a CSPRNG 32-byte hex operator secret (never printed).",
        epilog=("Before Docker starts: write data/web-access/access.conf (ACCESS_MODE=lan|domain, "
                "PUBLIC_ORIGIN) and run python3 scripts/configure-web-access.py --check, then --apply. "
                "See docs/wts-web-access.md."),
    )
    parser.add_argument("--file", type=Path, default=DEFAULT_FILE, help="local secret file path")
    parser.add_argument("--reset", action="store_true", help="explicitly replace an existing secret")
    args = parser.parse_args()
    old_umask = os.umask(0o077)
    try:
        prepare(args.file, reset=args.reset)
    except ValueError as error:
        print(f"operator secret setup refused: {error}", file=sys.stderr)
        return 1
    except OSError:
        print("operator secret setup failed; check local permissions/storage before retrying", file=sys.stderr)
        return 1
    finally:
        os.umask(old_umask)
    print("operator secret file ready (value not displayed; directory 0700 / file 0600)")
    if args.reset:
        print("Restart api-gateway through the approved runbook; all sessions will end.")
    print("Before startup: set ACCESS_MODE and PUBLIC_ORIGIN in data/web-access/access.conf, then run "
          "python3 scripts/configure-web-access.py --check and --apply (see docs/wts-web-access.md).")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
