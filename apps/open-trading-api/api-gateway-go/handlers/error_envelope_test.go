package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/recover"
)

func TestStandardizeHTTPErrorsRepresentativeFixtures(t *testing.T) {
	// SW-INT2: an English body message reaches the screen as the status label;
	// the original stays in details and the log.
	fixtures := []struct {
		status int
		code   string
		label  string
	}{
		{400, "invalid_request", "요청 확인 필요"},
		{404, "not_found", "찾을 수 없음"},
		{409, "conflict", "상태 충돌"},
		{422, "validation_error", "입력 확인 필요"},
		{500, "internal_error", "처리 실패"},
	}
	for _, fixture := range fixtures {
		fixture := fixture
		t.Run(fixture.code, func(t *testing.T) {
			app := fiber.New()
			app.Use(StandardizeHTTPErrors)
			app.Get("/fixture", func(c *fiber.Ctx) error {
				return c.Status(fixture.status).JSON(fiber.Map{"detail": "fixture message"})
			})
			response, err := app.Test(httptest.NewRequest(http.MethodGet, "/fixture", nil), -1)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			var payload httpErrorEnvelope
			if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			if payload.Code != fixture.code || payload.Message != fixture.label || payload.Details == nil {
				t.Fatalf("unexpected envelope: %#v", payload)
			}
		})
	}
}

func TestStandardizeHTTPErrorsWrapsReturnedFiberErrors(t *testing.T) {
	app := fiber.New()
	app.Use(StandardizeHTTPErrors)
	app.Get("/fixture", func(*fiber.Ctx) error {
		return fiber.NewError(fiber.StatusConflict, "busy")
	})

	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/fixture", nil), -1)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var payload httpErrorEnvelope
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if payload.Code != "conflict" || payload.Message != "상태 충돌" {
		t.Fatalf("unexpected envelope: %#v", payload)
	}
}

func TestSWINT2PublicErrorMessageKeepsKoreanAndDropsHTTPFragments(t *testing.T) {
	for _, tc := range []struct {
		status        int
		message, want string
	}{
		{502, "조회 실패", "조회 실패"},
		{502, "시세 조회 실패 (HTTP 503)", "시세 조회 실패"},
		{502, "community media upstream returned HTTP 500", "조회 실패"},
		{418, "teapot", "요청 실패"},
		{502, "코어엔진 차트 조회 실패: connection refused", "코어엔진 차트 조회 실패"},
		{503, "AAPL: 주문 거부", "AAPL: 주문 거부"},
		{502, "작업 시작: golden cross with volume", "작업 시작: golden cross with volume"},
		{502, "지표: ma(period=20)", "지표: ma(period=20)"},
		{502, "감시 실행 오류: error sending request for url (http://api-gateway:8080/api/orders)", "감시 실행 오류"},
		{502, "조회 실패: upstream status=500 body=oops", "조회 실패"},
		{502, "시세 조회 실패: dial tcp 10.0.0.1:443: i/o timeout", "시세 조회 실패"},
		{502, "KRX 시세 조회 실패", "KRX 시세 조회 실패"},
	} {
		if got := publicErrorMessage(tc.status, tc.message); got != tc.want {
			t.Errorf("publicErrorMessage(%d, %q)=%q want %q", tc.status, tc.message, got, tc.want)
		}
	}
}

func TestStandardizeHTTPErrorsWrapsRecoveredPanics(t *testing.T) {
	app := fiber.New()
	app.Use(StandardizeHTTPErrors)
	app.Use(recover.New())
	app.Get("/panic", func(*fiber.Ctx) error {
		panic("fixture panic")
	})

	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/panic", nil), -1)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var payload httpErrorEnvelope
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != fiber.StatusInternalServerError || payload.Code != "internal_error" || payload.Message == "" {
		t.Fatalf("unexpected panic envelope: status=%d payload=%#v", response.StatusCode, payload)
	}
}

func TestStandardizeHTTPErrorsPreservesExplicitBrokerBody(t *testing.T) {
	app := fiber.New()
	app.Use(StandardizeHTTPErrors)
	app.Get("/fixture", func(c *fiber.Ctx) error {
		preserveBrokerError(c)
		return c.Status(fiber.StatusBadGateway).SendString(`{"error":"broker raw"}`)
	})

	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/fixture", nil), -1)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var payload map[string]any
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if payload["error"] != "broker raw" || payload["code"] != nil {
		t.Fatalf("broker body changed: %#v", payload)
	}
}

func TestWriteErrorEnvelopeNeverDropsMessage(t *testing.T) {
	app := fiber.New()
	app.Get("/fixture", func(c *fiber.Ctx) error {
		return writeErrorEnvelope(c, fiber.StatusInternalServerError, "", errors.New("ignored"))
	})
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/fixture", nil), -1)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var payload httpErrorEnvelope
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if payload.Message == "" {
		t.Fatal("message must be present")
	}
}

func TestSWINT2OrderMutationEnvelopeKeepsItsMessage(t *testing.T) {
	app := fiber.New()
	app.Use(StandardizeHTTPErrors)
	app.Get("/order", func(c *fiber.Ctx) error {
		return c.Status(fiber.StatusBadGateway).JSON(fiber.Map{"status": "error", "message": "dial tcp: connection refused", "hint": "주문 연결에 실패했습니다 · 잠시 후 다시 시도해 주세요.", "error_code": "upstream_unreachable"})
	})
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/order", nil), -1)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var payload map[string]any
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if details, _ := payload["details"].(map[string]any); payload["message"] != "dial tcp: connection refused" && (details == nil || details["message"] != "dial tcp: connection refused") {
		t.Fatalf("payload=%v", payload)
	}
}
