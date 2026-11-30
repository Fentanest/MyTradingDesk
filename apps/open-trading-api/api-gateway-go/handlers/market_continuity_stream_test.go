package handlers

import (
	"bufio"
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/redis/go-redis/v9"
)

func TestMinuteBoundaryStreamIsOptInAndRemainsSeparateFromTicks(t *testing.T) {
	raw := os.Getenv("REDIS_TEST_URL")
	if raw == "" {
		t.Skip("isolated REDIS_TEST_URL required")
	}
	options, err := redis.ParseURL(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(options.Addr, "127.0.0.1:") {
		t.Fatal("isolated loopback Redis required")
	}
	bus, err := marketdata.New(raw)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	redisClient := redis.NewClient(options)
	defer redisClient.Close()
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	app.Get("/stream", marketRedisStream(&Deps{MarketData: bus}))
	base := webStreamServer(t, app)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	openStream := func(query string) (*http.Response, *bufio.Scanner) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/stream?codes=005930"+query, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			t.Fatal(resp.Status)
		}
		scan := bufio.NewScanner(resp.Body)
		for scan.Scan() {
			if scan.Text() == "event: axis" {
				return resp, scan
			}
		}
		resp.Body.Close()
		t.Fatalf("missing axis frame: %v", scan.Err())
		return nil, nil
	}
	legacy, old := openStream("")
	defer legacy.Body.Close()
	opted, current := openStream("&continuity=1")
	defer opted.Body.Close()
	for {
		counts, err := redisClient.PubSubNumSub(ctx, "md:tick:005930", "md:wts:minute-boundary").Result()
		if err != nil {
			t.Fatal(err)
		}
		if counts["md:tick:005930"] == 2 && counts["md:wts:minute-boundary"] == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := redisClient.Publish(ctx, "md:wts:minute-boundary", 180).Err(); err != nil {
		t.Fatal(err)
	}
	if err := redisClient.Publish(ctx, "md:tick:005930", `{"price":"100","recv_ts":"1"}`).Err(); err != nil {
		t.Fatal(err)
	}
	read := func(scan *bufio.Scanner, wantBoundary bool) {
		t.Helper()
		var tick, boundary bool
		for scan.Scan() {
			switch line := scan.Text(); {
			case line == "event: candle_boundary":
				if !wantBoundary || !scan.Scan() || scan.Text() != `data: {"minute_end_utc":180}` {
					t.Fatalf("unexpected minute frame: %q", scan.Text())
				}
				boundary = true
			case strings.HasPrefix(line, "data: ") && strings.Contains(line, `"code":"005930"`):
				tick = true
			}
			if tick && boundary == wantBoundary {
				return
			}
		}
		t.Fatalf("missing stream frame: tick=%v boundary=%v err=%v", tick, boundary, scan.Err())
	}
	read(old, false)
	read(current, true)
}
