package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
)

// RegisterSymbols wires /api/symbols/* endpoints.
// Symbols catalog is loaded from DataRoot/shared/catalog/kr/symbols.json.
func RegisterSymbols(g fiber.Router, d *Deps) {
	store := sharedCatalogStores(d.DataRoot).kr
	overseasStore := &lsOverseasSymbolStore{root: d.DataRoot}
	if d.LS != nil {
		overseasStore.client = d.LS
		// Warm the default master without making startup or a search wait for LS.
		_, _, _, _ = overseasStore.load(context.Background(), "prod", "US", "0")
	}

	overseasSearch := lsOverseasSymbolSearchHandler(overseasStore)
	g.Get("/search", func(c *fiber.Ctx) error {
		market := strings.ToLower(strings.TrimSpace(c.Query("market", "kr")))
		rawProductType := strings.TrimSpace(c.Query("product_type"))
		switch market {
		case "us":
			if rawProductType == "" {
				return overseasSearch(c)
			}
			return searchUSWithProductType(c, overseasStore, sharedCatalogStores(d.DataRoot), rawProductType)
		case "kr":
		default:
			return errJSON(c, fiber.StatusBadRequest, "시장을 확인해 주세요.")
		}
		if rawProductType != "" {
			return searchKRWithProductType(c, sharedCatalogStores(d.DataRoot), rawProductType)
		}
		q := strings.TrimSpace(c.Query("q"))
		if q == "" {
			q = strings.TrimSpace(c.Query("query"))
		}
		limit := c.QueryInt("limit", 30)
		if limit < 1 {
			limit = 30
		}
		exchange := strings.ToLower(strings.TrimSpace(c.Query("exchange")))
		all, err := store.load()
		if err != nil {
			return errJSON(c, fiber.StatusInternalServerError, err.Error())
		}
		state := store.searchState()
		if q == "" {
			state["query"], state["total"], state["items"] = "", 0, []fiber.Map{}
			return c.JSON(state)
		}

		out := make([]Symbol, 0, limit)
		query := strings.ToLower(q)
		for _, s := range all {
			if exchange != "" && exchange != "all" && exchange != normalizeExchange(s.Market) {
				continue
			}
			if strings.Contains(strings.ToLower(s.Code), query) || strings.Contains(strings.ToLower(s.Name), query) {
				out = append(out, s)
				if len(out) >= limit {
					break
				}
			}
		}
		state["query"], state["total"], state["items"] = q, len(out), normalizeSymbols(out)
		return c.JSON(state)
	})

	g.Get("/overseas/search", overseasSearch)

	g.Get("/status", func(c *fiber.Ctx) error {
		all, err := store.load()
		if err != nil {
			return errJSON(c, fiber.StatusInternalServerError, err.Error())
		}
		kospiCount, kosdaqCount := countExchanges(all)
		var updated any
		if store.updatedAt != "" && store.updatedAt != "seed" {
			updated = store.updatedAt
		}
		return c.JSON(fiber.Map{
			"kospi_count":    kospiCount,
			"kosdaq_count":   kosdaqCount,
			"total_count":    len(all),
			"kospi_updated":  updated,
			"kosdaq_updated": updated,
			"needs_update":   store.updatedAt == "" || store.updatedAt == "seed",
		})
	})

	// LS t8436 국내 마스터 수집 — Rust core-engine으로 위임.
	g.Post("/collect", func(c *fiber.Ctx) error {
		if d.RustEngine == "" {
			return errJSON(c, fiber.StatusBadGateway, "upstream not configured")
		}

		url := strings.TrimRight(d.RustEngine, "/") + "/api/symbols/collect"
		req, err := http.NewRequest(fiber.MethodPost, url, bytes.NewReader(bytes.Clone(c.Body())))
		if err != nil {
			return errJSON(c, fiber.StatusBadGateway, err.Error())
		}
		if contentType := c.Get(fiber.HeaderContentType); contentType != "" {
			req.Header.Set(fiber.HeaderContentType, strings.Clone(contentType))
		}

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return errJSON(c, fiber.StatusBadGateway, err.Error())
		}
		defer resp.Body.Close()

		body, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			return errJSON(c, fiber.StatusBadGateway, "종목 목록 갱신 결과를 확인하지 못했습니다. 목록을 새로고침해 주세요.")
		}
		if resp.StatusCode >= fiber.StatusBadRequest {
			msg := fmt.Sprintf("symbols collect upstream returned %d", resp.StatusCode)
			if len(body) > 0 {
				msg = strings.TrimSpace(string(body))
			}
			return errJSON(c, fiber.StatusBadGateway, msg)
		}
		if len(body) > 0 {
			doc, err := parseKISBody(body)
			if err != nil {
				return errJSON(c, fiber.StatusBadGateway, "종목 목록 갱신 결과를 확인하지 못했습니다. 목록을 새로고침해 주세요.")
			}
			if asString(doc["status"]) == "error" {
				msg := asString(doc["message"])
				if msg == "" {
					msg = "종목 목록을 갱신하지 못했습니다. 잠시 후 다시 시도해 주세요."
				}
				return c.JSON(fiber.Map{
					"success":      false,
					"kospi_count":  0,
					"kosdaq_count": 0,
					"total_count":  0,
					"errors":       []string{msg},
				})
			}
		}

		all, err := store.load()
		if err != nil {
			return errJSON(c, fiber.StatusInternalServerError, err.Error())
		}
		stores := sharedCatalogStores(d.DataRoot)
		_, _ = stores.krBonds.load()
		_, _ = stores.krFO.load()
		_, _ = stores.krELW.load()
		kospiCount, kosdaqCount := countExchanges(all)
		return c.JSON(fiber.Map{
			"success":      true,
			"kospi_count":  kospiCount,
			"kosdaq_count": kosdaqCount,
			"total_count":  len(all),
			"errors":       []string{},
		})
	})

	// KIS 미장 마스터(NAS/NYS/AMS) 갱신 — 국내 /collect 와 같은 보호(웹 세션·CSRF)로 core 에 위임한다.
	g.Post("/us/collect", symbolsUSCollectHandler(d))

	g.Get("/:code", func(c *fiber.Ctx) error {
		code := c.Params("code")
		all, err := store.load()
		if err != nil {
			return errJSON(c, fiber.StatusInternalServerError, err.Error())
		}
		for _, s := range all {
			if s.Code == code {
				return c.JSON(fiber.Map{
					"status": "success",
					"data":   normalizeSymbol(s),
				})
			}
		}
		return errJSON(c, fiber.StatusNotFound, "symbol not found: "+code)
	})
}

const (
	// v2: v1 caches guessed NYS for venue-less exchcd 81 rows; they are not reused.
	lsOverseasCacheSource    = "ls-g3190-v2"
	lsOverseasSymbolCacheTTL = 24 * time.Hour
	lsOverseasReadCount      = 500
	// 2026-10-20: NAS 11 pages/5,191 rows; NYS 6 pages/2,813 rows.
	lsOverseasMaxPages = 20 // 10,000 rows per group, with incomplete reads rejected.
)

type lsOverseasSymbol struct {
	KeySymbol    string   `json:"keysymbol,omitempty"`
	Symbol       string   `json:"symbol"`
	Exchange     string   `json:"exchange"`
	ExchangeName string   `json:"exchange_name,omitempty"`
	ExchCD       string   `json:"exchcd,omitempty"`
	KoreanName   string   `json:"korean_name,omitempty"`
	EnglishName  string   `json:"english_name,omitempty"`
	Currency     string   `json:"currency,omitempty"`
	Industry     string   `json:"industry,omitempty"`
	ISIN         string   `json:"isin,omitempty"`
	ListedDate   string   `json:"listed_date,omitempty"`
	Suspend      string   `json:"suspend,omitempty"`
	SellOnly     string   `json:"sellonly,omitempty"`
	Fractional   string   `json:"fractional_trading,omitempty"`
	Aliases      []string `json:"aliases,omitempty"`
}

type lsOverseasSymbolCacheFile struct {
	Source    string             `json:"source"`
	Natcode   string             `json:"natcode"`
	Exgubun   string             `json:"exgubun"`
	FetchedAt string             `json:"fetched_at"`
	Items     []lsOverseasSymbol `json:"items"`
}

type lsOverseasSymbolCache struct {
	items     []lsOverseasSymbol
	fetchedAt time.Time
}

var (
	errLSOverseasSymbolsLoading = errors.New("ls overseas symbol master loading")
	errLSOverseasSymbolNotFound = errors.New("ls overseas symbol not found")
)

const (
	// With a master loaded, a search waits this long at most for g3104; a
	// later probe result is kept for the next search (live probe pair ~0.2 s).
	lsOverseasProbeWait = 300 * time.Millisecond
	lsOverseasProbeTTL  = 10 * time.Minute
)

// lsOverseasProbe is one g3104 ticker check shared by concurrent searches.
// Its fields are written before done is closed.
type lsOverseasProbe struct {
	done chan struct{}
	at   time.Time
	row  lsOverseasSymbol
	err  error
}

