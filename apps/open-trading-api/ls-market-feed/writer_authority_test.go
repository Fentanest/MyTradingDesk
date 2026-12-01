package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func authorityTestConfig(t *testing.T) WriterAuthorityConfig {
	t.Helper()
	return WriterAuthorityConfig{Dir: t.TempDir(), ExpectedUID: os.Geteuid(), ExpectedGID: os.Getegid()}
}

func TestWriterAuthorityRequiresExplicitInitialization(t *testing.T) {
	cfg := authorityTestConfig(t)
	if _, err := readWriterLedger(cfg.Dir + "/" + writerAuthorityLedgerName); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing ledger: %v", err)
	}
	if err := InitializeWriterAuthority(cfg); err != nil {
		t.Fatal(err)
	}
	ledger, err := readWriterLedger(cfg.Dir + "/" + writerAuthorityLedgerName)
	if err != nil {
		t.Fatal(err)
	}
	if ledger.SchemaVersion != writerAuthoritySchema || ledger.Namespace == "" || ledger.Counter != 0 || ledger.RedisSeen {
		t.Fatalf("unexpected initialized ledger: %+v", ledger)
	}
	if err := InitializeWriterAuthority(cfg); err == nil {
		t.Fatal("second initialization replaced an existing durable ledger")
	}
}

func cleanupAuthorityRedis(t *testing.T, rdb *redis.Client, extra ...string) {
	t.Helper()
	keys := append([]string{writerAuthorityRedisRoot, writerAuthorityRedisActive, writerAuthorityRedisIncarnation}, extra...)
	cleanup := func() error {
		scoped := append([]string(nil), keys...)
		for _, key := range extra {
			symbol := ""
			for _, prefix := range []string{"md:candle:", "md:last:", "md:orderbook:"} {
				if strings.HasPrefix(key, prefix) {
					symbol = strings.TrimSuffix(strings.TrimPrefix(key, prefix), ":1m")
					break
				}
			}
			if symbol == "" || strings.ContainsAny(symbol, ":*?[]\\") {
				continue
			}
			for _, pattern := range []string{"md:candle:*:*:%s:*:1m", "md:last:*:*:%s:*", "md:orderbook:*:*:%s:*"} {
				iter := rdb.Scan(context.Background(), 0, fmt.Sprintf(pattern, strings.ToUpper(symbol)), 100).Iterator()
				for iter.Next(context.Background()) {
					scoped = append(scoped, iter.Val())
				}
				if err := iter.Err(); err != nil {
					return err
				}
			}
		}
		return rdb.Del(context.Background(), scoped...).Err()
	}
	if err := cleanup(); err != nil {
		t.Fatal(err)
	}
	// Some crash fixtures deliberately close this client before teardown.
	// Preserve the existing best-effort teardown; setup still fails on errors.
	t.Cleanup(func() { _ = cleanup() })
}

func authorityTestSink(code string) WriterSink {
	return WriterSink{
		Provider: "ls", Market: "kr", ListingExchange: "kospi", Symbol: code,
		FeedAxis: "unified", TR: "US3", Channel: "trade",
	}
}

func openTestAuthority(t *testing.T, rdb *redis.Client, extraKeys ...string) *WriterAuthority {
	t.Helper()
	cleanupAuthorityRedis(t, rdb, extraKeys...)
	cfg := authorityTestConfig(t)
	if err := InitializeWriterAuthority(cfg); err != nil {
		t.Fatal(err)
	}
	authority, err := OpenWriterAuthority(context.Background(), cfg, rdb)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(authority.Close)
	return authority
}

func allocateAuthorityReceipt(t *testing.T, authority *WriterAuthority, sink WriterSink) WriterReceipt {
	t.Helper()
	receipts, err := authority.AllocateBatch([]WriterSink{sink})
	if err != nil {
		t.Fatal(err)
	}
	return receipts[0]
}

