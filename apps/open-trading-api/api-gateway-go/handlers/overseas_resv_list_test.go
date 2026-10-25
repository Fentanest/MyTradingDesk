package handlers

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	authpkg "github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
)

func TestOverseasResvListCountryTR(t *testing.T) {
	type request struct {
		trID  string
		query url.Values
	}
	captured := make(chan request, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/oauth2/tokenP":
			_, _ = io.WriteString(w, `{"access_token":"fixture-token","access_token_token_expired":"`+time.Now().In(kstZone).Add(2*time.Hour).Format("2006-01-02 15:04:05")+`"}`)
		case "/uapi/overseas-stock/v1/trading/order-resv-list":
			captured <- request{r.Header.Get("tr_id"), r.URL.Query()}
			_, _ = io.WriteString(w, `{"rt_cd":"0","output":[]}`)
		default:
			t.Errorf("unexpected mock path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	manager := authpkg.NewManager(&config.Config{MyApp: "fixture-app", MySec: "fixture-secret", ProdUrl: server.URL})
	client := kis.NewClient(manager)
	manager.SetOutboundObserver(func(observation authpkg.OutboundObservation) { client.ObserveAuthOutbound(observation) })
	app := fiber.New()
	RegisterOverseasStockAccountGenerated(app.Group("/account"), &Deps{Auth: manager, KIS: client})
	for _, tc := range []struct{ name, country, exchange, want string }{
		{"inferred_us", "", "NASD", "TTTT3039R"},
		{"inferred_asia", "", "SEHK", "TTTS3014R"},
		{"unknown_exchange", "", "UNKNOWN", "TTTT3039R"},
		{"explicit_asia", "asia", "SEHK", "TTTS3014R"},
		{"explicit_us", "us", "NASD", "TTTT3039R"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query := "execution_provider=kis&mode=prod&OVRS_EXCG_CD=" + tc.exchange +
				"&CANO=12345678&ACNT_PRDT_CD=01&INQR_STRT_DT=20260101&INQR_END_DT=20260102&INQR_DVSN_CD=00"
			if tc.country != "" {
				query += "&nat_dv=" + tc.country
			}
			response, err := app.Test(httptest.NewRequest(http.MethodGet, "/account/order-resv-list?"+query, nil), testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusOK {
				body, _ := io.ReadAll(response.Body)
				t.Fatalf("status=%d body=%s", response.StatusCode, body)
			}
			select {
			case got := <-captured:
				if got.trID != tc.want {
					t.Fatalf("TR=%s, want %s", got.trID, tc.want)
				}
				if got.query.Get("OVRS_EXCG_CD") != tc.exchange || got.query.Has("nat_dv") {
					t.Fatalf("unexpected broker query: %v", got.query)
				}
			default:
				t.Fatal("no mock KIS request")
			}
		})
	}
}