type lsOverseasSymbolRefresh struct {
	loading bool
	retryAt time.Time
	err     error
}

type lsOverseasSymbolStore struct {
	root   string
	client interface {
		Call(ctx context.Context, profile string, resourceURL string, trCD string, body map[string]any) ([]byte, map[string]any, error)
		CallWithContinuation(ctx context.Context, profile string, resourceURL string, trCD string, body map[string]any, continuationKey string) ([]byte, map[string]any, error)
	}
	mu      sync.RWMutex
	cache   map[string]lsOverseasSymbolCache
	refresh map[string]lsOverseasSymbolRefresh
	probes  map[string]*lsOverseasProbe
}

type lsOverseasSearchResult struct {
	scored          []scoredLSOverseasSymbol
	fetchedAt       time.Time
	stale           bool
	hasMaster       bool
	loadErr         error
	probeIncomplete bool
	probeFound      bool
	matchesExchange func(lsOverseasSymbol) bool
}

func collectLSOverseasSearch(
	ctx context.Context,
	store *lsOverseasSymbolStore,
	q, natcode, exchangeFilter string,
	limitHint int,
) lsOverseasSearchResult {
	exgubun := lsOverseasExchangeGroup(exchangeFilter)
	venue := lsOverseasSearchVenue(exchangeFilter)
	matchesExchange := func(row lsOverseasSymbol) bool {
		if venue != "" {
			return row.Exchange == venue
		}
		if exgubun == "0" {
			return true
		}
		return lsOverseasRowGroup(row) == exgubun
	}
	profile := "prod"

	scored := make([]scoredLSOverseasSymbol, 0, limitHint)
	seen := map[string]int{}
	add := func(row lsOverseasSymbol, score int) {
		row.Symbol = strings.ToUpper(strings.TrimSpace(row.Symbol))
		if row.Symbol == "" {
			return
		}
		if row.Exchange == "" {
			row.Exchange = lsOverseasExchangeFromCodes(row.ExchCD, "", "")
		}
		row = enrichLSOverseasSymbol(row)
		// Every source (master, probe, assist table) obeys the requested venue.
		if !matchesExchange(row) {
			return
		}
		key := strings.TrimSpace(row.KeySymbol)
		if key == "" {
			key = row.Exchange + ":" + row.Symbol
		}
		key = strings.ToUpper(key)
		if at, dup := seen[key]; dup {
			// A confirmed venue completes an unconfirmed row with the same key.
			if scored[at].row.Exchange == "" && row.Exchange != "" {
				scored[at].row.Exchange = row.Exchange
				scored[at].row.ExchangeName = row.ExchangeName
				if score > scored[at].score {
					scored[at].score = score
				}
			}
			return
		}
		seen[key] = len(scored)
		scored = append(scored, scoredLSOverseasSymbol{score: score, row: row})
	}

	upperQuery := strings.ToUpper(q)
	items, fetchedAt, stale, loadErr := store.load(ctx, profile, natcode, exgubun)
	hasMaster := loadErr == nil || stale
	masterHasTicker := false
	probeIncomplete, probeFound := false, false
	for _, row := range items {
		if strings.EqualFold(row.Symbol, upperQuery) && row.Exchange != "" && matchesExchange(row) {
			masterHasTicker = true
			break
		}
	}
	if !masterHasTicker && looksLikeLSOverseasTicker(upperQuery) {
		var timeout <-chan struct{}
		if hasMaster {
			wait, cancel := context.WithTimeout(context.Background(), lsOverseasProbeWait)
			defer cancel()
			timeout = wait.Done()
		}
		probes := []*lsOverseasProbe{}
		for _, exchcd := range lsOverseasProbeExchanges(exgubun) {
			probes = append(probes, store.probe(profile, exchcd, upperQuery))
		}
		for _, probe := range probes {
			select {
			case <-probe.done:
			default:
				select {
				case <-probe.done:
				case <-timeout:
					probeIncomplete = true
					continue
				}
			}
			if errors.Is(probe.err, errLSOverseasSymbolNotFound) {
				continue
			}
			if probe.err != nil {
				probeIncomplete = true
				continue
			}
			if confirmed := enrichLSOverseasSymbol(probe.row); confirmed.Exchange == "" {
				probeIncomplete = true
			} else {
				probeFound = probeFound || matchesExchange(confirmed)
			}
			add(probe.row, lsOverseasScoreExactSymbol+lsOverseasScoreSubstring)
		}
	}
	for _, row := range items {
		if !lsOverseasContains(row, q) {
			continue
		}
		add(row, lsOverseasScore(row, q, upperQuery))
	}
	for _, row := range lsSearchAssistOverseasSymbols() {
		if !lsOverseasContains(row, q) {
			continue
		}
		add(row, lsOverseasScore(row, q, upperQuery))
	}

	return lsOverseasSearchResult{
		scored:          scored,
		fetchedAt:       fetchedAt,
		stale:           stale,
		hasMaster:       hasMaster,
		loadErr:         loadErr,
		probeIncomplete: probeIncomplete,
		probeFound:      probeFound,
		matchesExchange: matchesExchange,
	}
}

func lsOverseasSymbolSearchHandler(store *lsOverseasSymbolStore) fiber.Handler {
	return func(c *fiber.Ctx) error {
		q := strings.TrimSpace(c.Query("q"))
		if q == "" {
			q = strings.TrimSpace(c.Query("query"))
		}
		limit := c.QueryInt("limit", 20)
		if limit < 1 {
			limit = 20
		}
		if limit > 50 {
			limit = 50
		}
		if q == "" {
			return c.JSON(fiber.Map{
				"source": "ls",
				"query":  "",
				"total":  0,
				"items":  []fiber.Map{},
			})
		}

		natcode, okNatcode := parseOverseasNatcode(c.Query("natcode", "US"))
		if !okNatcode {
			return errJSON(c, fiber.StatusBadRequest, "natcode를 확인해 주세요.")
		}
		exchangeFilter := strings.TrimSpace(c.Query("exchange", "all"))
		res := collectLSOverseasSearch(c.Context(), store, q, natcode, exchangeFilter, limit)
		scored := res.scored
		if !res.hasMaster && res.loadErr != errLSOverseasSymbolsLoading && len(scored) == 0 {
			return errJSON(c, fiber.StatusBadGateway, res.loadErr.Error())
		}

		sort.SliceStable(scored, func(i, j int) bool {
			if scored[i].score != scored[j].score {
				return scored[i].score > scored[j].score
			}
			return scored[i].row.Symbol < scored[j].row.Symbol
		})
		if len(scored) > limit {
			scored = scored[:limit]
		}
		out := make([]fiber.Map, 0, len(scored))
		for _, item := range scored {
			out = append(out, normalizeLSOverseasSymbol(item.row))
		}
		response := fiber.Map{
			"source":          "ls",
			"source_tr":       "g3104+g3190",
			"query":           q,
			"natcode":         natcode,
			"exchange_filter": exchangeFilter,
			"total":           len(out),
			"items":           out,
		}
		if res.hasMaster {
			response["master_fetched_at"] = res.fetchedAt.Format(time.RFC3339)
		}
		if res.stale {
			response["stale"] = true
		}
		if !res.hasMaster {
			response["partial"] = true
			response["warning"] = res.loadErr.Error()
		} else if res.probeIncomplete && !res.probeFound {
			response["partial"] = true
		}
		// Rows without a confirmed venue are listings, not misses: say so.
		unconfirmed := 0
		for _, item := range scored {
			if item.row.Exchange == "" {
				unconfirmed++
			}
		}
		if unconfirmed > 0 {
			response["partial"] = true
			if response["warning"] == nil {
				response["warning"] = fmt.Sprintf("거래소 미확인 %d건 — 티커로 검색하면 거래소를 확인합니다", unconfirmed)
			}
		}
		return c.JSON(response)
	}
}

type scoredLSOverseasSymbol struct {
	score int
	row   lsOverseasSymbol
}

const (
	lsOverseasScoreExactSymbol  = 1000
	lsOverseasScoreExactName    = 800
	lsOverseasScoreEngStarts    = 400
	lsOverseasScoreSymbolStarts = 200
	lsOverseasScoreSubstring    = 50
)

// probe returns the shared g3104 check for exchcd+symbol, starting it in the
// background unless one is in flight or a listing or confirmed miss is cached
// within lsOverseasProbeTTL. Failures are retried by the next search.
func (s *lsOverseasSymbolStore) probe(profile string, exchcd string, symbol string) *lsOverseasProbe {
	key := exchcd + symbol
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.probes == nil {
		s.probes = map[string]*lsOverseasProbe{}
	}
	if probe := s.probes[key]; probe != nil {
		select {
		case <-probe.done:
			if now.Sub(probe.at) < lsOverseasProbeTTL &&
				(probe.err == nil || errors.Is(probe.err, errLSOverseasSymbolNotFound)) {
				return probe
			}
		default:
			return probe
		}
	}
	for old, probe := range s.probes {
		select {
		case <-probe.done:
			if now.Sub(probe.at) >= lsOverseasProbeTTL {
				delete(s.probes, old)
			}
		default:
		}
	}
	probe := &lsOverseasProbe{done: make(chan struct{})}
	s.probes[key] = probe
	symbol = strings.Clone(symbol) // Fiber query storage is request-scoped.
	go func() {
		probe.row, probe.err = s.probeTicker(context.Background(), profile, exchcd, symbol)
		probe.at = time.Now()
		close(probe.done)
	}()
	return probe
}

