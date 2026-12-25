package handlers

// N6-0 owns current-day membership: complete KSP and KSD t9945 responses,
// bracketed by the same known N2 market date. Metadata and hashes are locally
// generated, not broker fields. Historical candle rosters and partial snapshots
// were rejected because neither proves today's NXT membership.
import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/atomicfile"
	"github.com/gofiber/fiber/v2"
)

type NxtMembershipSnapshot struct {
	MembershipAsOfTradingDate string              `json:"membership_as_of_trading_date"`
	KSPComplete               bool                `json:"ksp_complete"`
	KSDComplete               bool                `json:"ksd_complete"`
	AcquiredAt                string              `json:"acquired_at"`
	SourceResponseHashes      map[string][]string `json:"source_response_hashes"`
	SnapshotRevision          string              `json:"snapshot_revision"`
	Codes                     map[string]bool     `json:"codes"`
}
type NxtOrderMembership struct {
	mu        sync.RWMutex
	snapshot  NxtMembershipSnapshot
	collectMu sync.Mutex
}

// Projection is a detached public snapshot; callers cannot change the authority
// by retaining a map reference. Raw refs are content-addressed gateway artifacts.
func (s *NxtOrderMembership) Projection() map[string]any {
	if s == nil {
		return map[string]any{"state": "Unknown"}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	raw, _ := json.Marshal(s.snapshot)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	refs := map[string][]string{}
	for market, hashes := range s.snapshot.SourceResponseHashes {
		for _, hash := range hashes {
			refs[market] = append(refs[market], "order-membership/raw/"+hash+".json")
		}
	}
	out["source_response_refs"] = refs
	return out
}

func (s *NxtOrderMembership) Verdict(code, date string) (string, string, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p := s.snapshot
	if p.MembershipAsOfTradingDate != date || !p.KSPComplete || !p.KSDComplete || p.SnapshotRevision == "" {
		return "Unknown", p.MembershipAsOfTradingDate, p.SnapshotRevision
	}
	listed, ok := p.Codes[code]
	if !ok {
		return "Unknown", date, p.SnapshotRevision
	}
	if listed {
		return "Listed", date, p.SnapshotRevision
	}
	return "NotListed", date, p.SnapshotRevision
}

func (s *NxtOrderMembership) Start(d *Deps) {
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			_ = s.Collect(ctx, d)
			cancel()
			<-ticker.C
		}
	}()
}

func membershipDate(p OrderSessionProjection) string {
	// Any independently known KR axis proves the N2 date. Missing KRX rule raw
	// must not invalidate the known NXT date or its current master snapshot.
	if p.CalendarState != "KnownOpen" {
		return ""
	}
	for _, venue := range p.Venues {
		if venue.State == "KnownOpen" && (venue.Basis == "confirmed" || venue.Basis == "rule_projected") {
			return p.MarketTradingDate
		}
	}
	return ""
}

