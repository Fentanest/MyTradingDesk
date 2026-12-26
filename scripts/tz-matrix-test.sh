#!/usr/bin/env bash
# 시간대 계약 검사 — **컨테이너 `TZ` 를 바꿔도 결과가 같아야 한다.**
#
# ## 계약
#
# 이 저장소의 시간대 규약은 "존을 코드에 명시한다" 이다. `TZ` 환경변수는 **로그 표시
# 전용**이고 저장값·판정·비교에는 영향을 주지 않는다. 이 스크립트는 그 계약을 기계가
# 검사하게 만든다 — 여러 `TZ` 로 같은 테스트를 돌려 **전부 같은 결과**가 나와야 한다.
#
# ## 왜 필요한가 (사람 grep 은 실제로 틀렸다)
#
# 2026-08-19 감사에서 나는 `time.Local` 만 grep 하고 api-gateway 를 "시간대 무관" 으로
# 분류했는데 틀렸다. `time.Now().Format("20060102")` 같은 코드는 **grep 에 안 걸린다** —
# `time.Now()` 가 돌려주는 Time 이 `time.Local` 을 품기 때문에 달력값을 뽑는 순간
# TZ 에 의존하는데, 소스에는 `Local` 이라는 글자가 없다. 실제로 그 서비스에는 브로커
# 주문·조회에 쓰는 거래일 생성이 7곳 있었다.
#
# 그래서 판정을 사람 눈에서 **테스트로 옮긴다.**
#
# ## 타임존 선택 근거
#
#   UTC                  기준선(운영 컨테이너 다수가 이 값)
#   Asia/Seoul           운영 기본값. 이것만 통과하는 것은 증거가 아니다
#   America/New_York     미장 축. DST 가 있어 고정 오프셋 가정을 깬다
#   Pacific/Kiritimati   UTC+14. **KST/UTC 만 보면 부호가 같은 오류를 놓친다** —
#                        KST(+9) 와 UTC(0) 사이에서만 재면 "+ 방향으로 밀리는 버그" 를
#                        발견해도 크기를 오판하고, KST 를 넘어서는 오차는 아예 못 본다
#
# ## 쓰는 법
#
#     scripts/tz-matrix-test.sh              # 기본(빠른 것: go 3종)
#     scripts/tz-matrix-test.sh feed         # 특정 스위트만
#     scripts/tz-matrix-test.sh all          # rust/python 포함(느림)
#     scripts/tz-matrix-test.sh all --strict # 미실행·균일 실패·flaky도 실패
#
# `TZ_MATRIX_EVIDENCE_DIR` 를 지정하면 각 칸(스위트×존, 대조군 포함)의 실행 출력 전문을
# 그 폴더에 `<suite>-<zone>.log`(대조군은 `-control`)로 남긴다. 지정이 없으면 남기지 않는다.
# 실패한 칸의 전문이 로그에서 사라지던 #92 를 위해 validate-all 이 이 폴더를 넘긴다.
#
# 기본 판정은 기존 계약대로 TZ별 차이만 nonzero다(진단용). `--strict`는 검증용으로,
# 시간대 결함뿐 아니라 flaky·균일 실패·미실행·0건 실행도 검증 미완료로 보고 nonzero를
# 반환한다. validate-all.sh 는 baseline·full 모두 `--strict` 로 부른다.
# 실패하면 그 스위트를 그 `TZ` 로 직접 돌려 어느 테스트인지 본다.

set -uo pipefail

# 저장소 루트를 **경로가 아니라 git 으로** 잡는다.
#
# 종전에는 `cd "$(dirname "$0")/.."` 였는데, 스크립트를 다른 곳으로 복사해 돌리면
# 그 복사본의 상위를 루트로 잡아 **모든 스위트가 조용히 실패**한다(실측으로 밟았다 —
# 실행 중인 스크립트를 편집하면 bash 가 깨지므로 사본을 만들어 돌렸다가, 이번엔
# 루트가 어긋나 "네 존 전부 실패" 라는 가짜 결과를 얻었다). 두 오염 다 측정이 아니라
# 나를 잰 것이다.
# 사본을 돌릴 일이 있다(실행 중 편집 금지 때문에). 그때는 루트를 명시한다.
ROOT="${TZ_MATRIX_ROOT:-}"
[ -n "$ROOT" ] || ROOT=$(git -C "$(dirname "$0")" rev-parse --show-toplevel 2>/dev/null) || ROOT=""
if [ -z "$ROOT" ] || [ ! -d "$ROOT/apps" ]; then
	ROOT=$(cd "$(dirname "$0")/.." && pwd)
fi
if [ ! -d "$ROOT/apps" ]; then
	echo "저장소 루트를 못 찾았다: ROOT=$ROOT" >&2
	exit 2
fi
CALLER_PWD="$PWD"
cd "$ROOT"

