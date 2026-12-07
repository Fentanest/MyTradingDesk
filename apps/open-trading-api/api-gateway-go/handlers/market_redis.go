package handlers

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

// RegisterMarketRedis wires /api/markets/realtime/* served from the LS realtime
// Redis bus (ls-market-feed producer). This is the automatic realtime market-data
// boundary. When MarketData is nil (no REDIS_URL), routes report unavailable.
func RegisterMarketRedis(g fiber.Router, d *Deps) {
	capture := newCandleRequestCaptureFromEnv()
	g.Get("/prices", marketRedisPrices(d))
	g.Get("/recent-trades", marketRecentTrades(d))
	g.Get("/candles", capture.wrap("get", marketRedisCandles(d)))
	g.Post("/candles/batch", capture.wrap("batch", marketRedisCandleBatch(d)))
	// 분봉 상세차트: 과거=DB 캔들스토어 + 오늘=LS 피드 병합(KIS 미사용).
	g.Get("/minute-candles/:code", controlledMinute(d, marketMinuteCandles(d)))
	g.Post("/minute-candles/cancel", cancelMinute(d))
	// 일/주/월/년봉 상세차트: 과거=DB 캔들스토어 + 오늘=LS t8451 미확정 봉.
	// 무캐시 — /quote/daily의 6시간 캐시에 오늘 봉을 실으면 값이 얼어붙는다.
	g.Get("/daily-candles/:code", marketDailyLiveCandles(d))
	g.Get("/after-display/protocol", marketAfterDisplayProtocol())
	g.Get("/stream", marketRedisStream(d))
	g.Get("/index-stream", marketRedisIndexStream(d))
	g.Get("/orderbook", marketRedisOrderbook(d))
	g.Get("/orderbook-stream", marketRedisOrderbookStream(d))
	g.Get("/auction-indication", marketAuctionIndication(d))
	g.Get("/session", marketRedisSession(d))
	g.Get("/order-session", func(c *fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		return c.JSON(d.OrderAuthority.Session(c.Query("market", "kr"), d.OrderAuthority.now()))
	})
	g.Get("/status", marketRedisStatus(d))
	// F1 A1: 실시간 키 현황·종목 키 이동·지금 반영(market_realtime_keys.go).
	g.Get("/keys", marketRealtimeKeys(d))
	g.Post("/assignments", marketRealtimeAssign(d))
	g.Post("/reconnect", marketRealtimeReconnect(d))
	g.Get("/vi", marketRedisVI(d))
	g.Get("/market-status", marketRedisMarketStatus(d))
}

// marketRedisCandles serves the realtime 1m bars the feed rolls from live ticks
// (md:candle:{code}:1m). Consumers (core-engine eval/preview) merge these "today"
// bars with the persistent candle store and aggregate to higher timeframes.
func marketRedisCandles(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if d.MarketData == nil {
			return redisUnavailable(c)
		}
		codes := parseRealtimeRequestCodes(c)
		if len(codes) == 0 {
			return errJSON(c, fiber.StatusBadRequest, "codes query required")
		}
		route, err := realtimeRequestRoute(c, d, codes)
		bars := map[string][]marketdata.MinuteBar{}
		if err == nil && route.servesTrades() {
			if route.v2 {
				var values map[marketdata.RealtimeCoordinate][]marketdata.MinuteBar
				values, err = d.MarketData.BatchCandlesByCoordinate(c.Context(), route.coords)
				bars = requestSymbols(values)
			} else {
				bars, err = d.MarketData.BatchCandles(c.Context(), codes)
			}
		}
		if err != nil {
			return marketLookupFailure(c, fiber.StatusBadGateway, "redis market-data error: "+err.Error())
		}
		if route.session != "" {
			for code, series := range bars {
				filtered := series[:0]
				for _, bar := range series {
					if route.acceptsSession(bar.Session) {
						filtered = append(filtered, bar)
					}
				}
				bars[code] = filtered
			}
		}
		return c.JSON(fiber.Map{
			"source": "ls-redis", "candles": bars, "bus_venue": route.busVenue,
			"requested_venue": route.venue, "serving": route.servesTrades(),
		})
	}
}

// sseHeartbeatInterval 은 모든 SSE 스트림이 `event: hb` 를 내보내는 주기다.
//
// 소비자의 "파이프가 살아 있나" 임계치는 이 값에서 유도된다(프런트
// `ORDERBOOK_PIPE_FRESHNESS_MS` = 이 주기 × 2 + 여유). **여기를 바꾸면 그쪽도
// 같이 바꿔야 한다** — 임계치가 주기보다 짧아지면 정상 스트림이 끊긴 것으로
// 보인다.
//
// 5초인 이유: 검출 지연이 주기의 두 배 남짓이라 15초면 진짜 끊김을 25초 뒤에야
// 안다. 비용은 접속당 초당 12바이트 수준이라 5초로 줄이는 쪽이 명백히 낫다.
const sseHeartbeatInterval = 5 * time.Second

const webStreamSessionKey = "wts.web-stream-session"

// Only server-validated handles reach this local. Copy it before Fiber releases
// the request; neither a stream nor its goroutines may retain the Fiber Ctx.
// A nil handle is an internal connection with its existing authentication.
type webStreamSession struct {
	session *WebSession
	store   *WebSessions
}

