package handlers

// PLAN.md §3.2–3.4 HTTP surface: internal watch-bot HMAC endpoints, the public
// read-only desk status, and the operator-only close/resume surface. Every
// response is short Korean labels or a stable code; broker codes, HTTP codes,
// trace IDs and account identifiers never appear in the public projections.

import (
	"context"
	"errors"
	"strings"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
)

func reconcileErrorResponse(c *fiber.Ctx, err error) error {
	var blocked *ReconcileBlocked
	var reconcileErr *ReconcileError
	switch {
	case errors.As(err, &blocked):
		return writeJSONStatus(c, fiber.StatusConflict, fiber.Map{
			"status": "blocked", "registered": false, "blocked": true, "code": blocked.Code, "message": blocked.Message,
		})
	case errors.As(err, &reconcileErr):
		return writeJSONStatus(c, fiber.StatusUnprocessableEntity, fiber.Map{
			"status": "error", "code": reconcileErr.Code, "message": reconcileErr.Message,
		})
	case errors.Is(err, ErrReconcileNotFound):
		return writeJSONStatus(c, fiber.StatusNotFound, fiber.Map{"status": "error", "code": "reconcile_operation_not_found", "message": "대사 건을 찾을 수 없습니다"})
	case errors.Is(err, ErrReconcileConflict):
		return writeJSONStatus(c, fiber.StatusConflict, fiber.Map{"status": "error", "resumable": false, "code": "reconcile_generation_mismatch", "message": "그 사이 새 불명·정지가 발생해 재개할 수 없습니다"})
	default:
		return writeJSONStatus(c, fiber.StatusServiceUnavailable, fiber.Map{"status": "error", "code": "reconcile_unavailable", "message": "대사 원장을 사용할 수 없습니다"})
	}
}

func reconcileService(d *Deps) *OrderReconcileService {
	if d == nil {
		return nil
	}
	return d.OrderReconcile
}

// RegisterOrderReconcileInternal registers the watch-bot pull/push contract.
func RegisterOrderReconcileInternal(app *fiber.App, d *Deps) {
	verify := func(c *fiber.Ctx, raw []byte) bool {
		if d == nil || d.FillStream == nil || len(d.FillStream.key) < 32 {
			return false
		}
		signature := strings.Clone(c.Get(orderInputSignature))
		return orderguard.Verify(d.FillStream.key, orderInputPurpose, raw, signature)
	}
	app.Post("/internal/watch-bot/order-reconcile/register", func(c *fiber.Ctx) error {
		raw := append([]byte(nil), c.Body()...)
		if !verify(c, raw) {
			return c.SendStatus(fiber.StatusForbidden)
		}
		svc := reconcileService(d)
		if svc == nil || !svc.Writable() {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"registered": false, "code": "reconcile_unavailable"})
		}
		var in ReconcileRegisterInput
		if orderguard.StrictDecode(raw, &in) != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"registered": false, "code": "invalid_reconcile_register"})
		}
		op, err := svc.Register(in)
		if err != nil {
			return reconcileErrorResponse(c, err)
		}
		return c.JSON(fiber.Map{"registered": true, "operation_id": op.OperationID, "revision": op.Revision})
	})
	app.Post("/internal/watch-bot/order-reconcile/result", func(c *fiber.Ctx) error {
		raw := append([]byte(nil), c.Body()...)
		if !verify(c, raw) {
			return c.SendStatus(fiber.StatusForbidden)
		}
		svc := reconcileService(d)
		if svc == nil || !svc.Writable() {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"recorded": false, "code": "reconcile_unavailable"})
		}
		var in ReconcileResultInput
		if orderguard.StrictDecode(raw, &in) != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"recorded": false, "code": "invalid_reconcile_result"})
		}
		op, err := svc.RecordResult(in)
		if err != nil {
			return reconcileErrorResponse(c, err)
		}
		return c.JSON(fiber.Map{"recorded": true, "operation_id": op.OperationID, "revision": op.Revision, "state": op.State})
	})
	app.Post("/internal/watch-bot/order-reconcile/unregistered-cancel", func(c *fiber.Ctx) error {
		raw := append([]byte(nil), c.Body()...)
		if !verify(c, raw) {
			return c.SendStatus(fiber.StatusForbidden)
		}
		svc := reconcileService(d)
		if svc == nil || !svc.Writable() {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"recorded": false, "code": "reconcile_unavailable"})
		}
		var in ReconcileUnregisteredCancelInput
		if orderguard.StrictDecode(raw, &in) != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"recorded": false, "code": "invalid_reconcile_register"})
		}
		if strings.TrimSpace(in.AccountRef) == "" {
			in.AccountRef = d.reconcileAccountRef(in.Provider, in.Profile)
		}
		if err := svc.RegisterUnregisteredCancel(in); err != nil {
			return reconcileErrorResponse(c, err)
		}
		return c.JSON(fiber.Map{"recorded": true, "operation_id": in.OperationID})
	})
	app.Get("/internal/watch-bot/order-reconcile/pending", func(c *fiber.Ctx) error {
		if !verify(c, []byte(c.Request().URI().QueryString())) {
			return c.SendStatus(fiber.StatusForbidden)
		}
		svc := reconcileService(d)
		if svc == nil || !svc.Writable() {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"operations": []any{}})
		}
		ops := svc.Pending(c.Query("user_id"), c.Query("job_id"), c.Query("provider"), c.Query("profile"), c.Query("market"))
		return c.JSON(fiber.Map{"operations": ops})
	})
	app.Post("/internal/watch-bot/order-reconcile/ack", func(c *fiber.Ctx) error {
		raw := append([]byte(nil), c.Body()...)
		if !verify(c, raw) {
			return c.SendStatus(fiber.StatusForbidden)
		}
		svc := reconcileService(d)
		if svc == nil || !svc.Writable() {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"acked": false, "code": "reconcile_unavailable"})
		}
		var in struct {
			OperationID string `json:"operation_id"`
			ReconcileOwnerAck
		}
		if orderguard.StrictDecode(raw, &in) != nil || in.OperationID == "" {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"acked": false, "code": "invalid_reconcile_ack"})
		}
		if err := svc.Ack(in.ReconcileOwnerAck, in.OperationID); err != nil {
			return reconcileErrorResponse(c, err)
		}
		return c.JSON(fiber.Map{"acked": true, "operation_id": in.OperationID})
	})
}