ZONES=(UTC Asia/Seoul America/New_York Pacific/Kiritimati)
# A changed TZ can make Go request build-cache entries that were not present
# during the preceding zone. Codex's workspace-write sandbox exposes the host
# default cache read-only, so use an explicit writable cache instead of
# misclassifying a cache write error as a timezone-dependent test failure.
TZ_MATRIX_GO_CACHE="${TZ_MATRIX_GO_CACHE:-${TMPDIR:-/tmp}/mytradingdesk-tz-matrix-go-cache}"
mkdir -p "$TZ_MATRIX_GO_CACHE"

# Import-time dotenv loaders must not see host app credentials. Copy without
# opening .env* (at any depth) or runtime data, and mount only that snapshot.
# tar preserves symlinks rather than following them into host files.
run_python_suite() (
	app="$1"
	shift
	source_dir=$(mktemp -d "${TMPDIR:-/tmp}/mytradingdesk-tz-source.XXXXXX") || return
	trap 'rm -rf "$source_dir"' EXIT
	local app_dir="apps/$app"
	mkdir -p "$source_dir/$app_dir" || return
	tar -C "$ROOT/$app_dir" --exclude='.env*' --exclude='data' -cf - . |
	    tar -C "$source_dir/$app_dir" -xf - || return
	if [[ -d "$ROOT/apps/py-shared" ]]; then
		mkdir -p "$source_dir/apps/py-shared" || return
		tar -C "$ROOT/apps/py-shared" --exclude='.env*' --exclude='data' -cf - . |
		    tar -C "$source_dir/apps/py-shared" -xf - || return
	fi
	if [[ "$app" == context-service ]]; then
		# These tests resolve shared tracked fixtures from the repository layout.
		local fixture
		for fixture in tests/e2e/fixtures/disclosure-ratios.json \
		    apps/open-trading-api/contracts/domestic-stock-code-cases.json; do
			install -D -m 0644 "$ROOT/$fixture" "$source_dir/$fixture" || return
		done
	fi
	docker compose --env-file /dev/null -p verify -f "$ROOT/scripts/tz-matrix-compose.yml" \
	    run --rm --no-deps --pull never -v "$source_dir:/src:ro" -w "/src/$app_dir" --entrypoint sh "$@"
)

