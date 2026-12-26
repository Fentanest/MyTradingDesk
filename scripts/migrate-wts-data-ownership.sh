#!/usr/bin/env bash
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
exec env MIGRATE_DEFAULT_ROOT="$REPO_ROOT" python3 - "$@" <<'PYTHON'
"""Safely migrate the WTS state ownership without following symlinks."""
import argparse
import json
import os
import stat
import subprocess
import sys
from pathlib import Path

EXCLUDED = ("data/shared/index-observations", "data/shared/last-known-quotes",
            "data/shared/writer-authority", "data/ls-feed-authority", "data/postgres",
            "data/archive")
TARGETS = ("data/api-gateway", "data/core-engine", "data/context-service", "data/operations",
           "data/diagnostics", "data/strategy-builder", "data/shared",
           "data/secrets/api-gateway", "data/secrets/core-engine",
           "data/secrets/context-service", "data/secrets/ls-coordinator")
ENV_KEYS = {"API_GATEWAY_DATA_DIR": "data/api-gateway", "CORE_ENGINE_DATA_DIR": "data/core-engine",
            "CONTEXT_SERVICE_DATA_DIR": "data/context-service", "OPERATIONS_DATA_DIR": "data/operations",
            "DIAGNOSTICS_DATA_DIR": "data/diagnostics", "STRATEGY_BUILDER_DATA_DIR": "data/strategy-builder",
            "SHARED_DATA_DIR": "data/shared",
            "LS_COORDINATOR_SECRETS_DIR": "data/secrets/ls-coordinator"}

def _parse_env_value(raw_val):
    s = raw_val.strip()
    if not s:
        return ""
    if s[0] in ("'", '"'):
        q = s[0]
        end = s.find(q, 1)
        return s[1:end].strip() if end != -1 else s[1:].strip()
    return s.split("#", 1)[0].strip()

def main():
    ap = argparse.ArgumentParser()
    mode = ap.add_mutually_exclusive_group()
    mode.add_argument("--dry-run", action="store_true")
    mode.add_argument("--apply", action="store_true")
    ap.add_argument("--rollback")
    ap.add_argument("--root", default=os.environ.get("MIGRATE_DEFAULT_ROOT") or str(Path(__file__).resolve().parent.parent))
    ap.add_argument("--uid", type=int, default=1000); ap.add_argument("--gid", type=int, default=1000)
    ap.add_argument("--manifest")
    a = ap.parse_args(); root = Path(a.root).resolve(strict=True)
    dry = a.dry_run or (not a.apply and not a.rollback)
    def excluded(p):
        rel = p.relative_to(root).as_posix()
        parts = rel.split("/")
        return any(rel == x or rel.startswith(x + "/") for x in EXCLUDED) or (
            len(parts) >= 2 and parts[0] == "data" and parts[1].startswith("m2-migration-"))
    def safe(p):
        if ".." in p.parts or not p.is_absolute(): return False
        if p == root: return False
        try: p.relative_to(root)
        except ValueError: return False
        return not excluded(p)
    lmap = {}
    raw = os.environ.get("MIGRATE_LSTAT_MAP")
    if raw:
        try: lmap = json.loads(raw)
        except ValueError: print("invalid MIGRATE_LSTAT_MAP", file=sys.stderr); return 2
    def owner(p, st):
        v = lmap.get(str(p), lmap.get(p.relative_to(root).as_posix()))
        return (int(v["uid"]), int(v["gid"]), int(v.get("mode", stat.S_IMODE(st.st_mode)))) if v else (st.st_uid, st.st_gid, stat.S_IMODE(st.st_mode))
    chown = os.environ.get("MIGRATE_CHOWN", "chown"); excluded_n=protected=would=changed=unreadable=0; records=[]
    if a.rollback:
        try: rows=json.loads(Path(a.rollback).read_text())
        except (OSError, ValueError) as e: print(f"invalid manifest: {e}",file=sys.stderr); return 2
        if not isinstance(rows,list): print("invalid manifest",file=sys.stderr); return 2
        for row in rows:
            p=Path(row["path"])
            if not safe(p) or int(row["uid"])==65532 or int(row["gid"])==65532:
                print("unsafe rollback manifest entry",file=sys.stderr); return 2
        for row in rows:
            p=Path(row["path"])
            try: st=p.lstat()
            except FileNotFoundError: continue
            uid,gid,_=owner(p,st)
            if (uid,gid)!=(int(row["uid"]),int(row["gid"])):
                if dry: would+=1
                elif subprocess.run([chown,"-h","--",f'{row["uid"]}:{row["gid"]}',str(p)]).returncode: return 1
                else: changed+=1
        print(f"excluded_skipped=0 protected_65532_skipped=0 {'would_change' if dry else 'changed'}={would if dry else changed} unreadable_dirs=0")
        return 0
    # Honor only the allowlisted .env path keys, and reject any resolved path outside root.
    cfg={}
    try:
        for line in (root/'.env').read_text().splitlines():
            stripped = line.strip()
            if not stripped or stripped.startswith('#'): continue
            k,sep,v=stripped.partition('=')
            k=k.strip()
            if not sep or k not in ENV_KEYS: continue
            val=_parse_env_value(v)
            if val: cfg[k]=val
    except FileNotFoundError: pass
    paths=[root/x for x in TARGETS]
    for k,default in ENV_KEYS.items():
        if k in cfg:
            p=Path(cfg[k]); paths.append((root/p if not p.is_absolute() else p).resolve())
    unique=[]
    for p in paths:
        if p not in unique: unique.append(p)
    # Walk each target once; nested target duplicates are discarded.
    roots=[p for p in unique if not any(q!=p and q in p.parents for q in unique)]
    def visit(p):
        nonlocal excluded_n,protected,would,changed,unreadable
        try: st=p.lstat()
        except OSError: return
        if excluded(p): excluded_n+=1; return
        uid,gid,_=owner(p,st)
        if uid==65532 or gid==65532: protected+=1
        elif (uid,gid)!=(a.uid,a.gid) and p != manifest_path:
            if dry: would+=1
            else:
                if subprocess.run([chown,"-h","--",f"{a.uid}:{a.gid}",str(p)]).returncode: raise RuntimeError(f"chown failed: {p}")
                changed+=1; records.append({"path":str(p),"uid":uid,"gid":gid})
        if stat.S_ISDIR(st.st_mode):
            try: children=list(os.scandir(p))
            except PermissionError: unreadable+=1; return
            for child in children: visit(Path(child.path))
    manifest_path = Path(a.manifest) if a.manifest else (
        root / "data/operations" / ("wts-ownership-migration-" + __import__("datetime").datetime.now(__import__("datetime").timezone.utc).strftime("%Y%m%dT%H%M%SZ") + ".json") if a.apply else None)
    try:
        for p in roots:
            if not safe(p): raise RuntimeError(f"target escapes root or excluded: {p}")
            visit(p)
    except RuntimeError as e:
        print(e,file=sys.stderr)
        if a.apply and records: write_manifest(manifest_path, records)
        return 1
    print(f"excluded_skipped={excluded_n} protected_65532_skipped={protected} {'would_change' if dry else 'changed'}={would if dry else changed} unreadable_dirs={unreadable}")
    if a.apply and records: write_manifest(manifest_path, records)
    if a.apply and unreadable: return 1
    return 0

def write_manifest(path, records):
    path.parent.mkdir(parents=True,exist_ok=True)
    path.write_text(json.dumps(records,indent=2)+"\n")
if __name__ == "__main__": raise SystemExit(main())
PYTHON
