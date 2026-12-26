import json, os, subprocess
from pathlib import Path

SCRIPT=Path(__file__).resolve().parents[1]/'scripts/migrate-wts-data-ownership.sh'
def run(root,*args,env=None): return subprocess.run([str(SCRIPT),'--root',str(root),*args],env={**os.environ,**(env or {})},text=True,capture_output=True)
def test_dry_run_exclusions_protection_links_modes_and_rollback(tmp_path):
 root=tmp_path; data=root/'data'; data.mkdir()
 protected=data/'secrets/ls-coordinator/ls-coordinator-market-feed.key'; protected.parent.mkdir(parents=True); protected.write_text('key'); protected.chmod(0o640)
 normal=data/'api-gateway/a'; normal.parent.mkdir(); normal.write_text('x'); normal.chmod(0o640)
 hidden=data/'shared/index-observations/hidden'; hidden.parent.mkdir(parents=True); hidden.write_text('x')
 external=tmp_path.parent/'migrate-outside'; external.write_text('safe'); link=data/'api-gateway/link'; link.symlink_to(external)
 env={'MIGRATE_CHOWN':'/bin/true','MIGRATE_LSTAT_MAP':json.dumps({str(protected):{'uid':1000,'gid':65532},str(normal):{'uid':0,'gid':0},str(link):{'uid':0,'gid':0}})}
 d=run(root,'--dry-run',env=env); assert d.returncode==0,d.stderr
 assert 'protected_65532_skipped=1' in d.stdout and 'would_change=2' in d.stdout
 manifest=root/'manifest.json'; a=run(root,'--apply','--manifest',str(manifest),env=env); assert a.returncode==0,a.stderr
 rows=json.loads(manifest.read_text()); assert rows and all(r['path']!=str(hidden) for r in rows)
 assert normal.stat().st_mode & 0o777==0o640 and protected.stat().st_mode & 0o777==0o640
 rb=run(root,'--rollback',str(manifest),'--dry-run',env=env); assert rb.returncode==0,rb.stderr
 bad=root/'bad.json'; bad.write_text(json.dumps([{'path':str(root/'data/../escape'),'uid':0,'gid':0}]))
 assert run(root,'--rollback',str(bad),'--dry-run',env=env).returncode==2
 bad.write_text(json.dumps([{'path':str(protected),'uid':1000,'gid':65532}]))
 assert run(root,'--rollback',str(bad),'--dry-run',env=env).returncode==2
 assert external.read_text()=='safe'


def test_default_manifest_and_real_rollback_use_only_chown_h(tmp_path):
 root=tmp_path; target=root/'data/api-gateway/file'; target.parent.mkdir(parents=True); target.write_text('x'); target.chmod(0o640)
 calls=root/'calls.jsonl'; spy=root/'chown-spy'; spy.write_text('#!/usr/bin/env python3\nimport json,os,sys\nwith open(os.environ["CALLS"],"a") as f: f.write(json.dumps(sys.argv[1:])+"\\n")\nsys.exit(0)\n'); spy.chmod(0o755)
 env={'MIGRATE_CHOWN':str(spy),'CALLS':str(calls),'MIGRATE_LSTAT_MAP':json.dumps({str(target):{'uid':0,'gid':0}})}
 applied=run(root,'--apply',env=env); assert applied.returncode==0,applied.stderr
 manifests=list((root/'data/operations').glob('wts-ownership-migration-*.json')); assert len(manifests)==1
 calls.write_text('')
 rollback=run(root,'--rollback',str(manifests[0]),env={k:v for k,v in env.items() if k!='MIGRATE_LSTAT_MAP'}); assert rollback.returncode==0,rollback.stderr
 argv=[json.loads(line) for line in calls.read_text().splitlines()]
 assert argv and all(args[0]=='-h' for args in argv) and all('chmod' not in args for args in argv)
 assert argv[-1][-2:]==['0:0',str(target)]


