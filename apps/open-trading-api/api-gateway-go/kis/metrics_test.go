package kis

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/valyala/fasthttp"
)

func TestMetricsCollectorRetainsRequestLabelsAfterFiberReuse(t *testing.T) {
	collector := newMetricsCollector()
	// Keep the maps beyond the small-map representation before buffer reuse.
	for i := 0; i < 9; i++ {
		collector.observeCall("fixture", "prod", "GET", "/uapi/domestic-stock/", fmt.Sprintf("seed-%d", i), 200, "0", time.Millisecond)
	}
	client := &Client{metrics: collector}
	app := fiber.New()
	app.Get("/internal/wts-stock-info/:tr", func(c *fiber.Ctx) error {
		// The stock-info bridge passes this borrowed parameter to kis.Client.
		trID := c.Params("tr")
		if trID == "UNOBSERVED00" {
			return nil
		}
		collector.observeCall("market_data", "prod", "GET", "/uapi/domestic-stock/", trID, 200, "0", time.Millisecond)
		collector.observeFailure("market_data", "prod", "GET", "/uapi/domestic-stock/", trID, "transport", time.Millisecond)
		return nil
	})
	handler := app.Handler()
	var ctx fasthttp.RequestCtx
	// Reuse one real request buffer, sequentially: no race or synthetic nil is
	// needed.
	const requests = 2
	for i := 0; i < requests; i++ {
		ctx.Request.SetRequestURI(fmt.Sprintf("/internal/wts-stock-info/FHKST%07d", i))
		handler(&ctx)
		if ctx.Response.StatusCode() != fiber.StatusOK {
			t.Fatalf("fixture request %d: HTTP %d", i, ctx.Response.StatusCode())
		}
	}
	// The next request need not make a KIS call (for example /metrics).
	// Parsing another URI reuses the path storage without recording its TR.
	ctx.Request.SetRequestURI("/internal/wts-stock-info/UNOBSERVED00")
	handler(&ctx)

	rendered := client.Metrics()
	for i := 0; i < requests; i++ {
		labels := fmt.Sprintf(`origin="market_data",mode="prod",method="GET",category="domestic_stock",tr_id="FHKST%07d"`, i)
		for _, expected := range []string{
			`open_trading_api_kis_requests_total{` + labels + `,status_code="200",rt_cd="0"} 1`,
			`open_trading_api_kis_failures_total{` + labels + `,status_code="transport",rt_cd="unknown",failure="transport"} 1`,
			`open_trading_api_kis_request_duration_seconds_count{` + labels + `} 2`,
			`open_trading_api_kis_request_duration_seconds_sum{` + labels + `} 0.002000`,
		} {
			if !strings.Contains(rendered, expected+"\n") {
				t.Fatalf("request buffer reuse lost metric %q\n%s", expected, rendered)
			}
		}
	}
}

func TestMetricsCollectorRendersPrometheusText(t *testing.T) {
	t.Parallel()

	collector := newMetricsCollector()
	collector.observeCall(
		"market_data",
		"prod",
		"GET",
		"/uapi/domestic-stock/v1/quotations/inquire-price",
		"FHKST01010100",
		200,
		"0",
		120*time.Millisecond,
	)
	collector.observeFailure(
		"execution",
		"vps",
		"POST",
		"/uapi/overseas-stock/v1/trading/order",
		"VTTS0308U",
		"transport",
		250*time.Millisecond,
	)

	rendered := collector.render()
	for _, expected := range []string{
		`open_trading_api_kis_requests_total{origin="market_data",mode="prod",method="GET",category="domestic_stock",tr_id="FHKST01010100",status_code="200",rt_cd="0"} 1`,
		`open_trading_api_kis_failures_total{origin="execution",mode="vps",method="POST",category="overseas_stock",tr_id="VTTS0308U",status_code="transport",rt_cd="unknown",failure="transport"} 1`,
		`open_trading_api_kis_request_duration_seconds_bucket{origin="market_data",mode="prod",method="GET",category="domestic_stock",tr_id="FHKST01010100",le="0.25"} 1`,
	} {
		if !strings.Contains(rendered, expected) {
			t.Fatalf("expected metrics output to contain %q\n%s", expected, rendered)
		}
	}
}

