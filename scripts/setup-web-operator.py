#!/usr/bin/env python3
"""Prepare the startup-loaded WTS operator secret locally, without displaying it.

TLS belongs to the external reverse proxy. This tool does not read .env, inspect
existing secret contents, configure Docker, or restart services.
"""
from __future__ import annotations

import argparse
import fcntl
import os
from pathlib import Path
import secrets
import stat
import sys
import tempfile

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

        payload = (secrets.token_hex(32) + "\n").encode("ascii")
        os.fchmod(directory, 0o700)
        fd, temporary = tempfile.mkstemp(prefix=".operator-token-", dir=target.parent)
        try:
            with os.fdopen(fd, "wb") as output:
                os.fchmod(output.fileno(), 0o600)
                # Root-operated recovery must preserve the container-readable owner.
                current = os.fstat(output.fileno())
                if previous and (current.st_uid, current.st_gid) != (previous.st_uid, previous.st_gid):
                    os.fchown(output.fileno(), previous.st_uid, previous.st_gid)
                if output.write(payload) != len(payload):
                    raise OSError("short secret write")
                output.flush()
                os.fsync(output.fileno())
            if reset:
                os.replace(temporary, target)
            else:
                # Exclusive publication also refuses a file created by another tool.
                os.link(temporary, target)
                os.unlink(temporary)
            os.fsync(directory)
        finally:
            if os.path.exists(temporary):
                os.unlink(temporary)
    finally:
        os.close(directory)


def main() -> int:
    parser = argparse.ArgumentParser(
        description="Create a CSPRNG 32-byte hex operator secret (never printed).",
        epilog=("Before Docker starts: configure WTS_PUBLIC_ORIGIN as a canonical HTTPS "
                "browser origin and prepare a trusted certificate at the external reverse "
                "proxy (including mobile trust). WTS receives HTTP; no WTS TLS mount. "
                "See docs/open-trading-api/system-status-operator-runbook.md."),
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
    print("Before startup: configure WTS_PUBLIC_ORIGIN and external HTTPS proxy/certificate trust.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