func (s *NxtOrderMembership) Collect(ctx context.Context, d *Deps) error {
	s.collectMu.Lock()
	defer s.collectMu.Unlock()
	before := membershipDate(d.OrderAuthority.Session("kr", d.OrderAuthority.now()))
	if before == "" {
		return fmt.Errorf("membership_calendar_unknown")
	}
	s.mu.RLock()
	done := s.snapshot.MembershipAsOfTradingDate == before && s.snapshot.KSPComplete && s.snapshot.KSDComplete
	s.mu.RUnlock()
	if done {
		return nil
	}
	if d.LS == nil {
		return fmt.Errorf("membership_transport_unavailable")
	}
	p := NxtMembershipSnapshot{Codes: map[string]bool{}, SourceResponseHashes: map[string][]string{}}
	for _, market := range []struct{ name, gubun string }{{"KSP", "1"}, {"KSD", "2"}} {
		continuation := ""
		seen := map[string]bool{}
		for page := 0; ; page++ {
			if page >= 100 {
				return fmt.Errorf("membership_pagination_incomplete")
			}
			raw, parsed, err := d.LS.CallWithContinuation(ctx, "prod", "/stock/market-data", "t9945", map[string]any{"t9945InBlock": map[string]any{"gubun": market.gubun}}, continuation)
			if err != nil {
				return err
			}
			rows, ok := parsed["t9945OutBlock"].([]any)
			if !ok || len(rows) == 0 {
				return fmt.Errorf("membership_outblock_missing_or_empty")
			}
			hash := calendarHash(raw)
			root := filepath.Join(defaultDataRootValue(d.DataRoot), "order-membership", "raw")
			if err := os.MkdirAll(root, 0700); err != nil {
				return err
			}
			if err := atomicfile.WriteFile(filepath.Join(root, hash+".json"), raw, atomicfile.Options{Mode: 0o600}); err != nil {
				return err
			}
			p.SourceResponseHashes[market.name] = append(p.SourceResponseHashes[market.name], hash)
			for _, row := range rows {
				item, ok := row.(map[string]any)
				if !ok {
					return fmt.Errorf("membership_row_invalid")
				}
				code, flag := asString(item["shcode"]), asString(item["nxt_chk"])
				if len(code) != 6 || (flag != "0" && flag != "1") {
					return fmt.Errorf("membership_nxt_chk_invalid")
				}
				listed := flag == "1"
				if old, exists := p.Codes[code]; exists && old != listed {
					return fmt.Errorf("membership_duplicate_conflict")
				}
				p.Codes[code] = listed
			}
			transport := asMap(parsed["_ls_transport"])
			cont := asString(transport["tr_cont"])
			if cont == "N" {
				break
			}
			continuation = asString(transport["tr_cont_key"])
			if cont != "Y" || continuation == "" || seen[continuation] {
				return fmt.Errorf("membership_continuation_unproven")
			}
			seen[continuation] = true
		}
		if market.name == "KSP" {
			p.KSPComplete = true
		} else {
			p.KSDComplete = true
		}
	}
	after := membershipDate(d.OrderAuthority.Session("kr", d.OrderAuthority.now()))
	if after == "" || before != after {
		return fmt.Errorf("membership_date_changed")
	}
	p.MembershipAsOfTradingDate = after
	p.AcquiredAt = d.OrderAuthority.now().Format(time.RFC3339Nano)
	// Deterministic normalization; response ordering and collection timestamps do
	// not masquerade as membership changes.
	codes := make([]string, 0, len(p.Codes))
	for code := range p.Codes {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	normalized := make([]any, 0, len(codes))
	for _, code := range codes {
		normalized = append(normalized, []any{code, p.Codes[code]})
	}
	p.SnapshotRevision = orderContentHash([]any{after, normalized})
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	root := filepath.Join(defaultDataRootValue(d.DataRoot), "order-membership")
	if err := atomicfile.WriteFile(filepath.Join(root, p.SnapshotRevision+".json"), raw, atomicfile.Options{Mode: 0o600}); err != nil {
		return err
	}
	s.mu.Lock()
	s.snapshot = p
	s.mu.Unlock()
	return nil
}

// Every modify lookup is fresh and exact-profile. Search all pages even after
// a match, so duplicate order numbers cannot be hidden by early return.
func lsFreshOriginalOrder(c *fiber.Ctx, d *Deps, profile string, req OrderResolutionRequest) (map[string]any, error) {
	if req.OrderNo == "" {
		return nil, fiber.NewError(400, "order_no_required")
	}
	if d.LS == nil || !d.LS.Available(profile) {
		return nil, fiber.NewError(400, "ls_profile_unavailable")
	}
	if _, _, err := lsAccount(d, profile); err != nil {
		return nil, fiber.NewError(400, "ls_account_unavailable")
	}
	cursor, continuation := "", ""
	seen := map[string]bool{}
	var matches []map[string]any
	for page := 0; ; page++ {
		if page >= 100 {
			return nil, fiber.NewError(400, "original_order_search_incomplete")
		}
		_, raw, err := d.LS.CallWithContinuation(c.Context(), profile, "/stock/accno", "t0425", map[string]any{"t0425InBlock": map[string]any{"expcode": "", "chegb": "0", "medosu": "0", "sortgb": "1", "cts_ordno": cursor}}, continuation)
		if err != nil {
			return nil, fiber.NewError(400, "original_order_fresh_lookup_failed")
		}
		rows, ok := raw["t0425OutBlock1"].([]any)
		header, headerOK := raw["t0425OutBlock"].(map[string]any)
		if !ok || !headerOK {
			return nil, fiber.NewError(400, "original_order_schema_invalid")
		}
		for _, row := range rows {
			item, ok := row.(map[string]any)
			if !ok {
				return nil, fiber.NewError(400, "original_order_schema_invalid")
			}
			if strings.TrimLeft(asString(item["ordno"]), "0") == strings.TrimLeft(req.OrderNo, "0") {
				matches = append(matches, item)
			}
		}
		cursor = strings.TrimSpace(asString(header["cts_ordno"]))
		transport := asMap(raw["_ls_transport"])
		cont := strings.TrimSpace(asString(transport["tr_cont"]))
		continuation = strings.TrimSpace(asString(transport["tr_cont_key"]))
		// A non-Y header (including LS "0") is terminal only with empty CTS.
		if strings.Trim(cursor, "0 ") == "" && cont != "Y" {
			break
		}
		if strings.Trim(cursor, "0 ") == "" || seen[cursor] || cont != "Y" || continuation == "" {
			return nil, fiber.NewError(400, "original_order_search_incomplete")
		}
		seen[cursor] = true
	}
	if len(matches) != 1 {
		return nil, fiber.NewError(400, "original_order_missing_or_duplicate")
	}
	o := matches[0]
	side := lsSideLabel(asString(o["medosu"]))
	if normalizeDomesticOrderCode(asString(o["expcode"])) != normalizeDomesticOrderCode(req.StockCode) || side != buySellLabel(req.Action) {
		return nil, fiber.NewError(400, "original_order_identity_mismatch")
	}
	venue := asString(o["exchname"])
	if venue != "KRX" && venue != "NXT" || asString(o["hogagb"]) == "" {
		return nil, fiber.NewError(400, "original_order_venue_unknown")
	}
	if req.OrgNo != "" && strings.TrimLeft(req.OrgNo, "0") != strings.TrimLeft(asString(o["orgordno"]), "0") {
		return nil, fiber.NewError(400, "original_order_org_no_mismatch")
	}
	// Mutable fill quantities are excluded from the preview identity; the broker
	// still validates remaining quantity, while venue/type/lineage stay bound.
	return map[string]any{"ordno": asString(o["ordno"]), "orgordno": asString(o["orgordno"]), "exchname": venue, "hogagb": asString(o["hogagb"])}, nil
}
