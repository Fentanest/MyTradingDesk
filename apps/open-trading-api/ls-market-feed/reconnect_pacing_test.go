package main

import (
	"testing"
	"time"
)

func TestReconnectBackoffResetsAfterStableConnection(t *testing.T) {
	// Synthetic socket uptimes: no broker connection or 30-second sleep.
	if got := nextReconnectBackoff(maxReconnectBackoff, reconnectStableAfter-time.Nanosecond); got != maxReconnectBackoff {
		t.Fatalf("short-lived connection reset backoff: %v", got)
	}
	backoff := nextReconnectBackoff(maxReconnectBackoff, reconnectStableAfter)
	if backoff != time.Second {
		t.Fatalf("stable connection backoff = %v, want 1s", backoff)
	}
	if got := nextReconnectBackoff(backoff, 0); got != 2*time.Second {
		t.Fatalf("failure after reset backoff = %v, want 2s", got)
	}
}

func TestReconnectBackoffGrowsOnConsecutiveFailures(t *testing.T) {
	var backoff time.Duration
	for attempt, want := range []time.Duration{
		time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second,
		16 * time.Second, 32 * time.Second, 64 * time.Second, 128 * time.Second,
		256 * time.Second, 5 * time.Minute, 5 * time.Minute,
	} {
		// Alternate failed dials (0) and short-lived fake sockets (1s).
		backoff = nextReconnectBackoff(backoff, time.Duration(attempt%2)*time.Second)
		if backoff != want {
			t.Fatalf("attempt %d backoff = %v, want %v", attempt+1, backoff, want)
		}
	}
}

// **회귀 고정: 재접속 백오프는 흩어져야 한다.**
//
// 지터가 없으면 샤드들이 같은 박자로 재시도한다. LS 는 공인 IP 단위로 신규 연결을
// 제한하므로(2026-08-18 실측: 40 동시 연결 후 4분 30초 차단) 그 일제 재시도가
// 차단을 연장시킨다 — 이날 재접속 카운터가 0 → 36 까지 불어났다.
func TestJitteredBackoffSpreadsRetries(t *testing.T) {
	const base = 8 * time.Second
	seen := map[time.Duration]int{}
	for i := 0; i < 500; i++ {
		got := jitteredBackoff(base)
		if got < base/2 || got > base {
			t.Fatalf("지터는 [backoff/2, backoff] 안이어야 한다: %v (base %v)", got, base)
		}
		seen[got]++
	}
	// 값이 한 점에 몰리면 지터가 아니다(= 박자가 맞는다).
	if len(seen) < 50 {
		t.Fatalf("재시도가 흩어지지 않았다: 서로 다른 값 %d개뿐", len(seen))
	}
}

// 백오프 0 은 0 을 돌려준다(rand.Int63n(0) 은 패닉이므로 경계를 고정한다).
func TestJitteredBackoffHandlesZero(t *testing.T) {
	if got := jitteredBackoff(0); got != 0 {
		t.Fatalf("0 backoff 는 0 이어야 한다: %v", got)
	}
}

// 상한을 넘겨도 범위 안에 머문다.
func TestJitteredBackoffStaysWithinCap(t *testing.T) {
	got := jitteredBackoff(maxReconnectBackoff)
	if got < maxReconnectBackoff/2 || got > maxReconnectBackoff {
		t.Fatalf("상한 백오프의 지터 범위 위반: %v", got)
	}
}

// 기동 간격이 실제로 샤드를 시간에 흩어 놓는지 — 마지막 샤드까지의 지연.
//
// 샤드 수가 늘수록 동시 SYN 이 늘어나는 구조였으므로, 간격이 0 이면 이 계약이
// 깨진 것이다.
func TestConnectStaggerSpreadsShardStartup(t *testing.T) {
	if connectStagger <= 0 {
		t.Fatal("샤드 연결 간격이 0 이면 전부 동시에 SYN 을 낸다")
	}
	// 미장 전종목 규모(1,000종/소켓 → 13샤드 + 국장 14 = 27)에서 기동이
	// 현실적인 시간 안에 끝나야 한다 — 간격이 너무 크면 콜드스타트가 길어진다.
	if spread := time.Duration(27) * connectStagger; spread > 30*time.Second {
		t.Fatalf("27샤드 기동이 %v 나 걸린다 — 간격이 과하다", spread)
	}
}

// 혼자 끊긴 샤드는 종전 그대로 빨리 붙어야 한다 — 넓게 흩으면 그 샤드의 종목
// 1,500개가 장중에 몇 초를 통째로 잃는다.
func TestReconnectWaitLoneShardUnchanged(t *testing.T) {
	for i := 0; i < 200; i++ {
		got := reconnectWait(time.Second, 1)
		if got < 500*time.Millisecond || got > time.Second {
			t.Fatalf("lone shard wait %v outside the plain jitter band", got)
		}
	}
}

