package handlers

// Default read-only ReconcilePageSource (PLAN.md §3, runner). It reuses the
// existing KIS/Kiwoom domestic page readers: one physical call per page, no
// hidden retry, every page kept as native bytes and preserved through
// reconcile.PreservePage. Providers/markets without a verified reader return an
// explicit incomplete result, so their operations stay unresolved and the
// previous facts are preserved; nothing is guessed from an absence.

import (
	"context"
	"errors"
	"sort"
	"time"

	authpkg "github.com/koreainvestment/open-trading-api/api-gateway-go/auth"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/fentanest/mytradingdesk/order-guard-go/reconcile"
)

type brokerReconcileSource struct {
	d   *Deps
	svc *OrderReconcileService
}

func NewBrokerReconcileSource(d *Deps, svc *OrderReconcileService) ReconcilePageSource {
	return &brokerReconcileSource{d: d, svc: svc}
}

func (b *brokerReconcileSource) Fetch(ctx context.Context, provider, profile, accountRef, market string) (ReconcileFetchResult, error) {
	unsupported := ReconcileFetchResult{ErrorLabel: "이 증권사 내역 조회 준비 중"}
	if market != "kr" || profile != "prod" || (provider != "kis" && provider != "kiwoom") || b.d == nil || b.d.Auth == nil || b.d.Auth.Config() == nil {
		return unsupported, errors.New("reconcile reader unsupported for this provider/market")
	}
	contract, err := loadReconcileContract()
	if err != nil {
		return ReconcileFetchResult{ErrorLabel: "대사 계약 확인 실패"}, err
	}
	account, product := "", ""
	if provider == "kis" {
		account, product = acctNumbers(b.d.Auth.Config(), "prod")
	} else {
		account, product = b.d.Auth.Config().KiwoomProdAccount, b.d.Auth.Config().KiwoomProductCode
		if product == "" {
			product = "01"
		}
	}
	if account == "" || (accountRef != orderguard.AccountRef(provider, profile, account+"|"+product) &&
		accountRef != orderguard.AccountRef(provider, profile, account) &&
		accountRef != b.d.reconcileAccountRef(provider, profile)) {
		return ReconcileFetchResult{ErrorLabel: "계좌 확인 실패"}, errors.New("reconcile account mismatch")
	}
	type target struct{ symbol, date string }
	targets := map[target]bool{}
	b.svc.mu.Lock()
	for _, op := range b.svc.operationsInScope(provider, profile, accountRef, market) {
		st := op.ReconcileStatus()
		if st != reconcileStatusUnresolved && st != reconcileStatusOperatorClosed {
			continue
		}
		date := op.TradingDate
		if date == "" {
			date = time.Now().In(kstZone).Format("20060102")
		}
		targets[target{op.Symbol, date}] = true
	}
	b.svc.mu.Unlock()
	ordered := make([]target, 0, len(targets))
	for t := range targets {
		ordered = append(ordered, t)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].symbol+ordered[i].date < ordered[j].symbol+ordered[j].date })

	out := ReconcileFetchResult{Scope: provider + "|" + profile + "|" + accountRef + "|" + market}
	seen := map[string]bool{}
	add := func(profileName string, native [][]byte) error {
		for _, raw := range native {
			digest := orderguard.Digest(raw)
			if seen[digest] {
				return errors.New("reconcile query repeated a page")
			}
			seen[digest] = true
			page, perr := reconcile.PreservePage(contract, profileName, raw)
			if perr != nil {
				return perr
			}
			out.Pages = append(out.Pages, page)
		}
		return nil
	}
	kisCtx := authpkg.WithKISOrigin(ctx, "execution")
	for _, t := range ordered {
		scope := stopScope{User: "reconcile", Job: "reconcile", Provider: provider, Profile: profile, Account: account, Symbol: t.symbol, TradingDate: t.date}
		var (
			pending, history [][]byte
			pName, hName     string
		)
		if provider == "kis" {
			pName, hName = "kis_kr_possible", "kis_kr_history"
			pending, err = kisStopPages(kisCtx, b.d, scope, false, "")
			if err == nil {
				if aerr := add(pName, pending); aerr != nil {
					err = aerr
				}
			}
			for _, venue := range []string{"KRX", "NXT"} {
				if err != nil {
					break
				}
				history, err = kisStopPages(kisCtx, b.d, scope, true, venue)
				if err == nil {
					err = add(hName, history)
				}
			}
		} else {
			pName, hName = "kiwoom_kr_pending", "kiwoom_kr_history"
			pending, err = kiwoomStopPages(ctx, b.d, scope, false, "")
			if err == nil {
				err = add(pName, pending)
			}
			for _, venue := range []string{"KRX", "NXT"} {
				if err != nil {
					break
				}
				history, err = kiwoomStopPages(ctx, b.d, scope, true, venue)
				if err == nil {
					err = add(hName, history)
				}
			}
		}
		if err != nil {
			out.ErrorLabel = "내역 확인 실패"
			return out, err
		}
	}
	out.Complete = len(out.Pages) > 0
	return out, nil
}
