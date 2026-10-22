package main

// SPLIT-P3J: workbook 2026-10-04, VI B24:B38 and KRX MKO B24:B34/G27.
// H0STVIC0 G22 says business date while C22/F22 and examples say stock code.
// The date subscription is a candidate, NOT measured authority. No runtime flag
// can promote the live gate; P8 evidence/review must establish these contracts.
import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

const kisVITR = "H0STVIC0"
const kisMarketTR = "H0STMKO0"
const kisSafetySlots = 3 // VI 1 + KOSPI/KOSDAQ market operations 2, before symbols

var kisVIColumns = []string{"BSOP_DATE", "MKSC_SHRN_ISCD", "HTS_KOR_ISNM", "MRKT_DIV_CLS_CODE", "VI_CLS_CODE", "VI_CNCL_HOUR", "CNTG_VI_HOUR", "VI_KIND_CODE", "VI_PRC", "VI_STND_PRC", "VI_DPRT", "VI_DMC_STND_PRC", "VI_DMC_DPRT", "VI_COUNT", "ETP_YN"}
var kisMarketColumns = []string{"MKSC_SHRN_ISCD", "TRHT_YN", "TR_SUSP_REAS_CNTT", "MKOP_CLS_CODE", "ANTC_MKOP_CLS_CODE", "MRKT_TRTM_CLS_CODE", "DIVI_APP_CLS_CODE", "ISCD_STAT_CLS_CODE", "VI_CLS_CODE", "OVTM_VI_CLS_CODE", "EXCH_CLS_CODE"}

type kisEntryState struct {
	mu         sync.Mutex
	date       string
	candidates map[string][]string
	vi         marketdata.EntryConfirmation
	markets    map[string]marketdata.EntryConfirmation
	snapshots  map[string]map[string]string
}

// FetchUniverse already reads the KIS catalog written by the core collector
// (P3-e). Reuse it: no second downloader or independent master parser. That
// catalog lacks a halt flag; a TRHT_YN/58 frame rotates to the next candidate
// while the gate stays unconfirmed. Daily rebuild also removes delisted codes.
func kisMarketCandidates(symbols []Symbol) map[string][]string {
	out := map[string][]string{}
	for _, symbol := range symbols {
		// The core normalizes ST/0 to 01/0, but preserves ST with a blank ETP
		// field from KIS. Interpret those ordinary-stock forms only here.
		etp := strings.TrimSpace(symbol.ETFGubun)
		ordinary := (symbol.SecurityGroup == "01" && etp == "0") ||
			(symbol.SecurityGroup == "ST" && (etp == "" || etp == "0"))
		// ST includes preferred shares; use the common-stock code suffix, not names.
		if (symbol.Market == "kospi" || symbol.Market == "kosdaq") && validKRCode(symbol.Shcode) &&
			strings.HasSuffix(symbol.Shcode, "0") && ordinary && !symbol.IsSpac {
			out[symbol.Market] = append(out[symbol.Market], symbol.Shcode)
		}
	}
	for market := range out {
		sort.Strings(out[market])
	}
	return out
}

func newKISEntryState(candidates map[string][]string) *kisEntryState {
	// Each shard rotates its own representatives under its entry mutex.
	owned := make(map[string][]string, len(candidates))
	for market, codes := range candidates {
		owned[market] = append([]string(nil), codes...)
	}
	return &kisEntryState{candidates: owned, markets: map[string]marketdata.EntryConfirmation{}, snapshots: map[string]map[string]string{}}
}

func unconfirmed(reason string) marketdata.EntryConfirmation {
	return marketdata.EntryConfirmation{State: "unconfirmed", Reason: reason}
}

func (s *Shard) kisBusinessDate() string {
	if s.domesticSession == nil {
		return ""
	}
	state := s.domesticSession()
	if state.CalendarState != "KnownOpen" || !state.IsTradingDay {
		return ""
	}
	date := strings.ReplaceAll(state.MarketTradingDate, "-", "")
	if _, err := time.Parse("20060102", date); err != nil {
		return ""
	}
	return date
}

func (s *Shard) resetKISEntry(date string) {
	e := s.kis.entry
	e.mu.Lock()
	defer e.mu.Unlock()
	// Unknown calendars and same-day reconnects must retain the last date and
	// latched halts. Only a known new business date retires those snapshots.
	if date != "" && date != e.date {
		e.snapshots = map[string]map[string]string{}
		e.date = date
	}
	e.resetConfirmationLocked(date)
	s.kis.lastReceivedAt.Store(0)
}