// validLocked also guards attachment against an eviction between HTTP admission
// and stream startup. Revoked handles can never renew or rejoin the store.
func (s *webStreamSession) validLocked() bool {
	select {
	case <-s.session.Done:
		return false
	default:
		now := s.store.now()
		return s.session.createdAt.Add(webSessionAbsoluteTTL).After(now) &&
			(s.session.streams > 0 || s.session.expiry().After(now))
	}
}

func (s *webStreamSession) valid() bool {
	if s == nil {
		return true
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	return s.validLocked()
}

// Open streams are continuous authenticated use. The store observes this at
// pruning/status/admission, and records the final use when the stream closes.
// Done wakes blocked transports on logout, LRU eviction or absolute expiry. stop joins the
// watcher before Fiber can recycle the connection wrapper.
func (s *webStreamSession) start(closeTransport func()) (context.Context, func()) {
	ctx, cancel := context.WithCancel(context.Background())
	if s == nil {
		return ctx, cancel
	}
	s.store.mu.Lock()
	attached := s.validLocked()
	if attached {
		s.session.streams++
		s.store.touch(s.session, s.store.now())
	} else {
		cancel()
	}
	remaining := s.session.createdAt.Add(webSessionAbsoluteTTL).Sub(s.store.now())
	s.store.mu.Unlock()
	finished, exited := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(exited)
		timer := time.NewTimer(remaining)
		defer timer.Stop()
		select {
		case <-finished:
			return
		case <-s.session.Done:
		case <-ctx.Done():
		case <-timer.C:
			s.store.mu.Lock()
			s.store.prune(s.store.now()) // closes Done, including silent WS/SSE
			s.store.mu.Unlock()
		}
		cancel()
		closeTransport()
	}()
	return ctx, func() {
		close(finished)
		cancel()
		<-exited
		if attached {
			s.store.mu.Lock()
			if s.validLocked() {
				s.store.touch(s.session, s.store.now())
			}
			s.session.streams--
			s.store.mu.Unlock()
		}
	}
}

// sseStream is the per-connection writer state serveSSE hands to its run
// callback: Emit/Ping serialize all frame writes on the body-stream goroutine
// and report `false` once the client disconnected (a write or Flush failed).
type sseStream struct {
	w       *bufio.Writer
	session *webStreamSession
	// Heartbeat fires every sseHeartbeatInterval; run loops select on it and
	// call Ping.
	Heartbeat <-chan time.Time
}

// Emit writes one SSE frame. event == "" writes a bare `data:` frame (the tick
// stream contract); otherwise a named `event:` + `data:` frame. Payloads that
// fail to marshal are skipped (returns true, keep looping). Returns false when
// the client disconnected.
func (s *sseStream) Emit(event string, payload any) bool {
	if !s.session.valid() {
		return false
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return true
	}
	if !s.session.valid() {
		return false
	}
	if event == "" {
		if _, err := fmt.Fprintf(s.w, "data: %s\n\n", data); err != nil {
			return false
		}
	} else if _, err := fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", event, data); err != nil {
		return false
	}
	return s.w.Flush() == nil
}

// Ping writes the heartbeat frame; false on disconnect.
//
// # 왜 주석(`: ping`)이 아니라 명명 이벤트인가
//
// SSE 주석 줄은 명세상 `EventSource` 가 **아무 이벤트도 발생시키지 않는다.**
// 종전 `: ping` 은 선 위로 흐르기는 했지만 브라우저에서 관측할 방법이 없었고,
// 그래서 프런트는 "붙어 있나"를 **데이터 도착 간격**으로 추측할 수밖에 없었다.
// 마감 후 조용한 종목은 호가가 8~9초씩 안 움직여 배지가 `REST 폴백` 으로
// 깜빡였다 — 2026-08-19 16:22 KST 079550 실측에서 공백 9초·8초가 났고, 같은
// 시각 `md:feed:status` 는 `connected_shards=23/23 · reconnects=0` 이었다.
// **WS 는 완벽히 붙어 있었고 배지만 거짓이었다.**
//
// 명명 이벤트로 바꾸면 소비자가 **파이프 생존**과 **데이터 신선도**를 갈라
// 판정할 수 있다. `onopen` 과 달리 이것은 응답 헤더가 아니라 **본문**이라,
// 프록시가 본문을 버퍼링하면 도착하지 않는다 — 도착했다는 사실 자체가 끝까지
// 흐른다는 증거다. `stream.ts` 가 onopen 을 기각한 사유를 정면으로 통과한다.
//
// nginx `proxy_read_timeout` 갱신에는 영향이 없다. 그건 **바이트가 흐르면**
// 되는 것이지 주석이어야 하는 게 아니다.
//
// `t` 는 epoch 밀리초(절대 시각)다 — 달력값을 뽑지 않으므로 존과 무관하다.
func (s *sseStream) Ping() bool {
	if !s.session.valid() {
		return false
	}
	if _, err := fmt.Fprintf(s.w, "event: hb\ndata: {\"t\":%d}\n\n", time.Now().UnixMilli()); err != nil {
		return false
	}
	return s.w.Flush() == nil
}

// serveSSE wires the SSE scaffolding shared by the realtime stream handlers:
// headers, the body-stream writer with a fresh cancellable lifecycle context
// (the request ctx is not safe once the handler returned; teardown happens when
// a Flush fails on client disconnect), the `: connected` preamble, and the
// heartbeat ticker. run owns the subscription(s) and the select loop, emitting
// frames via s.Emit / s.Ping.
//
// 주기는 Deps.SSEHeartbeat 이며 0 이면 운영 기본값(sseHeartbeatInterval)이다.
// 운영 경로는 주입값을 두지 않으므로 종전과 같은 5s 다.
func (d *Deps) serveSSE(c *fiber.Ctx, run func(ctx context.Context, s *sseStream)) error {
	return serveSSEWithHeartbeat(c, d.SSEHeartbeat, run)
}