def test_manifest_rejects_external_excluded_and_protected_entries(tmp_path):
 root=tmp_path; target=root/'data/api-gateway/file'; target.parent.mkdir(parents=True); target.write_text('x')
 manifest=root/'bad.json'
 rows=[{'path':str(root/'../outside'),'uid':0,'gid':0},
       {'path':str(root/'data/postgres/file'),'uid':0,'gid':0},
       {'path':str(target),'uid':0,'gid':65532}]
 for row in rows:
  manifest.write_text(json.dumps([row]))
  assert run(root,'--rollback',str(manifest),'--dry-run').returncode==2


def test_default_root_resolves_repo_root_from_different_cwd(tmp_path):
 fake_repo = tmp_path / 'fake-repo'
 fake_script = fake_repo / 'scripts/migrate-wts-data-ownership.sh'
 fake_script.parent.mkdir(parents=True)
 fake_script.write_bytes(SCRIPT.read_bytes())
 fake_script.chmod(0o755)
 target = fake_repo / 'data/api-gateway/item'
 target.parent.mkdir(parents=True)
 target.write_text('x')
 other_cwd = tmp_path / 'other'
 other_cwd.mkdir()
 (other_cwd / '.env').write_text('SHARED_DATA_DIR=.\n')
 env = {
  **os.environ,
  'MIGRATE_CHOWN': '/bin/true',
  'MIGRATE_LSTAT_MAP': json.dumps({str(target): {'uid': 0, 'gid': 0}}),
 }
 for cwd in (fake_repo, other_cwd):
  proc = subprocess.run(
   [str(fake_script), '--dry-run'],
   cwd=str(cwd),
   env=env,
   text=True,
   capture_output=True,
  )
  assert proc.returncode == 0, proc.stderr
  assert 'would_change=1' in proc.stdout


def test_env_empty_values_inline_comments_and_ls_coordinator_secrets_override(tmp_path):
 root = tmp_path
 custom_gw = root / 'data/custom-gw/item'
 custom_gw.parent.mkdir(parents=True)
 custom_gw.write_text('gw')
 custom_ctx = root / 'data/custom-ctx/item'
 custom_ctx.parent.mkdir(parents=True)
 custom_ctx.write_text('ctx')
 custom_ls_norm = root / 'data/custom-ls-secrets/normal.key'
 custom_ls_prot = root / 'data/custom-ls-secrets/protected.key'
 custom_ls_norm.parent.mkdir(parents=True)
 custom_ls_norm.write_text('norm')
 custom_ls_prot.write_text('prot')
 (root / '.env').write_text(
  '# SHARED_DATA_DIR=.\n'
  'SHARED_DATA_DIR=\n'
  'OPERATIONS_DATA_DIR=   # empty with comment\n'
  'API_GATEWAY_DATA_DIR=data/custom-gw # inline comment\n'
  'CONTEXT_SERVICE_DATA_DIR="data/custom-ctx" # quoted inline comment\n'
  'LS_COORDINATOR_SECRETS_DIR=data/custom-ls-secrets # override\n'
 )
 env = {
  'MIGRATE_CHOWN': '/bin/true',
  'MIGRATE_LSTAT_MAP': json.dumps({
   str(custom_gw): {'uid': 0, 'gid': 0},
   str(custom_ctx): {'uid': 0, 'gid': 0},
   str(custom_ls_norm): {'uid': 0, 'gid': 0},
   str(custom_ls_prot): {'uid': 1000, 'gid': 65532},
  }),
 }
 res = run(root, '--dry-run', env=env)
 assert res.returncode == 0, res.stderr
 assert 'protected_65532_skipped=1' in res.stdout
 assert 'would_change=3' in res.stdout


def test_env_dot_and_rollback_root_are_rejected(tmp_path):
 root = tmp_path
 (root / '.env').write_text('SHARED_DATA_DIR=.\n')
 res = run(root, '--dry-run')
 assert res.returncode == 1
 assert 'escapes root' in res.stderr
 (root / '.env').unlink()
 manifest = root / 'root-rollback.json'
 manifest.write_text(json.dumps([{'path': str(root), 'uid': 0, 'gid': 0}]))
 rb = run(root, '--rollback', str(manifest), '--dry-run')
 assert rb.returncode == 2
 assert 'unsafe rollback manifest entry' in rb.stderr