// Caller holds e.mu. Calendar uncertainty alone does not reset socket liveness.
func (e *kisEntryState) resetConfirmationLocked(date string) {
	e.vi = unconfirmed("vi_key_and_activation_release_not_measured")
	if date == "" {
		e.vi.Reason = "business_date_unconfirmed"
	}
	for _, market := range []string{"kospi", "kosdaq"} {
		e.markets[market] = unconfirmed("market_open_close_not_measured")
		if len(e.candidates[market]) == 0 {
			e.markets[market] = unconfirmed("master_representative_unavailable")
		}
		if date == "" {
			e.markets[market] = unconfirmed("business_date_unconfirmed")
		}
	}
}

func (s *Shard) kisSafetySubscriptions() []Sub {
	e := s.kis.entry
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	var subs []Sub
	if e.date != "" {
		subs = append(subs, Sub{kisVITR, e.date})
	}
	for _, market := range []string{"kospi", "kosdaq"} {
		if codes := e.candidates[market]; len(codes) > 0 {
			subs = append(subs, Sub{kisMarketTR, codes[0]})
		}
	}
	return subs
}

// A trading-date change retires the old socket/registrations before a new date
// is sent. Reuse the existing reconnect owner instead of adding a second writer.
func (f *Feed) refreshKISEntryDate() {
	for _, s := range f.getShards() {
		if !s.isKIS() || s.kis.entry == nil {
			continue
		}
		date := s.kisBusinessDate()
		s.kis.entry.mu.Lock()
		stale := date != "" && s.kis.entry.date != date
		if date == "" || s.kis.entry.vi.Reason == "business_date_unconfirmed" {
			s.kis.entry.resetConfirmationLocked(date)
		}
		s.kis.entry.mu.Unlock()
		if stale {
			s.resetKISEntry(date)
			s.kis.mu.RLock()
			drop := s.kis.dropConn
			s.kis.mu.RUnlock()
			if drop != nil {
				drop()
			}
		}
	}
}

func (f *Feed) entrySafetyStatus(now time.Time) string {
	out := marketdata.EntrySafety{Provider: providerKIS, ObservedAt: now.UnixMilli(), VI: map[string]marketdata.EntryConfirmation{}, Markets: map[string]marketdata.EntryConfirmation{}}
	for _, axis := range []string{"krx", "nxt", "unified"} {
		out.VI[axis] = unconfirmed("axis_not_measured")
		for _, market := range []string{"kospi", "kosdaq"} {
			out.Markets[axis+":"+market] = unconfirmed("axis_not_measured")
		}
	}
	for _, s := range f.getShards() {
		if !s.isKIS() || s.kis.entry == nil {
			continue
		}
		e := s.kis.entry
		e.mu.Lock()
		out.Connected = s.connected.Load()
		out.LastReceivedAt = s.kis.lastReceivedAt.Load()
		out.BusinessDate = e.date
		out.VI["krx"] = e.vi
		for market, c := range e.markets {
			out.Markets["krx:"+market] = c
		}
		e.mu.Unlock()
	}
	raw, _ := json.Marshal(out)
	return string(raw)
}