// 다 같이 끊기면(LS 의 일일 close 1000 "Bye") 기동과 같은 페이싱으로 흩어져야 한다.
// 종전에는 24샤드가 전부 0.5~1.0초 창에 몰려 ≈48연결/s 로 재시도했다.
func TestReconnectWaitMassDisconnectSpreads(t *testing.T) {
	const fleet = 24
	spread := reconnectStagger * fleet
	var early int
	for i := 0; i < 400; i++ {
		got := reconnectWait(time.Second, fleet)
		if got < 0 || got > spread {
			t.Fatalf("mass wait %v outside [0,%v]", got, spread)
		}
		if got < 500*time.Millisecond {
			early++
		}
	}
	// 균등 분포라면 0.5초 미만은 대략 500ms/7.2s ≈ 7%. 한 창에 몰리지 않는지만 본다.
	if early > 400/4 {
		t.Fatalf("%d/400 landed inside the old 0.5s window — not spread", early)
	}
}

// 백오프가 이미 넓어졌으면(연속 실패) 그 값을 좁히지 않는다.
func TestReconnectWaitKeepsLargeBackoff(t *testing.T) {
	got := reconnectWait(maxReconnectBackoff, 24)
	if got < maxReconnectBackoff/2 {
		t.Fatalf("large backoff must not be narrowed, got %v", got)
	}
}

// 분산 창이 백오프 하한 backoff/2 를 깨면 연속 실패 중에도 수십 ms 로 재시도한다.
func TestReconnectWaitNeverUndercutsHalfBackoff(t *testing.T) {
	const backoff = 4 * time.Second
	const peers = 24
	spread := reconnectStagger * peers
	if spread <= backoff {
		t.Skipf("spread %v <= backoff — 이 경로가 실행되지 않는 설정", spread)
	}
	seen := map[time.Duration]int{}
	for i := 0; i < 400; i++ {
		got := reconnectWait(backoff, peers)
		if got < backoff/2 || got > spread {
			t.Fatalf("wait %v outside [%v,%v]", got, backoff/2, spread)
		}
		seen[got]++
	}
	if len(seen) < 50 {
		t.Fatalf("재시도가 흩어지지 않았다: 서로 다른 값 %d개뿐", len(seen))
	}
}

// 4시간 즉시 거절 장기 무응답: 최악 하한(backoff/2) 기준 재시도 횟수가 상한 안이고,
// 초기 5회 간격과 폭주 경보 임계는 그대로다.
func TestLongOutageBackoffCapsRetryVolume(t *testing.T) {
	var backoff, elapsed time.Duration
	var first []time.Duration
	attempts := 0
	for elapsed < 4*time.Hour {
		backoff = nextReconnectBackoff(backoff, 0)
		if attempts < 5 {
			first = append(first, backoff)
		}
		elapsed += backoff / 2
		attempts++
	}
	if attempts > 110 {
		t.Fatalf("4시간 무응답 최악 재시도 %d회 > 110 (30초 상한이면 960회)", attempts)
	}
	for i, want := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second} {
		if first[i] != want {
			t.Fatalf("초기 백오프 %d = %v, want %v", i+1, first[i], want)
		}
	}
	if reconnectStormThreshold != 3 || reconnectStormWindow != 2*time.Minute {
		t.Fatalf("storm detector = %d/%v, want 3/2m", reconnectStormThreshold, reconnectStormWindow)
	}
}

func TestReconnectStormWarnsWhenEveryCoreShardCrossesThreshold(t *testing.T) {
	system := &Shard{id: 0, system: true}
	standby := &Shard{id: 1}
	worker := &Shard{id: 2, symbols: []Symbol{usSymbol("NAS", "AAPL")}}
	detector := newReconnectStormDetector([]*Shard{system, standby, worker})
	start := time.Date(2026, 9, 3, 0, 0, 0, 0, time.UTC)
	for attempt := 0; attempt < reconnectStormThreshold; attempt++ {
		for _, shard := range []*Shard{system, worker} {
			got := detector.Observe(shard, start.Add(time.Duration(attempt*3+shard.id)*time.Second))
			want := 0
			if attempt == reconnectStormThreshold-1 && shard == worker {
				want = 2
			}
			if got != want {
				t.Fatalf("attempt=%d shard=%d affected=%d want %d", attempt, shard.id, got, want)
			}
		}
	}
	if detector.Observe(system, start.Add(30*time.Second)) != 0 {
		t.Fatal("one storm must emit only one terminal warning")
	}
}

func TestReconnectStormRequiresEventsInsideWindow(t *testing.T) {
	system := &Shard{id: 0, system: true}
	worker := &Shard{id: 1, symbols: []Symbol{usSymbol("NAS", "AAPL")}}
	detector := newReconnectStormDetector([]*Shard{system, worker})
	start := time.Date(2026, 9, 3, 0, 0, 0, 0, time.UTC)
	for attempt := 0; attempt < reconnectStormThreshold; attempt++ {
		if detector.Observe(system, start.Add(time.Duration(attempt)*time.Second)) != 0 {
			t.Fatal("partial fleet must not trigger")
		}
	}
	for attempt := 0; attempt < reconnectStormThreshold; attempt++ {
		if detector.Observe(worker, start.Add(reconnectStormWindow+time.Duration(attempt+1)*time.Second)) != 0 {
			t.Fatal("non-overlapping shard reconnects must not trigger")
		}
	}
}