# suite 이름 → 실행 명령. 새 서비스를 추가할 때 여기에 한 줄 늘린다.
run_suite() {
	case "$1" in
	n13-u9) (cd "$ROOT/apps/open-trading-api/strategy_builder/frontend" && NEXT_PUBLIC_API_URL=http://127.0.0.1:1 node --import tsx --test src/components/board/indices/*.test.ts src/components/markets/shared/desk/live/relative-strength*.test.ts) ;;
	# Go 는 `-v` 로 돌린다 — 기본 출력은 전부 t.Skip 인 패키지도 `ok` 한 줄이라
	# (예: REDIS_TEST_URL 없이 Redis 시험만 있는 패키지) 실행 여부를 셀 수 없다.
	feed)      (cd "$ROOT/apps/open-trading-api/ls-market-feed"  && GOCACHE="$TZ_MATRIX_GO_CACHE" go test -count=1 -v ./... ) ;;
	# handlers 실측(TZ=UTC·heavy-run·격리 Redis, 존 루프 전 프리롤 빌드 후): 워밍 375.15s,
	# 수리 전 부하 측정 419.5s, #92 보고 350~440s. 10m=600s 는 워밍의 1.6배·부하
	# 최대의 1.43배다. 콜드 cargo 빌드는 프리롤로 존 밖에 있으므로 이 한도는 시험
	# 자체의 변동만 덮는다(숨기기용 증가 아님).
	gateway)   (cd "$ROOT/apps/open-trading-api/api-gateway-go"  && GOCACHE="$TZ_MATRIX_GO_CACHE" MTD_CORE_BIN="$gateway_core_bin" go test -count=1 -timeout 10m -v ./... ) ;;
	engine)    (cd "$ROOT/apps/open-trading-api/core-engine-rust" && cargo test --locked -j 4 -q -- --test-threads=4 ) ;;
	# 국장 시계 계약만 의존 없이 고정한 것. 전체 pytest 스위트는 외부 의존이 무거워
	# 이 환경에서 수집되지 않으므로(requests 등), 계약 자체를 unittest 로 분리했다.
	context)   (cd "$ROOT/apps/context-service"  && python3 -m unittest tests.test_kst_clock_contract ) ;;
	# N7-F/P8-V3: 시험 전용 Compose는 운영 마운트·키·고정 방화벽 브리지를
	# 상속하지 않는다. .env를 읽지 않고 이미 있는 서비스 이미지로만 실행한다.
	# 전체 스위트는 **컨테이너 안에서** 돈다. 호스트에는 의존 트리가 없지만
	# (수집 140건 에러) 서비스 이미지에는 requests·yfinance·pandas 가 전부 있고
	# pytest 하나만 없다. 소스를 마운트해 pytest 만 얹으면 385건이 수집된다.
	#
	# DB URL 두 개를 비우는 이유: 이 컨테이너의 실환경이 테스트로 새어
	# `test_disabled_without_database_url` 이 "DB 미설정" 상태를 관측하지 못한다.
	# `service/config.py` 가 `CONTEXT_SERVICE_DATABASE_URL` → `DATABASE_URL` 순으로
	# 읽으므로 **둘 다** 비워야 한다. 실측 확인했다 — 비우면 통과한다.
	# **시간대와 무관한 실패**이고, 네 존에서 똑같이 나므로 판정을 흐리지 않는다.
	context-full) run_python_suite context-service -e "TZ=$TZ_MATRIX_ZONE" -e "DATABASE_URL=" -e "CONTEXT_SERVICE_DATABASE_URL=" context-service \
	    -c 'pip install --quiet pytest >/dev/null 2>&1; python -m pytest -q' ;;
	# 시장별 거래일 계약만 의존 없이 고정한 것(전체 pytest 는 의존이 무겁다).
	agents)    (cd "$ROOT/apps/tradingagents"    && python3 -m unittest tests.test_market_clock_contract ) ;;
	# context-full 과 같은 방식(컨테이너 + 소스 마운트 + pytest). 1,072건이 돈다.
	#
	# `test_doc_sync_*` 7개는 제외한다 — 저장소 경로 깊이를 가정해 `/src` 마운트에서
	# `IndexError: 3` 로 **수집 자체가 실패**한다. 시간대와 무관하고, 남겨 두면 62건
	# 수집 오류로 스위트 전체가 안 돈다.
	# The optional DeepSeek integration test is enabled by a real key. Matrix
	# tests must not inherit that production credential and contact a live LLM.
	# The startup owner-file loader overwrites environment keys, so disable it
	# as well; merely clearing DEEPSEEK_API_KEY still loaded the mounted secret.
	agents-full) run_python_suite tradingagents -e "TZ=$TZ_MATRIX_ZONE" -e "DEEPSEEK_API_KEY=placeholder" \
	    -e "TRADINGAGENTS_CREDENTIALS_DIR=" -e "TRADINGAGENTS_REQUIRED_CREDENTIAL_FILES=" tradingagents-web \
	    -c 'pip install --quiet pytest >/dev/null 2>&1; python -m pytest -q --ignore-glob="tests/test_doc_sync_*"' ;;
	*) echo "unknown suite: $1" >&2; return 2 ;;
	esac
}


FAST=(feed gateway context agents)
SLOW=(engine context-full agents-full)

TZ_MATRIX_GATEWAY_CORE_PREBUILD=1
TZ_MATRIX_REDIS_SUITES="feed gateway"
TZ_MATRIX_SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib/tz-matrix-core.sh
source "${TZ_MATRIX_SCRIPT_DIR}/lib/tz-matrix-core.sh"

tz_matrix_main "$@"

if [ $fail -ne 0 ]; then
	echo "❌ **시간대 결함**: 존마다 결과가 달라지는 스위트가 있다 — 존을 코드에 명시하지 않았다"
	echo "   재현: cd <서비스> && TZ=<존> <테스트 명령>"
fi
if [ $flaky -ne 0 ]; then
	echo "⚠️  **판정 불가**: 대조군(같은 존 재실행)이 흔들리는 스위트가 있다 — 그 스위트는"
	echo "   비결정적이라 시간대 결함 여부를 말할 수 없다. 먼저 그 비결정성을 없애야 한다."
fi
if [ $uniform -ne 0 ]; then
	echo "⚠️  **실행된 존 전부에서 똑같이 실패하는** 스위트가 있다 — 시간대 결함은 아니지만 실패다."
	echo "   시간대와 무관한 별개 문제이므로 따로 본다."
fi
if [ $skip -ne 0 ]; then
	echo "⚠️  **미실행·0건 실행이 있다** — 그 범위는 검사되지 않았다"
fi
if [ $fail -eq 0 ] && [ $flaky -eq 0 ] && [ $uniform -eq 0 ] && [ $skip -eq 0 ]; then
	echo "✅ 전 스위트가 모든 TZ 에서 동일하게 통과 — 계약 유지"
fi

if [ $STRICT -ne 0 ] && {
	[ $fail -ne 0 ] || [ $flaky -ne 0 ] || [ $uniform -ne 0 ] || [ $skip -ne 0 ];
}; then
	echo "❌ strict 판정: fail/flaky/uniform/skip 중 하나 이상이 있어 검증이 완결되지 않았다"
	exit 1
fi
exit $fail
