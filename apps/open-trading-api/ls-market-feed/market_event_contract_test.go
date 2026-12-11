package main

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

// ls-market-event-contract.json is the cross-language source of truth. This
// binding test rejects a publisher/observer rename before a live US session.
const marketEventContractPath = "../contracts/ls-market-event-contract.json"

type marketEventContract struct {
	Events struct {
		Trade struct {
			Kind        string `json:"kind"`
			SymbolField string `json:"symbol_field"`
		} `json:"trade"`
		SubscriptionAck struct {
			Kind string `json:"kind"`
		} `json:"subscription_ack"`
		SubscriptionReject struct {
			Kind string `json:"kind"`
		} `json:"subscription_reject"`
	} `json:"events"`
	NasdaqObserver struct {
		TradeTR                  string   `json:"trade_tr"`
		RequiredListingExchanges []string `json:"required_listing_exchanges"`
	} `json:"nasdaq_observer"`
}

func loadMarketEventContract(t *testing.T) marketEventContract {
	t.Helper()
	raw, err := os.ReadFile(marketEventContractPath)
	if err != nil {
		t.Fatalf("시장 이벤트 계약을 읽을 수 없다: %v", err)
	}
	var contract marketEventContract
	if err := json.Unmarshal(raw, &contract); err != nil {
		t.Fatalf("시장 이벤트 계약 파싱 실패: %v", err)
	}
	return contract
}

func TestTradeAndSubscriptionEventsMatchContract(t *testing.T) {
	contract := loadMarketEventContract(t)
	snap := normalizeTrade("AAPL", "us-nasdaq", map[string]any{"ovsdate": "20260831"}, sessionStamp{}, "unified")
	if snap["kind"] != contract.Events.Trade.Kind || contract.Events.Trade.SymbolField != "shcode" {
		t.Fatalf("trade event mismatch: snapshot=%q contract=%+v", snap["kind"], contract.Events.Trade)
	}
	if contract.NasdaqObserver.TradeTR != overseasTradeTR {
		t.Fatalf("trade TR mismatch: implementation=%q contract=%q", overseasTradeTR, contract.NasdaqObserver.TradeTR)
	}
	if len(contract.NasdaqObserver.RequiredListingExchanges) != 3 ||
		contract.NasdaqObserver.RequiredListingExchanges[0] != "NASDAQ" ||
		contract.NasdaqObserver.RequiredListingExchanges[1] != "NYSE" ||
		contract.NasdaqObserver.RequiredListingExchanges[2] != "NYSE_ARCA" {
		t.Fatalf("required_listing_exchanges=%v", contract.NasdaqObserver.RequiredListingExchanges)
	}

	ack, ok := subscriptionStatusEvent(map[string]any{
		"tr_cd": overseasTradeTR, "tr_key": "82AAPL            ", "rsp_cd": registerOK,
	}, time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	if !ok || ack["kind"] != contract.Events.SubscriptionAck.Kind || ack["symbol"] != "AAPL" {
		t.Fatalf("subscription ACK mismatch: ok=%v event=%v", ok, ack)
	}
	reject, ok := subscriptionStatusEvent(map[string]any{
		"tr_cd": overseasTradeTR, "tr_key": "81IBM             ", "rsp_cd": "99999", "rsp_msg": "denied",
	}, time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	if !ok || reject["kind"] != contract.Events.SubscriptionReject.Kind || reject["symbol"] != "IBM" || reject["response_code"] != "99999" {
		t.Fatalf("subscription reject mismatch: ok=%v event=%v", ok, reject)
	}
}
