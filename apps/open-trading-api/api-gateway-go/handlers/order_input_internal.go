package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
)

const orderInputPurpose = "watchbot-input:v1"
const orderInputSignature = "X-Order-Input-Signature"

type orderInputKey struct{}
type trustedInputBounds struct {
	SessionEnd int64
	InputEnd   int64
	Reason     string
}
type orderInputEnvelope struct {
	Version    int             `json:"schema_version"`
	RequestID  string          `json:"request_id"`
	IssuedAt   int64           `json:"issued_at_utc"`
	SessionEnd int64           `json:"end_utc"`
	Market     string          `json:"market"`
	Provider   string          `json:"provider"`
	Profile    string          `json:"profile"`
	UserID     string          `json:"user_id"`
	InputEnd   int64           `json:"input_valid_until_utc"`
	Reason     string          `json:"input_validity_reason"`
	Order      json.RawMessage `json:"order"`
}
type orderInputRecord struct {
	Digest string `json:"request_digest"`
	Phase  string `json:"phase"`
	Status int    `json:"status,omitempty"`
	Body   []byte `json:"body,omitempty"`
}
type orderInputControl struct {
	root   string
	halted atomic.Bool
}

func inputUnknown(c *fiber.Ctx, status int, code string) error {
	return c.Status(status).JSON(fiber.Map{"status": "error", "code": code, "error_code": "result_indeterminate", "outcome": "outcome_unknown", "sent": nil, "message": "주문 전송 결과를 확인할 수 없습니다. 주문 내역을 확인해 주세요."})
}
func (s *orderInputControl) halt() {
	s.halted.Store(true)
	f, e := os.OpenFile(filepath.Join(s.root, "HALTED"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e == nil {
		_, _ = f.WriteString("order input replay evidence unavailable\n")
		_ = f.Sync()
		_ = f.Close()
	}
}
func syncInputDir(root string) error {
	f, e := os.Open(root)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}
func readInputRecord(path string) (*orderInputRecord, bool, error) {
	before, e := os.Lstat(path)
	if errors.Is(e, os.ErrNotExist) {
		return nil, false, nil
	}
	if e != nil {
		return nil, true, e
	}
	if !before.Mode().IsRegular() || before.Mode().Perm() != 0600 || before.Size() > 2*orderguard.MaxCommandBytes {
		return nil, true, errors.New("replay evidence invalid")
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, true, e
	}
	defer f.Close()
	after, e := f.Stat()
	if e != nil || !os.SameFile(before, after) {
		return nil, true, errors.New("replay evidence changed")
	}
	var r orderInputRecord
	decoder := json.NewDecoder(f)
	decoder.DisallowUnknownFields()
	if e = decoder.Decode(&r); e != nil {
		return nil, true, e
	}
	return &r, true, nil
}
func claimInputRecord(path string, r orderInputRecord) error {
	raw, e := json.Marshal(r)
	if e != nil {
		return e
	}
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	_, e = f.Write(raw)
	if e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	return syncInputDir(filepath.Dir(path))
}
func completeInputRecord(path string, r orderInputRecord) error {
	raw, e := json.Marshal(r)
	if e != nil {
		return e
	}
	if len(raw) > 2*orderguard.MaxCommandBytes {
		return errors.New("replay evidence too large")
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".input-result-")
	if e != nil {
		return e
	}
	name := f.Name()
	defer os.Remove(name)
	if e = f.Chmod(0600); e == nil {
		_, e = f.Write(raw)
	}
	if e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	if e = os.Rename(name, path); e != nil {
		return e
	}
	return syncInputDir(filepath.Dir(path))
}

// RegisterOrderInputInternal is outside /api and web-gateway explicitly denies
// /internal. Authentication covers the exact complete envelope, including both
// limits, issuance time and the stable attempt ID. No key/signature is logged.
func RegisterOrderInputInternal(app *fiber.App, d *Deps) {
	control := &orderInputControl{}
	if d.DataRoot == "" {
		control.halted.Store(true)
	} else {
		control.root = filepath.Join(d.DataRoot, "order-input-replay")
		if os.MkdirAll(control.root, 0700) != nil {
			control.halted.Store(true)
		}
		if info, e := os.Lstat(control.root); e != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
			control.halted.Store(true)
		}
		if _, e := os.Stat(filepath.Join(control.root, "HALTED")); e == nil {
			control.halted.Store(true)
		}
	}
	app.Post("/internal/watch-bot/order", func(c *fiber.Ctx) error {
		raw := append([]byte(nil), c.Body()...)
		if len(raw) > orderguard.MaxCommandBytes || d.FillStream == nil || len(d.FillStream.key) < 32 {
			return inputUnknown(c, 503, "order_input_auth_unavailable")
		}
		if !orderguard.Verify(d.FillStream.key, orderInputPurpose, raw, c.Get(orderInputSignature)) {
			return inputUnknown(c, 403, "order_input_auth_failed")
		}
		var envelope orderInputEnvelope
		if orderguard.StrictDecode(raw, &envelope) != nil || envelope.RequestID == "" || len(envelope.RequestID) > 256 {
			return inputUnknown(c, 400, "order_input_invalid")
		}
		if control.root == "" {
			return inputUnknown(c, 503, "order_input_evidence_unavailable")
		}
		path := filepath.Join(control.root, orderguard.Digest([]byte(envelope.RequestID))+".json")
		digest := orderguard.Digest(raw)
		replay := func() (bool, error) {
			r, exists, e := readInputRecord(path)
			if !exists {
				return false, nil
			}
			if e != nil || r.Digest != digest || r.Phase != "complete" || r.Status < 100 || r.Status > 599 {
				return true, inputUnknown(c, 409, "order_input_replay_pending")
			}
			c.Type("json")
			return true, c.Status(r.Status).Send(r.Body)
		}
		if done, e := replay(); done {
			return e
		}
		if control.halted.Load() {
			return inputUnknown(c, 503, "order_input_evidence_unavailable")
		}
		record := orderInputRecord{Digest: digest, Phase: "claimed"}
		if e := claimInputRecord(path, record); e != nil {
			if errors.Is(e, os.ErrExist) {
				if done, e := replay(); done {
					return e
				}
			}
			control.halt()
			return inputUnknown(c, 503, "order_input_evidence_unavailable")
		}
		finish := func() error {
			record.Phase = "complete"
			record.Status = c.Response().StatusCode()
			record.Body = append([]byte(nil), c.Response().Body()...)
			if completeInputRecord(path, record) != nil {
				control.halt()
				return inputUnknown(c, 503, "order_input_evidence_unavailable")
			}
			return nil
		}
		reject := func(code, message string) error {
			_ = c.Status(422).JSON(fiber.Map{"status": "error", "blocked": true, "sent": false, "phase": "admission_rejected", "code": code, "message": message})
			return finish()
		}
		now := n18Now(d).Unix()
		if envelope.Version != 1 || envelope.Profile != "prod" || (envelope.Provider != "kiwoom" && envelope.Provider != "ls" && envelope.Provider != "toss") || (envelope.Market != "kr" && envelope.Market != "us") || envelope.UserID == "" || len(envelope.UserID) > 128 || strings.ContainsAny(envelope.UserID, "\r\n\x00") {
			return reject("order_input_invalid", "내부 주문 요청을 확인할 수 없어 전송하지 않았습니다")
		}
		if envelope.IssuedAt <= 0 || envelope.IssuedAt < now-60 || envelope.IssuedAt > now+60 {
			return reject("order_input_auth_expired", "내부 주문 요청의 유효 시각이 지나 전송하지 않았습니다")
		}
		if envelope.SessionEnd <= 0 || envelope.InputEnd <= 0 || envelope.Reason != "decision_input" || orderguard.StrictJSON(envelope.Order) != nil || !bytes.HasPrefix(bytes.TrimSpace(envelope.Order), []byte("{")) {
			return reject("order_input_unavailable", "주문 판정 입력의 유효 시각을 확인할 수 없어 전송하지 않았습니다")
		}
		state := &orderguard.SubmissionState{}
		ctx := orderguard.WithSubmissionState(c.UserContext(), state)
		ctx = orderguard.WithSubmissionID(ctx, "watchbot-"+orderguard.Digest([]byte(envelope.RequestID)))
		c.SetUserContext(ctx)
		c.Locals(orderInputKey{}, trustedInputBounds{envelope.SessionEnd, envelope.InputEnd, envelope.Reason})
		c.Request().Header.Del("Cookie")
		c.Request().Header.Del("Origin")
		c.Request().Header.Del(orderInputSignature)
		c.Request().Header.Set("X-User-Id", envelope.UserID)
		c.Request().Header.Set("X-Trade-Mode", "prod")
		c.Request().Header.Set("X-Confirm-Live", "yes")
		c.Request().Header.Set("X-Execution-Broker", envelope.Provider)
		c.Request().Header.Set("X-Execution-Profile", envelope.Profile)
		c.Request().Header.SetContentType("application/json")
		c.Request().SetBody(envelope.Order)
		c.Request().URI().SetQueryString("execution_provider=" + envelope.Provider + "&execution_profile=" + envelope.Profile)
		target := "/api/domestic-stock/order/execute-prepared"
		if envelope.Market == "us" {
			target = "/api/overseas-stock/order/order"
			var order map[string]any
			_ = json.Unmarshal(envelope.Order, &order)
			if order["session"] == "daytime" {
				target = "/api/overseas-stock/order/daytime-order"
			}
		}
		c.Path(target)
		routeErr := c.RestartRouting()
		if routeErr != nil {
			_ = c.Status(500).JSON(fiber.Map{"status": "error", "message": "주문 처리 결과를 확인할 수 없습니다", "outcome": "outcome_unknown", "sent": nil})
		}
		var body map[string]any
		if json.Unmarshal(c.Response().Body(), &body) == nil && (c.Response().StatusCode() >= 400 || body["status"] == "error" || body["status"] == "blocked") {
			if !state.Dispatched.Load() {
				body["sent"] = false
				body["phase"] = "admission_rejected"
			} else if _, exists := body["sent"]; !exists {
				body["sent"] = nil
			}
			status := c.Response().StatusCode()
			_ = c.Status(status).JSON(body)
		}
		return finish()
	})
}
