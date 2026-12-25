package main

// NXT representative selection (decision D506, 2026-12-07).
//
// The KIS catalog (kis_entry_gate.go kisMarketCandidates) is sorted by code, so
// its first row is not guaranteed to trade on NXT. The old gate reused the KRX
// first row for the NXT/unified MKO subscriptions and matched every incoming
// frame against it, which left H0NXMKO0/H0UNMKO0 attached to a stock that never
// emits a frame. This store asks the gateway's existing CTPF1002R bridge
// (api-gateway-go/handlers/wts_stock_info.go) whether a candidate trades on NXT
// and keeps one verified representative per market for a business date.
//
// Only bounded work happens here: the first kisNXTCandidateLimit candidates per
// market, at most kisNXTDailyLookups lookups per business date and market, and
// at most kisNXTMaxAttempts transient tries per candidate. Exhaustion or API
// errors leave the market unselected (fail closed) so the gate reports
// master_representative_unavailable instead of subscribing the KRX placeholder.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/netdial"
)

const (
	kisNXTCandidateLimit = 12
	kisNXTDailyLookups   = 16
	kisNXTMaxAttempts    = 2
	kisNXTLookupTimeout  = 3 * time.Second
)

type kisNXTRepresentatives struct {
	// refreshMu serializes background refreshes without holding mu across HTTP.
	refreshMu sync.Mutex
	mu        sync.Mutex
	baseURL   string
	client    *http.Client

	date     string
	codes    map[string]string          // market -> verified representative
	lookups  map[string]int             // market -> lookups spent on date
	rejected map[string]map[string]bool // market -> codes that cannot represent
}

func newKISNXTRepresentatives(baseURL string) *kisNXTRepresentatives {
	return &kisNXTRepresentatives{
		baseURL:  strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		client:   &http.Client{Timeout: kisNXTLookupTimeout, Transport: netdial.IPv4Transport()},
		codes:    map[string]string{},
		lookups:  map[string]int{},
		rejected: map[string]map[string]bool{},
	}
}

// enabled reports whether a gateway base URL is configured. Tests and local
// runs without the gateway keep the store inert instead of issuing lookups.
func (r *kisNXTRepresentatives) enabled() bool { return r != nil && r.baseURL != "" }

// code returns the verified representative for a business date and market, or
// "" when this date has none (fail closed).
func (r *kisNXTRepresentatives) code(date, market string) string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if date == "" || r.date != date {
		return ""
	}
	return r.codes[market]
}

// reject drops a representative that stopped trading so the next refresh can
// move past it. KRX is unaffected: this store never owns the KRX representative.
func (r *kisNXTRepresentatives) reject(date, market, code string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if date == "" || r.date != date || r.codes[market] != code {
		return
	}
	delete(r.codes, market)
	if r.rejected[market] == nil {
		r.rejected[market] = map[string]bool{}
	}
	r.rejected[market][code] = true
}

// refresh advances one business date's selection. It returns true when at least
// one market gained a representative, so the caller can wake registrations.
// refreshMu serializes refreshes; mu is only held while reading or writing state,
// never across the HTTP lookup, so socket readers/writers never wait on it.
func (r *kisNXTRepresentatives) refresh(ctx context.Context, date string, catalog map[string][]string) bool {
	if !r.enabled() || date == "" {
		return false
	}
	r.refreshMu.Lock()
	defer r.refreshMu.Unlock()
	r.mu.Lock()
	if r.date != date {
		r.date = date
		r.codes = map[string]string{}
		r.lookups = map[string]int{}
		r.rejected = map[string]map[string]bool{}
	}
	r.mu.Unlock()
	changed := false
	for _, market := range kisSafetyMarkets {
		if r.code(date, market) != "" {
			continue
		}
		if r.selectMarket(ctx, date, market, catalog[market]) {
			changed = true
		}
	}
	return changed
}

