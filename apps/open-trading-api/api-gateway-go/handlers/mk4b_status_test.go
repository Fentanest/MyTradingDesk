package handlers

import (
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/credentialstatus"
	"testing"
)

func TestMK4bGatewayCredentialStatus(t *testing.T) {
	cfg := &config.Config{MyApp: "prod", MySec: "sec"}
	recorder := credentialstatus.New(t.TempDir())
	for id, result := range map[string]string{"kis:prod": "success", "kis:collection:2": "broker_failure"} {
		if err := recorder.Record("api-gateway", id, "business", result); err != nil {
			t.Fatal(err)
		}
	}
	items := gatewayCredentialStatus(&Deps{Auth: auth.NewManager(cfg), CredentialRecorder: recorder})
	foundProd := false
	for _, item := range items {
		if item["id"] == "kis:collection:2" {
			t.Fatal("retired credential exposed")
		}
		if item["id"] == "kis:prod" {
			foundProd = true
			if item["last_result_class"] != "success" || item["configured"] != true {
				t.Fatal("PROD contaminated")
			}
		}
	}
	if !foundProd {
		t.Fatal("PROD status missing")
	}
}