// RegisterOrderReconcilePublic registers the read-only desk API (both markets).
func RegisterOrderReconcilePublic(g fiber.Router, d *Deps) {
	g.Get("/reconcile/status", func(c *fiber.Ctx) error {
		svc := reconcileService(d)
		if svc == nil {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"status": "error", "message": "대사 상태를 사용할 수 없습니다"})
		}
		provider := executionProvider(c, d)
		profile := executionProfile(c, d)
		market := strings.ToLower(strings.TrimSpace(c.Query("market")))
		if market != "us" {
			market = "kr"
		}
		// A read-only query never depends on calendar, session window or HALT.
		return c.JSON(svc.Status(provider, profile, d.reconcileAccountRef(provider, profile), market))
	})
	g.Post("/reconcile/refresh", func(c *fiber.Ctx) error {
		svc := reconcileService(d)
		if svc == nil || !svc.Writable() || svc.runner == nil {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"status": "error", "message": "대사 조회를 사용할 수 없습니다"})
		}
		provider := executionProvider(c, d)
		profile := executionProfile(c, d)
		market := strings.ToLower(strings.TrimSpace(c.Query("market")))
		if market != "us" {
			market = "kr"
		}
		accountRef := d.reconcileAccountRef(provider, profile)
		ctx, cancel := context.WithTimeout(c.UserContext(), 20*time.Second)
		defer cancel()
		_ = svc.runner.Trigger(ctx, provider, profile, accountRef, market)
		return c.JSON(fiber.Map{"status": "success", "triggered": true})
	})
}

