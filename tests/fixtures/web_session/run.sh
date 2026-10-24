#!/usr/bin/env bash
# No production compose, network, credential mount, or order endpoint.
set -euo pipefail
root="$(cd "$(dirname "$0")/../../.." && pwd)"
work="${root}/.sol-logs/${1:-AUTH-03}/nginx"
mkdir -p "${work}/html" "${work}/tmp" "${work}/cache" "${work}/data"
export TMPDIR="${work}/tmp" GOTMPDIR="${work}/tmp" GOCACHE="${work}/cache"
export CGO_ENABLED=0 GOPROXY=off GOSUMDB=off
cd "${root}/apps/open-trading-api/api-gateway-go"
go test -c -o "${work}/session.test" "${root}/tests/fixtures/web_session/nginx_test.go"
python3 - "${root}" "${work}" <<'PY'
from pathlib import Path
import sys
root, work = map(Path, sys.argv[1:])
s = (root / 'apps/web-gateway/nginx.conf').read_text()
for old, new in [('api-gateway:2997','127.0.0.1:2997'), ('context-service:8003','127.0.0.1:8003'), ('workspace-ui:3000','127.0.0.1:3000'), ('watch-bot-live-ui:3000','127.0.0.1:3001'), ('/usr/share/nginx/html','/fixture/html')]:
    assert old in s
    s = s.replace(old, new)
(work/'default.conf').write_text(s)
(work/'nginx.conf').write_text('''worker_processes 1;
pid /fixture/nginx.pid;
error_log /fixture/error.log warn;
events { worker_connections 128; }
http {
    include /etc/nginx/mime.types;
    access_log off;
    client_body_temp_path /fixture/tmp/body;
    proxy_temp_path /fixture/tmp/proxy;
    fastcgi_temp_path /fixture/tmp/fastcgi;
    uwsgi_temp_path /fixture/tmp/uwsgi;
    scgi_temp_path /fixture/tmp/scgi;
    include /fixture/default.conf;
}
''')
# Stand-ins only: production login assets are AUTH-04-owned and absent here.
for name in ('index.html','login.html','login.js','login.css'):
    (work/'html'/name).write_text('fixture')
PY
docker run --rm --network none --read-only --cap-drop ALL \
  --user "$(id -u):$(id -g)" --name auth-03-nginx-fixture \
  -v "${work}:/fixture" --entrypoint /fixture/session.test \
  nginx:1.27-alpine -test.v -test.timeout=45s