// abandonTestAuthority models process death: the kernel-owned descriptors are
// released without calling WriterAuthority.Close, while Redis state is left
// exactly as the dead process last committed it.
func abandonTestAuthority(t *testing.T, authority *WriterAuthority) {
	t.Helper()
	if err := syscall.Flock(int(authority.lockFile.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if err := authority.lockFile.Close(); err != nil {
		t.Fatal(err)
	}
	if err := authority.rdb.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestWriterAuthorityDurabilityActivationAndAtomicCommit(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	code := "__n17_authority__"
	cleanupAuthorityRedis(t, rdb, lastKey(code))
	cfg := authorityTestConfig(t)
	if err := InitializeWriterAuthority(cfg); err != nil {
		t.Fatal(err)
	}
	authority, err := OpenWriterAuthority(ctx, cfg, rdb)
	if err != nil {
		t.Fatal(err)
	}
	defer authority.Close()
	if _, err := OpenWriterAuthority(ctx, cfg, rdb); err == nil {
		t.Fatal("second process acquired the stable lock inode")
	}

	sink := authorityTestSink(code)
	receipts, err := authority.AllocateBatch([]WriterSink{sink})
	if err != nil {
		t.Fatal(err)
	}
	receipt := receipts[0]
	ledger, err := readDurableWriterLedger(cfg.Dir)
	if err != nil || ledger.Counter != receipt.Counter {
		t.Fatalf("allocation was not durable before activation: counter=%d err=%v", ledger.Counter, err)
	}
	if err := authority.Activate(ctx, receipt); err != nil {
		t.Fatal(err)
	}

	perSymbol := rdb.Subscribe(ctx, tickChannel(code))
	marketWide := rdb.Subscribe(ctx, "md:ticks:kospi")
	defer perSymbol.Close()
	defer marketWide.Close()
	if _, err := perSymbol.Receive(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := marketWide.Receive(ctx); err != nil {
		t.Fatal(err)
	}
	bus := &RedisBus{rdb: rdb, observations: newObservationStore()}
	bus.AttachWriterAuthority(authority)
	bus.defaultRealtime.axis.Store("unified")
	snap := map[string]string{"shcode": code, "market": "kospi", "price": "70000", "trade_volume": "3"}
	if outcome, err := bus.publishTickAuthorized(ctx, snap, observationRef{}, receipt); outcome != WriterAccepted || err != nil {
		t.Fatalf("commit: outcome=%s err=%v", outcome, err)
	}
	if got, err := rdb.HGet(ctx, lastKey(code), "price").Result(); err != nil || got != "70000" {
		t.Fatalf("snapshot mutation: value=%q err=%v", got, err)
	}
	select {
	case <-perSymbol.Channel():
	case <-time.After(testWaitLimit(t)):
		t.Fatal("missing per-symbol publish from the accepted atomic commit")
	}

	select {
	case message := <-marketWide.Channel():
		t.Fatalf("obsolete market-wide channel received a tick: %s", message.Channel)
	case <-time.After(50 * time.Millisecond):
	}

	if !authority.Retire(ctx, receipt) {
		t.Fatal("active receipt was not retired")
	}
	if outcome, err := bus.publishTickAuthorized(ctx, snap, observationRef{}, receipt); outcome != WriterRejectedRetired || !errors.Is(err, errWriterRetired) {
		t.Fatalf("retired commit: outcome=%s err=%v", outcome, err)
	}
	if got := bus.roller; got != nil {
		t.Fatal("test bus unexpectedly has a roller")
	}
}

func TestWriterAuthorityRedisLossRotatesDurableEpoch(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	code := "__n17_redis_loss__"
	cleanupAuthorityRedis(t, rdb, lastKey(code))
	cfg := authorityTestConfig(t)
	if err := InitializeWriterAuthority(cfg); err != nil {
		t.Fatal(err)
	}
	first, err := OpenWriterAuthority(ctx, cfg, rdb)
	if err != nil {
		t.Fatal(err)
	}
	oldReceipt := allocateAuthorityReceipt(t, first, authorityTestSink(code))
	if err := first.Activate(ctx, oldReceipt); err != nil {
		t.Fatal(err)
	}
	oldNamespace := first.Namespace()
	first.Close()
	if err := rdb.Del(ctx, writerAuthorityRedisRoot, writerAuthorityRedisActive, writerAuthorityRedisIncarnation).Err(); err != nil {
		t.Fatal(err)
	}
	second, err := OpenWriterAuthority(ctx, cfg, rdb)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if second.Namespace() == oldNamespace {
		t.Fatal("Redis loss re-installed the previous durable namespace")
	}
	ledger, err := readWriterLedger(second.ledgerPath())
	if err != nil || ledger.Namespace != second.Namespace() || !ledger.RedisSeen {
		t.Fatalf("rotated namespace was not durably read back: %+v err=%v", ledger, err)
	}
	if ledger.Counter != oldReceipt.Counter {
		t.Fatalf("epoch rotation reset durable counter: got=%d want=%d", ledger.Counter, oldReceipt.Counter)
	}
	bus := &RedisBus{rdb: rdb, observations: newObservationStore()}
	bus.AttachWriterAuthority(second)
	bus.defaultRealtime.axis.Store("unified")
	snap := map[string]string{"shcode": code, "market": "kospi", "price": "1", "trade_volume": "1"}
	if outcome, err := bus.publishTickAuthorized(ctx, snap, observationRef{}, oldReceipt); outcome != WriterAuthorityUnavailable || !errors.Is(err, errWriterAuthorityUnavailable) {
		t.Fatalf("old epoch token was not rejected locally: outcome=%s err=%v", outcome, err)
	}
	if _, err := rdb.HGet(ctx, writerAuthorityRedisActive, oldReceipt.Sink.key()).Result(); !errors.Is(err, redis.Nil) {
		t.Fatalf("old token was automatically re-installed: err=%v", err)
	}
	newReceipt := allocateAuthorityReceipt(t, second, authorityTestSink(code))
	if newReceipt.Counter <= oldReceipt.Counter || newReceipt.Namespace == oldReceipt.Namespace {
		t.Fatalf("new epoch allocation did not advance: old=%+v new=%+v", oldReceipt, newReceipt)
	}
	if err := second.Activate(ctx, newReceipt); err != nil {
		t.Fatal(err)
	}
}

func TestWriterAuthorityReopenWithRetainedEpochRecoversStaleToken(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	staleSink := authorityTestSink("__n17_reopen_stale__")
	foreignSink := authorityTestSink("__n17_reopen_foreign__")
	cleanupAuthorityRedis(t, rdb, lastKey(staleSink.Symbol))
	cfg := authorityTestConfig(t)
	if err := InitializeWriterAuthority(cfg); err != nil {
		t.Fatal(err)
	}
	first, err := OpenWriterAuthority(ctx, cfg, rdb)
	if err != nil {
		t.Fatal(err)
	}
	oldReceipt := allocateAuthorityReceipt(t, first, staleSink)
	if err := first.Activate(ctx, oldReceipt); err != nil {
		t.Fatal(err)
	}
	foreignToken := "foreign-namespace:1"
	if err := rdb.HSet(ctx, writerAuthorityRedisActive, foreignSink.key(), foreignToken).Err(); err != nil {
		t.Fatal(err)
	}
	abandonTestAuthority(t, first)

	second, err := OpenWriterAuthority(ctx, cfg, rdb)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if second.Namespace() != oldReceipt.Namespace {
		t.Fatalf("retained Redis epoch rotated: old=%q new=%q", oldReceipt.Namespace, second.Namespace())
	}
	newReceipt := allocateAuthorityReceipt(t, second, staleSink)
	if err := second.Activate(ctx, newReceipt); err != nil {
		t.Fatalf("same-namespace stale token blocked reopen: %v", err)
	}
	bus := &RedisBus{rdb: rdb, observations: newObservationStore()}
	bus.AttachWriterAuthority(second)
	bus.defaultRealtime.axis.Store("unified")
	snap := map[string]string{"shcode": staleSink.Symbol, "market": "kospi", "price": "1", "trade_volume": "1"}
	if outcome, err := bus.publishTickAuthorized(ctx, snap, observationRef{}, oldReceipt); outcome != WriterRejectedRetired || !errors.Is(err, errWriterRetired) {
		t.Fatalf("old token after reopen: outcome=%s err=%v", outcome, err)
	}

	foreignReceipt := allocateAuthorityReceipt(t, second, foreignSink)
	if err := second.Activate(ctx, foreignReceipt); err == nil {
		t.Fatal("different-namespace token did not preserve activation conflict")
	}
	if got, err := rdb.HGet(ctx, writerAuthorityRedisActive, foreignSink.key()).Result(); err != nil || got != foreignToken {
		t.Fatalf("different-namespace token changed: got=%q err=%v", got, err)
	}
}

func TestWriterAuthorityLateActivateAfterReopenIsFenced(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	protectedSink := authorityTestSink("__n17_incarnation_protected__")
	emptySink := authorityTestSink("__n17_incarnation_empty__")
	cleanupAuthorityRedis(t, rdb, lastKey(protectedSink.Symbol))
	cfg := authorityTestConfig(t)
	if err := InitializeWriterAuthority(cfg); err != nil {
		t.Fatal(err)
	}
	first, err := OpenWriterAuthority(ctx, cfg, rdb)
	if err != nil {
		t.Fatal(err)
	}
	oldReceipts, err := first.AllocateBatch([]WriterSink{protectedSink, emptySink})
	if err != nil {
		t.Fatal(err)
	}
	oldIncarnation := first.incarnation
	first.Close()

	second, err := OpenWriterAuthority(ctx, cfg, rdb)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if second.incarnation == oldIncarnation {
		t.Fatal("reopen reused the previous process incarnation")
	}
	newReceipt := allocateAuthorityReceipt(t, second, protectedSink)
	if err := second.Activate(ctx, newReceipt); err != nil {
		t.Fatal(err)
	}

	assertRejectedIncarnation := func(operation string, result any, evalErr error) {
		t.Helper()
		if evalErr != nil {
			t.Fatalf("%s eval: %v", operation, evalErr)
		}
		status, detail, ok := parseAuthorityPair(result)
		if !ok || status != string(WriterRejectedRetired) || detail != "incarnation" {
			t.Fatalf("%s result: status=%q detail=%q ok=%v", operation, status, detail, ok)
		}
	}

	result, err := activateWriterTokenScript.Run(ctx, rdb,
		[]string{writerAuthorityRedisRoot, writerAuthorityRedisActive, writerAuthorityRedisIncarnation},
		oldReceipts[0].Namespace, oldReceipts[0].Sink.key(), oldReceipts[0].Token, oldIncarnation).Result()
	assertRejectedIncarnation("late activation", result, err)
	if got, err := rdb.HGet(ctx, writerAuthorityRedisActive, protectedSink.key()).Result(); err != nil || got != newReceipt.Token {
		t.Fatalf("late activation changed new token: got=%q want=%q err=%v", got, newReceipt.Token, err)
	}

	result, err = activateWriterTokenScript.Run(ctx, rdb,
		[]string{writerAuthorityRedisRoot, writerAuthorityRedisActive, writerAuthorityRedisIncarnation},
		oldReceipts[1].Namespace, oldReceipts[1].Sink.key(), oldReceipts[1].Token, oldIncarnation).Result()
	assertRejectedIncarnation("late activation into empty sink", result, err)
	if _, err := rdb.HGet(ctx, writerAuthorityRedisActive, emptySink.key()).Result(); !errors.Is(err, redis.Nil) {
		t.Fatalf("late activation installed a token into an empty sink: %v", err)
	}

	result, err = authorizedTickCommitScript.Run(ctx, rdb,
		[]string{writerAuthorityRedisRoot, writerAuthorityRedisActive, lastKey(protectedSink.Symbol), tickChannel(protectedSink.Symbol), writerAuthorityRedisIncarnation},
		oldReceipts[0].Namespace, oldReceipts[0].Sink.key(), oldReceipts[0].Token,
		int64(snapshotKeyTTL/time.Second), "{}", 4, oldIncarnation, "trade",
		"market", "kospi", "price", "1", "shcode", protectedSink.Symbol, "trade_volume", "1").Result()
	assertRejectedIncarnation("late tick commit", result, err)
	if exists, err := rdb.Exists(ctx, lastKey(protectedSink.Symbol)).Result(); err != nil || exists != 0 {
		t.Fatalf("late tick commit mutated snapshot: exists=%d err=%v", exists, err)
	}

	result, err = recoverStaleWriterTokensScript.Run(ctx, rdb,
		[]string{writerAuthorityRedisRoot, writerAuthorityRedisActive, writerAuthorityRedisIncarnation},
		oldReceipts[0].Namespace, oldIncarnation).Result()
	assertRejectedIncarnation("late recovery", result, err)
	result, err = retireWriterTokenScript.Run(ctx, rdb,
		[]string{writerAuthorityRedisRoot, writerAuthorityRedisActive, writerAuthorityRedisIncarnation},
		oldReceipts[0].Namespace, protectedSink.key(), newReceipt.Token, oldIncarnation).Result()
	assertRejectedIncarnation("late retirement", result, err)
	if retired, err := quiesceWriterEpochScript.Run(ctx, rdb,
		[]string{writerAuthorityRedisRoot, writerAuthorityRedisActive, writerAuthorityRedisIncarnation},
		oldReceipts[0].Namespace, oldIncarnation).Int(); err != nil || retired != 0 {
		t.Fatalf("late quiesce bypassed incarnation fence: retired=%d err=%v", retired, err)
	}
	if got, err := rdb.HGet(ctx, writerAuthorityRedisActive, protectedSink.key()).Result(); err != nil || got != newReceipt.Token {
		t.Fatalf("late commands changed new token: got=%q want=%q err=%v", got, newReceipt.Token, err)
	}
}

func TestWriterAuthorityCandleFlushRejectsInvalidIncarnationWithoutMutation(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	const (
		namespace   = "candle-fence-epoch"
		token       = namespace + ":1"
		incarnation = "candle-fence-incarnation"
	)
	for _, tc := range []struct {
		name       string
		prepare    func(string) error
		wantStatus string
	}{
		{name: "missing", wantStatus: string(WriterAuthorityUnavailable)},
		{name: "wrongtype", wantStatus: string(WriterAuthorityUnavailable), prepare: func(key string) error {
			return rdb.HSet(ctx, key, "bad", "type").Err()
		}},
		{name: "mismatch", wantStatus: string(WriterRejectedRetired), prepare: func(key string) error {
			return rdb.Set(ctx, key, "other-incarnation", 0).Err()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := authorityTestSink("__n17_candle_fence_" + tc.name + "__")
			key := candleKey(sink.Symbol)
			cleanupAuthorityRedis(t, rdb, key)
			if err := rdb.Set(ctx, writerAuthorityRedisRoot, namespace, 0).Err(); err != nil {
				t.Fatal(err)
			}
			if err := rdb.HSet(ctx, writerAuthorityRedisActive, sink.key(), token).Err(); err != nil {
				t.Fatal(err)
			}
			if tc.prepare != nil {
				if err := tc.prepare(writerAuthorityRedisIncarnation); err != nil {
					t.Fatal(err)
				}
			}
			const original = `{"ts":100,"o":1,"h":1,"l":1,"c":1,"v":1}`
			if err := rdb.RPush(ctx, key, original).Err(); err != nil {
				t.Fatal(err)
			}
			if err := rdb.Expire(ctx, key, 17*time.Minute).Err(); err != nil {
				t.Fatal(err)
			}
			beforeList, err := rdb.LRange(ctx, key, 0, -1).Result()
			if err != nil {
				t.Fatal(err)
			}
			beforeExpiry, err := rdb.PExpireTime(ctx, key).Result()
			if err != nil {
				t.Fatal(err)
			}

			result, err := candleFlushScript.Run(ctx, rdb,
				[]string{key, writerAuthorityRedisRoot, writerAuthorityRedisActive, writerAuthorityRedisIncarnation},
				`{"ts":200,"o":2,"h":2,"l":2,"c":2,"v":2}`, int64(200), int64(0),
				int64(candleKeyTTL/time.Second), candleMaxBars,
				namespace, sink.key(), token, incarnation).Slice()
			if err != nil {
				t.Fatal(err)
			}
			status, _, _, _, ok := candleFlushResult(result)
			if !ok || status != tc.wantStatus {
				t.Fatalf("flush result=%#v status=%q ok=%v want=%q", result, status, ok, tc.wantStatus)
			}
			afterList, err := rdb.LRange(ctx, key, 0, -1).Result()
			if err != nil {
				t.Fatal(err)
			}
			afterExpiry, err := rdb.PExpireTime(ctx, key).Result()
			if err != nil {
				t.Fatal(err)
			}
			if len(afterList) != len(beforeList) || afterList[0] != beforeList[0] {
				t.Fatalf("rejected flush mutated LIST: before=%q after=%q", beforeList, afterList)
			}
			if afterExpiry != beforeExpiry {
				t.Fatalf("rejected flush mutated TTL deadline: before=%s after=%s", beforeExpiry, afterExpiry)
			}
		})
	}
}

type incarnationReadBarrierHook struct {
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (h *incarnationReadBarrierHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h *incarnationReadBarrierHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		args := cmd.Args()
		var key string
		if len(args) > 1 {
			key, _ = args[1].(string)
		}
		if h.armed.Load() && cmd.FullName() == "get" && key == writerAuthorityRedisIncarnation {
			h.once.Do(func() {
				close(h.entered)
				<-h.release
			})
		}
		return next(ctx, cmd)
	}
}

func (h *incarnationReadBarrierHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func TestWriterAuthorityEnsureReadyKeepsOtherShardTickAccepted(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	code := "__n17_ensure_ready_race__"
	authority := openTestAuthority(t, rdb, lastKey(code))
	receipt := allocateAuthorityReceipt(t, authority, authorityTestSink(code))
	if err := authority.Activate(ctx, receipt); err != nil {
		t.Fatal(err)
	}
	barrier := &incarnationReadBarrierHook{entered: make(chan struct{}), release: make(chan struct{})}
	authority.rdb.AddHook(barrier)
	barrier.armed.Store(true)
	releaseOnce := sync.Once{}
	release := func() { releaseOnce.Do(func() { close(barrier.release) }) }
	defer release()

	ensureDone := make(chan error, 1)
	go func() { ensureDone <- authority.EnsureReady(ctx) }()
	select {
	case <-barrier.entered:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("shard B readiness check did not reach the incarnation barrier")
	}

	bus := &RedisBus{rdb: rdb, observations: newObservationStore()}
	bus.AttachWriterAuthority(authority)
	bus.defaultRealtime.axis.Store("unified")
	commitDone := make(chan struct {
		outcome WriterCommitOutcome
		err     error
	}, 1)
	go func() {
		outcome, err := bus.publishTickAuthorized(ctx,
			map[string]string{"shcode": code, "market": "kospi", "price": "72000", "trade_volume": "1"},
			observationRef{}, receipt)
		commitDone <- struct {
			outcome WriterCommitOutcome
			err     error
		}{outcome: outcome, err: err}
	}()
	select {
	case result := <-commitDone:
		if result.outcome != WriterAccepted || result.err != nil {
			t.Fatalf("shard A tick while shard B checks readiness: outcome=%s err=%v", result.outcome, result.err)
		}
	case <-time.After(testWaitLimit(t)):
		t.Fatal("shard A tick was blocked by shard B readiness confirmation")
	}

	release()
	select {
	case err := <-ensureDone:
		if err != nil {
			t.Fatalf("shard B readiness confirmation: %v", err)
		}
	case <-time.After(testWaitLimit(t)):
		t.Fatal("shard B readiness confirmation did not finish after barrier release")
	}
}

func TestWriterAuthorityActivateDeadlineReachesSocketIO(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var enteredOnce sync.Once
	base := redis.NewClient(&redis.Options{
		Addr: "net-pipe",
		Dialer: func(context.Context, string, string) (net.Conn, error) {
			client, server := net.Pipe()
			go func() {
				defer server.Close()
				var firstByte [1]byte
				if _, err := server.Read(firstByte[:]); err == nil {
					enteredOnce.Do(func() { close(entered) })
					<-release
				}
			}()
			return client, nil
		},
	})
	defer base.Close()
	authority := &WriterAuthority{
		rdb:         newWriterAuthorityRedisClient(base),
		ledger:      writerLedger{Namespace: "deadline-epoch"},
		incarnation: "deadline-incarnation",
	}
	authority.ready.Store(true)
	defer authority.Close()
	defer close(release)
	if !authority.rdb.Options().ContextTimeoutEnabled {
		t.Fatal("authority Redis client does not propagate context deadlines to socket I/O")
	}
	receipt := WriterReceipt{
		Namespace: authority.ledger.Namespace,
		Counter:   1,
		Token:     authority.ledger.Namespace + ":1",
		Sink:      authorityTestSink("__n17_activate_deadline__"),
		OwnerID:   "00000000-0000-4000-8000-000000000001",
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	started := time.Now()
	err := authority.Activate(ctx, receipt)
	elapsed := time.Since(started)
	if err == nil {
		t.Fatal("Activate unexpectedly completed against a stalled socket")
	}
	if elapsed >= time.Second {
		t.Fatalf("Activate ignored the context deadline during socket I/O: elapsed=%s err=%v", elapsed, err)
	}
	select {
	case <-entered:
	default:
		t.Fatal("Activate returned before attempting socket I/O")
	}
}

type activationWriteBarrier struct {
	targetKey []byte
	armed     atomic.Bool
	entered   chan struct{}
	release   chan struct{}
	once      sync.Once
}

type activationBarrierConn struct {
	net.Conn
	barrier *activationWriteBarrier
}

func (c *activationBarrierConn) Write(p []byte) (int, error) {
	if c.barrier.armed.Load() && bytes.Contains(p, c.barrier.targetKey) {
		c.barrier.once.Do(func() {
			close(c.barrier.entered)
			<-c.barrier.release
		})
	}
	return c.Conn.Write(p)
}

func newActivationBarrierRedis(t *testing.T, base *redis.Client, barrier *activationWriteBarrier) *redis.Client {
	t.Helper()
	options := *base.Options()
	dial := options.Dialer
	options.Dialer = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &activationBarrierConn{Conn: conn, barrier: barrier}, nil
	}
	rdb := redis.NewClient(&options)
	t.Cleanup(func() { _ = rdb.Close() })
	return rdb
}

func TestWriterAuthorityCloseWaitsForInFlightTransition(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	sink := authorityTestSink("__n17_close_transition__")
	cleanupAuthorityRedis(t, rdb)
	barrier := &activationWriteBarrier{
		targetKey: []byte(sink.key()),
		entered:   make(chan struct{}),
		release:   make(chan struct{}),
	}
	trackedRedis := newActivationBarrierRedis(t, rdb, barrier)
	cfg := authorityTestConfig(t)
	if err := InitializeWriterAuthority(cfg); err != nil {
		t.Fatal(err)
	}
	first, err := OpenWriterAuthority(ctx, cfg, trackedRedis)
	if err != nil {
		t.Fatal(err)
	}
	releaseOnce := sync.Once{}
	release := func() { releaseOnce.Do(func() { close(barrier.release) }) }
	defer first.Close()
	defer release()
	receipt := allocateAuthorityReceipt(t, first, sink)
	if err := activateWriterTokenScript.Load(ctx, first.rdb).Err(); err != nil {
		t.Fatal(err)
	}
	barrier.armed.Store(true)
	activateDone := make(chan error, 1)
	go func() { activateDone <- first.Activate(ctx, receipt) }()
	select {
	case <-barrier.entered:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("activation did not reach transport barrier")
	}

	closeStarted := make(chan struct{})
	closeDone := make(chan struct{})
	go func() {
		close(closeStarted)
		first.Close()
		close(closeDone)
	}()
	<-closeStarted
	deadline := time.Now().Add(100 * time.Millisecond)
	for time.Now().Before(deadline) {
		second, openErr := OpenWriterAuthority(ctx, cfg, rdb)
		if openErr == nil {
			second.Close()
			t.Fatal("Close released flock before the in-flight activation completed")
		}
		select {
		case <-closeDone:
			t.Fatal("Close returned before the in-flight activation completed")
		default:
		}
		time.Sleep(5 * time.Millisecond)
	}
	if first.closed.Load() {
		t.Fatal("Close marked authority closed before acquiring the transition lock")
	}

	release()
	if err := <-activateDone; err != nil {
		t.Fatalf("activation after barrier release: %v", err)
	}
	select {
	case <-closeDone:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("Close did not finish after activation completed")
	}
	second, err := OpenWriterAuthority(ctx, cfg, rdb)
	if err != nil {
		t.Fatalf("reopen after Close: %v", err)
	}
	defer second.Close()
	if _, err := rdb.HGet(ctx, writerAuthorityRedisActive, sink.key()).Result(); !errors.Is(err, redis.Nil) {
		t.Fatalf("reopen did not recover the completed old activation: %v", err)
	}
}

func TestWriterAuthorityShutdownWaitsForShardGoroutines(t *testing.T) {
	t.Run("waits_after_cancel", func(t *testing.T) {
		feed := newFeed(Config{}, nil, time.UTC)
		shardCtx, cancel := context.WithCancel(context.Background())
		feed.mu.Lock()
		feed.cancel = cancel
		feed.rootCtx = shardCtx
		feed.mu.Unlock()
		exited := make(chan struct{})
		feed.shardWG.Add(1)
		go func() {
			defer feed.shardWG.Done()
			<-shardCtx.Done()
			close(exited)
		}()
		if !feed.stopShards(time.Second) {
			t.Fatal("tracked shard did not stop within the shutdown budget")
		}
		select {
		case <-exited:
		default:
			t.Fatal("shutdown returned before the tracked shard exited")
		}
		if err := feed.startShards(context.Background()); !errors.Is(err, context.Canceled) {
			t.Fatalf("rebuild after shutdown: %v", err)
		}
	})

	t.Run("bounded_timeout", func(t *testing.T) {
		feed := newFeed(Config{}, nil, time.UTC)
		feed.shardWG.Add(1)
		if feed.stopShards(10 * time.Millisecond) {
			t.Fatal("shutdown wait ignored a tracked shard that had not exited")
		}
		feed.shardWG.Done()
	})
}

func TestWriterAuthorityRecoveryScriptRejectsWrongTypeAndEpochMismatch(t *testing.T) {
	for _, tc := range []struct {
		name       string
		rootValue  string
		corrupt    func(context.Context, *redis.Client, string) error
		wantDetail string
	}{
		{name: "root_wrongtype", corrupt: func(ctx context.Context, rdb *redis.Client, _ string) error {
			return rdb.HSet(ctx, writerAuthorityRedisRoot, "bad", "type").Err()
		}, wantDetail: "hash"},
		{name: "active_wrongtype", rootValue: "expected-epoch", corrupt: func(ctx context.Context, rdb *redis.Client, _ string) error {
			return rdb.Set(ctx, writerAuthorityRedisActive, "bad-type", 0).Err()
		}, wantDetail: "string"},
		{name: "epoch_mismatch", rootValue: "foreign-epoch", wantDetail: "epoch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rdb := testRedis(t)
			ctx := context.Background()
			cleanupAuthorityRedis(t, rdb)
			if tc.rootValue != "" {
				if err := rdb.Set(ctx, writerAuthorityRedisRoot, tc.rootValue, 0).Err(); err != nil {
					t.Fatal(err)
				}
			}
			sinkKey := authorityTestSink("__n17_recovery_branch__").key()
			token := "expected-epoch:1"
			incarnation := "expected-incarnation"
			if err := rdb.Set(ctx, writerAuthorityRedisIncarnation, incarnation, 0).Err(); err != nil {
				t.Fatal(err)
			}
			if tc.name != "active_wrongtype" {
				if err := rdb.HSet(ctx, writerAuthorityRedisActive, sinkKey, token).Err(); err != nil {
					t.Fatal(err)
				}
			}
			if tc.corrupt != nil {
				if err := tc.corrupt(ctx, rdb, "expected-epoch"); err != nil {
					t.Fatal(err)
				}
			}
			result, err := recoverStaleWriterTokensScript.Run(ctx, rdb,
				[]string{writerAuthorityRedisRoot, writerAuthorityRedisActive, writerAuthorityRedisIncarnation},
				"expected-epoch", incarnation).Result()
			if err != nil {
				t.Fatal(err)
			}
			status, detail, ok := parseAuthorityPair(result)
			if !ok || status != string(WriterAuthorityUnavailable) || detail != tc.wantDetail {
				t.Fatalf("recovery result: status=%q detail=%q ok=%v", status, detail, ok)
			}
			if tc.name != "active_wrongtype" {
				if got, err := rdb.HGet(ctx, writerAuthorityRedisActive, sinkKey).Result(); err != nil || got != token {
					t.Fatalf("rejected recovery mutated active token: got=%q err=%v", got, err)
				}
			} else if got, err := rdb.Get(ctx, writerAuthorityRedisActive).Result(); err != nil || got != "bad-type" {
				t.Fatalf("rejected recovery mutated WRONGTYPE sentinel: got=%q err=%v", got, err)
			}
		})
	}
}

type socketTimeoutError struct{}

func (socketTimeoutError) Error() string   { return "injected socket timeout" }
func (socketTimeoutError) Timeout() bool   { return true }
func (socketTimeoutError) Temporary() bool { return true }

type retryableAfterExecTracker struct {
	targetKey   []byte
	injectedErr error
	armed       atomic.Bool
	writes      atomic.Int64
	failures    atomic.Int64
}

type retryableAfterExecConn struct {
	net.Conn
	tracker  *retryableAfterExecTracker
	failRead atomic.Bool
}

func (c *retryableAfterExecConn) Write(p []byte) (int, error) {
	if bytes.Contains(p, c.tracker.targetKey) {
		c.tracker.writes.Add(1)
		if c.tracker.armed.CompareAndSwap(true, false) {
			c.failRead.Store(true)
		}
	}
	return c.Conn.Write(p)
}

func (c *retryableAfterExecConn) Read(p []byte) (int, error) {
	if !c.failRead.CompareAndSwap(true, false) {
		return c.Conn.Read(p)
	}
	// Consume the server reply first, proving that Redis executed the script,
	// then hide that reply behind a retryable transport error.
	if _, err := c.Conn.Read(p); err != nil {
		return 0, err
	}
	c.tracker.failures.Add(1)
	return 0, c.tracker.injectedErr
}

func newRetryableAfterExecRedis(t *testing.T, base *redis.Client, tracker *retryableAfterExecTracker) *redis.Client {
	t.Helper()
	options := *base.Options()
	dial := options.Dialer
	options.Dialer = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &retryableAfterExecConn{Conn: conn, tracker: tracker}, nil
	}
	rdb := redis.NewClient(&options)
	t.Cleanup(func() { _ = rdb.Close() })
	return rdb
}

func TestWriterAuthorityCommitUnknownDoesNotReplay(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "socket_timeout", err: socketTimeoutError{}},
		{name: "eof", err: io.EOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rdb := testRedis(t)
			ctx := context.Background()
			code := "__n17_commit_unknown_" + tc.name + "__"
			cleanupAuthorityRedis(t, rdb, lastKey(code))
			tracker := &retryableAfterExecTracker{targetKey: []byte(lastKey(code)), injectedErr: tc.err}
			trackedRedis := newRetryableAfterExecRedis(t, rdb, tracker)
			cfg := authorityTestConfig(t)
			if err := InitializeWriterAuthority(cfg); err != nil {
				t.Fatal(err)
			}
			authority, err := OpenWriterAuthority(ctx, cfg, trackedRedis)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(authority.Close)
			if authority.rdb.Options().MaxRetries != 0 {
				t.Fatalf("authority Redis client retries mutating scripts: %d", authority.rdb.Options().MaxRetries)
			}
			receipt := allocateAuthorityReceipt(t, authority, authorityTestSink(code))
			if err := authority.Activate(ctx, receipt); err != nil {
				t.Fatal(err)
			}

			controlTracker := &retryableAfterExecTracker{targetKey: []byte(lastKey(code)), injectedErr: tc.err}
			controlRedis := newRetryableAfterExecRedis(t, rdb, controlTracker)
			if err := authorizedTickCommitScript.Load(ctx, controlRedis).Err(); err != nil {
				t.Fatal(err)
			}
			controlTracker.armed.Store(true)
			result, err := authorizedTickCommitScript.Run(ctx, controlRedis,
				[]string{writerAuthorityRedisRoot, writerAuthorityRedisActive, lastKey(code), tickChannel(code), writerAuthorityRedisIncarnation},
				receipt.Namespace, receipt.Sink.key(), receipt.Token, int64(snapshotKeyTTL/time.Second), "{}", 4, authority.incarnation, "trade",
				"market", "kospi", "price", "70000", "shcode", code, "trade_volume", "1").Result()
			status, _, ok := parseAuthorityPair(result)
			if err != nil || !ok || status != string(WriterAccepted) {
				t.Fatalf("retry-enabled control: result=%v err=%v", result, err)
			}
			if controlTracker.writes.Load() != 2 || controlTracker.failures.Load() != 1 {
				t.Fatalf("retry-enabled control writes=%d failures=%d, want 2/1", controlTracker.writes.Load(), controlTracker.failures.Load())
			}

			// Preload the exact mutating script before injecting the transport
			// error, so a NOSCRIPT fallback cannot be mistaken for a replay.
			if err := authorizedTickCommitScript.Load(ctx, authority.rdb).Err(); err != nil {
				t.Fatal(err)
			}
			tracker.armed.Store(true)
			bus := &RedisBus{rdb: rdb, observations: newObservationStore()}
			bus.AttachWriterAuthority(authority)
			bus.defaultRealtime.axis.Store("unified")
			snap := map[string]string{"shcode": code, "market": "kospi", "price": "71000", "trade_volume": "2"}
			if outcome, err := bus.publishTickAuthorized(ctx, snap, observationRef{}, receipt); outcome != WriterCommitUnknown || !errors.Is(err, errWriterCommitUnknown) {
				t.Fatalf("retryable error after exec: outcome=%s err=%v", outcome, err)
			}
			if tracker.writes.Load() != 1 || tracker.failures.Load() != 1 {
				t.Fatalf("no-retry transport writes=%d failures=%d, want 1/1", tracker.writes.Load(), tracker.failures.Load())
			}
			if got, err := rdb.HGet(ctx, lastKey(code), "price").Result(); err != nil || got != "71000" {
				t.Fatalf("commit-unknown side effect must not be assumed absent: value=%q err=%v", got, err)
			}
			if outcome, err := bus.publishTickAuthorized(ctx, snap, observationRef{}, receipt); outcome != WriterAuthorityUnavailable || !errors.Is(err, errWriterAuthorityUnavailable) {
				t.Fatalf("automatic retry path did not fail closed: outcome=%s err=%v", outcome, err)
			}
			if tracker.writes.Load() != 1 {
				t.Fatalf("commit-unknown was replayed on transport: writes=%d", tracker.writes.Load())
			}
		})
	}
}