func (s *lsOverseasSymbolStore) probeTicker(ctx context.Context, profile string, exchcd string, symbol string) (lsOverseasSymbol, error) {
	if s == nil || s.client == nil {
		return lsOverseasSymbol{}, fmt.Errorf("ls client not configured")
	}
	exchcd = strings.TrimSpace(exchcd)
	body := map[string]any{
		"g3104InBlock": map[string]any{
			"delaygb":   "R",
			"keysymbol": exchcd + symbol,
			"exchcd":    exchcd,
			"symbol":    symbol,
		},
	}
	_, raw, err := s.client.Call(ctx, profile, "/overseas-stock/market-data", "g3104", body)
	// Check the broker status for both listings and confirmed misses.
	if transport, ok := raw["_ls_transport"]; ok {
		if status := asString(asMap(transport)["http_status"]); status != "200" {
			if err != nil {
				return lsOverseasSymbol{}, err
			}
			return lsOverseasSymbol{}, fmt.Errorf("ls g3104 unexpected HTTP status %q", status)
		}
	}
	if lsG3104ConfirmsSymbolAbsent(raw, err) {
		return lsOverseasSymbol{}, errLSOverseasSymbolNotFound
	}
	if err != nil {
		return lsOverseasSymbol{}, err
	}
	block := asMap(raw["g3104OutBlock"])
	// The client passes IGW40011 without an OutBlock check; it is not a
	// documented g3104 reply, and an empty or null block names no listing.
	blockSymbol, isString := block["symbol"].(string)
	blockSymbol = strings.TrimSpace(blockSymbol)
	if code := asString(raw["rsp_cd"]); code == "IGW40011" || !isString || blockSymbol == "" {
		return lsOverseasSymbol{}, fmt.Errorf("ls g3104 reply without listing data (rsp_cd %s)", code)
	}
	if !strings.EqualFold(blockSymbol, strings.TrimSpace(symbol)) {
		return lsOverseasSymbol{}, errors.New("ls g3104 reply with a different symbol")
	}
	hasExchangeHint := firstNonEmptyString(
		asString(block["exchcd"]),
		asString(block["exchange"]),
		asString(block["exchange_id"]),
		asString(block["exchange_name"]),
		asString(block["exchname"]),
	) != ""
	row := parseLSOverseasSymbol(block)
	if row.KeySymbol == "" {
		row.KeySymbol = exchcd + symbol
	}
	if row.ExchCD == "" {
		row.ExchCD = exchcd
	}
	if row.Exchange == "" || !hasExchangeHint {
		row.Exchange = lsOverseasExchangeFromCodes(row.ExchCD, "", "")
		row.ExchangeName = lsOverseasExchangeName(row.Exchange)
	}
	if strings.TrimSpace(row.KoreanName) == "" && strings.TrimSpace(row.EnglishName) == "" {
		row.EnglishName = symbol
	}
	if row.Currency == "" {
		row.Currency = "USD"
	}
	return row, nil
}

// M1 observed this g3104 reply on both exchange groups. The shared LS client
// returns the parsed reply alongside a schema error for the missing block.
func lsG3104ConfirmsSymbolAbsent(raw map[string]any, err error) bool {
	if raw == nil || (err != nil && err.Error() != "ls response schema: expected g3104 OutBlock is missing") {
		return false
	}
	blockValue := raw["g3104OutBlock"]
	block := asMap(blockValue)
	return asString(raw["rsp_cd"]) == "00000" &&
		asString(raw["rsp_msg"]) == "[g3104] 해당종목이 없습니다." &&
		(blockValue == nil || (block != nil && len(block) == 0))
}

// parseOverseasNatcode normalizes the natcode query: empty means "US" and only
// the LS g3190 country codes in the allow-list pass. Anything else (path
// separators, "..", unknown countries) is rejected before any cache path,
// refresh entry or LS call is built from it.
func parseOverseasNatcode(raw string) (string, bool) {
	natcode := strings.ToUpper(strings.TrimSpace(raw))
	if natcode == "" {
		natcode = "US"
	}
	if !isValidOverseasNatcode(natcode) {
		return "", false
	}
	return natcode, true
}

func isValidOverseasNatcode(natcode string) bool { return natcode == "US" }

func isValidOverseasExgubun(exgubun string) bool {
	return exgubun == "0" || exgubun == "1" || exgubun == "2"
}

