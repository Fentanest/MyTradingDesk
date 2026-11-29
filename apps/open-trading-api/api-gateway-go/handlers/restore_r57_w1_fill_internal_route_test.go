package handlers

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

// R57 행 4(복원): 내부 체결 통보 경로는 루트 app 에만 있고 /api 그룹 밖이다.
// 원문(717808c0^ fill_stream_contracts.py): main.go 가 RegisterFillStreamInternal 을 /api 그룹보다 앞서 등록,
// api.Get(fillStreamPath) 는 없음. 소스 문자열 대신 실제 fiber 앱에 올려 HTTP 로 단언한다:
// 루트 경로는 서명 검증(미서명 403, 유효 서명은 핸들러까지 도달), /api 아래 같은 경로는 올바른 서명이어도 404.
func TestRestoreR57FillStreamInternalRouteIsOutsideAPIGroup(t *testing.T) {
	key := bytes.Repeat([]byte("k"), 32)
	keyPath := t.TempDir() + "/fill-key"
	if err := os.WriteFile(keyPath, key, 0600); err != nil {
		t.Fatal(err)
	}
	d := &Deps{FillStream: NewFillStreamControl(keyPath)}
	d.FillStream.Now = func() time.Time { return time.Unix(1_800_000_000, 0) }

	app := fiber.New()
	RegisterFillStreamInternal(app, d) // main.go 와 같은 순서: /api 그룹보다 먼저, 루트 app 에
	api := app.Group("/api")
	api.Get("/ping", func(c *fiber.Ctx) error { return c.SendString("ok") })

	const query = "provider=ls%26kis" // 서명 통과 뒤 provider 검증에서 400 으로 멈춘다(버스 접근 전)
	get := func(path string, signed bool) int {
		req := httptest.NewRequest("GET", path+"?"+query, nil)
		if signed {
			req.Header.Set(fillTimestampHeader, "1800000000")
			req.Header.Set(fillSignatureHeader, FillStreamSign(key, "GET", path, query, "1800000000"))
		}
		resp, err := app.Test(req, testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}

	if got := get(fillStreamPath, false); got != http.StatusForbidden {
		t.Fatalf("unsigned internal fill stream = %d, want 403", got)
	}
	if got := get(fillStreamPath, true); got != http.StatusBadRequest {
		t.Fatalf("signed internal fill stream did not reach handler: %d, want 400", got)
	}
	for _, path := range []string{"/api" + fillStreamPath, "/api/fills/stream"} {
		for _, signed := range []bool{false, true} {
			if got := get(path, signed); got != http.StatusNotFound {
				t.Fatalf("%s signed=%v = %d, want 404 (route must not exist under /api)", path, signed, got)
			}
		}
	}
	if got := get("/api/ping", false); got != http.StatusOK {
		t.Fatalf("control /api route = %d", got)
	}
}