func TestWriterAuthorityLateCallbackCannotMutateNewOwner(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	code := "__n17_late_callback__"
	authority := openTestAuthority(t, rdb, lastKey(code), candleKey(code))
	sink := authorityTestSink(code)
	oldReceipt := allocateAuthorityReceipt(t, authority, sink)
	if err := authority.Activate(ctx, oldReceipt); err != nil {
		t.Fatal(err)
	}
	roller := newMinuteRollerWithObservations(rdb, newObservationStore())
	bus := &RedisBus{rdb: rdb, roller: roller, observations: roller.observations}
	bus.AttachWriterAuthority(authority)
	bus.defaultRealtime.axis.Store("unified")
	now := time.Now()
	oldSnap := map[string]string{"shcode": code, "market": "kospi", "price": "100", "trade_volume": "5"}
	if outcome, err := bus.publishTickAuthorized(ctx, oldSnap, observationRef{}, oldReceipt); outcome != WriterAccepted || err != nil {
		t.Fatalf("old owner seed: outcome=%s err=%v", outcome, err)
	}
	if !authority.Retire(ctx, oldReceipt) {
		t.Fatal("old owner was not retired")
	}
	newReceipt := allocateAuthorityReceipt(t, authority, sink)
	if err := authority.Activate(ctx, newReceipt); err != nil {
		t.Fatal(err)
	}
	roller.MarkCaptureStartAuthorized(ctx, code, now.Add(-time.Minute), newReceipt)
	newSnap := map[string]string{"shcode": code, "market": "kospi", "price": "200", "trade_volume": "2"}
	if outcome, err := bus.publishTickAuthorized(ctx, newSnap, observationRef{}, newReceipt); outcome != WriterAccepted || err != nil {
		t.Fatalf("new owner commit: outcome=%s err=%v", outcome, err)
	}
	roller.MarkCaptureGapAuthorized(ctx, code, now, oldReceipt)
	if outcome, err := bus.publishTickAuthorized(ctx, oldSnap, observationRef{}, oldReceipt); outcome != WriterRejectedRetired || !errors.Is(err, errWriterRetired) {
		t.Fatalf("late old callback: outcome=%s err=%v", outcome, err)
	}
	stateKey, err := roller.rollerStateKey(code, newReceipt)
	if err != nil {
		t.Fatal(err)
	}
	roller.mu.Lock()
	current := *roller.cur[stateKey]
	capture := roller.captureAuthority[stateKey]
	roller.mu.Unlock()
	if !current.authority.same(newReceipt) || current.Open != 200 || current.Cls != 200 || current.Vol != 2 {
		t.Fatalf("late callback changed new owner bar: %+v", current)
	}
	if !capture.same(newReceipt) {
		t.Fatalf("late gap callback cleared new capture owner: %+v", capture)
	}
	if got, err := rdb.HGet(ctx, lastKey(code), "price").Result(); err != nil || got != "200" {
		t.Fatalf("late callback changed latest snapshot: value=%q err=%v", got, err)
	}
}