// serveSSEWithHeartbeat 는 serveSSE 와 같되 하트비트 주기를 호출자가 정한다.
// 제품 경로는 전부 sseHeartbeatInterval 을 쓰고, 내부 체결통보 스트림의
// 테스트만 짧은 주기를 주입한다(fill_stream.go). 0 이하이면 기본 주기다.
func serveSSEWithHeartbeat(c *fiber.Ctx, interval time.Duration, run func(ctx context.Context, s *sseStream)) error {
	if interval <= 0 {
		interval = sseHeartbeatInterval
	}
	c.Set("Content-Type", "text/event-stream")
	// no-transform: Next.js 프록시의 gzip 압축(=버퍼링)을 막는다 — X-Accel-Buffering은
	// nginx 전용이라 Next compression에는 안 먹고, no-transform은 honor된다.
	c.Set("Cache-Control", "no-store, no-transform")
	c.Set("Connection", "keep-alive")
	c.Set("X-Accel-Buffering", "no") // disable proxy buffering (nginx)
	session, _ := c.Locals(webStreamSessionKey).(*webStreamSession)
	conn := c.Context().Conn()
	c.Context().SetBodyStreamWriter(func(w *bufio.Writer) {
		ctx, stop := session.start(func() { _ = conn.Close() })
		defer stop()
		heartbeat := time.NewTicker(interval)
		defer heartbeat.Stop()
		if !session.valid() {
			return
		}
		if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil {
			return
		}
		if w.Flush() != nil {
			return
		}
		run(ctx, &sseStream{w: w, Heartbeat: heartbeat.C, session: session})
	})
	return nil
}

// marketRedisStream is the push path: instead of polling /prices, a client opens an
// SSE connection and receives each tick the instant the feed publishes it to
// md:tick:{code}. Cuts the ~750ms poll staleness to ~0. One Redis pub/sub
// subscription per connection. KRX may carry an additional dated window check.
func marketRedisStream(d *Deps) fiber.Handler {
	return marketRedisDataStream(d, false)
}

// Cache the trade date's calendar window between heartbeats. An absent
// calendar or unverified clock leaves the publisher's source fields intact.
type krxQuoteSession struct {
	date   string
	window lastKnownSessionWindow
}

func (s *krxQuoteSession) regularWindow(d *Deps, q marketdata.Quote) *bool {
	if q.FeedMode != "krx" || q.TZ != "Asia/Seoul" || strings.HasPrefix(q.Market, "us") {
		return nil
	}
	date := formatLastKnownDate(q.Date)
	if q.BusinessDate != "" && formatLastKnownDate(q.BusinessDate) != date {
		return nil
	}
	clock := strings.ReplaceAll(strings.TrimSpace(q.TradeTime), ":", "")
	if date == "" || len(clock) < 6 {
		return nil
	}
	at, err := time.ParseInLocation("2006-01-02 150405", date+" "+clock[:6], kstZone)
	if err != nil {
		return nil
	}
	if s.date != date {
		s.date, s.window = date, lastKnownSessionWindow{}
		bounds, _ := lastKnownSessionWindows(d, "kr", date)
		for _, window := range bounds {
			if window.axis == "krx" {
				s.window = window
				break
			}
		}
	}
	if s.window.end.IsZero() {
		return nil
	}
	regular := !at.Before(s.window.start) && !at.After(s.window.end)
	if q.MarketClsCode != "" {
		switch q.MarketClsCode {
		case "2", "5":
			if !regular {
				return nil
			}
		case "1", "3":
			if regular {
				return nil
			}
		default:
			return nil
		}
	}
	return &regular
}

func marketRedisOrderbookStream(d *Deps) fiber.Handler {
	return marketRedisDataStream(d, true)
}

