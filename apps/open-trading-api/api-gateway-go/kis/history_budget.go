package kis

import (
	"context"
	"crypto/tls"
	"fmt"
	"math"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/internal/netdial"
)

type historyBudget struct {
	mu         sync.Mutex
	leased     bool
	foreground []*budgetWaiter
	background []*budgetWaiter
	err        error
	owner      *auth.Manager
	interval   time.Duration
	next       time.Time
}

// budgetWaiter is one blocked history page. The lease is handed to it by
// release; a buffered send keeps that handoff non-blocking under the lock and
// lets a canceled waiter consume and return an already-transferred lease.
type budgetWaiter struct{ granted chan struct{} }

type historyBackgroundKey struct{}

// WithHistoryBackground marks a history page as background work. Only lease
// ordering changes: one in-flight page and the configured interval remain.
func WithHistoryBackground(ctx context.Context) context.Context {
	return context.WithValue(ctx, historyBackgroundKey{}, true)
}

func isHistoryBackground(ctx context.Context) bool {
	background, _ := ctx.Value(historyBackgroundKey{}).(bool)
	return background
}

func collectionSetting(name string, fallback, upper float64) (float64, error) {
	s := os.Getenv(name)
	if s == "" {
		return fallback, nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 || v > upper {
		return 0, fmt.Errorf("invalid %s", name)
	}
	return v, nil
}

func newHistoryBudget(owner *auth.Manager) *historyBudget {
	p := &historyBudget{}
	rps, err := collectionSetting("KIS_COLLECTION_RPS", 10, 20)
	if err != nil {
		p.err = err
		return p
	}
	share, err := collectionSetting("KIS_PROD_COLLECTION_PERCENT", 50, 100)
	if err != nil {
		p.err = err
		return p
	}
	rate := rps * share / 100
	interval := math.Ceil(float64(time.Second) / rate)
	if math.IsInf(interval, 0) || interval >= float64(time.Duration(1<<63-1)) {
		p.err = fmt.Errorf("collection rate interval is not representable")
		return p
	}
	p.owner, p.interval = owner, time.Duration(interval)
	return p
}

// A key is leased through token preparation and the single business response.
// Its next deadline is set on release, so delayed token preparation, cancellation
// or simultaneous TRs cannot accumulate permits and then burst on that key.
// Foreground pages always receive a released lease before background ones.
func (p *historyBudget) acquire(ctx context.Context) (*historyBudget, error) {
	if p.err != nil {
		return nil, p.err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	background := isHistoryBackground(ctx)
	waiter := &budgetWaiter{granted: make(chan struct{}, 1)}

	p.mu.Lock()
	if !p.leased && (!background || len(p.foreground) == 0) {
		p.leased = true
		p.mu.Unlock()
		return p.ready(ctx)
	}
	if background {
		p.background = append(p.background, waiter)
	} else {
		p.foreground = append(p.foreground, waiter)
	}
	p.mu.Unlock()

	select {
	case <-ctx.Done():
		// release() may have handed the lease over just before cancellation.
		// If our entry is still queued it is removed; otherwise consume the
		// grant and pass it on so no waiter is starved.
		if !p.removeWaiter(waiter) {
			<-waiter.granted
			p.release()
		}
		return nil, ctx.Err()
	case <-waiter.granted:
		return p.ready(ctx)
	}
}

func (p *historyBudget) ready(ctx context.Context) (*historyBudget, error) {
	if err := ctx.Err(); err != nil {
		p.release()
		return nil, err
	}
	if err := p.owner.CollectionTokenReady(); err != nil {
		p.release()
		return nil, err
	}
	return p, nil
}

// removeWaiter reports whether the waiter was still queued. A false result
// means release() already transferred the lease to it.
func (p *historyBudget) removeWaiter(waiter *budgetWaiter) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for index, queued := range p.foreground {
		if queued == waiter {
			p.foreground = append(p.foreground[:index], p.foreground[index+1:]...)
			return true
		}
	}
	for index, queued := range p.background {
		if queued == waiter {
			p.background = append(p.background[:index], p.background[index+1:]...)
			return true
		}
	}
	return false
}

func (p *historyBudget) release() {
	p.next = time.Now().Add(p.interval)
	p.mu.Lock()
	defer p.mu.Unlock()
	// The lease itself stays held across a handoff, so at most one page is ever
	// in flight. Foreground waiters always win over queued background pages.
	var next *budgetWaiter
	if len(p.foreground) > 0 {
		next = p.foreground[0]
		p.foreground = p.foreground[1:]
	} else if len(p.background) > 0 {
		next = p.background[0]
		p.background = p.background[1:]
	}
	if next == nil {
		p.leased = false
		return
	}
	next.granted <- struct{}{}
}

func waitCollection(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Use the caller's mock transport, but harden real transports against Go's
// reused-connection GET retry and redirects. One logical attempt is one send.
func collectionHTTP(client *http.Client) *http.Client {
	copy := *client
	transport := client.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	if t, ok := transport.(*http.Transport); ok {
		t = t.Clone()
		t.DialContext = netdial.WrapDialContext(t.DialContext)
		t.DisableKeepAlives = true
		t.ForceAttemptHTTP2 = false
		// A clone of an already-used default transport may retain its h2 map.
		// Explicitly disable it so HTTP/2 GOAWAY retries cannot add a send.
		t.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
		copy.Transport = t
	}
	copy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &copy
}