func TestWriterAuthorityWrongTypeFailsBeforeMutation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		corrupt func(context.Context, *redis.Client, string) error
	}{
		{name: "root", corrupt: func(ctx context.Context, rdb *redis.Client, _ string) error {
			if err := rdb.Del(ctx, writerAuthorityRedisRoot).Err(); err != nil {
				return err
			}
			return rdb.HSet(ctx, writerAuthorityRedisRoot, "bad", "type").Err()
		}},
		{name: "active", corrupt: func(ctx context.Context, rdb *redis.Client, _ string) error {
			return rdb.Set(ctx, writerAuthorityRedisActive, "bad-type", 0).Err()
		}},
		{name: "snapshot", corrupt: func(ctx context.Context, rdb *redis.Client, code string) error {
			return rdb.Set(ctx, lastKey(code), "sentinel", 0).Err()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rdb := testRedis(t)
			ctx := context.Background()
			code := "__n17_wrongtype_" + tc.name + "__"
			authority := openTestAuthority(t, rdb, lastKey(code))
			receipt := allocateAuthorityReceipt(t, authority, authorityTestSink(code))
			if err := authority.Activate(ctx, receipt); err != nil {
				t.Fatal(err)
			}
			if err := tc.corrupt(ctx, rdb, code); err != nil {
				t.Fatal(err)
			}
			bus := &RedisBus{rdb: rdb, observations: newObservationStore()}
			bus.AttachWriterAuthority(authority)
			bus.defaultRealtime.axis.Store("unified")
			snap := map[string]string{"shcode": code, "market": "kospi", "price": "9", "trade_volume": "1"}
			if outcome, err := bus.publishTickAuthorized(ctx, snap, observationRef{}, receipt); outcome != WriterAuthorityUnavailable || !errors.Is(err, errWriterAuthorityUnavailable) {
				t.Fatalf("WRONGTYPE commit: outcome=%s err=%v", outcome, err)
			}
			if tc.name == "snapshot" {
				if got, err := rdb.Get(ctx, lastKey(code)).Result(); err != nil || got != "sentinel" {
					t.Fatalf("WRONGTYPE target mutated: value=%q err=%v", got, err)
				}
			} else if exists, err := rdb.Exists(ctx, lastKey(code)).Result(); err != nil || exists != 0 {
				t.Fatalf("authority WRONGTYPE mutated snapshot: exists=%d err=%v", exists, err)
			}
		})
	}
}