func (s *Shard) handleKISEntryFrame(ctx context.Context, tr string, body map[string]any, now time.Time) error {
	e := s.kis.entry
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	code := strings.TrimSpace(toStr(body["MKSC_SHRN_ISCD"]))
	if !validKRCode(code) {
		return nil
	}
	if tr == kisVITR {
		if e.date == "" || toStr(body["BSOP_DATE"]) != e.date {
			return nil
		}
		e.vi.LastReceivedAt = now.UnixMilli()
		// VI_CLS_CODE has no legend in this sheet. Y/N follows the adjacent KRX
		// MKO sheet B32; cancellation time is required to release. Still unmeasured.
		cls, cancel := toStr(body["VI_CLS_CODE"]), toStr(body["VI_CNCL_HOUR"])
		active := cls == "Y" && (cancel == "" || cancel == "000000")
		released := cls == "N" && validKISHour(cancel) && cancel != "000000"
		if !active && !released {
			e.vi.State = "unconfirmed"
			e.vi.Reason = "vi_interpretation_unconfirmed"
			return nil
		}
		// Keep legacy VI meanings: vi_gubun is 0/1/2/3 and vi_kind a label.
		// The KIS VI_KIND_CODE legend is absent; leave those fields unknown
		// for activation instead of pretending KIS codes are LS codes.
		gubun, eventTime := "", toStr(body["CNTG_VI_HOUR"])
		if released {
			gubun, eventTime = "0", cancel
		}
		snap := map[string]string{"shcode": code, "market": s.marketForCode(code), "source": providerKIS, "axis": "krx", "feed_mode": "krx", "kind": "vi",
			"active": strconv.FormatBool(active), "vi_gubun": gubun, "vi_kind": "", "vi_time": eventTime,
			"kis_vi_cls_code": cls, "kis_vi_kind_code": toStr(body["VI_KIND_CODE"]), "interpretation": "unconfirmed",
			"trg_price": toStr(body["VI_PRC"]), "static_ref": toStr(body["VI_STND_PRC"]), "dynamic_ref": toStr(body["VI_DMC_STND_PRC"]), "recv_ts": strconv.FormatInt(now.UnixMilli(), 10)}
		err := s.bus.PublishVI(ctx, snap, body)
		if err == nil {
			s.vicks.Add(1)
		}
		return err
	}
	market := ""
	for m, codes := range e.candidates {
		if len(codes) > 0 && codes[0] == code {
			market = m
		}
	}
	if market == "" {
		return nil
	}
	c := e.markets[market]
	c.LastReceivedAt = now.UnixMilli()
	e.markets[market] = c
	snap := e.snapshots[market]
	if snap == nil {
		snap = map[string]string{"market": market, "source": providerKIS, "axis": "krx", "kind": "market_status"}
		e.snapshots[market] = snap
	}
	applyKISMarketCode(snap, toStr(body["MKOP_CLS_CODE"]))
	snap["recv_ts"] = strconv.FormatInt(now.UnixMilli(), 10)
	if toStr(body["TRHT_YN"]) == "Y" || toStr(body["ISCD_STAT_CLS_CODE"]) == "58" {
		// Pick the next eligible master row and release the old registration. Keep
		// the market halt latched while awaiting data on the replacement.
		e.candidates[market] = e.candidates[market][1:]
		e.markets[market] = unconfirmed("representative_replaced_waiting_for_state")
		s.wakeRegistrations()
	}
	return s.bus.PublishMarketStatus(ctx, snap, body)
}

func validKISHour(v string) bool { _, err := time.Parse("150405", v); return err == nil }
func validKRCode(v string) bool {
	if len(v) != 6 {
		return false
	}
	for _, c := range v {
		if (c < '0' || c > '9') && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return true
}

func applyKISMarketCode(snap map[string]string, code string) {
	snap["jstatus"] = code
	switch code {
	case "164":
		snap["temporary_halt"] = "on" // No documented release: never infer one.
	case "174", "182", "184":
		snap["circuit"] = "on"
	case "175", "185":
		snap["circuit"] = "off"
	case "387":
		snap["sidecar_sell"] = "on"
	case "388":
		snap["sidecar_sell"] = "off"
	case "397":
		snap["sidecar_buy"] = "on"
	case "398":
		snap["sidecar_buy"] = "off"
	}
	if snap["sidecar_sell"] == "on" || snap["sidecar_buy"] == "on" {
		snap["sidecar"] = "on"
	} else if snap["sidecar_sell"] == "off" || snap["sidecar_buy"] == "off" {
		snap["sidecar"] = "off"
	}
}

func decodeKISEntryData(tr, countText, payload string) ([]kisFrame, error) {
	columns := kisVIColumns
	if tr == kisMarketTR {
		columns = kisMarketColumns
	}
	count, err := strconv.Atoi(countText)
	values := strings.Split(payload, "^")
	// MKO official example omits the trailing exchange field. Accept that exact
	// shape, not arbitrary prefixes or guessed field positions.
	if tr == kisMarketTR && count == 1 && len(values) == len(columns)-1 {
		values = append(values, "")
	}
	if err != nil || count < 1 || len(values) != count*len(columns) {
		return nil, fmt.Errorf("%s: invalid safety record shape", tr)
	}
	var out []kisFrame
	for i := 0; i < count; i++ {
		body := map[string]any{}
		for j, name := range columns {
			body[name] = strings.TrimSpace(values[i*len(columns)+j])
		}
		out = append(out, kisFrame{trCd: tr, header: map[string]any{"tr_cd": tr}, body: body})
	}
	return out, nil
}
