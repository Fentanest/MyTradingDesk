package handlers

import (
	"encoding/json"
	"github.com/gofiber/fiber/v2"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestN18AftermarketMinuteNeverOverlaysTheSelectedCacheAxis(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p3cCacheWire(t, w, r, []chartCacheBar{p3cBar(time.Now().Add(-time.Minute).Unix(), 7, "Forming")}, "healthy")
	}))
	defer server.Close()
	app := fiber.New()
	app.Get("/minute/:code", marketMinuteCandles(&Deps{RustEngine: server.URL}))
	for _, axis := range []string{"J", "NX", "UN"} {
		response, err := app.Test(httptest.NewRequest("GET", "/minute/005930?market="+axis+"&period=1m", nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		json.NewDecoder(response.Body).Decode(&out)
		response.Body.Close()
		if out["feed_overlay"] != false || out["venue"] != venueForMarket(axis) || len(out["candles"].([]any)) != 1 {
			t.Fatal(axis, out)
		}
	}
}