func marketRedisDataStream(d *Deps, orderbook bool) fiber.Handler {
	return func(c *fiber.Ctx) error {
		md := d.MarketData
		if md == nil {
			return redisUnavailable(c)
		}
		codes := parseRealtimeRequestCodes(c)
		if len(codes) == 0 {
			return errJSON(c, fiber.StatusBadRequest, "codes query required")
		}
		route, err := realtimeRequestRoute(c, d, codes)
		if err != nil {
			return marketLookupFailure(c, fiber.StatusBadGateway, "redis market-data error: "+err.Error())
		}
		if route.market == "us" && !validRealtimeUSSession(route.session) {
			return errJSON(c, fiber.StatusBadRequest, "valid session query required")
		}
		// These values outlive Fiber's request buffer.
		route.venue, route.market, route.session = strings.Clone(route.venue), strings.Clone(route.market), strings.Clone(route.session)
		continuity := c.Query("continuity") == "1"
		internal := internalRealtimeCaller(c, continuity)
		lease := deskStreamLease(c, route, orderbook, internal)
		return d.serveSSE(c, func(ctx context.Context, s *sseStream) {
			var quotes <-chan marketdata.Quote
			var subscribeErr error
			if route.servesTrades() {
				var stop func()
				if route.v2 {
					quotes, stop, subscribeErr = md.TickStreamByCoordinates(ctx, route.coords)
				} else {
					quotes, stop, subscribeErr = md.SubscribeLegacyTicks(ctx, codes)
				}
				defer stop()
				if subscribeErr != nil {
					log.Printf("realtime stream subscribe failed: %v", subscribeErr)
					return
				}
			}
			var books <-chan marketdata.Orderbook
			if orderbook {
				var stop func()
				if route.v2 {
					books, stop, subscribeErr = md.OrderbookStreamByCoordinates(ctx, route.coords)
				} else {
					books, stop, subscribeErr = md.SubscribeLegacyOrderbooks(ctx, codes)
				}
				defer stop()
				if subscribeErr != nil {
					log.Printf("realtime stream subscribe failed: %v", subscribeErr)
					return
				}
			}
			var boundaries <-chan int64
			if continuity {
				var stop func()
				boundaries, stop = md.MinuteBoundaryStream(ctx)
				defer stop()
			}
			if lease != nil {
				lease.update(d, time.Now(), false)
				defer func() { lease.update(d, time.Now(), true) }()
			}
			channel := "trade"
			if orderbook {
				channel = "orderbook"
			}
			tickEvent := ""
			meta := fiber.Map{"bus_venue": route.busVenue, "requested_venue": route.venue, "serving": route.servesTrades()}
			if route.v2 {
				meta["default_venue"] = route.busVenue
				meta["bus_venue"] = route.venue
			}
			if orderbook {
				tickEvent = "tick"
				meta["tick_serving"], meta["capabilities"] = route.servesTrades(), auctionCapabilities()
			}
			states := make(map[string]realtimeState, len(codes))
			// Capture the initial HASH after all subscriptions are acknowledged.
			// A snapshot is never a replay cursor for the queued trade messages.
			initialQuotes, err := route.quotes(ctx, md)
			if err != nil {
				return
			}
			initialBooks := map[string]marketdata.Orderbook{}
			if orderbook {
				initialBooks, err = route.books(ctx, md)
				if err != nil {
					return
				}
			}
			readStates := func() {
				now := lastKnownNow(d)
				for _, code := range codes {
					if orderbook {
						book := route.streamBook(initialBooks[code])
						initialBooks[code] = book
						states[code] = route.state(d, code, channel, book.Present, book.FromTradingDay(now), now)
					} else {
						quote := initialQuotes[code]
						states[code] = route.state(d, code, channel, quote.Present, quote.FromTradingDay(now), now)
					}
				}
			}
			readStates()
			addRealtimeStates(meta, codes, states)
			if !s.Emit("axis", meta) {
				return
			}
			for _, code := range codes {
				if internal || (!initialQuotes[code].Present && !initialBooks[code].Present) {
					continue
				}
				state := states[code]
				snapshot := fiber.Map{"code": code, "subscription_state": state.Subscription, "data_state": state.Data}
				if quote := initialQuotes[code]; quote.Present {
					snapshot["quote"] = quote
				}
				if book := initialBooks[code]; book.Present {
					snapshot["orderbook"] = book
				}
				if !s.Emit("snapshot", snapshot) {
					return
				}
			}

			var auctionChanges <-chan struct{}
			var auctionTick <-chan time.Time
			var resetAuctionTimer func(time.Duration)
			emitter := auctionEmitter{}
			emitAuctions := func() bool { return emitter.emit(s, readAuctions(ctx, d, codes, route.venue, lastKnownNow(d))) }
			auctions := orderbook && !internal && route.market != "us" && auctionEnabled()
			if auctions {
				noteDeskAuctionDemand(d, codes, route.venue, lastKnownNow(d))
				var stopChanges, stopTimer func()
				auctionChanges, stopChanges = md.AuctionChanges(ctx, route.venue, codes)
				defer stopChanges()
				if !emitAuctions() {
					return
				}
				session, _ := md.Session(ctx)
				auctionTick, resetAuctionTimer, stopTimer = newAuctionWakeTimer(auctionWakeDelay(session, route.venue, lastKnownNow(d)))
				defer stopTimer()
			}
			var seq uint64
			var krxSession krxQuoteSession
			for {
				select {
				case <-ctx.Done():
					return
				case q, ok := <-quotes:
					if !ok {
						return
					}
					if !q.Present || !route.acceptsQuote(q) {
						continue
					}
					seq++
					state := realtimeState{Subscription: "subscribed_live", Data: "live"}
					if !orderbook {
						initialQuotes[q.Code] = q
					}
					var regular *bool
					if route.venue == "krx" && (!route.v2 || q.Source != "kis" || q.BusinessDate != "" && q.MarketClsCode != "") {
						regular = krxSession.regularWindow(d, q)
					}
					if !s.Emit(tickEvent, struct {
						marketdata.Quote
						realtimeState
						Seq           uint64 `json:"seq"`
						RegularWindow *bool  `json:"krx_regular_window,omitempty"`
					}{q, state, seq, regular}) {
						return
					}
				case book, ok := <-books:
					if !ok {
						return
					}
					book = route.streamBook(book)
					if !book.Present {
						continue
					}
					state := realtimeState{Subscription: "subscribed_live", Data: "live"}
					initialBooks[book.Code] = book
					if !s.Emit("orderbook", struct {
						marketdata.Orderbook
						realtimeState
					}{book, state}) {
						return
					}
				case end, ok := <-boundaries:
					if !ok || !s.Emit("candle_boundary", fiber.Map{"minute_end_utc": end}) {
						return
					}
				case _, ok := <-auctionChanges:
					if !ok {
						auctionChanges = nil
					}
					if !emitAuctions() {
						return
					}
				case <-auctionTick:
					if !emitAuctions() {
						return
					}
					session, _ := md.Session(ctx)
					resetAuctionTimer(auctionWakeDelay(session, route.venue, lastKnownNow(d)))
				case <-s.Heartbeat:
					krxSession = krxQuoteSession{}
					status, incarnation, err := md.RealtimeBusStatus(ctx)
					busVenue := normalizeFeedModeToVenue(status["feed_mode"])
					if busVenue == "" {
						busVenue = feedAxisFallback
					}
					if err != nil || marketdata.BusContractV2Active(status, incarnation) != route.v2 ||
						(route.v2 && incarnation != route.incarnation) || busVenue != route.busVenue {
						return // EventSource reconnects using the current bus contract.
					}
					route.setStatus(status)
					if lease != nil {
						lease.update(d, time.Now(), false)
					}
					if auctions {
						noteDeskAuctionDemand(d, codes, route.venue, lastKnownNow(d))
					}
					readStates()
					addRealtimeStates(meta, codes, states)
					if (!internal && !s.Emit("subscription", meta)) || !s.Ping() {
						return
					}
				}
			}
		})
	}
}

