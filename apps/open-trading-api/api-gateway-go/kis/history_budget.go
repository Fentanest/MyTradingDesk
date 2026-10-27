package kis

import (
	"context"
	"crypto/tls"
	"fmt"
	"math"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
)

type historyBudget struct {
	lease    chan struct{}
	err      error
	owner    *auth.Manager
	interval time.Duration
	next     time.Time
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
	p := &historyBudget{lease: make(chan struct{}, 1)}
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
func (p *historyBudget) acquire(ctx context.Context) (*historyBudget, error) {
	if p.err != nil {
		return nil, p.err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Hand off to blocked readers instead of racing every 10ms. A paginated
	// read must join the waiters again rather than repeatedly barging ahead.
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case p.lease <- struct{}{}:
	}
	if err := ctx.Err(); err != nil {
		<-p.lease
		return nil, err
	}
	if err := p.owner.CollectionTokenReady(); err != nil {
		<-p.lease
		return nil, err
	}
	return p, nil
}
func (p *historyBudget) release() {
	p.next = time.Now().Add(p.interval)
	<-p.lease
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
