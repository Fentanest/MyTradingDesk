package handlers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// writeUSMaster lays down a us-symbols.json like the core-engine collector does.
func writeUSMaster(t *testing.T, rows []map[string]any) string {
	t.Helper()
	root := t.TempDir()
	raw, err := json.Marshal(rows)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	path := newUSSymbolStore(root).path()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	return root
}

// **회귀 고정: `@US`/`@ALL` 는 실시간 구독 목록이 아니라 미장 마스터 전종목이다.**
//
// 종전에는 환경 변수 고정 23종(제거됨)만 반환해 `@US`=23,
// `@ALL`=4,391 이 나왔다. 마스터에 12,228종을 갖고 있는데도 그랬다.
func TestOverseasUniverseComesFromTheMasterNotTheFeedSubscription(t *testing.T) {
	root := writeUSMaster(t, []map[string]any{
		// active=false 가 대다수다. 그 필드는 "실시간 구독 중인가"라서
		// 필터로 쓰면 고치려던 증상으로 되돌아간다.
		{"symbol": "F", "exchange": "NYS", "name_en": "FORD MOTOR", "name_ko": "포드", "active": false},
		{"symbol": "T", "exchange": "NYS", "name_en": "AT&T INC", "name_ko": "AT&T", "active": false},
		{"symbol": "AAPL", "exchange": "NAS", "name_en": "APPLE INC", "name_ko": "애플", "active": true},
	})
	store := newUSSymbolStore(root)

	members, total := store.overseasUniverseMembers(0)
	codes := map[string]bool{}
	for _, m := range members {
		codes[m.Code] = true
	}
	if !codes["F"] || !codes["T"] {
		t.Fatalf("구독하지 않는 마스터 종목도 포함해야 한다: %v", codes)
	}
	if total != 3 {
		t.Fatalf("마스터 3종만 나와야 한다(고정 종목 없음), total=%d", total)
	}
	if len(members) != total {
		t.Fatalf("cap 0 이면 자르지 않는다: %d vs %d", len(members), total)
	}
}

// cap 으로 자르면 마스터 순서대로 잘리고 자르기 전 총계를 알려준다.
func TestOverseasUniverseCapKeepsMasterOrderAndTotal(t *testing.T) {
	root := writeUSMaster(t, []map[string]any{
		{"symbol": "AAA", "exchange": "NAS", "name_en": "A", "active": false},
		{"symbol": "BBB", "exchange": "NAS", "name_en": "B", "active": false},
		{"symbol": "CCC", "exchange": "NAS", "name_en": "C", "active": false},
	})
	members, total := newUSSymbolStore(root).overseasUniverseMembers(2)
	if len(members) != 2 || total != 3 || members[0].Code == "" {
		t.Fatalf("cap 2: members=%d total=%d", len(members), total)
	}
}

// 중복 제거 — 마스터에 같은 티커가 둘이어도 한 번만.
func TestOverseasUniverseDedupesSubscribedAndMaster(t *testing.T) {
	root := writeUSMaster(t, []map[string]any{
		{"symbol": "AAPL", "exchange": "NAS", "name_en": "APPLE INC", "active": true},
		{"symbol": "AAPL", "exchange": "NAS", "name_en": "APPLE INC", "active": true},
	})
	members, _ := newUSSymbolStore(root).overseasUniverseMembers(0)
	count := 0
	for _, m := range members {
		if m.Code == "AAPL" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("AAPL 이 %d 번 나왔다", count)
	}
}

// 마스터 파일이 없으면 유니버스는 빈 목록이다(고정 종목으로 채우지 않는다).
func TestOverseasUniverseEmptyWhenMasterMissing(t *testing.T) {
	members, total := newUSSymbolStore(t.TempDir()).overseasUniverseMembers(0)
	if len(members) != 0 || total != 0 {
		t.Fatalf("마스터가 없으면 비어야 한다: %d/%d", len(members), total)
	}
}