func (r realtimeRead) streamBook(book marketdata.Orderbook) marketdata.Orderbook {
	if !r.acceptsSession(book.SessionCode) ||
		(r.market == "us" && !strings.HasPrefix(book.Market, "us")) ||
		(r.market == "kr" && strings.HasPrefix(book.Market, "us")) {
		return marketdata.Orderbook{Code: book.Code}
	}
	if !r.v2 && (r.market == "kr" || (r.market == "" && book.Axis != "" && !strings.HasPrefix(book.Market, "us"))) {
		return orderbookForVenue(book, book.Code, r.venue)
	}
	return book
}

func validRealtimeUSSession(session string) bool {
	switch session {
	case "regular", "premarket", "after", "daytime":
		return true
	}
	return false
}

func redisUnavailable(c *fiber.Ctx) error {
	return marketLookupFailure(c, fiber.StatusServiceUnavailable, "realtime market-data bus is not configured (REDIS_URL unset)")
}

// marketRedisPrices — `?market=J|NX|UN` 이 오면 **그 축을 버스가 실제로 싣고 있을
// 때만** 스냅샷을 준다. 체결(US3/S3_/NS3)은 축 분해가 없는 단일 계열이라, 축이
// 어긋나면 통합값에 J 라벨만 붙는 꼴이 된다(CLAUDE.md 12). 그럴 땐 `present:false`
// 로 정직하게 비우고 `bus_venue` 로 사유를 알린다 — 다른 원천으로 자동 폴백하지 않는다.
func marketRedisPrices(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		includeStale := strings.ToLower(strings.TrimSpace(c.Query("include_stale")))
		if includeStale != "" && includeStale != "true" && includeStale != "false" {
			return errJSON(c, fiber.StatusBadRequest, "include_stale must be true or false")
		}
		if includeStale == "true" {
			return marketRedisLastKnownPrices(c, d)
		}
		if d.MarketData == nil {
			return redisUnavailable(c)
		}
		codes := parseRealtimeRequestCodes(c)
		if len(codes) == 0 {
			return errJSON(c, fiber.StatusBadRequest, "codes query required")
		}
		route, err := realtimeRequestRoute(c, d, codes)
		if err != nil {
			return marketLookupFailure(c, fiber.StatusBadGateway, "redis market-data error: "+err.Error())
		}
		if route.market == "us" && !validRealtimeUSSession(route.session) {
			return errJSON(c, fiber.StatusBadRequest, "valid session query required")
		}
		quotes, err := route.quotes(c.Context(), d.MarketData)
		if err != nil {
			return marketLookupFailure(c, fiber.StatusBadGateway, "redis market-data error: "+err.Error())
		}
		// preserve request order
		//
		// 전일 스냅샷은 `present:false` 로 내린다. md:last TTL 이 26h 라 개장 전에는
		// 전일 값이 그대로 살아 있는데, 이 엔드포인트는 KIS 폴백이 없어 그대로
		// 내보내면 데스크가 어제 종가를 오늘 실시간으로 그린다. 종전 TTL(1h)에서
		// 자연 만료로 없던 것과 같은 상태를 명시적으로 만든다.
		now := lastKnownNow(d)
		out := make([]marketdata.Quote, 0, len(codes))
		states := make(map[string]realtimeState, len(codes))
		for _, code := range codes {
			quote := quotes[code]
			live := quote.FromTradingDay(now)
			states[code] = route.state(d, code, "trade", quote.Present, live, now)
			if !live {
				quote = marketdata.Quote{Code: code}
			}
			out = append(out, quote)
		}
		result := fiber.Map{"source": "ls-redis", "quotes": out, "bus_venue": route.busVenue, "requested_venue": route.venue}
		if !route.servesTrades() {
			result["status"] = "unavailable"
		}
		addRealtimeStates(result, codes, states)
		return c.JSON(result)
	}
}