// selectMarket walks the bounded candidate prefix for one market without holding
// mu during a lookup. Every HTTP call is charged against the daily budget before
// it starts, so retries stay bounded even if the caller cancels mid-flight.
func (r *kisNXTRepresentatives) selectMarket(ctx context.Context, date, market string, candidates []string) bool {
	limit := len(candidates)
	if limit > kisNXTCandidateLimit {
		limit = kisNXTCandidateLimit
	}
	for i := 0; i < limit; i++ {
		code := candidates[i]
		r.mu.Lock()
		if r.date != date {
			r.mu.Unlock()
			return false
		}
		if code == "" || r.rejected[market][code] {
			r.mu.Unlock()
			continue
		}
		r.mu.Unlock()

		for attempt := 0; attempt < kisNXTMaxAttempts; attempt++ {
			r.mu.Lock()
			if r.date != date {
				r.mu.Unlock()
				return false
			}
			if r.lookups[market] >= kisNXTDailyLookups {
				r.mu.Unlock()
				return false
			}
			r.lookups[market]++
			r.mu.Unlock()

			tradable, stop, err := r.query(ctx, code)
			if err != nil {
				// Transient failure: retry the same candidate within its bounded
				// attempts, then move on. Exhausted candidates are not retired.
				continue
			}
			r.mu.Lock()
			if r.date != date {
				r.mu.Unlock()
				return false
			}
			if tradable == "Y" && stop == "N" {
				if r.codes[market] == "" {
					r.codes[market] = code
				}
				r.mu.Unlock()
				return true
			}
			if r.rejected[market] == nil {
				r.rejected[market] = map[string]bool{}
			}
			r.rejected[market][code] = true
			r.mu.Unlock()
			break
		}
	}
	return false
}

// query calls the gateway's fixed CTPF1002R bridge and validates the response.
func (r *kisNXTRepresentatives) query(ctx context.Context, code string) (tradable, stop string, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	endpoint := r.baseURL + "/internal/wts-stock-info/CTPF1002R?PRDT_TYPE_CD=300&PDNO=" + url.QueryEscape(code)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", "", err
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("CTPF1002R %s: HTTP %d", code, resp.StatusCode)
	}
	var body struct {
		RtCd   string `json:"rt_cd"`
		Output struct {
			Pdno             string `json:"pdno"`
			CpttTradTrPsblYn string `json:"cptt_trad_tr_psbl_yn"`
			NxtTrStopYn      string `json:"nxt_tr_stop_yn"`
		} `json:"output"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body); err != nil {
		return "", "", err
	}
	if strings.TrimSpace(body.RtCd) != "0" {
		return "", "", fmt.Errorf("CTPF1002R %s: rt_cd=%q", code, body.RtCd)
	}
	if !kisCTPF1002RMatchesCode(body.Output.Pdno, code) {
		return "", "", fmt.Errorf("CTPF1002R %s: pdno=%q", code, strings.TrimSpace(body.Output.Pdno))
	}
	tradable = strings.TrimSpace(body.Output.CpttTradTrPsblYn)
	stop = strings.TrimSpace(body.Output.NxtTrStopYn)
	if (tradable != "Y" && tradable != "N") || (stop != "Y" && stop != "N") {
		return "", "", fmt.Errorf("CTPF1002R %s: incomplete NXT flags", code)
	}
	return tradable, stop, nil
}

// kisCTPF1002RMatchesCode accepts the pdno forms KIS actually returns for a
// 6-digit request. The 2026-12-01 CTPF1002R examples carry the 12-character
// zero-padded form ("00000A000660"); "A"+code and zero-padded numeric codes are
// also observed. Anything else, including "" or another symbol, is rejected.
func kisCTPF1002RMatchesCode(got, code string) bool {
	if code == "" {
		return false
	}
	switch strings.TrimSpace(got) {
	case code, "A" + code, "00000A" + code, "000000" + code:
		return true
	}
	return false
}

// runKISNXTRepresentatives keeps the shared store advancing without blocking the
// feed's socket loops. It runs sequentially and wakes KIS registrations only
// when a representative was newly selected.
func (f *Feed) runKISNXTRepresentatives(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		f.refreshKISNXTRepresentatives(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// refreshKISNXTRepresentatives reads the current shard generation's catalog and
// shared store. A rebuild replaces both, so the next tick picks up the new pair.
func (f *Feed) refreshKISNXTRepresentatives(ctx context.Context) {
	shards := f.getShards()
	var catalog map[string][]string
	var nxt *kisNXTRepresentatives
	date := ""
	for _, s := range shards {
		if !s.isKIS() || s.kis.entry == nil {
			continue
		}
		e := s.kis.entry
		e.mu.Lock()
		if catalog == nil {
			catalog = e.catalog
		}
		if nxt == nil {
			nxt = e.nxt
		}
		if date == "" {
			date = e.date
		}
		e.mu.Unlock()
		if nxt != nil {
			break
		}
	}
	if nxt == nil || !nxt.enabled() || date == "" {
		return
	}
	if nxt.refresh(ctx, date, catalog) {
		for _, s := range shards {
			if s.isKIS() && s.kis.entry != nil {
				s.wakeRegistrations()
			}
		}
	}
}
