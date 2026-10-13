#!/usr/bin/env bash
# 미장 전종목 구독의 **부하와 커버리지** 실측. 읽기 전용이다 — 등록도 주문도 하지 않는다.
#
# ## 왜 필요한가
#
# `us-symbols.json` 12,228종은 **KIS 마스터 명단이지 LS 취급 종목 명단이 아니다.**
# 등록 ack 는 근거가 되지 않는다(문서 §12 — LS 는 없는 tr_key 에도 rsp_cd=00000 을
# 준다). 그래서 "LS 가 실제로 몇 종에 틱을 주는가"는 **장중에 틱이 온 종목을 세는
# 것으로만** 알 수 있다. 이 스크립트가 그 숫자를 만든다.
#
# ## 언제 돌리나
#
# **미장 정규장(22:30~05:00 KST) 중에.** 주간거래/프리마켓에 돌리면 그 시간대에
# 거래되는 소수만 잡혀 커버리지를 과소 판정한다(실측: 배치 직후 주간거래 시간에는
# 24종뿐이었다).
#
# ## 판정 기준
#
# 부하는 `publish_errs` · `reconnects` · `candle_drops` **세 개가 0 인지로만** 본다.
# `read_gap_max_us` 는 **전 샤드 중 최대** 프레임 간격이라 조용한 샤드 하나가 값을
# 지배한다 — 부하 지표로 읽으면 오판한다.
#
# 사용법:  scripts/ls-us-universe-measure.sh [간격초]
#          간격초를 주면 그 간격으로 두 번 재서 증분(틱/분)을 함께 낸다.

set -euo pipefail
cd "$(dirname "$0")/.."

redis() { docker compose exec -T redis redis-cli "$@" 2>/dev/null | tr -d '\r'; }

# 미장 심볼은 영문 대문자로 시작한다. 국장은 6자리 숫자라 이 패턴으로 갈린다.
us_ticked() {
	redis --scan --pattern 'md:last:*' | sed 's/^md:last://' | grep -cE '^[A-Z][A-Z0-9.-]*$' || true
}

snapshot() {
	redis HGETALL md:feed:status | paste - -
}

field() { snapshot | awk -v k="$1" '$1==k {print $2}'; }

report() {
	local label="$1"
	echo "── $label ($(date '+%H:%M:%S %Z'))"
	printf '   세션 %s · 샤드 %s/%s · 투자자 %s/%s\n' \
		"$(field session)" "$(field connected_shards)" "$(field shards)" \
		"$(field connected_investor_shards)" "$(field investor_shards)"
	printf '   유니버스 국장 %s + 미장 %s · 등록 %s\n' \
		"$(field domestic_symbols)" "$(field overseas_symbols)" "$(field subscribed)"
	printf '   틱 %s · 호가 %s · VI %s\n' "$(field ticks)" "$(field obticks)" "$(field vicks)"
	printf '   [부하 판정] publish_errs %s · reconnects %s · candle_drops %s\n' \
		"$(field publish_errs)" "$(field reconnects)" "$(field candle_drops)"
	printf '   [참고] read_gap_max_us %s ← 전 샤드 최대 간격이라 부하 지표가 아님\n' \
		"$(field read_gap_max_us)"
	printf '   Redis %s / %s · 키 %s\n' \
		"$(redis INFO memory | awk -F: '/^used_memory_human/{print $2}')" \
		"$(redis INFO memory | awk -F: '/^maxmemory_human/{print $2}')" \
		"$(redis DBSIZE)"
	printf '   ▶ 미장 커버리지: 틱이 온 종목 %s / 등록 %s\n' \
		"$(us_ticked)" "$(field overseas_symbols)"
}

report "1차"

interval="${1:-}"
if [[ -n "$interval" ]]; then
	t0_ticks=$(field ticks)
	t0_us=$(us_ticked)
	sleep "$interval"
	echo
	report "2차 (+${interval}s)"
	echo
	echo "── 증분"
	printf '   틱 +%s (%.1f/s)\n' "$(($(field ticks) - t0_ticks))" \
		"$(awk -v d="$(($(field ticks) - t0_ticks))" -v s="$interval" 'BEGIN{print d/s}')"
	printf '   신규 틱 종목 +%s\n' "$(($(us_ticked) - t0_us))"
fi