// marketRedisOrderbook — `?market=` 축의 잔량만 돌려준다. 통합(UH1) 프레임은 한 장에
// krx_/nxt_/unt_ 세 계열을 실어 오므로 세 탭이 추가 구독 없이 각자 축을 받는다.
// 그 축이 없으면 다른 축으로 채우지 않고 `present:false` + `axes` 로 비운다.
func marketRedisOrderbook(d *Deps) fiber.Handler {
	closedBooks := &closedBookLookups{}
	return func(c *fiber.Ctx) error {
		includeStale := strings.ToLower(strings.TrimSpace(c.Query("include_stale")))
		if includeStale != "" && includeStale != "true" && includeStale != "false" {
			return errJSON(c, fiber.StatusBadRequest, "include_stale must be true or false")
		}
		if includeStale == "true" {
			return marketRedisLastKnownOrderbooks(c, d, closedBooks)
		}
		if d.MarketData == nil {
			return redisUnavailable(c)
		}
		codes := parseRealtimeRequestCodes(c)
		if len(codes) == 0 {
			return errJSON(c, fiber.StatusBadRequest, "codes query required")
		}
		route, err := realtimeRequestRoute(c, d, codes)
		if err != nil {
			return marketLookupFailure(c, fiber.StatusBadGateway, "redis market-data error: "+err.Error())
		}
		if route.market == "us" && !validRealtimeUSSession(route.session) {
			return errJSON(c, fiber.StatusBadRequest, "valid session query required")
		}
		if c.Query("tab_id") != "" && !internalRealtimeCaller(c, false) {
			noteDeskOrderbookDemand(d, codes)
		}
		books, err := route.books(c.Context(), d.MarketData)
		if err != nil {
			return marketLookupFailure(c, fiber.StatusBadGateway, "redis market-data error: "+err.Error())
		}
		now := lastKnownNow(d)
		out := make([]marketdata.Orderbook, 0, len(codes))
		states := make(map[string]realtimeState, len(codes))
		for _, code := range codes {
			book := route.streamBook(books[code])
			live := book.FromTradingDay(now)
			states[code] = route.state(d, code, "orderbook", book.Present, live, now)
			if !live {
				book = marketdata.Orderbook{Code: code}
			}
			out = append(out, book)
		}
		result := fiber.Map{"source": "ls-redis", "orderbooks": out}
		addRealtimeStates(result, codes, states)
		return c.JSON(result)
	}
}

// orderbookForVenue: 축 뷰를 꺼내되, 없으면 **지어내지 않고** 빈 스냅샷을 준다.
func orderbookForVenue(book marketdata.Orderbook, code, venue string) marketdata.Orderbook {
	if !book.Present {
		return book
	}
	if view, ok := book.AxisView(venue); ok {
		return view
	}
	return marketdata.Orderbook{Code: code, Present: false, Axis: venue, Axes: book.Axes}
}

func marketRedisSession(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if d.MarketData == nil {
			return redisUnavailable(c)
		}
		state, err := d.MarketData.Session(c.Context())
		if err != nil {
			return marketLookupFailure(c, fiber.StatusBadGateway, "redis session error: "+err.Error())
		}
		return c.JSON(state)
	}
}

func marketRedisStatus(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if d.MarketData == nil {
			return statusWithObservations(c, d, fiber.Map{"configured": false})
		}
		status, err := d.MarketData.FeedStatus(c.Context())
		if err != nil {
			return statusWithObservations(c, d, fiber.Map{
				"configured": true,
				"reachable":  false,
				"error":      err.Error(),
			})
		}
		reachable := realtimeFeedReachable(status)
		return statusWithObservations(c, d, fiber.Map{
			"configured":   true,
			"reachable":    reachable,
			"entry_safety": marketdata.ParseEntrySafety(status),
			"status":       status,
			"slo": fiber.Map{
				"measurement_window":    "feed status publish interval",
				"read_gap_max_us":       status["read_gap_max_us"],
				"publish_errors":        status["publish_errs"],
				"reconnects":            status["reconnects"],
				"startup_state":         status["startup_state"],
				"token_last_success_at": status["last_success_at"],
			},
		})
	}
}

// A status hash can exist while shards are still reconnecting. Entry-safety
// consumers must not treat that as a live feed merely because Redis answered.
func realtimeFeedReachable(status map[string]string) bool {
	shards, shardsErr := strconv.Atoi(strings.TrimSpace(status["shards"]))
	connected, connectedErr := strconv.Atoi(strings.TrimSpace(status["connected_shards"]))
	return len(status) > 0 && shardsErr == nil && connectedErr == nil && shards > 0 && connected == shards
}

// marketRedisVI serves every currently-active VI of today on every axis, written
// by the feed's KIS H0ST/NX/UNVIC0 gate (the only md:vi writer, U21), with the
// per-axis entry_safety that says whether an empty list is a fact.
func marketRedisVI(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if d.MarketData == nil {
			return redisUnavailable(c)
		}
		targets := watchBotVITargets(c)
		status, err := d.MarketData.FeedStatus(c.Context())
		safety := marketdata.ParseEntrySafety(status)
		results, eventFields := d.verifyInitialVI(c.UserContext(), status, safety, targets)
		if len(results) != 0 {
			// An ACK may have changed while the snapshot was in flight.
			status, err = d.MarketData.FeedStatus(c.Context())
			safety = marketdata.ParseEntrySafety(status)
		}
		if err != nil {
			log.Printf("market safety lookup failed path=%s reason=%q", c.Path(), err.Error())
			safety = marketdata.EntrySafety{}
		}
		var active []marketdata.VI
		var events map[string]int64
		var activeErr error
		if len(eventFields) == 0 {
			active, activeErr = d.MarketData.ActiveVIs(c.Context())
		} else {
			active, events, activeErr = d.MarketData.ActiveVIsWithEvents(c.Context(), eventFields)
		}
		if activeErr != nil {
			return marketLookupFailure(c, fiber.StatusBadGateway, "redis vi error: "+activeErr.Error())
		}
		active = applyInitialVI(status, &safety, targets, results, active, events)
		return c.JSON(fiber.Map{"source": "redis", "active": active, "entry_safety": safety, "entry_safety_query_failed": err != nil})
	}
}

