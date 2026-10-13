package main

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// 장운영정보(JIF) interpretation.
//
// JIF realtime delivers only two coded fields — jangubun(장구분) and jstatus(장상태).
// LS does not publish the jstatus code legend in its machine-readable spec, and the
// 사이드카(sidecar)/서킷브레이커(circuit breaker) events are rare (they may never fire
// during a given session), so we cannot hard-derive the mapping from docs alone.
//
// Design: every JIF frame is published raw to md:market-status:raw, and the
// sidecar/circuit jstatus code sets are env-overridable. The moment a real event is
// observed in the raw stream (or the user supplies the code table), the codes are
// set via env + restart — no rebuild, no risk of a false alarm in the meantime
// (unmapped codes leave sidecar/circuit false and only carry the raw jstatus label).
//
//	LS_FEED_JIF_SIDECAR_CODES          jstatus codes meaning 사이드카 발동
//	LS_FEED_JIF_SIDECAR_RELEASE_CODES  jstatus codes meaning 사이드카 해제
//	LS_FEED_JIF_CIRCUIT_CODES          jstatus codes meaning 서킷브레이커 발동
//	LS_FEED_JIF_CIRCUIT_RELEASE_CODES  jstatus codes meaning 서킷브레이커 해제

// jangubunMarket best-effort maps the JIF 장구분 code to a market name. KRX uses
// short codes here; unknown values pass through so the gateway/UI can still show the
// raw code. (Confirm against md:market-status:raw.)
var jangubunMarket = map[string]string{
	"1": "kospi",
	"2": "kosdaq",
	"K": "kospi",
	"Q": "kosdaq",
}

func marketFromJangubun(jangubun string) string {
	if m, ok := jangubunMarket[strings.TrimSpace(jangubun)]; ok {
		return m
	}
	return ""
}

// MarketStatusInterp holds the env-configured jstatus code sets.
type MarketStatusInterp struct {
	sidecar        map[string]bool
	sidecarRelease map[string]bool
	circuit        map[string]bool
	circuitRelease map[string]bool
}

func codeSet(raw string) map[string]bool {
	out := map[string]bool{}
	for _, p := range strings.Split(raw, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			out[p] = true
		}
	}
	return out
}

// LoadMarketStatusInterp reads the jstatus code sets from the environment.
func LoadMarketStatusInterp() MarketStatusInterp {
	return MarketStatusInterp{
		sidecar:        codeSet(os.Getenv("LS_FEED_JIF_SIDECAR_CODES")),
		sidecarRelease: codeSet(os.Getenv("LS_FEED_JIF_SIDECAR_RELEASE_CODES")),
		circuit:        codeSet(os.Getenv("LS_FEED_JIF_CIRCUIT_CODES")),
		circuitRelease: codeSet(os.Getenv("LS_FEED_JIF_CIRCUIT_RELEASE_CODES")),
	}
}

// normalizeMarketStatus turns a JIF frame into the normalized market-status snapshot.
// sidecar/circuit are "on"/"off"/"" (unknown) so the UI can latch state across frames.
func normalizeMarketStatus(body map[string]any, interp MarketStatusInterp) map[string]string {
	jangubun := strings.TrimSpace(toStr(body["jangubun"]))
	jstatus := strings.TrimSpace(toStr(body["jstatus"]))
	snap := map[string]string{
		"market":   marketFromJangubun(jangubun),
		"jangubun": jangubun,
		"jstatus":  jstatus,
		"kind":     "market_status",
		"recv_ts":  strconv.FormatInt(time.Now().UnixMilli(), 10),
	}
	switch {
	case interp.sidecar[jstatus]:
		snap["sidecar"] = "on"
	case interp.sidecarRelease[jstatus]:
		snap["sidecar"] = "off"
	}
	switch {
	case interp.circuit[jstatus]:
		snap["circuit"] = "on"
	case interp.circuitRelease[jstatus]:
		snap["circuit"] = "off"
	}
	return snap
}
