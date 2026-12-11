package kis

import (
	"context"
	"fmt"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type minuteWaitContext struct {
	context.Context
	once    sync.Once
	waiting chan struct{}
}

func (c *minuteWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}
func TestMinuteCancelledLeaseWaitHasZeroPhysicalSendsAndReleasesOwner(t *testing.T) {
	var sends atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, time.Now().In(time.FixedZone("KST", 9*3600)).Add(time.Hour).Format("2006-01-02 15:04:05"))
			return
		}
		sends.Add(1)
		fmt.Fprint(w, `{"rt_cd":"0"}`)
	}))
	defer server.Close()
	owner := auth.NewManagerWithTokenCache(&config.Config{MyApp: "minute-fixture", MySec: "fixture", ProdUrl: server.URL}, t.TempDir())
	client := NewClient(owner)
	client.historyOnce.Do(func() { client.historyBudget = newHistoryBudget(owner) })
	client.historyBudget.holdForTest()
	parent, cancel := context.WithCancel(context.Background())
	probe := &minuteWaitContext{Context: parent, waiting: make(chan struct{})}
	done := make(chan error, 1)
	call := func(ctx context.Context) error {
		_, _, err := client.CallWithHeadersLimitBeforeSend(auth.WithKISOrigin(ctx, "history_cache"), "default", "prod", "GET", mk4KR, "FHKST03010100", map[string]string{"FID_PERIOD_DIV_CODE": "D"}, nil, nil, 1, nil)
		return err
	}
	go func() { done <- call(probe) }()
	<-probe.waiting
	cancel()
	if err := <-done; err == nil {
		t.Fatal("cancelled wait succeeded")
	}
	client.historyBudget.releaseForTest()
	if sends.Load() != 0 {
		t.Fatalf("physical sends=%d", sends.Load())
	}
	if err := call(context.Background()); err != nil {
		t.Fatal(err)
	}
	if sends.Load() != 1 {
		t.Fatal("independent request could not acquire released lease")
	}
}