// marketRedisMarketStatus serves 장운영정보 (사이드카/서킷브레이커/임시정지) per market
// written by the feed's KIS H0ST/NX/UNMKO0 gate (the only md:market-status writer, U21).
func marketRedisMarketStatus(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if d.MarketData == nil {
			return redisUnavailable(c)
		}
		statuses, err := d.MarketData.MarketStatuses(c.Context())
		if err != nil {
			return marketLookupFailure(c, fiber.StatusBadGateway, "redis market-status error: "+err.Error())
		}
		status, err := d.MarketData.FeedStatus(c.Context())
		if err != nil {
			log.Printf("market safety lookup failed path=%s reason=%q", c.Path(), err.Error())
			status = nil // preserve the primary rows, not a stale safety approval.
		}
		return c.JSON(fiber.Map{"source": "redis", "markets": statuses, "entry_safety": marketdata.ParseEntrySafety(status), "entry_safety_query_failed": err != nil})
	}
}

func parseRealtimeRequestCodes(c *fiber.Ctx) []string {
	switch strings.ToLower(strings.TrimSpace(c.Query("market"))) {
	case "kr", "j", "krx", "nx", "nxt", "un", "unified":
		return parseRealtimeCodesWith(c.Query("codes"), normalizeDomesticStockCode)
	default:
		return parseRealtimeCodes(c.Query("codes"))
	}
}

func parseRealtimeCodes(raw string) []string {
	return parseRealtimeCodesWith(raw, normalizeRealtimeCode)
}

func parseRealtimeCodesWith(raw string, normalize func(string) string) []string {
	seen := map[string]bool{}
	var out []string
	for _, field := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\t' || r == ' '
	}) {
		code := normalize(field)
		if code == "" || seen[code] {
			continue
		}
		seen[code] = true
		// SSE callbacks outlive Fiber's request/query buffer.
		out = append(out, strings.Clone(code))
	}
	return out
}

func normalizeRealtimeCode(field string) string {
	code := strings.ToUpper(strings.TrimSpace(field))
	if code == "" {
		return ""
	}
	if strings.Contains(code, ":") {
		parts := strings.Split(code, ":")
		code = strings.TrimSpace(parts[len(parts)-1])
	}
	if len(code) > 2 && (strings.HasPrefix(code, "81") || strings.HasPrefix(code, "82")) {
		code = strings.TrimSpace(code[2:])
	}
	allDigits := true
	for _, r := range code {
		if r < '0' || r > '9' {
			allDigits = false
			break
		}
	}
	if allDigits {
		if normalized := normalizeStockCode(code); normalized != "" {
			return normalized
		}
	}
	if len(code) > 1 && strings.HasPrefix(code, "A") {
		restAllDigits := true
		for _, r := range code[1:] {
			if r < '0' || r > '9' {
				restAllDigits = false
				break
			}
		}
		if restAllDigits {
			if normalized := normalizeStockCode(code); normalized != "" {
				return normalized
			}
		}
	}
	if len(code) > 24 {
		return ""
	}
	return code
}

// One routing decision is shared by the snapshot and its Pub/Sub channels.
type realtimeRead struct {
	status        map[string]string
	registrations realtimeRegistrationFacts
	overflow      []realtimeDemandTuple
	unserved      []struct {
		Tuple realtimeDemandTuple `json:"tuple"`
	}
	incarnation string
	v2          bool
	busVenue    string
	venue       string
	market      string
	session     string
	codes       []string
	coords      []marketdata.RealtimeCoordinate
}

func realtimeRoute(ctx context.Context, d *Deps, market, venue, session string, codes []string) (realtimeRead, error) {
	status, incarnation, err := d.MarketData.RealtimeBusStatus(ctx)
	route := realtimeRead{
		incarnation: incarnation, v2: marketdata.BusContractV2Active(status, incarnation),
		busVenue: normalizeFeedModeToVenue(status["feed_mode"]), venue: venue, market: market, session: session, codes: codes,
	}
	route.setStatus(status)
	if route.busVenue == "" {
		route.busVenue = feedAxisFallback
	}
	if route.venue == "" {
		route.venue = route.busVenue
	}
	if route.v2 {
		route.coords = realtimeCoordinates(d, market, route.venue, codes)
	}
	return route, err
}

func (r *realtimeRead) setStatus(status map[string]string) {
	r.status = status
	r.registrations, r.overflow, r.unserved = realtimeRegistrationFacts{}, nil, nil
	if json.Unmarshal([]byte(status["subscription_facts"]), &r.registrations) != nil {
		r.registrations = realtimeRegistrationFacts{}
	}
	if json.Unmarshal([]byte(status["demand_overflow_tuples"]), &r.overflow) != nil {
		r.overflow = nil
	}
	if json.Unmarshal([]byte(status["demand_unserved_tuples"]), &r.unserved) != nil {
		r.unserved = nil
	}
}

