package handlers

// Index charts may display last observations independently of entry eligibility.
// Keep this decoder in the index owner: the shared stock reader deliberately
// removes unverified bars and its trading consumers must retain that contract.
import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"
)

type indexDisplayCache struct {
	chartCacheResponse
	DisplayBars []chartCacheBar `json:"display_bars"`
}

// indexCacheOptions are sent only by the overseas board first screen: the
// interactive coordinator lane and a page cap. Zero values send nothing.
type indexCacheOptions struct {
	CallLane string
	MaxPages int
}

func fetchIndexChartCache(ctx context.Context, d *Deps, code, period, from, to string, now time.Time) (indexDisplayCache, string) {
	return fetchIndexChartCacheWithOptions(ctx, d, code, period, from, to, now, indexCacheOptions{})
}

func fetchIndexChartCacheWithOptions(ctx context.Context, d *Deps, code, period, from, to string, now time.Time, opts indexCacheOptions) (indexDisplayCache, string) {
	var out indexDisplayCache
	if ctx == nil {
		ctx = context.Background()
	}
	if d == nil || d.RustEngine == "" {
		return out, "core-engine unavailable"
	}
	start, err := chartDate(from, now)
	if err != nil {
		return out, "invalid index start date"
	}
	end, err := chartDate(to, now)
	if err != nil || start.After(end) {
		return out, "invalid index end date"
	}
	key := chartCacheKey{"kr", "J", code, period, true, "J"}
	source, zone := "KIS", kstZone
	if parts := strings.Split(code, "@"); len(parts) == 2 {
		key = chartCacheKey{"us", parts[0], code, period, true, "regular"}
		source = "LS"
		zone, err = time.LoadLocation("America/New_York")
		if err != nil {
			return out, "index timezone unavailable"
		}
	}
	asOf := now.UTC().Format(time.RFC3339)
	payload := map[string]any{
		"key": key, "from": start.Format("2006-01-02"), "to": end.Format("2006-01-02"),
		"as_of": asOf, "min_bars": 1,
	}
	if opts.CallLane != "" {
		payload["call_lane"] = opts.CallLane
	}
	if opts.MaxPages > 0 {
		payload["max_pages"] = opts.MaxPages
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(d.RustEngine, "/")+"/api/history-cache", bytes.NewReader(body))
	if err != nil {
		return out, "index cache request failed"
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClientFactory(30 * time.Second).Do(req)
	if err != nil {
		return out, "index cache query failed"
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return out, fmt.Sprintf("index cache HTTP %d", resp.StatusCode)
	}
	if json.NewDecoder(resp.Body).Decode(&out) != nil || out.Key != key || out.AsOf != asOf || out.Bars == nil || out.Health == "" {
		return indexDisplayCache{}, "invalid index cache response"
	}
	// Unattributed received months still produce displayable overseas index Y.
	if out.Source != source && !(key.Market == "us" && period == "Y" && out.Source == "legacy_unattributed") {
		return indexDisplayCache{}, "invalid index cache source"
	}
	firstPeriod, lastPeriod := chartPeriodDate(start, period), chartPeriodDate(end, period)
	for _, bars := range [][]chartCacheBar{out.Bars, out.DisplayBars} {
		previous := int64(0)
		for _, bar := range bars {
			c := bar.Candle
			at := time.Unix(c.Ts, 0).UTC()
			future := at.Format("20060102") > now.In(zone).Format("20060102")
			if strings.HasSuffix(period, "m") {
				at = at.In(zone)
				future = c.Ts > now.Unix()
			}
			finite := true
			for _, n := range []float64{c.Open, c.High, c.Low, c.Close, c.Volume} {
				finite = finite && !math.IsNaN(n) && !math.IsInf(n, 0)
			}
			periodDate := chartPeriodDate(at, period)
			if !finite || c.Ts <= previous || periodDate < firstPeriod || periodDate > lastPeriod || future ||
				c.Open <= 0 || c.High <= 0 || c.Low <= 0 || c.Close <= 0 || c.Volume < 0 ||
				(c.Volume > 0 && (c.High < c.Open || c.High < c.Close || c.Low > c.Open || c.Low > c.Close)) ||
				(bar.State != "Closed" && bar.State != "Forming") || (bar.State == "Closed" && bar.Settlement > now.Unix()) {
				return indexDisplayCache{}, "invalid index cache bar"
			}
			previous = c.Ts
		}
	}
	return out, ""
}