func TestExtractRTCDHandlesInvalidJSON(t *testing.T) {
	t.Parallel()

	if got := extractRTCD([]byte("not-json")); got != "" {
		t.Fatalf("expected empty rt_cd for invalid json, got %q", got)
	}
	if got := extractRTCD([]byte(`{"rt_cd":"1"}`)); got != "1" {
		t.Fatalf("expected rt_cd=1, got %q", got)
	}
}

func TestMetricsHistogramBucketsStayCumulativeAndBoundedByCount(t *testing.T) {
	collector := newMetricsCollector()
	for _, duration := range []time.Duration{30 * time.Millisecond, 120 * time.Millisecond, 6 * time.Second} {
		collector.observeCall("market_data", "prod", "GET", "/uapi/domestic-stock/v1/quotations/inquire-price",
			"FHKST01010100", 200, "0", duration)
	}
	rendered := collector.render()
	labels := `origin="market_data",mode="prod",method="GET",category="domestic_stock",tr_id="FHKST01010100"`
	for _, expected := range []struct {
		le    string
		count string
	}{
		{"0.05", "1"}, {"0.1", "1"}, {"0.25", "2"}, {"0.5", "2"},
		{"1", "2"}, {"2", "2"}, {"5", "2"}, {"10", "3"}, {"+Inf", "3"},
	} {
		line := fmt.Sprintf("open_trading_api_kis_request_duration_seconds_bucket{%s,le=%q} %s", labels, expected.le, expected.count)
		if !strings.Contains(rendered, line+"\n") {
			t.Fatalf("histogram bucket %s = want %s\n%s", expected.le, expected.count, rendered)
		}
	}
	if !strings.Contains(rendered, fmt.Sprintf("open_trading_api_kis_request_duration_seconds_count{%s} 3", labels)) {
		t.Fatalf("histogram count missing\n%s", rendered)
	}
}

func TestInferCategoryClassifiesOverseasPriceAsOverseasStock(t *testing.T) {
	t.Parallel()
	collector := newMetricsCollector()
	collector.observeCall(
		"manual",
		"prod",
		"GET",
		"/uapi/overseas-price/v1/quotations/search-info",
		"CTPF1702R",
		200,
		"0",
		80*time.Millisecond,
	)
	rendered := collector.render()
	want := `open_trading_api_kis_requests_total{origin="manual",mode="prod",method="GET",category="overseas_stock",tr_id="CTPF1702R",status_code="200",rt_cd="0"} 1`
	if !strings.Contains(rendered, want) {
		t.Fatalf("expected %q in metrics:\n%s", want, rendered)
	}
	if strings.Contains(rendered, `category="unknown"`) {
		t.Fatalf("CTPF1702R must not be labeled category=unknown:\n%s", rendered)
	}
}

func TestInferCategoryClassifiesELWTuplesAsELW(t *testing.T) {
	t.Parallel()
	collector := newMetricsCollector()
	for _, call := range []struct{ path, trID string }{
		{"/uapi/domestic-stock/v1/quotations/inquire-elw-price", "FHKEW15010000"},
		{"/uapi/elw/v1/quotations/lp-trade-trend", "FHPEW03760000"},
		{"/uapi/elw/v1/quotations/sensitivity-trend-daily", "FHPEW02830200"},
	} {
		collector.observeCall("market_data", "prod", "GET", call.path, call.trID, 200, "0", 10*time.Millisecond)
	}
	rendered := collector.render()
	for _, trID := range []string{"FHKEW15010000", "FHPEW03760000", "FHPEW02830200"} {
		want := `open_trading_api_kis_requests_total{origin="market_data",mode="prod",method="GET",category="elw",tr_id="` + trID + `",status_code="200",rt_cd="0"} 1`
		if !strings.Contains(rendered, want) {
			t.Fatalf("expected %q in metrics:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, `category="unknown"`) || strings.Contains(rendered, `category="domestic_stock"`) {
		t.Fatalf("ELW TRs must be category=elw only:\n%s", rendered)
	}
}
