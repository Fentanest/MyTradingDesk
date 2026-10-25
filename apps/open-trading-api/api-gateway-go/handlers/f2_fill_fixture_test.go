package handlers

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/redis/go-redis/v9"
)

// The feed process needs broker keys and opens broker websockets at startup.
// This leg uses its exact Redis envelope with the real gateway route and a
// loopback, DB 15 Redis. The feed publisher is exercised separately in its
// own package; neither leg can reach a broker endpoint.
func f2RedisURL(t *testing.T) string {
	t.Helper()
	raw := os.Getenv("REDIS_TEST_URL")
	if raw == "" {
		t.Skip("REDIS_TEST_URL required for F2 fixture")
	}
	opt, err := redis.ParseURL(raw)
	if err != nil {
		t.Fatal(err)
	}
	host, port, err := net.SplitHostPort(opt.Addr)
	if err != nil || opt.DB != 15 || (host != "localhost" && net.ParseIP(host) == nil) ||
		(host != "localhost" && !net.ParseIP(host).IsLoopback()) || (port != "6379" && port != "6416") {
		t.Fatalf("F2 fixture requires loopback Redis DB 15 at 6379 or 6416: %q", opt.Addr)
	}
	return raw
}

type f2SSE struct {
	response *http.Response
	reader   *bufio.Reader
}

func f2Connect(t *testing.T, client *http.Client, base, provider string, key []byte) *f2SSE {
	t.Helper()
	ts := fmt.Sprint(time.Now().Unix())
	path := fillStreamPath + "?provider=" + url.QueryEscape(provider)
	req, err := http.NewRequest(http.MethodGet, base+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(fillTimestampHeader, ts)
	req.Header.Set(fillSignatureHeader, FillStreamSign(key, "GET", fillStreamPath, "provider="+provider, ts))
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		t.Fatalf("SSE status=%d", resp.StatusCode)
	}
	return &f2SSE{resp, bufio.NewReader(resp.Body)}
}

func (s *f2SSE) next(t *testing.T) (string, map[string]any) {
	t.Helper()
	var event, data string
	for {
		line, err := s.reader.ReadString('\n')
		if err != nil {
			t.Fatalf("SSE read: %v", err)
		}
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "event: ") {
			event = strings.TrimPrefix(line, "event: ")
		}
		if strings.HasPrefix(line, "data: ") {
			data = strings.TrimPrefix(line, "data: ")
		}
		if line != "" || event == "" {
			continue
		}
		var doc map[string]any
		if err := json.Unmarshal([]byte(data), &doc); err != nil {
			t.Fatal(err)
		}
		return event, doc
	}
}

func TestF2FixtureGatewayRedisSSEReplayReconnect(t *testing.T) {
	raw := f2RedisURL(t)
	ctx := context.Background()
	opt, _ := redis.ParseURL(raw)
	rdb := redis.NewClient(opt)
	defer rdb.Close()
	if err := rdb.Ping(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	bus, err := marketdata.New(raw)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	secret := []byte(strings.Repeat("f2-fixture-key", 3))
	path := t.TempDir() + "/secret"
	if err := os.WriteFile(path, secret, 0600); err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	ctl := NewFillStreamControl(path)
	ctl.Heartbeat = 30 * time.Millisecond
	RegisterFillStreamInternal(app, &Deps{FillBus: bus, FillStream: ctl})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() { _ = app.Listener(listener) }()
	defer app.Shutdown()
	client := &http.Client{Timeout: testWaitLimit(t)}
	for _, provider := range []string{"ls", "kis"} {
		t.Run(provider, func(t *testing.T) {
			channel, recent, status := marketdata.FillKeyNames(provider)
			if err := rdb.Del(ctx, recent, status).Err(); err != nil {
				t.Fatal(err)
			}
			defer rdb.Del(ctx, recent, status)
			tr := "SC1"
			if provider == "kis" {
				tr = "H0STCNI0"
			}
			session := "f2-fixture-" + provider
			registrations := `["SC1","AS1"]`
			if provider == "kis" {
				registrations = `["H0STCNI0","H0GSCNI0"]`
			}
			if err := rdb.HSet(ctx, status, map[string]string{"session_state": "registered", "session_id": session,
				"registrations": registrations, "registered_at": "1", "last_notice_at": "0", "gap_since": "0"}).Err(); err != nil {
				t.Fatal(err)
			}
			if err := rdb.Expire(ctx, status, 20*time.Second).Err(); err != nil {
				t.Fatal(err)
			}
			makeNotice := func(seq int) string {
				body := map[string]any{"account": "SYNTHETIC_ACCOUNT_SENTINEL", "order": "fixture-order"}
				doc := map[string]any{"provider": provider, "tr_cd": tr, "seq": seq, "session_id": session,
					"recv_ts": int64(1700000000000), "body": body}
				encoded, err := json.Marshal(doc)
				if err != nil {
					t.Fatal(err)
				}
				return string(encoded)
			}
			for seq := 1; seq <= 2; seq++ {
				if err := rdb.RPush(ctx, recent, makeNotice(seq)).Err(); err != nil {
					t.Fatal(err)
				}
			}
			base := "http://" + listener.Addr().String()
			for connection := 1; connection <= 2; connection++ {
				sse := f2Connect(t, client, base, provider, secret)
				got := make([]int, 0, 3)
				replayCount := 2
				if connection == 2 {
					replayCount = 3
				}
				for len(got) < replayCount {
					event, doc := sse.next(t)
					if event != "notice" {
						t.Fatalf("expected replay notice before status, got %s", event)
					}
					got = append(got, int(doc["seq"].(float64)))
					if doc["session_id"] != session || doc["tr_cd"] != tr ||
						!reflect.DeepEqual(doc["body"], map[string]any{"account": "SYNTHETIC_ACCOUNT_SENTINEL", "order": "fixture-order"}) {
						t.Fatalf("notice metadata/body mismatch: seq=%v session=%v tr=%v", doc["seq"], doc["session_id"], doc["tr_cd"])
					}
				}
				event, doc := sse.next(t)
				if event != "status" || doc["session_state"] != "registered" || doc["registrations"] != registrations {
					t.Fatalf("feed status not forwarded: event=%s state=%v registrations=%v", event, doc["session_state"], doc["registrations"])
				}
				if connection == 1 {
					if err := rdb.Publish(ctx, channel, makeNotice(2)).Err(); err != nil {
						t.Fatal(err)
					}
					if err := rdb.RPush(ctx, recent, makeNotice(3)).Err(); err != nil {
						t.Fatal(err)
					}
					if err := rdb.Publish(ctx, channel, makeNotice(3)).Err(); err != nil {
						t.Fatal(err)
					}
					for {
						event, doc = sse.next(t)
						if event == "hb" {
							continue
						}
						if event != "notice" {
							t.Fatalf("unexpected event %s", event)
						}
						got = append(got, int(doc["seq"].(float64)))
						break
					}
				}
				if !reflect.DeepEqual(got, []int{1, 2, 3}) {
					t.Fatalf("connection=%d seq=%v", connection, got)
				}
				t.Logf("provider=%s connection=%d replay/live seq=%v session=%s body=equal", provider, connection, got, session)
				sse.response.Body.Close()
			}
		})
	}
}
