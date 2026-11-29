package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// 요구 19(복원): 동시 차트 탭과 재시도가 실제 조정기의 TR 간격을 지키고, 재시도마다 물리 전송이 간격을 다시 통과한다.
// 원문: bd4d1b29^ us_chart_lane.rs uc2_multi_chart_tabs_and_retry_share_tokens_per_tr,
//
//	ls_rest.rs uc2_retry_reenters_physical_budget_and_forwards_one_attempt. 사설 bucket 대신 조정기를 쓴다.
func TestRestoreR19ConcurrentChartTabsAndRetriesKeepTRInterval(t *testing.T) {
	// 실패(재시도) 경로와 성공 경로를 각각 확인한다. 두 탭 × 최대 3회 물리 전송(재시도 경로) / 탭당 1회(성공 경로).
	for _, tc := range []struct {
		name   string
		status int
		sends  int
	}{{"retries", 503, 6}, {"success", 200, 2}} {
		t.Run(tc.name, func(t *testing.T) { runR19(t, tc.status, tc.sends) })
	}
}

func runR19(t *testing.T, status, wantSends int) {
	// 간격은 읽기 응답 보호 간격(responseProtectionInterval=500ms)보다 길게 잡는다 — 그보다 짧으면 TR 간격을 없애도
	// 응답 보호가 같은 간격을 만들어 시험이 TR 간격을 가르지 못한다.
	const interval = 800 * time.Millisecond
	var mu sync.Mutex
	var sends, received []time.Time
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			_, _ = w.Write([]byte(`{"access_token":"token","expires_in":3600}`))
			return
		}
		mu.Lock()
		received = append(received, time.Now())
		mu.Unlock()
		if status != 200 {
			// 일반 5xx(http_5xx)로 일반 소비자 재시도(최대 3회)를 태운다. 유량 초과 응답(IGW00201→throttle)은 조정기가
			// 간격×(실패+1) 로 따로 미루므로 재시도가 TR 간격을 다시 통과하는지 가리지 못한다 — 여기서는 쓰지 않는다.
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"rsp_cd":"99999","rsp_msg":"temporary"}`))
			return
		}
		_, _ = w.Write([]byte(`{"rsp_cd":"00000"}`))
	}))
	defer server.Close()
	setTestLSCredentials(t, server.URL)
	c := newCoordinator(filepath.Join(t.TempDir(), "ledger.jsonl"), map[string]time.Duration{"oauth2-token": time.Millisecond, "g3204": interval}, nil)
	defer c.Close()
	egress, err := NewEgress(c, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// 전송 시각은 조정기 BeginSend 를 지나 client.Do 가 요청을 내보내는 지점(RoundTrip 진입, 단조 시계)에서 잰다.
	// 제품은 BeginSend 의 내구 기록 뒤 상태 갱신에서 nextAllowed=now+간격을 잡고 그때까지 같은 (키,TR) 허가를 막으며,
	// 그 뒤 client.Do 까지 대기하는 단계가 없다(egress.go Execute). 그래서 이 지점의 간격은 설정 간격 이상이어야 한다.
	base := egress.http.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	egress.http.Transport = mkTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/oauth2/token" {
			mu.Lock()
			sends = append(sends, time.Now())
			mu.Unlock()
		}
		return base.RoundTrip(r)
	})
	var wg sync.WaitGroup
	for tab := 0; tab < 2; tab++ {
		wg.Add(1)
		go func(tab int) {
			defer wg.Done()
			req := executeFixture("g3204", "interactive-market-data", map[string]any{"g3204InBlock": map[string]any{"symbol": "AAPL", "exchcd": "82"}})
			req.RequestID = "tab-" + string(rune('a'+tab))
			req.LogicalWorkID = req.RequestID
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			if _, err := egress.Execute(ctx, req); err != nil {
				t.Errorf("tab %d: %v", tab, err)
			}
		}(tab)
	}
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if len(sends) != wantSends || len(received) != wantSends {
		t.Fatalf("expected %d physical sends (tabs and their retries), sent %d received %d", wantSends, len(sends), len(received))
	}
	// 전송 기록은 잠금 안에서 시각을 잡아 덧붙이므로 이미 시간순이다.
	for i := 1; i < len(sends); i++ {
		// 보조 관측: 가짜 서버 수신 간격은 서버 처리 고루틴의 깨어남 지연이 섞여 단언에 쓰지 않는다.
		t.Logf("R19 send %d->%d: sent %v received %v (interval %v)", i-1, i, sends[i].Sub(sends[i-1]), received[i].Sub(received[i-1]), interval)
		// 잔여(r4 실측): 간격 기준점(BeginSend)이 실제 전송보다 부하 아래 최대 5.09ms 앞선다 — 수 ms 이내 실패는 이 잔여이지 수신 흔들림이 아니다, 문턱 완화로 닫지 않는다.
		if gap := sends[i].Sub(sends[i-1]); gap < interval {
			t.Fatalf("physical sends %d and %d started %v apart, below the %v TR interval", i-1, i, gap, interval)
		}
	}
}

// 요구 19 보조(복원): 호출 한도 응답(IGW00201→throttle) 뒤 같은 TR 의 다음 물리 전송은 조정기 백오프
// (간격×(연속 실패+1), coordinator.go applyReport)만큼 늦어진다. 재시도 대기(250ms·1s)·TR 간격·응답 보호(500ms)보다
// 긴 값이라 백오프가 빠지면 간격이 그 아래로 떨어진다. 전송 시각은 R19 와 같이 RoundTrip 진입(단조 시계)에서 잰다.
func TestRestoreR19ThrottleResponseBacksOffNextSend(t *testing.T) {
	const interval = 800 * time.Millisecond
	var mu sync.Mutex
	var sends []time.Time
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			_, _ = w.Write([]byte(`{"access_token":"token","expires_in":3600}`))
			return
		}
		w.WriteHeader(503)
		_, _ = w.Write([]byte(`{"rsp_cd":"IGW00201"}`))
	}))
	defer server.Close()
	setTestLSCredentials(t, server.URL)
	c := newCoordinator(filepath.Join(t.TempDir(), "ledger.jsonl"), map[string]time.Duration{"oauth2-token": time.Millisecond, "g3204": interval}, nil)
	defer c.Close()
	egress, err := NewEgress(c, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := egress.http.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	egress.http.Transport = mkTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/oauth2/token" {
			mu.Lock()
			sends = append(sends, time.Now())
			mu.Unlock()
		}
		return base.RoundTrip(r)
	})
	req := executeFixture("g3204", "interactive-market-data", map[string]any{"g3204InBlock": map[string]any{"symbol": "AAPL", "exchcd": "82"}})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := egress.Execute(ctx, req)
	if err != nil || out.Result != "throttle" || out.Attempts != 3 {
		t.Fatalf("expected three throttled physical attempts: %+v %v", out, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(sends) != 3 {
		t.Fatalf("expected 3 physical sends, got %d", len(sends))
	}
	// 전송 n 의 throttle 보고는 전송 n 뒤에 반영되고 다음 허가는 그 보고 시각+간격×(실패+1) 이후라 이 하한은 정확하다.
	for i := 1; i < len(sends); i++ {
		want := interval * time.Duration(i+1)
		if gap := sends[i].Sub(sends[i-1]); gap < want {
			t.Fatalf("send %d followed throttle %d after %v, below the %v backoff", i, i-1, gap, want)
		}
	}
}