// load returns the last complete master immediately (with its fetch time) and
// starts at most one refresh per key. A failed refresh keeps the old master and
// is retried only on a later request after a cooldown; per-call retries remain
// owned by the LS client. The NAS ("2") and NYS+AMS ("1") groups are subsets of
// the all-exchanges master ("0"), so a group is filtered from it whenever it is
// in memory or on disk; the group's own g3190 master is read only without it.
func (s *lsOverseasSymbolStore) load(_ context.Context, profile string, natcode string, exgubun string) ([]lsOverseasSymbol, time.Time, bool, error) {
	if s == nil {
		return nil, time.Time{}, false, fmt.Errorf("ls overseas symbol store not configured")
	}
	if !isValidOverseasNatcode(natcode) || !isValidOverseasExgubun(exgubun) {
		return nil, time.Time{}, false, fmt.Errorf("ls overseas symbol store: invalid natcode/exgubun")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cache == nil {
		s.cache = map[string]lsOverseasSymbolCache{}
	}
	if s.refresh == nil {
		s.refresh = map[string]lsOverseasSymbolRefresh{}
	}
	if exgubun != "0" {
		if _, ok := s.cachedLocked(natcode, "0"); ok {
			all, fetchedAt, stale, err := s.loadLocked(profile, natcode, "0")
			group := make([]lsOverseasSymbol, 0, len(all))
			for _, row := range all {
				if lsOverseasRowGroup(row) == exgubun {
					group = append(group, row)
				}
			}
			return group, fetchedAt, stale, err
		}
	}
	return s.loadLocked(profile, natcode, exgubun)
}

// cachedLocked returns the memory entry, adopting a disk cache file first.
func (s *lsOverseasSymbolStore) cachedLocked(natcode string, exgubun string) (lsOverseasSymbolCache, bool) {
	key := natcode + ":" + exgubun
	entry, ok := s.cache[key]
	if !ok {
		if items, fetchedAt, found := s.loadDisk(natcode, exgubun); found {
			entry = lsOverseasSymbolCache{items: items, fetchedAt: fetchedAt}
			s.cache[key] = entry
			ok = true
		}
	}
	return entry, ok
}

func (s *lsOverseasSymbolStore) loadLocked(profile string, natcode string, exgubun string) ([]lsOverseasSymbol, time.Time, bool, error) {
	if !isValidOverseasNatcode(natcode) || !isValidOverseasExgubun(exgubun) {
		return nil, time.Time{}, false, fmt.Errorf("ls overseas symbol store: invalid natcode/exgubun")
	}
	key := natcode + ":" + exgubun
	entry, ok := s.cachedLocked(natcode, exgubun)
	items := append([]lsOverseasSymbol(nil), entry.items...)
	now := time.Now()
	if ok && now.Sub(entry.fetchedAt) < lsOverseasSymbolCacheTTL {
		return items, entry.fetchedAt, false, nil
	}
	state := s.refresh[key]
	if !state.loading && !now.Before(state.retryAt) {
		s.refresh[key] = lsOverseasSymbolRefresh{loading: true}
		natcode = strings.Clone(natcode) // The refresh can outlive the HTTP request.
		go func() {
			items, err := s.fetch(context.Background(), profile, natcode, exgubun)
			if err == nil {
				fetchedAt := time.Now().UTC()
				s.storeMemory(key, items, fetchedAt)
				_ = s.storeDisk(natcode, exgubun, items, fetchedAt)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			state := lsOverseasSymbolRefresh{err: err}
			if err != nil {
				state.retryAt = time.Now().Add(30 * time.Second)
			}
			s.refresh[key] = state
		}()
		state = s.refresh[key]
	}
	if state.err != nil {
		return items, entry.fetchedAt, ok, state.err
	}
	return items, entry.fetchedAt, ok, errLSOverseasSymbolsLoading
}

func (s *lsOverseasSymbolStore) fetch(ctx context.Context, profile string, natcode string, exgubun string) ([]lsOverseasSymbol, error) {
	if s == nil || s.client == nil {
		return nil, fmt.Errorf("ls client not configured")
	}
	// g3190 does not accept the UI's all-exchanges group ("0"): LS returns
	// empty rsp_cd/rsp_msg without OutBlocks. Load the two supported groups.
	if exgubun == "0" {
		nasdaq, err := s.fetch(ctx, profile, natcode, "2")
		if err != nil {
			return nil, err
		}
		nyse, err := s.fetch(ctx, profile, natcode, "1")
		if err != nil {
			return nil, err
		}
		return append(nasdaq, nyse...), nil
	}
	out := []lsOverseasSymbol{}
	cursor := ""
	seen := map[string]bool{}
	seenCursors := map[string]bool{"": true}
	for page := 0; page < lsOverseasMaxPages; page++ {
		body := map[string]any{
			"g3190InBlock": map[string]any{
				"delaygb":   "R",
				"natcode":   natcode,
				"exgubun":   exgubun,
				"readcnt":   lsOverseasReadCount,
				"cts_value": cursor,
			},
		}
		_, raw, err := s.client.CallWithContinuation(ctx, profile, "/overseas-stock/market-data", "g3190", body, cursor)
		if err != nil {
			return nil, err
		}
		// The client passes IGW40011 without an OutBlock check; it is not a
		// documented g3190 reply, so it must not end the master as complete.
		if code := strings.TrimSpace(asString(raw["rsp_cd"])); code == "IGW40011" {
			return nil, fmt.Errorf("ls g3190 incomplete group %s: rsp_cd %s at page %d", exgubun, code, page+1)
		}
		// Every documented page carries a header object and a row array (the
		// last page's array may be empty); null or mistyped blocks are not a page.
		header, headerOK := raw["g3190OutBlock"].(map[string]any)
		rows, rowsOK := raw["g3190OutBlock1"].([]any)
		if !headerOK || !rowsOK {
			return nil, fmt.Errorf("ls g3190 incomplete group %s: missing or malformed OutBlock at page %d", exgubun, page+1)
		}
		for _, value := range rows {
			fields, ok := value.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("ls g3190 incomplete group %s: malformed row at page %d", exgubun, page+1)
			}
			row := parseLSOverseasSymbol(fields)
			if row.Symbol == "" {
				// Unlike an empty last page ([]), a row naming no symbol cannot be
				// identified; dropping it would finish the group short.
				return nil, fmt.Errorf("ls g3190 incomplete group %s: row without symbol at page %d", exgubun, page+1)
			}
			key := strings.ToUpper(strings.TrimSpace(row.KeySymbol))
			if key == "" {
				key = row.Exchange + ":" + row.Symbol
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, row)
		}
		next := asString(header["cts_value"])
		continuation := asString(asMap(raw["_ls_transport"])["tr_cont"])
		// LS resets the body cursor to 1 on the final page; its N header wins.
		if continuation == "N" || (next == "" && continuation != "Y") {
			return out, nil
		}
		if len(rows) == 0 || next == "" || seenCursors[next] {
			return nil, fmt.Errorf("ls g3190 incomplete group %s: empty page or non-progressing cursor at page %d", exgubun, page+1)
		}
		seenCursors[next] = true
		cursor = next
	}
	return nil, fmt.Errorf("ls g3190 incomplete group %s: page limit %d reached", exgubun, lsOverseasMaxPages)
}

func (s *lsOverseasSymbolStore) storeMemory(key string, items []lsOverseasSymbol, fetchedAt time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cache == nil {
		s.cache = map[string]lsOverseasSymbolCache{}
	}
	s.cache[key] = lsOverseasSymbolCache{items: append([]lsOverseasSymbol(nil), items...), fetchedAt: fetchedAt}
}

func (s *lsOverseasSymbolStore) rootDir() string {
	if strings.TrimSpace(s.root) == "" {
		return "/app/data"
	}
	return s.root
}

func (s *lsOverseasSymbolStore) cachePath(natcode string, exgubun string) string {
	if !isValidOverseasNatcode(natcode) || !isValidOverseasExgubun(exgubun) {
		return ""
	}
	name := fmt.Sprintf("ls_overseas_symbols_%s_%s.json", strings.ToUpper(natcode), exgubun)
	return filepath.Join(s.rootDir(), name)
}

func (s *lsOverseasSymbolStore) loadDisk(natcode string, exgubun string) ([]lsOverseasSymbol, time.Time, bool) {
	path := s.cachePath(natcode, exgubun)
	if path == "" {
		return nil, time.Time{}, false
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, time.Time{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, time.Time{}, false
	}
	var payload lsOverseasSymbolCacheFile
	if err := json.Unmarshal(raw, &payload); err != nil || payload.Source != lsOverseasCacheSource {
		return nil, time.Time{}, false
	}
	fetchedAt := info.ModTime()
	if parsed, err := time.Parse(time.RFC3339, payload.FetchedAt); err == nil {
		fetchedAt = parsed
	}
	return payload.Items, fetchedAt, true
}

func (s *lsOverseasSymbolStore) storeDisk(natcode string, exgubun string, items []lsOverseasSymbol, fetchedAt time.Time) error {
	target := s.cachePath(natcode, exgubun)
	if target == "" {
		return fmt.Errorf("ls overseas symbol store: invalid natcode/exgubun")
	}
	if err := os.MkdirAll(s.rootDir(), 0o755); err != nil {
		return err
	}
	payload := lsOverseasSymbolCacheFile{
		Source:    lsOverseasCacheSource,
		Natcode:   natcode,
		Exgubun:   exgubun,
		FetchedAt: fetchedAt.UTC().Format(time.RFC3339),
		Items:     items,
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.rootDir(), ".ls_overseas_symbols_*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func parseLSOverseasSymbol(row map[string]any) lsOverseasSymbol {
	symbol := strings.ToUpper(asString(row["symbol"]))
	exchcd := asString(row["exchcd"])
	rawExchange := firstNonEmptyString(asString(row["exchange"]), asString(row["exchange_id"]))
	exchangeName := firstNonEmptyString(asString(row["exchange_name"]), asString(row["exchname"]))
	exchange := lsOverseasExchangeFromCodes(exchcd, rawExchange, exchangeName)
	return lsOverseasSymbol{
		KeySymbol:    firstNonEmptyString(asString(row["keysymbol"]), exchcd+symbol),
		Symbol:       symbol,
		Exchange:     exchange,
		ExchangeName: firstNonEmptyString(exchangeName, lsOverseasExchangeName(exchange)),
		ExchCD:       exchcd,
		KoreanName:   asString(row["korname"]),
		EnglishName:  asString(row["engname"]),
		Currency:     firstNonEmptyString(asString(row["currency"]), "USD"),
		Industry:     firstNonEmptyString(asString(row["induname"]), asString(row["industry"])),
		ISIN:         asString(row["isin"]),
		ListedDate:   asString(row["listed_date"]),
		Suspend:      asString(row["suspend"]),
		SellOnly:     asString(row["sellonly"]),
		Fractional:   asString(row["point"]),
	}
}

func normalizeLSOverseasSymbol(row lsOverseasSymbol) fiber.Map {
	name := firstNonEmptyString(row.KoreanName, row.EnglishName, row.Symbol)
	sector := firstNonEmptyString(row.Industry, "기타")
	return fiber.Map{
		"symbol":             row.Symbol,
		"code":               row.Symbol,
		"name":               name,
		"korean_name":        row.KoreanName,
		"english_name":       row.EnglishName,
		"exchange":           row.Exchange,
		"exchange_name":      firstNonEmptyString(row.ExchangeName, lsOverseasExchangeName(row.Exchange)),
		"exchcd":             row.ExchCD,
		"keysymbol":          row.KeySymbol,
		"sector":             sector,
		"industry":           row.Industry,
		"currency":           firstNonEmptyString(row.Currency, "USD"),
		"isin":               row.ISIN,
		"listed_date":        row.ListedDate,
		"trading_status":     row.Suspend,
		"sellonly":           row.SellOnly,
		"fractional_trading": row.Fractional,
		"aliases":            row.Aliases,
	}
}

func lsOverseasExchangeGroup(exchange string) string {
	switch strings.ToLower(strings.TrimSpace(exchange)) {
	case "nas", "nasd", "nasdaq", "82", "2":
		return "2"
	case "nys", "nyse", "ams", "amex", "81", "1":
		return "1"
	default:
		return "0"
	}
}

// lsOverseasRowGroup is the LS group of a row: its confirmed venue, else the
// transport group of its exchcd (a venue-less group 81 row is still group 1).
func lsOverseasRowGroup(row lsOverseasSymbol) string {
	if row.Exchange != "" {
		return lsOverseasExchangeGroup(row.Exchange)
	}
	return lsOverseasExchangeGroup(row.ExchCD)
}

// LS uses one transport group for NYSE and AMEX. A named venue is
// narrower; raw LS group aliases (1 and 81) still select both venues.
func lsOverseasSearchVenue(exchange string) string {
	switch strings.ToLower(strings.TrimSpace(exchange)) {
	case "nyse", "nys":
		return "NYS"
	case "amex", "ams":
		return "AMS"
	default:
		return ""
	}
}

func lsOverseasProbeExchanges(exgubun string) []string {
	switch exgubun {
	case "2":
		return []string{"82"}
	case "1":
		return []string{"81"}
	default:
		return []string{"82", "81"}
	}
}

func lsAssistSymbol(symbol string, exchange string, englishName string, koreanName string, industry string, aliases ...string) lsOverseasSymbol {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	exchange = strings.ToUpper(strings.TrimSpace(exchange))
	normalizedExchange := lsOverseasExchangeFromCodes(lsOverseasExchCDForInput(exchange), exchange, "")
	exchcd := lsOverseasExchCDForInput(normalizedExchange)
	cleanAliases := []string{}
	for _, alias := range aliases {
		if strings.TrimSpace(alias) != "" {
			cleanAliases = append(cleanAliases, strings.TrimSpace(alias))
		}
	}
	return lsOverseasSymbol{
		KeySymbol:    exchcd + symbol,
		Symbol:       symbol,
		Exchange:     normalizedExchange,
		ExchangeName: lsOverseasExchangeName(normalizedExchange),
		ExchCD:       exchcd,
		KoreanName:   koreanName,
		EnglishName:  englishName,
		Currency:     "USD",
		Industry:     industry,
		Aliases:      cleanAliases,
	}
}

// lsSearchAssistOverseasSymbolsTable is built once at package init; the
// previous per-call rebuild ran inside per-row search/enrich loops. The slice
// and its entries (including each Aliases backing array) are shared across
// requests and MUST be treated as read-only: callers may copy row structs
// (range does this), but must copy Aliases before mutating it — see
// enrichLSOverseasSymbol, which clones with append([]string(nil), ...).
var lsSearchAssistOverseasSymbolsTable = []lsOverseasSymbol{
	lsAssistSymbol("SPCX", "NAS", "Space Exploration Technologies Corp", "스페이스X", "우주항공/통신", "SpaceX", "스페이스엑스", "Starlink", "스타링크"),
	lsAssistSymbol("AAPL", "NAS", "Apple Inc", "애플", "빅테크", "Apple"),
	lsAssistSymbol("MSFT", "NAS", "Microsoft Corp", "마이크로소프트", "빅테크", "Microsoft"),
	lsAssistSymbol("NVDA", "NAS", "NVIDIA Corp", "엔비디아", "반도체", "Nvidia"),
	lsAssistSymbol("TSLA", "NAS", "Tesla Inc", "테슬라", "자동차/전기차", "Tesla"),
	lsAssistSymbol("AMZN", "NAS", "Amazon.com Inc", "아마존", "플랫폼/소비", "Amazon"),
	lsAssistSymbol("GOOGL", "NAS", "Alphabet Inc Class A", "알파벳", "빅테크", "Google", "구글"),
	lsAssistSymbol("META", "NAS", "Meta Platforms Inc", "메타", "플랫폼", "Facebook", "페이스북"),
	lsAssistSymbol("AVGO", "NAS", "Broadcom Inc", "브로드컴", "반도체", "Broadcom"),
	lsAssistSymbol("AMD", "NAS", "Advanced Micro Devices Inc", "AMD", "반도체", "Advanced Micro Devices"),
	lsAssistSymbol("PLTR", "NAS", "Palantir Technologies Inc", "팔란티어", "소프트웨어/AI", "Palantir"),
	lsAssistSymbol("NFLX", "NAS", "Netflix Inc", "넷플릭스", "미디어", "Netflix"),
	lsAssistSymbol("INTC", "NAS", "Intel Corp", "인텔", "반도체", "Intel"),
	lsAssistSymbol("MU", "NAS", "Micron Technology Inc", "마이크론", "반도체", "Micron"),
	lsAssistSymbol("SNDK", "NAS", "Sandisk Corp", "샌디스크", "반도체/스토리지", "SanDisk", "Sandisk"),
	lsAssistSymbol("ORCL", "NYS", "Oracle Corp", "오라클", "소프트웨어", "Oracle"),
	lsAssistSymbol("CRM", "NYS", "Salesforce Inc", "세일즈포스", "소프트웨어", "Salesforce"),
	lsAssistSymbol("IBM", "NYS", "International Business Machines Corp", "IBM", "소프트웨어/인프라", "International Business Machines"),
	lsAssistSymbol("UBER", "NYS", "Uber Technologies Inc", "우버", "모빌리티", "Uber"),
	lsAssistSymbol("DIS", "NYS", "Walt Disney Co", "디즈니", "미디어", "Disney"),
	lsAssistSymbol("NKE", "NYS", "Nike Inc", "나이키", "소비재", "Nike"),
	lsAssistSymbol("BA", "NYS", "Boeing Co", "보잉", "항공우주", "Boeing"),
	lsAssistSymbol("GE", "NYS", "GE Aerospace", "GE 에어로스페이스", "산업재", "General Electric"),
	lsAssistSymbol("MCD", "NYS", "McDonald's Corp", "맥도날드", "소비재", "McDonalds"),
	lsAssistSymbol("HD", "NYS", "Home Depot Inc", "홈디포", "소비재", "Home Depot"),
	lsAssistSymbol("COST", "NAS", "Costco Wholesale Corp", "코스트코", "소비재", "Costco"),
	lsAssistSymbol("WMT", "NAS", "Walmart Inc", "월마트", "소비재", "Walmart"),
	lsAssistSymbol("KO", "NYS", "Coca-Cola Co", "코카콜라", "소비재", "Coca Cola"),
	lsAssistSymbol("JPM", "NYS", "JPMorgan Chase & Co", "JP모건", "금융", "JPMorgan"),
	lsAssistSymbol("XOM", "NYS", "Exxon Mobil Corp", "엑슨모빌", "에너지", "Exxon"),
	lsAssistSymbol("LLY", "NYS", "Eli Lilly and Co", "일라이릴리", "헬스케어", "Eli Lilly"),
	lsAssistSymbol("UNH", "NYS", "UnitedHealth Group Inc", "유나이티드헬스", "헬스케어", "UnitedHealth"),
	lsAssistSymbol("V", "NYS", "Visa Inc", "비자", "금융", "Visa"),
	lsAssistSymbol("MA", "NYS", "Mastercard Inc", "마스터카드", "금융", "Mastercard"),
	lsAssistSymbol("QQQ", "NAS", "Invesco QQQ Trust", "인베스코 QQQ", "ETF", "Nasdaq 100 ETF", "나스닥 ETF"),
	lsAssistSymbol("SOXX", "NAS", "iShares Semiconductor ETF", "아이셰어즈 반도체 ETF", "ETF", "Semiconductor ETF", "반도체 ETF"),
	lsAssistSymbol("SPY", "AMS", "SPDR S&P 500 ETF Trust", "SPDR S&P 500 ETF", "ETF", "S&P 500 ETF"),
	lsAssistSymbol("DIA", "AMS", "SPDR Dow Jones Industrial Average ETF Trust", "다우존스 ETF", "ETF", "Dow Jones ETF", "다우 ETF"),
	lsAssistSymbol("IWM", "AMS", "iShares Russell 2000 ETF", "러셀2000 ETF", "ETF", "Russell 2000 ETF"),
}

// lsSearchAssistOverseasSymbols returns the shared read-only assist table.
// Do not mutate the returned slice or its entries in place.
func lsSearchAssistOverseasSymbols() []lsOverseasSymbol {
	return lsSearchAssistOverseasSymbolsTable
}

func enrichLSOverseasSymbol(row lsOverseasSymbol) lsOverseasSymbol {
	symbol := strings.ToUpper(strings.TrimSpace(row.Symbol))
	if symbol == "" {
		return row
	}
	rowExchange := strings.ToUpper(strings.TrimSpace(row.Exchange))
	for _, assist := range lsSearchAssistOverseasSymbols() {
		if assist.Symbol != symbol {
			continue
		}
		if rowExchange != "" && assist.Exchange != rowExchange {
			continue
		}
		if rowExchange == "" {
			// Only a verified assist venue in the row's own LS group completes it.
			if group := lsOverseasExchangeGroup(row.ExchCD); group == "0" || lsOverseasExchangeGroup(assist.Exchange) != group {
				continue
			}
			row.Exchange = assist.Exchange
			rowExchange = assist.Exchange
		}
		if row.KoreanName == "" {
			row.KoreanName = assist.KoreanName
		}
		if row.EnglishName == "" || strings.EqualFold(row.EnglishName, row.Symbol) {
			row.EnglishName = assist.EnglishName
		}
		if row.Industry == "" || row.Industry == "LS FEED" {
			row.Industry = assist.Industry
		}
		if len(row.Aliases) == 0 {
			row.Aliases = append([]string(nil), assist.Aliases...)
		}
		if row.ExchangeName == "" {
			row.ExchangeName = assist.ExchangeName
		}
		return row
	}
	return row
}

func lsOverseasExchCDForInput(exchange string) string {
	switch strings.ToUpper(strings.TrimSpace(exchange)) {
	case "82", "NAS", "NASD", "NASDAQ":
		return "82"
	default:
		return "81"
	}
}

func lsOverseasExchangeFromCodes(exchcd string, rawExchange string, exchangeName string) string {
	// LS g3104 names the venue in Korean (2026-10-21 live: SPY/DIA/IWM 81
	// "아멕스", AAPL 82 "나스닥", KO 81 "뉴욕"); exchcd 81 alone does not
	// separate NYSE from AMEX/Arca.
	haystack := strings.ToUpper(strings.TrimSpace(rawExchange + " " + exchangeName))
	if strings.Contains(haystack, "AMEX") || strings.Contains(haystack, "ARCA") || strings.Contains(haystack, "AMS") || strings.Contains(haystack, "아멕스") {
		return "AMS"
	}
	if strings.Contains(haystack, "NAS") || strings.Contains(haystack, "나스닥") {
		return "NAS"
	}
	if strings.Contains(haystack, "NYSE") || strings.Contains(haystack, "NYS") || strings.Contains(haystack, "뉴욕") {
		return "NYS"
	}
	switch strings.TrimSpace(exchcd) {
	case "82":
		return "NAS"
	default:
		// 81 is one LS group for NYSE and AMEX: without a venue name it stays
		// unconfirmed ("") and only a named venue is ever reported.
		return "" // unknown exchange: not guessed
	}
}

func lsOverseasExchangeName(exchange string) string {
	switch strings.ToUpper(strings.TrimSpace(exchange)) {
	case "NAS":
		return "NASDAQ"
	case "AMS":
		return "AMEX"
	case "NYS":
		return "NYSE"
	default:
		return ""
	}
}

func looksLikeLSOverseasTicker(query string) bool {
	query = strings.TrimSpace(query)
	if len(query) < 1 || len(query) > 16 {
		return false
	}
	for _, r := range query {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func lsOverseasContains(row lsOverseasSymbol, query string) bool {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return true
	}
	if strings.Contains(strings.ToLower(row.Symbol), needle) ||
		strings.Contains(strings.ToLower(row.KeySymbol), needle) ||
		strings.Contains(strings.ToLower(row.KoreanName), needle) ||
		strings.Contains(strings.ToLower(row.EnglishName), needle) ||
		strings.Contains(strings.ToLower(row.Industry), needle) {
		return true
	}
	for _, alias := range row.Aliases {
		if strings.Contains(strings.ToLower(alias), needle) {
			return true
		}
	}
	return false
}

func lsOverseasScore(row lsOverseasSymbol, query string, upperQuery string) int {
	score := 0
	if strings.EqualFold(row.Symbol, upperQuery) || strings.EqualFold(row.KeySymbol, upperQuery) {
		score += lsOverseasScoreExactSymbol
	}
	if row.KoreanName != "" && row.KoreanName == query {
		score += lsOverseasScoreExactName
	}
	if row.KoreanName != "" && strings.HasPrefix(strings.ToLower(row.KoreanName), strings.ToLower(query)) {
		score += lsOverseasScoreEngStarts
	}
	if row.EnglishName != "" {
		upperName := strings.ToUpper(row.EnglishName)
		if upperName == upperQuery || strings.HasPrefix(upperName, upperQuery+" ") {
			score += lsOverseasScoreEngStarts
		}
	}
	for _, alias := range row.Aliases {
		upperAlias := strings.ToUpper(alias)
		if upperAlias == upperQuery {
			score += lsOverseasScoreExactName
			continue
		}
		if strings.HasPrefix(upperAlias, upperQuery) {
			score += lsOverseasScoreEngStarts
		}
	}
	if strings.HasPrefix(strings.ToUpper(row.Symbol), upperQuery) {
		score += lsOverseasScoreSymbolStarts
	}
	score += lsOverseasScoreSubstring
	return score
}

type Symbol struct {
	Code          string `json:"code"`
	Name          string `json:"name"`
	Market        string `json:"market,omitempty"`
	ETFGubun      string `json:"etf_gubun,omitempty"`
	SecurityGroup string `json:"security_group,omitempty"`
}

func normalizeExchange(market string) string {
	switch strings.ToLower(strings.TrimSpace(market)) {
	case "kosdaq":
		return "kosdaq"
	case "kospi":
		return "kospi"
	default:
		return ""
	}
}

func exchangeName(exchange string) string {
	switch exchange {
	case "kosdaq":
		return "KOSDAQ"
	case "kospi":
		return "KOSPI"
	}
	return ""
}

func normalizeSymbol(s Symbol) fiber.Map {
	exchange := normalizeExchange(s.Market)
	return fiber.Map{
		"code":          s.Code,
		"name":          s.Name,
		"exchange":      exchange,
		"exchange_name": exchangeName(exchange),
	}
}

func normalizeSymbols(list []Symbol) []fiber.Map {
	items := make([]fiber.Map, 0, len(list))
	for _, s := range list {
		items = append(items, normalizeSymbol(s))
	}
	return items
}

func countExchanges(list []Symbol) (int, int) {
	kospiCount := 0
	kosdaqCount := 0
	for _, s := range list {
		switch normalizeExchange(s.Market) {
		case "kosdaq":
			kosdaqCount++
		case "kospi":
			kospiCount++
		}
	}
	return kospiCount, kosdaqCount
}

type symbolStore struct {
	root        string
	mu          sync.RWMutex
	cache       []Symbol
	cachedMtime int64
	updatedAt   string
	// listState: "complete" (master file read), "stale" (file unreadable, previous
	// list kept) or "seed" (no master yet, five-symbol seed). fetchedAt is the master
	// file time of the list actually served.
	listState string
	fetchedAt time.Time
}

// searchState reports the served list state for the search response.
func (s *symbolStore) searchState() fiber.Map {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := fiber.Map{"partial": s.listState == "seed", "stale": s.listState == "stale"}
	if !s.fetchedAt.IsZero() {
		out["master_fetched_at"] = s.fetchedAt.UTC().Format(time.RFC3339)
	}
	return out
}

func (s *symbolStore) path() string {
	root := s.root
	if root == "" {
		root = "/app/data"
	}
	return filepath.Join(root, "shared", "catalog", "kr", "symbols.json")
}

// load returns the cached symbol list, reloading from disk if the file mtime
// changed since the last load. This keeps the cache fresh after a /collect
// invocation without requiring a gateway restart.
func (s *symbolStore) load() ([]Symbol, error) {
	path := s.path()
	info, statErr := os.Stat(path)

	s.mu.RLock()
	currentMtime := s.cachedMtime
	currentLen := len(s.cache)
	currentState := s.listState
	s.mu.RUnlock()

	if statErr == nil && info.ModTime().UnixNano() == currentMtime && currentLen > 0 && currentState == "complete" {
		s.mu.RLock()
		defer s.mu.RUnlock()
		return s.cache, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if statErr != nil {
		// Fallback minimal seed list — UI is usable even before collection runs.
		if !s.fetchedAt.IsZero() {
			s.listState = "stale"
			return s.cache, nil
		}
		if s.listState == "seed" {
			return s.cache, nil
		}
		seed := []Symbol{
			{Code: "005930", Name: "삼성전자", Market: "KOSPI"},
			{Code: "000660", Name: "SK하이닉스", Market: "KOSPI"},
			{Code: "035420", Name: "NAVER", Market: "KOSPI"},
			{Code: "035720", Name: "카카오", Market: "KOSPI"},
			{Code: "207940", Name: "삼성바이오로직스", Market: "KOSPI"},
		}
		s.cache = seed
		s.updatedAt = "seed"
		s.listState, s.fetchedAt = "seed", time.Time{}
		return seed, nil
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var list []Symbol
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	s.cachedMtime = info.ModTime().UnixNano()
	s.updatedAt = info.ModTime().Format("2006-01-02 15:04:05")
	s.listState, s.fetchedAt = "complete", info.ModTime()
	s.cache = list
	return list, nil
}

// symbolsUSCollectHandler: core 가 동시 요청을 한 번으로 묶고 실패하면 기존 명단을 그대로 둔다.
// 원문 오류는 로그에만 남기고 화면에는 짧은 사유만 준다.
func symbolsUSCollectHandler(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		failed := fiber.Map{"success": false, "total_count": 0, "errors": []string{"미국 종목 목록을 받지 못했습니다. 기존 목록을 유지합니다."}}
		if d.RustEngine == "" {
			return c.Status(fiber.StatusBadGateway).JSON(failed)
		}
		resp, err := http.Post(strings.TrimRight(d.RustEngine, "/")+"/api/us-symbols/collect", "application/json", nil)
		if err != nil {
			log.Printf("us master collect: %v", err)
			return c.Status(fiber.StatusBadGateway).JSON(failed)
		}
		defer resp.Body.Close()
		var doc struct {
			Status  string `json:"status"`
			Message string `json:"message"`
			Counts  struct {
				Eligible int `json:"eligible"`
			} `json:"counts"`
		}
		if resp.StatusCode >= fiber.StatusBadRequest || json.NewDecoder(resp.Body).Decode(&doc) != nil {
			log.Printf("us master collect: upstream HTTP %d", resp.StatusCode)
			return c.Status(fiber.StatusBadGateway).JSON(failed)
		}
		switch doc.Status {
		case "success", "not_modified", "fresh":
			_, _ = sharedCatalogStores(d.DataRoot).usFO.load()
			return c.JSON(fiber.Map{"success": true, "total_count": doc.Counts.Eligible, "errors": []string{}})
		default:
			log.Printf("us master collect: %s %s", doc.Status, doc.Message)
			return c.JSON(failed)
		}
	}
}

type usFOSearchRow struct {
	score  int
	symbol string
	item   fiber.Map
}

// searchOverseasFORows ranks overseas-futures master rows for a query. The bool
// reports whether the master file was collected at all.
func searchOverseasFORows(store *usFOStore, q, exchangeFilter string) ([]usFOSearchRow, bool) {
	list, collected := store.load()
	lowerQuery := strings.ToLower(strings.TrimSpace(q))
	if lowerQuery == "" {
		return nil, collected
	}
	exch := strings.ToUpper(strings.TrimSpace(exchangeFilter))
	rows := make([]usFOSearchRow, 0, 16)
	for _, fo := range list {
		if exch != "" && exch != "ALL" && !strings.EqualFold(fo.Exchange, exch) {
			continue
		}
		extra := strings.Join([]string{fo.UnderlyingCode, fo.UnderlyingName, fo.Exchange, fo.ExchangeName}, " ")
		score := rankKRSearchMatch(fo.Symbol, fo.Name, extra, lowerQuery)
		if score == 0 {
			continue
		}
		rows = append(rows, usFOSearchRow{score: score, symbol: fo.Symbol, item: fiber.Map{
			"symbol":        fo.Symbol,
			"code":          fo.Symbol,
			"name":          firstNonEmptyString(fo.Name, fo.Symbol),
			"exchange":      fo.Exchange,
			"exchange_name": fo.ExchangeName,
			"currency":      fo.Currency,
			"product_type":  "overseas_fo",
			"product_label": "해외선물",
		}})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].score != rows[j].score {
			return rows[i].score > rows[j].score
		}
		return rows[i].symbol < rows[j].symbol
	})
	return rows, collected
}

// mergeOverseasFORows interleaves futures rows with already-ranked equity rows
// by score (equity first on ties) and cuts to the limit.
func mergeOverseasFORows(equity []fiber.Map, scores []int, fo []usFOSearchRow, limit int) []fiber.Map {
	out := make([]fiber.Map, 0, len(equity)+len(fo))
	i, j := 0, 0
	for len(out) < limit && (i < len(equity) || j < len(fo)) {
		if j >= len(fo) || (i < len(equity) && scores[i] >= fo[j].score) {
			out = append(out, equity[i])
			i++
		} else {
			out = append(out, fo[j].item)
			j++
		}
	}
	return out
}

func parseSearchProductTypes(raw, market string) map[string]bool {
	allowed := map[string]bool{}
	for _, token := range strings.Split(raw, ",") {
		normalized := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(token), "-", "_"))
		if normalized == "" {
			continue
		}
		if market == "kr" {
			if normalized == "all" {
				allowed["stock"] = true
				allowed["etf"] = true
				allowed["etn"] = true
				allowed["domestic_bond"] = true
				allowed["domestic_fo"] = true
				allowed["elw"] = true
				continue
			}
			switch normalized {
			case "stock", "etf", "etn", "domestic_bond", "domestic_fo", "elw":
				allowed[normalized] = true
			}
		} else {
			if normalized == "all" {
				allowed["stock"] = true
				allowed["etf"] = true
				allowed["etn"] = true
				allowed["overseas_fo"] = true
				continue
			}
			switch normalized {
			case "stock", "etf", "etn", "overseas_fo":
				allowed[normalized] = true
			}
		}
	}
	return allowed
}

type krSearchCandidate struct {
	score int
	code  string
	item  fiber.Map
}

func rankKRSearchMatch(code, name, extra, lowerQuery string) int {
	lowerCode := strings.ToLower(code)
	lowerName := strings.ToLower(name)
	switch {
	case lowerCode == lowerQuery:
		return 400
	case strings.HasPrefix(lowerCode, lowerQuery):
		return 300
	case strings.HasPrefix(lowerName, lowerQuery):
		return 200
	case strings.Contains(lowerCode, lowerQuery) || strings.Contains(lowerName, lowerQuery):
		return 100
	case extra != "" && strings.Contains(strings.ToLower(extra), lowerQuery):
		return 80
	default:
		return 0
	}
}

func searchKRWithProductType(c *fiber.Ctx, stores *catalogStores, rawProductType string) error {
	q := strings.TrimSpace(c.Query("q"))
	if q == "" {
		q = strings.TrimSpace(c.Query("query"))
	}
	limit := c.QueryInt("limit", 30)
	if limit < 1 {
		limit = 30
	}
	exchange := strings.ToLower(strings.TrimSpace(c.Query("exchange")))
	allowed := parseSearchProductTypes(rawProductType, "kr")

	all, err := stores.kr.load()
	if err != nil {
		return errJSON(c, fiber.StatusInternalServerError, err.Error())
	}
	state := stores.kr.searchState()

	var (
		bonds          []DomesticBondMaster
		bondsCollected bool
		fos            []DomesticFOMaster
		foCollected    bool
		elws           []DomesticELWMaster
		elwCollected   bool
		missing        []string
	)
	if allowed["domestic_bond"] {
		bonds, bondsCollected = stores.krBonds.load()
		if !bondsCollected {
			missing = append(missing, "채권")
		}
	}
	if allowed["domestic_fo"] {
		fos, foCollected = stores.krFO.load()
		if !foCollected {
			missing = append(missing, "선물옵션")
		}
	}
	if allowed["elw"] {
		elws, elwCollected = stores.krELW.load()
		if !elwCollected {
			missing = append(missing, "ELW")
		}
	}
	if len(missing) > 0 {
		alreadyPartial, _ := state["partial"].(bool)
		state["partial"] = true
		if !alreadyPartial {
			state["partial_reason"] = "catalog_uncollected"
			state["warning"] = strings.Join(missing, "·") + " 마스터 미수집 — 설정에서 마스터 수집 후 검색 가능"
		}
	}

	if q == "" {
		state["query"], state["total"], state["items"] = "", 0, []fiber.Map{}
		return c.JSON(state)
	}

	lowerQuery := strings.ToLower(q)
	candidates := make([]krSearchCandidate, 0, limit)

	if allowed["stock"] || allowed["etf"] || allowed["etn"] {
		for _, s := range all {
			if exchange != "" && exchange != "all" && exchange != normalizeExchange(s.Market) {
				continue
			}
			pt := classifyDomesticMasterSymbol(s)
			if !allowed[pt] {
				continue
			}
			score := rankKRSearchMatch(s.Code, s.Name, "", lowerQuery)
			if score == 0 {
				continue
			}
			row := normalizeSymbol(s)
			row["product_type"] = pt
			row["product_label"] = deskProductLabel(pt)
			candidates = append(candidates, krSearchCandidate{score: score, code: s.Code, item: row})
		}
	}

	allowKRXNonEquity := exchange == "" || exchange == "all" || exchange == "krx"
	if allowed["domestic_bond"] && allowKRXNonEquity {
		for _, bond := range bonds {
			score := rankKRSearchMatch(bond.Code, bond.Name, "", lowerQuery)
			if score == 0 {
				continue
			}
			row := fiber.Map{
				"code":          bond.Code,
				"name":          bond.Name,
				"exchange":      "krx",
				"exchange_name": "KRX",
				"product_type":  "domestic_bond",
				"product_label": "채권",
			}
			candidates = append(candidates, krSearchCandidate{score: score, code: bond.Code, item: row})
		}
	}

	if allowed["domestic_fo"] && allowKRXNonEquity {
		for _, fo := range fos {
			score := rankKRSearchMatch(fo.Code, fo.Name, fo.StandardCode+" "+fo.UnderlyingName, lowerQuery)
			if score == 0 {
				continue
			}
			row := fiber.Map{
				"code":          fo.Code,
				"name":          fo.Name,
				"exchange":      "krx",
				"exchange_name": "KRX",
				"product_type":  "domestic_fo",
				"product_label": krFOProductLabel(fo),
			}
			candidates = append(candidates, krSearchCandidate{score: score, code: fo.Code, item: row})
		}
	}

	if allowed["elw"] && allowKRXNonEquity {
		for _, elw := range elws {
			score := rankKRSearchMatch(elw.Code, elw.Name, elw.StandardCode+" "+elw.IssuerName+" "+strings.Join(elw.UnderlyingCodes, " "), lowerQuery)
			if score == 0 {
				continue
			}
			row := fiber.Map{
				"code":          elw.Code,
				"name":          elw.Name,
				"exchange":      "krx",
				"exchange_name": "KRX",
				"product_type":  "elw",
				"product_label": "ELW",
			}
			candidates = append(candidates, krSearchCandidate{score: score, code: elw.Code, item: row})
		}
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		return candidates[i].code < candidates[j].code
	})
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}

	items := make([]fiber.Map, 0, len(candidates))
	for _, candidate := range candidates {
		items = append(items, candidate.item)
	}
	state["query"], state["total"], state["items"] = q, len(items), items
	return c.JSON(state)
}