func TestWriterAuthorityConcurrentActivationHasOneWinner(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	code := "__n17_activation_race__"
	authority := openTestAuthority(t, rdb)
	sink := authorityTestSink(code)
	receipts, err := authority.AllocateBatch([]WriterSink{sink, sink})
	if err != nil {
		t.Fatal(err)
	}
	type activationResult struct {
		receipt WriterReceipt
		err     error
	}
	start := make(chan struct{})
	results := make(chan activationResult, len(receipts))
	var wg sync.WaitGroup
	for _, receipt := range receipts {
		receipt := receipt
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results <- activationResult{receipt: receipt, err: authority.Activate(ctx, receipt)}
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	winners := make([]WriterReceipt, 0, 1)
	losers := 0
	for result := range results {
		if result.err == nil {
			winners = append(winners, result.receipt)
		} else {
			losers++
		}
	}
	if len(winners) != 1 || losers != 1 {
		t.Fatalf("activation race winners=%d losers=%d", len(winners), losers)
	}
	if got, err := rdb.HGet(ctx, writerAuthorityRedisActive, sink.key()).Result(); err != nil || got != winners[0].Token {
		t.Fatalf("active token does not match sole winner: got=%q winner=%q err=%v", got, winners[0].Token, err)
	}
}

func TestWriterAuthorityQuiesceRemovesEpochAndFencesOldToken(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	code := "__n17_quiesce__"
	authority := openTestAuthority(t, rdb, lastKey(code))
	receipt := allocateAuthorityReceipt(t, authority, authorityTestSink(code))
	if err := authority.Activate(ctx, receipt); err != nil {
		t.Fatal(err)
	}
	if err := authority.Quiesce(ctx); err != nil {
		t.Fatal(err)
	}
	if count, err := rdb.Exists(ctx, writerAuthorityRedisRoot, writerAuthorityRedisActive, writerAuthorityRedisIncarnation).Result(); err != nil || count != 0 {
		t.Fatalf("quiesce left authority keys: count=%d err=%v", count, err)
	}
	bus := &RedisBus{rdb: rdb, observations: newObservationStore()}
	bus.AttachWriterAuthority(authority)
	bus.defaultRealtime.axis.Store("unified")
	snap := map[string]string{"shcode": code, "market": "kospi", "price": "3", "trade_volume": "1"}
	if outcome, err := bus.publishTickAuthorized(ctx, snap, observationRef{}, receipt); outcome != WriterAuthorityUnavailable || !errors.Is(err, errWriterAuthorityUnavailable) {
		t.Fatalf("quiesced token write: outcome=%s err=%v", outcome, err)
	}
	if count, err := rdb.Exists(ctx, writerAuthorityRedisRoot, writerAuthorityRedisActive, writerAuthorityRedisIncarnation, lastKey(code)).Result(); err != nil || count != 0 {
		t.Fatalf("quiesced token recreated state: count=%d err=%v", count, err)
	}
}
