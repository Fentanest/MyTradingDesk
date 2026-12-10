package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

func TestWTSFix3PublicPointerModeOnNewAndReusedBundle(t *testing.T) {
	m := newMcalImporter(t.TempDir())
	p := mcalPointer{ManifestSHA256: calendarHash([]byte("manifest")), GenerationID: "f3", ReceivedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	for i := 0; i < 2; i++ {
		if err := m.storeBundle(p, map[string][]byte{"manifest.json": []byte("manifest")}); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(filepath.Join(m.dir, "current.json"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o644 {
			t.Fatalf("publication %d mode %o", i, info.Mode().Perm())
		}
	}
	private := filepath.Join(t.TempDir(), "private.json")
	if err := writeCalendarAtomic(private, map[string]string{"state": "private"}); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(private)
	if info.Mode().Perm() != 0o640 {
		t.Fatal("private writer permission changed")
	}
}

func TestWTSFix3ImportedIndexCalendarAndSpecialClose(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 11, 3, 14, 39, 0, 0, kstZone)
	mcalF3Bundle(t, root, []mcalRow{
		mcalTestRow("krx", "20261102", "open", kst("opening_auction", "08:30:00", "09:00:00"), kst("regular", "09:00:00", "15:20:00"), kst("closing_auction", "15:20:00", "15:30:00")),
		mcalTestRow("krx", "20261103", "open", kst("opening_auction", "08:30:00", "09:00:00"), kst("regular", "09:00:00", "13:50:00"), kst("closing_auction", "13:50:00", "14:00:00")),
	}, now.Add(-time.Hour), now.Add(-time.Minute))
	calendar := NewWTSCalendar(root)
	if err := calendar.publish(now); err != nil {
		t.Fatal(err)
	}
	deps := &Deps{DataRoot: root, WTSCalendar: calendar}
	for _, tc := range []struct {
		at   time.Time
		want string
	}{{now, "20261102"}, {now.Add(time.Minute), "20261103"}} {
		got, err := latestConfirmedKRXTradingDay(context.Background(), deps, tc.at)
		if err != nil || got.Date != tc.want {
			t.Fatalf("%s got %+v err %v", tc.at, got, err)
		}
	}
	// No guessing past an imported unknown current day.
	mcalF3Bundle(t, root, []mcalRow{mcalTestRow("krx", "20261103", "unknown")}, now, now)
	if err := calendar.publish(now); err != nil {
		t.Fatal(err)
	}
	if _, err := latestConfirmedKRXTradingDay(context.Background(), deps, now); err == nil {
		t.Fatal("unknown current date accepted")
	}
}

func TestWTSFix3MemberSnapshotUsesTodayInsteadOfHistoryCutoff(t *testing.T) {
	// 00:00:00 KST 를 고정한다 — 조회일자·basis_date 가 같은 시계에서 나오는지
	// 자정 경계와 무관하게 결정적으로 검증한다.
	now := time.Date(2026, 11, 4, 0, 0, 0, 0, kstZone)
	today := now.In(kstZone).Format("20060102")
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("from") != today || r.URL.Query().Get("to") != today {
			t.Errorf("historical member fanout: %s", r.URL)
		}
		json.NewEncoder(w).Encode(map[string]any{"members": []any{map[string]any{"member_code": "00003", "member_name": "한국증권", "buy_volume": 12, "sell_volume": nil}}, "foreign_buy_total": 12, "foreign_sell_total": 4})
	}))
	defer core.Close()
	app := fiber.New()
	app.Get("/snapshot", func(c *fiber.Ctx) error {
		p, err := fetchMemberSnapshotViewLS(&Deps{
			RustEngine:     core.URL,
			OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }},
		}, c, "000660", "UN")
		if err != nil {
			return err
		}
		return c.JSON(p)
	})
	response, err := app.Test(httptest.NewRequest("GET", "/snapshot", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var got map[string]any
	json.NewDecoder(response.Body).Decode(&got)
	if got["basis_date"] != today || len(asArray(got["buyers"])) != 1 || got["foreign_net_qty"] != float64(8) {
		t.Fatalf("snapshot %+v", got)
	}
}