func normalizeUSCatalogExchange(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "NASD", "NAS", "NASDAQ":
		return "NAS"
	case "NYSE", "NYS":
		return "NYS"
	case "AMEX", "AMS":
		return "AMS"
	default:
		return strings.ToUpper(strings.TrimSpace(raw))
	}
}

type typedUSOverseasSymbol struct {
	score       int
	row         lsOverseasSymbol
	productType string
}

func searchUSWithProductType(
	c *fiber.Ctx,
	overseasStore *lsOverseasSymbolStore,
	stores *catalogStores,
	rawProductType string,
) error {
	usStore := stores.us
	q := strings.TrimSpace(c.Query("q"))
	if q == "" {
		q = strings.TrimSpace(c.Query("query"))
	}
	limit := c.QueryInt("limit", 20)
	if limit < 1 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}

	allowedTypes := parseSearchProductTypes(rawProductType, "us")
	wantEquity := allowedTypes["stock"] || allowedTypes["etf"] || allowedTypes["etn"]
	wantFO := allowedTypes["overseas_fo"]
	var foRows []usFOSearchRow
	if wantFO {
		var foCollected bool
		foRows, foCollected = searchOverseasFORows(stores.usFO, q, strings.TrimSpace(c.Query("exchange", "all")))
		if !wantEquity {
			response := fiber.Map{"source": "ls", "source_tr": "o3101", "query": q, "total": 0, "items": []fiber.Map{}}
			if len(foRows) > limit {
				foRows = foRows[:limit]
			}
			items := make([]fiber.Map, 0, len(foRows))
			for _, row := range foRows {
				items = append(items, row.item)
			}
			response["total"] = len(items)
			response["items"] = items
			if !foCollected {
				response["partial"] = true
				response["partial_reason"] = "catalog_uncollected"
				response["warning"] = "해외선물 마스터 미수집 — 설정에서 미장 마스터 수집 후 검색 가능"
			}
			return c.JSON(response)
		}
	}

	usCatalog := usStore.load()
	usCatalogCollected := len(usCatalog) > 0

	if q == "" {
		response := fiber.Map{
			"source": "ls",
			"query":  "",
			"total":  0,
			"items":  []fiber.Map{},
		}
		if !usCatalogCollected {
			response["partial"] = true
			response["partial_reason"] = "catalog_uncollected"
			response["warning"] = "미국 ETF·ETN 분류 카탈로그 미수집"
		}
		return c.JSON(response)
	}

	natcode, okNatcode := parseOverseasNatcode(c.Query("natcode", "US"))
	if !okNatcode {
		return errJSON(c, fiber.StatusBadRequest, "natcode를 확인해 주세요.")
	}
	exchangeFilter := strings.TrimSpace(c.Query("exchange", "all"))
	allowed := parseSearchProductTypes(rawProductType, "us")

	byPair := make(map[string]string, len(usCatalog))
	bySymbol := make(map[string]string, len(usCatalog))
	for _, cat := range usCatalog {
		sym := strings.ToUpper(strings.TrimSpace(cat.Symbol))
		if sym == "" {
			continue
		}
		pt := classifyUSMasterSymbol(cat)
		exch := normalizeUSCatalogExchange(cat.Exchange)
		if exch != "" {
			byPair[sym+"|"+exch] = pt
		}
		if _, exists := bySymbol[sym]; !exists || pt != "stock" {
			bySymbol[sym] = pt
		}
	}
	classifyRow := func(symbol, exchange string) string {
		sym := strings.ToUpper(strings.TrimSpace(symbol))
		exch := normalizeUSCatalogExchange(exchange)
		if pt, ok := byPair[sym+"|"+exch]; ok {
			return pt
		}
		if pt, ok := bySymbol[sym]; ok {
			return pt
		}
		return "stock"
	}

	res := collectLSOverseasSearch(c.Context(), overseasStore, q, natcode, exchangeFilter, limit)
	upperQuery := strings.ToUpper(q)

	merged := make([]typedUSOverseasSymbol, 0, len(res.scored)+limit)
	seenPair := map[string]bool{}
	for _, item := range res.scored {
		sym := strings.ToUpper(strings.TrimSpace(item.row.Symbol))
		exch := normalizeUSCatalogExchange(item.row.Exchange)
		pairKey := sym + "|" + exch
		seenPair[pairKey] = true
		pt := classifyRow(sym, exch)
		merged = append(merged, typedUSOverseasSymbol{
			score:       item.score,
			row:         item.row,
			productType: pt,
		})
	}

	// Supplement with US catalog entries (e.g. SPY, VOO, DIA, IWM, GLD, ARKK)
	// while preserving LS priority and Korean aliases on duplicate (symbol, exchange).
	for _, cat := range usCatalog {
		sym := strings.ToUpper(strings.TrimSpace(cat.Symbol))
		if sym == "" {
			continue
		}
		exch := normalizeUSCatalogExchange(cat.Exchange)
		exchCD := lsOverseasExchCDForInput(exch)
		row := enrichLSOverseasSymbol(lsOverseasSymbol{
			KeySymbol:    exchCD + sym,
			Symbol:       sym,
			Exchange:     exch,
			ExchangeName: lsOverseasExchangeName(exch),
			ExchCD:       exchCD,
			KoreanName:   strings.TrimSpace(cat.NameKo),
			EnglishName:  strings.TrimSpace(cat.NameEn),
			Currency:     "USD",
		})
		if !res.matchesExchange(row) {
			continue
		}
		if !lsOverseasContains(row, q) {
			continue
		}
		pairKey := sym + "|" + normalizeUSCatalogExchange(row.Exchange)
		if seenPair[pairKey] {
			continue
		}
		seenPair[pairKey] = true
		merged = append(merged, typedUSOverseasSymbol{
			score:       lsOverseasScore(row, q, upperQuery),
			row:         row,
			productType: classifyUSMasterSymbol(cat),
		})
	}

	filtered := make([]typedUSOverseasSymbol, 0, len(merged))
	for _, item := range merged {
		if allowed[item.productType] {
			filtered = append(filtered, item)
		}
	}

	if !res.hasMaster && res.loadErr != errLSOverseasSymbolsLoading && len(filtered) == 0 && !usCatalogCollected {
		return errJSON(c, fiber.StatusBadGateway, res.loadErr.Error())
	}

	sort.SliceStable(filtered, func(i, j int) bool {
		if filtered[i].score != filtered[j].score {
			return filtered[i].score > filtered[j].score
		}
		return filtered[i].row.Symbol < filtered[j].row.Symbol
	})
	if len(filtered) > limit {
		filtered = filtered[:limit]
	}

	out := make([]fiber.Map, 0, len(filtered))
	scores := make([]int, 0, len(filtered))
	for _, item := range filtered {
		row := normalizeLSOverseasSymbol(item.row)
		row["product_type"] = item.productType
		row["product_label"] = deskProductLabel(item.productType)
		out = append(out, row)
		scores = append(scores, item.score)
	}
	if len(foRows) > 0 {
		out = mergeOverseasFORows(out, scores, foRows, limit)
	}

	response := fiber.Map{
		"source":          "ls",
		"source_tr":       "g3104+g3190",
		"query":           q,
		"natcode":         natcode,
		"exchange_filter": exchangeFilter,
		"total":           len(out),
		"items":           out,
	}
	if res.hasMaster {
		response["master_fetched_at"] = res.fetchedAt.Format(time.RFC3339)
	}
	if res.stale {
		response["stale"] = true
	}
	if !res.hasMaster {
		response["partial"] = true
		response["warning"] = res.loadErr.Error()
	} else if res.probeIncomplete && !res.probeFound {
		response["partial"] = true
	}
	unconfirmed := 0
	for _, item := range filtered {
		if item.row.Exchange == "" {
			unconfirmed++
		}
	}
	if unconfirmed > 0 {
		response["partial"] = true
		if response["warning"] == nil {
			response["warning"] = fmt.Sprintf("거래소 미확인 %d건 — 티커로 검색하면 거래소를 확인합니다", unconfirmed)
		}
	}
	if !usCatalogCollected {
		response["partial"] = true
		if res.hasMaster {
			if !(res.probeIncomplete && !res.probeFound) {
				response["partial_reason"] = "catalog_uncollected"
			}
			// An unconfirmed-venue warning must not hide the missing catalog.
			const catalogWarning = "미국 ETF·ETN 분류 카탈로그 미수집"
			if existing, ok := response["warning"].(string); !ok || existing == "" {
				response["warning"] = catalogWarning
			} else if !strings.Contains(existing, catalogWarning) {
				response["warning"] = existing + " · " + catalogWarning
			}
		}
	}
	return c.JSON(response)
}
