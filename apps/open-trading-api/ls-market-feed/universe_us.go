package main

// 미장 전종목 실시간 유니버스 — `symbols.json` 매니페스트를 그대로 읽는다.
//
// # 왜 매니페스트인가 (LS `g3190` 은 기각됐다)
//
// 미장 "전종목 명단"의 정본은 core-engine 이 KIS 정적 마스터(nasmst/nysmst/amsmst)
// 에서 만들어 공유 catalog에 놓는
// `${LS_FEED_DATA_ROOT}/symbols.json`(= `/app/data/shared/catalog/us/symbols.json`)이다
// (실측 12,228행). **파일명에 `us-` 접두를 다시 붙이지 말 것** — 마운트 루트가 이미
// `.../catalog/us` 라 `us/us-symbols.json` 을 찾게 되고, 읽기 실패는 치명적이지 않아
// 피드가 조용히 명시 목록 23종만으로 돈다(2026-09-04 근인).
// LS 해외 마스터 `g3190` 은 core-engine `us_master.rs` 모듈 주석에서 이미 기각됐다 —
// ① 현재 코드가 명세에 없는 `exgubun="0"` 을 보내 캐시가 `items: 0` 이고
// ② 고쳐도 `10페이지 × 500건 = 5,000건` 상한이라 12,693건을 담지 못한다.
// **여기서 그 길을 다시 파지 말 것.** 피드는 shared catalog exact read-only mount만
// 읽고, `.env`의 host/legacy 경로 override와 거대 공용 데이터 bind는 다시 도입하지 않는다.
//
// # 매니페스트 행에서 쓰는 필드
//
//	symbol         티커(실측 최대 5자 — LS tr_key 는 16자까지 담는다)
//	exchcd         "81"(NYS·AMS) | "82"(NAS) — tr_key 접두이자 **조회 축**
//	exchange       "NAS" | "NYS" | "AMS" — Market 이름 유도용
//	security_type  "2"=주식(6,236) "3"=ETP/ETF(5,992). "1"지수·"4"워런트는 실측 0건
//
// `eligible`/`exclude_reason` 은 **이 파일에 없다** — 카탈로그
// (`kis-master/us-master-latest.json`)에만 있고, 매니페스트에는 `eligible` 인 행만
// 승격된다. 즉 여기 있는 12,228행은 이미 한 번 걸러진 명단이다.
//
// # 국장과 달리 ETF 를 빼지 않는다
//
// 국장 `isSubscribable` 은 ETF/ETN 을 제외한다. 미장은 기본으로 넣는다. 근거는
// 셋이다 — ① 사용자 요구가 "등록 안 해도 싹 다"였다 ② 데스크가 지금도 QQQ·SOXX·
// SPY·DIA·IWM 을 명시 구독 중이라 ETF 를 빼면 **지금 되던 것이 되지 않는다**
// ③ 우선주 재포함 때와 같은 논리로, ETF 도 전략이 감시하고 싶어 할 거래 종목이다.
// 좁히고 싶으면 `LS_FEED_OVERSEAS_SECURITY_TYPES` 로 줄인다(빈 값 = 전부).
//
// # 소켓당 종목 수를 국장과 따로 두는 이유
//
// 하드 제약은 **소켓 용량이 아니라 소켓 개수**다. 실측(문서 §11.3)에서 단일 소켓이
// 국장 전종목 4,288건 등록을 0에러로 받았고, 반대로 **공인 IP 단위 신규 연결
// 제한**은 몰아 열면 40소켓이 0개 성공한다. 미장 12,228을 국장과 같은 200/소켓으로
// 쪼개면 샤드가 62개 늘어 기동 자체가 그 제한을 때린다. 그래서 미장은 큰 샤드를
// 쓴다(기본 1,500/소켓 → 9샤드). 소켓당 등록 rate 40/s 는 별개 제약이라 그대로
// 지켜진다 — 1,500종 × 2종류(체결/호가) = 3,000건이 33/s 로 약 91초 콜드스타트다.
//
// # 실패해도 유니버스를 비우지 않는다
//
// 파일이 없거나 깨졌으면 **에러를 반환하고 호출자는 마스터 없이 계속 간다.** 이때
// 사용자가 저장한 거래소가 있는 관심종목·봇 항목만 저장값으로 구독하고, 거래소가 빈
// 항목은 구독하지 않고 미확인(`demand_unknown_overseas`)으로 센다. 국장은 영향이 없다.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// usManifestRow is one row of `us-symbols.json`. 모르는 필드는 무시한다 —
// 정본은 core-engine 이고 여기서는 구독에 필요한 넷만 본다.
type usManifestRow struct {
	Symbol       string `json:"symbol"`
	Exchcd       string `json:"exchcd"`
	Exchange     string `json:"exchange"`
	SecurityType string `json:"security_type"`
	NameEn       string `json:"name_en"`
}