func realtimeRequestRoute(c *fiber.Ctx, d *Deps, codes []string) (realtimeRead, error) {
	market := strings.ToLower(strings.TrimSpace(c.Query("market")))
	venue, session := "", strings.ToLower(strings.TrimSpace(c.Query("session")))
	switch market {
	case "":
	case "us":
		venue = "us"
	case "kr":
		venue = normalizeFeedModeToVenue(c.Query("venue"))
	default:
		venue = venueForMarket(market)
		market = "kr"
	}
	return realtimeRoute(c.UserContext(), d, market, venue, session, codes)
}

func realtimeCoordinates(d *Deps, market, venue string, codes []string) []marketdata.RealtimeCoordinate {
	stores := sharedCatalogStores(defaultDataRootValue(d.DataRoot))
	listings := make(map[string]string, len(codes))
	for _, code := range codes {
		listings[code] = ""
	}
	setListing := func(code, listing string) {
		if old, requested := listings[code]; requested && listing != "" {
			switch {
			case old == "":
				listings[code] = listing
			case old != listing:
				listings[code] = "ambiguous"
			}
		}
	}
	if market != "us" {
		domestic, _ := stores.kr.loadCurrent()
		for _, row := range domestic {
			setListing(normalizeDomesticStockCode(row.Code), normalizeExchange(row.Market))
		}
	}
	if market != "kr" {
		for _, row := range stores.us.loadCurrent() {
			listing := strings.ToLower(lsOverseasExchangeName(row.Exchange))
			if listing != "" {
				setListing(strings.ToUpper(strings.TrimSpace(row.Symbol)), "us-"+listing)
			}
		}
	}
	coords := make([]marketdata.RealtimeCoordinate, 0, len(codes))
	for _, code := range codes {
		listing := listings[code]
		coord := marketdata.RealtimeCoordinate{Market: "kr", ListingExchange: listing, Symbol: code, FeedAxis: venue}
		if strings.HasPrefix(listing, "us-") {
			coord.Market, coord.FeedAxis = "us", listing
		}
		if _, err := coord.Identity(); err == nil {
			coords = append(coords, coord)
		}
	}
	return coords
}

func (r realtimeRead) servesTrades() bool {
	return r.v2 || r.market == "us" || r.busVenue == r.venue
}

func (r realtimeRead) acceptsSession(actual string) bool {
	return r.session == "" || r.session == actual
}

func requestSymbols[T any](values map[marketdata.RealtimeCoordinate]T) map[string]T {
	out := make(map[string]T, len(values))
	for coord, value := range values {
		out[coord.Symbol] = value
	}
	return out
}

func (r realtimeRead) acceptsQuote(q marketdata.Quote) bool {
	us := strings.HasPrefix(q.Market, "us")
	return r.acceptsSession(q.SessionCode) && !(r.market == "us" && !us || r.market == "kr" && us) &&
		(r.v2 || us || q.FeedMode == "" || normalizeFeedModeToVenue(q.FeedMode) == r.venue)
}

func (r realtimeRead) quotes(ctx context.Context, md *marketdata.Client) (map[string]marketdata.Quote, error) {
	var quotes map[string]marketdata.Quote
	var err error
	switch {
	case !r.servesTrades():
		return nil, nil
	case r.v2:
		var byCoordinate map[marketdata.RealtimeCoordinate]marketdata.Quote
		byCoordinate, err = md.BatchQuotesByCoordinate(ctx, r.coords)
		quotes = requestSymbols(byCoordinate)
	default:
		quotes, err = md.BatchLast(ctx, r.codes)
	}
	for code, quote := range quotes {
		if !r.acceptsQuote(quote) {
			delete(quotes, code)
		}
	}
	return quotes, err
}

func (r realtimeRead) books(ctx context.Context, md *marketdata.Client) (map[string]marketdata.Orderbook, error) {
	var books map[string]marketdata.Orderbook
	var err error
	if r.v2 {
		var byCoordinate map[marketdata.RealtimeCoordinate]marketdata.Orderbook
		byCoordinate, err = md.BatchOrderbooksByCoordinate(ctx, r.coords)
		books = requestSymbols(byCoordinate)
	} else {
		// A legacy UH1 book can explicitly declare multiple views. Existing
		// consumers still apply AxisView to this payload.
		books, err = md.BatchOrderbook(ctx, r.codes)
	}
	for code, book := range books {
		if !r.acceptsSession(book.SessionCode) ||
			(r.market == "us" && !strings.HasPrefix(book.Market, "us")) ||
			(r.market == "kr" && strings.HasPrefix(book.Market, "us")) {
			delete(books, code)
		}
	}
	return books, err
}

func realtimeQuotes(ctx context.Context, d *Deps, market, venue string, codes []string) (map[string]marketdata.Quote, error) {
	session := ""
	if market == "us" {
		session = venue
	}
	route, err := realtimeRoute(ctx, d, market, venue, session, codes)
	if err != nil {
		return nil, err
	}
	return route.quotes(ctx, d.MarketData)
}

func realtimeBooks(ctx context.Context, d *Deps, market, venue string, codes []string) (map[string]marketdata.Orderbook, error) {
	session := ""
	if market == "us" {
		session = venue
	}
	route, err := realtimeRoute(ctx, d, market, venue, session, codes)
	if err != nil {
		return nil, err
	}
	return route.books(ctx, d.MarketData)
}
