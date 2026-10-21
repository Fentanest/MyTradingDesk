import datetime, hashlib, json, os, pathlib, re, subprocess, sys
root=pathlib.Path.cwd(); folder=root/'.sol-logs/SW-P25/evidence/fix'
name=sys.argv[1]; cmd=sys.argv[2:]
paths=subprocess.check_output(['git','ls-files','apps/open-trading-api/core-engine-rust','tests/architecture','contracts','scripts/verify-repository-contracts.sh'],text=True).splitlines()
paths+=['apps/open-trading-api/core-engine-rust/src/graph_runtime/replay_daily_tests.rs']
def hashes():return {p:hashlib.sha256((root/p).read_bytes()).hexdigest() for p in paths if (root/p).is_file()}
r={'command':cmd,'cwd':str(root),'started_at':datetime.datetime.now(datetime.timezone.utc).isoformat(),'input_hashes':hashes(),'environment':{k:os.environ[k] for k in ['TMPDIR','CARGO_TARGET_DIR','CARGO_BUILD_JOBS','CARGO_PROFILE_DEV_DEBUG','CARGO_PROFILE_TEST_DEBUG','PYTHONPATH','PYTHONDONTWRITEBYTECODE','PYTEST_DISABLE_PLUGIN_AUTOLOAD'] if k in os.environ}}
with (folder/(name+'.log')).open('w') as f: rc=subprocess.call(cmd,stdout=f,stderr=subprocess.STDOUT)
s=(folder/(name+'.log')).read_text()
r.update(exit_code=rc,finished_at=datetime.datetime.now(datetime.timezone.utc).isoformat(),inputs_unchanged=r['input_hashes']==hashes(),summaries=re.findall(r'(?:test result:.*|\d+ failed, \d+ passed[^\n]*|\d+ passed[^\n]*)',s),log_sha256=hashlib.sha256(s.encode()).hexdigest())
(folder/(name+'-receipt.json')).write_text(json.dumps(r,indent=2))
print(json.dumps({k:v for k,v in r.items() if k not in ['input_hashes','environment']}));sys.exit(rc)