// 매니페스트 파일명. **`us-symbols.json` 이 아니다** — 마운트 루트가 이미
// `/app/data/shared/catalog/us` 라 파일명에 `us-` 를 또 붙이면 `us/us-symbols.json`
// 이 되어 실재하지 않는 경로가 된다. 정본은 docker-compose.yml 의
// `LS_FEED_DATA_ROOT` 주석("…/catalog/us/symbols.json을 유니버스로 쓴다")이고
// core-engine `us_master.rs` 가 그 이름으로 쓴다.
//
// 2026-09-04 실측: 이 오타 때문에 읽기가 `no such file or directory` 로 실패했고,
// 실패가 **치명이 아니라서**(main.go 주석) 경고 한 줄만 남긴 채 명시 목록 25종으로
// 조용히 돌고 있었다. 미장 실시간·분봉 적재가 25종에 묶여 있던 원인이다.
const usManifestFileName = "symbols.json"

// USManifestPath returns the manifest path under the mounted data root.
func USManifestPath(dataRoot string) string {
	return filepath.Join(dataRoot, usManifestFileName)
}

// usSecurityTypeSet turns the configured csv into a lookup. 빈 설정은 **전부 허용**
// 이다(nil 반환) — "빈 값이면 아무것도 통과 못 한다"로 두면 오타 한 번에 미장
// 유니버스가 통째로 사라지고, 그 실패는 로그에 이유가 남지 않는다.
func usSecurityTypeSet(types []string) map[string]bool {
	out := map[string]bool{}
	for _, t := range types {
		if t = strings.TrimSpace(t); t != "" {
			out[t] = true
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// LoadUSManifestSymbols reads the manifest into realtime-ready Symbols.
//
// 6.2MB / 12,228행이라 스트리밍으로 훑는다. 한 행이 깨져도 그 행만 버리고 계속
// 간다 — 배열 자체가 깨졌을 때만 에러다.
func LoadUSManifestSymbols(path string, types map[string]bool) ([]Symbol, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	dec := json.NewDecoder(bufio.NewReaderSize(file, 1<<16))
	if _, err := dec.Token(); err != nil { // 여는 '['
		return nil, fmt.Errorf("us manifest: %w", err)
	}
	out := make([]Symbol, 0, 13000)
	seen := map[string]bool{}
	skippedType, skippedShape := 0, 0
	for dec.More() {
		var row usManifestRow
		if err := dec.Decode(&row); err != nil {
			return nil, fmt.Errorf("us manifest row: %w", err)
		}
		symbol := strings.ToUpper(strings.TrimSpace(row.Symbol))
		exchcd := strings.TrimSpace(row.Exchcd)
		// tr_key 는 18자에 `exchcd`(2) + 티커가 들어간다. 실측 최대 5자라 걸릴 일이
		// 없지만, 넘치면 등록은 ack 를 받고도(§12: ack 는 tr_key 를 검증하지 않는다)
		// 틱이 영영 오지 않는다 — 조용한 실패라 여기서 자른다.
		if symbol == "" || len(symbol) > 16 || (exchcd != "81" && exchcd != "82") {
			skippedShape++
			continue
		}
		if types != nil && !types[strings.TrimSpace(row.SecurityType)] {
			skippedType++
			continue
		}
		if seen[symbol] {
			continue
		}
		seen[symbol] = true
		// exchcd (81/82) is authoritative; the text only names the market.
		_, market, ok := overseasExchange(row.Exchange)
		if !ok {
			_, market, _ = overseasExchange(exchcd)
		}
		name := strings.TrimSpace(row.NameEn)
		if name == "" {
			name = symbol
		}
		out = append(out, Symbol{
			Shcode:      symbol,
			Name:        name,
			Market:      market,
			RealtimeKey: padRight(exchcd+symbol, 18),
			TradeTR:     overseasTradeTR,
			QuoteTR:     overseasQuoteTR,
		})
	}
	if skippedShape > 0 || skippedType > 0 {
		log.Printf("us manifest: %d rows skipped (security_type %d, shape %d)",
			skippedType+skippedShape, skippedType, skippedShape)
	}
	return out, nil
}