// RegisterOrderReconcileAdmin registers the operator-only close/resume/list/run
// surface. It is mounted below deps.Operator.RequireOperator in main.
func RegisterOrderReconcileAdmin(g fiber.Router, d *Deps) {
	g.Get("/order-reconcile/operations", func(c *fiber.Ctx) error {
		svc := reconcileService(d)
		if svc == nil || !svc.Writable() {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"status": "error", "code": "reconcile_unavailable"})
		}
		ops, locks, halts := svc.AdminOperationsDTO(c.Query("provider"), c.Query("profile"), c.Query("market"), c.Query("status"))
		return c.JSON(fiber.Map{
			"server_time":      time.Now().UTC().Format(time.RFC3339),
			"connection_halts": halts,
			"symbol_locks":     locks,
			"operations":       ops,
		})
	})
	g.Post("/order-reconcile/run", func(c *fiber.Ctx) error {
		svc := reconcileService(d)
		if svc == nil || !svc.Writable() || svc.runner == nil {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"status": "error", "code": "reconcile_unavailable"})
		}
		var body struct {
			Provider    string `json:"provider"`
			Profile     string `json:"profile"`
			Market      string `json:"market"`
			Symbol      string `json:"symbol"`
			OperationID string `json:"operation_id"`
		}
		if err := c.BodyParser(&body); err != nil || body.Provider == "" || body.Profile == "" || (body.Market != "kr" && body.Market != "us") {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"status": "error", "code": "invalid_reconcile_run"})
		}
		accountRef := d.reconcileAccountRef(body.Provider, body.Profile)
		ctx, cancel := context.WithTimeout(c.UserContext(), 25*time.Second)
		defer cancel()
		err := svc.runner.Trigger(ctx, body.Provider, body.Profile, accountRef, body.Market)
		return c.JSON(fiber.Map{"status": "success", "complete": err == nil, "query_error_label": map[bool]any{true: nil, false: "내역 확인 실패"}[err == nil]})
	})
	g.Post("/order-reconcile/operations/:id/close", func(c *fiber.Ctx) error {
		svc := reconcileService(d)
		if svc == nil || !svc.Writable() {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"status": "error", "code": "reconcile_unavailable"})
		}
		var body ReconcileCloseInput
		if err := c.BodyParser(&body); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"status": "error", "code": "invalid_reconcile_close"})
		}
		// A browser-supplied verified flag is ignored: the server re-verifies the
		// private evidence bytes and hash itself.
		op, err := svc.CloseOperation(d, c.Params("id"), body)
		if err != nil {
			return reconcileErrorResponse(c, err)
		}
		return c.JSON(fiber.Map{"status": "success", "operation_id": op.OperationID, "reconcile_status": op.ReconcileStatus(), "resumable": op.ReconcileDecision != nil && op.ReconcileDecision.Status == reconcileStatusOperatorClosed})
	})
	g.Post("/order-reconcile/resume", func(c *fiber.Ctx) error {
		svc := reconcileService(d)
		if svc == nil || !svc.Writable() {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"status": "error", "code": "reconcile_unavailable"})
		}
		var body ReconcileResumeInput
		if err := c.BodyParser(&body); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"status": "error", "code": "invalid_reconcile_resume"})
		}
		if err := svc.Resume(body); err != nil {
			return reconcileErrorResponse(c, err)
		}
		return c.JSON(fiber.Map{"status": "success", "resumed": true})
	})
}

// reconcileAccountRef is the non-secret account scope. When no raw account
// identifier is available it still separates provider/profile deterministically
// and never exposes a secret.
func (d *Deps) reconcileAccountRef(provider, profile string) string {
	if d != nil && d.OrderAccountRef != nil {
		if v := strings.TrimSpace(d.OrderAccountRef(provider, profile)); v != "" {
			return v
		}
	}
	return d.OrderReconcile.AccountRef(provider, profile, "")
}

// DefaultOrderAccountRef derives the non-secret account scope (16-hex hash)
// from the configured broker account. Raw account numbers are never stored or
// returned; "" lets reconcileAccountRef fall back.
func DefaultOrderAccountRef(d *Deps) func(provider, profile string) string {
	return func(provider, profile string) string {
		if d == nil {
			return ""
		}
		var cfg *config.Config
		if d.Auth != nil {
			cfg = d.Auth.Config()
		}
		switch provider {
		case "kis":
			if cfg == nil {
				return ""
			}
			if acct, prod := acctNumbers(cfg, profile); acct != "" {
				return d.OrderReconcile.AccountRef("kis", profile, acct+"|"+prod)
			}
		case "kiwoom":
			if cfg == nil {
				return ""
			}
			if acct, prod, err := cfg.KiwoomAccountFor(profile); err == nil && acct != "" {
				return d.OrderReconcile.AccountRef("kiwoom", profile, acct+"|"+prod)
			}
		case "ls":
			if cfg == nil {
				return ""
			}
			if acct, _, err := cfg.LSAccountFor(profile); err == nil && acct != "" {
				return d.OrderReconcile.AccountRef("ls", profile, acct)
			}
		case "toss":
			if d.Toss != nil {
				return d.Toss.CachedAccountRef(profile, func(raw string) string { return d.OrderReconcile.AccountRef("toss", profile, raw) })
			}
		}
		return ""
	}
}
