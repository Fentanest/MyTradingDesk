package handlers

import (
	"strings"
	"testing"
	"time"

	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
)

// R2-G2P: a paged read still running reaches the page DTO as "in progress n pages"
// even when the other currency was received (the account is returned without error).
func TestPortfolioInProgressSurvivesOtherCurrencySuccess(t *testing.T) {
	account := basePortfolioAccount("kiwoom", time.Now())
	err := readPortfolioMarketLegs(&account, []portfolioMarketLeg{
		{currency: "KRW", read: func() error { return &kiwoomPagesInProgress{Received: 3} }},
		{currency: "USD", read: func() error { account.AsOf = time.Now(); return nil }},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range account.Warnings {
		if strings.Contains(w, "KRW balance unavailable") {
			t.Fatalf("progress reported as failure: %v", account.Warnings)
		}
	}
	cache := portfoliomodel.OverviewCache{SchemaVersion: portfoliomodel.SchemaVersion,
		Overview: portfoliomodel.Overview{SchemaVersion: portfoliomodel.SchemaVersion, Accounts: []portfoliomodel.Account{account}}}
	page := portfolioPageFromCache(nil, cache, true, nil, time.Now())
	if len(page.Valuations) != 1 || len(page.Valuations[0].InProgress) != 1 || !strings.Contains(page.Valuations[0].InProgress[0], "KRW balance 3 pages") {
		t.Fatalf("in-progress lost before the DTO: %+v", page.Valuations)
	}
}
