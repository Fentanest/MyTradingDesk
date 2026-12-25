package handlers

// 미장 종목 마스터 로더.
//
// core-engine 이 수집해 두는 `shared/catalog/us/symbols.json`을 국내 `symbols.json`
// 과 같은 mtime 캐시 방식으로 읽는다. 마스터가 없으면 빈 목록이다(고정 종목으로
// 채우지 않는다).
//
// ⚠ `active` 필드는 "실시간 구독 중인가"라서 종목 존재 판정에 쓰지 말 것.

import (
	"strings"
)

// usSymbol is one row of data/us-symbols.json (core-engine us_master collector).
type usSymbol struct {
	SecurityType string `json:"security_type"`
	// KIS US master [22]: 001 ETF, 002 ETN, 003 ETC, 004 Others, 005 VIX ETF, 006 VIX ETN.
	Classification string `json:"classification"`
	Symbol         string `json:"symbol"`
	Exchange       string `json:"exchange"`
	NameEn         string `json:"name_en"`
	NameKo         string `json:"name_ko"`
	Active         bool   `json:"active"`
}

type usSymbolStore struct {
	*diskJSONCatalog[usSymbol]
}

func newUSSymbolStore(root string) *usSymbolStore {
	c := newDiskJSONCatalog(root, "shared/catalog/us/symbols.json", func(list []usSymbol) []usSymbol {
		out := make([]usSymbol, 0, len(list))
		for _, row := range list {
			symbol := strings.ToUpper(strings.TrimSpace(row.Symbol))
			if symbol == "" {
				continue
			}
			row.Symbol = symbol
			row.Exchange = strings.ToUpper(strings.TrimSpace(row.Exchange))
			out = append(out, row)
		}
		return out
	})
	c.keepCacheOnMissing = true
	return &usSymbolStore{diskJSONCatalog: c}
}

// load returns the cached US master, reloading when the file mtime changed.
// A missing/unreadable master is not an error: the universe is simply empty
// (or the previous cache is kept on a missing file).
func (s *usSymbolStore) load() []usSymbol {
	rows, _ := s.diskJSONCatalog.load()
	return rows
}
