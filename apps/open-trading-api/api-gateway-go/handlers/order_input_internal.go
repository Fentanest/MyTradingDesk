package handlers

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
)

const orderInputFreshnessSeconds int64 = 60

const orderInputPurpose = "watchbot-input:v1"
const orderInputSignature = "X-Order-Input-Signature"

type orderInputKey struct{}
type orderInputRoundtripKey struct{}

const orderInputRPCField = "_watch_bot_order_input"

type orderInputRoundtrip struct {
	RawBase64 string `json:"raw_base64"`
	Signature string `json:"signature"`
}
type trustedInputBounds struct {
	SessionEnd int64
	InputEnd   int64
	Reason     string
}
type orderInputEnvelope struct {
	Version     int             `json:"schema_version"`
	RequestID   string          `json:"request_id"`
	IssuedAt    int64           `json:"issued_at_utc"`
	SessionEnd  int64           `json:"end_utc"`
	Market      string          `json:"market"`
	Provider    string          `json:"provider"`
	Profile     string          `json:"profile"`
	UserID      string          `json:"user_id"`
	InputEnd    int64           `json:"input_valid_until_utc"`
	Reason      string          `json:"input_validity_reason"`
	OperationID string          `json:"operation_id,omitempty"`
	Order       json.RawMessage `json:"order"`
}
type orderInputRecord struct {
	RetainThrough int64  `json:"retain_through_utc,omitempty"`
	Digest        string `json:"request_digest"`
	Phase         string `json:"phase"`
	Status        int    `json:"status,omitempty"`
	Body          []byte `json:"body,omitempty"`
}
type orderInputControl struct {
	root        string
	halted      atomic.Bool
	lastCleanup atomic.Int64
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
	if decoder.Decode(new(any)) != io.EOF {
		return nil, true, errors.New("replay evidence trailing data")
	}
	return &r, true, nil
}

// Serialize mutations with cleanup across gateway processes, without a new
// worker or configuration. The directory lock is released on process exit.
func lockInputDir(root string) (func(), error) {
	f, err := os.Open(root)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close() }, nil
}

// Only resolved complete records with explicit retention metadata may expire.
// Legacy, claimed, corrupt and outcome-unknown evidence is kept indefinitely.
func pruneInputRecords(root string, now int64) error {
	unlock, err := lockInputDir(root)
	if err != nil {
		return err
	}
	defer unlock()
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	changed := false
	for _, entry := range entries {
		if len(entry.Name()) != 69 || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(root, entry.Name())
		r, exists, err := readInputRecord(path)
		if err != nil || !exists || r.Phase != "complete" || r.Status < 100 || r.Status > 599 || len(r.Digest) != 64 || r.RetainThrough <= 0 || now <= r.RetainThrough || now-r.RetainThrough <= orderInputFreshnessSeconds {
			continue
		}
		var body struct {
			Status    string `json:"status"`
			Sent      *bool  `json:"sent"`
			Outcome   string `json:"outcome"`
			ErrorCode string `json:"error_code"`
		}
		if json.Unmarshal(r.Body, &body) != nil || body.Outcome == "outcome_unknown" || body.ErrorCode == "result_indeterminate" {
			continue
		}
		if !(r.Status >= 200 && r.Status < 300 && body.Status == "success") && !(body.Sent != nil && !*body.Sent) && !(body.Sent != nil && *body.Sent && body.Outcome == "rejected" && body.ErrorCode == "upstream_rejected") {
			continue
		}
		if err := os.Remove(path); err != nil {
			return err
		}
		changed = true
	}
	if changed {
		return syncInputDir(root)
	}
	return nil
}

func claimInputRecord(path string, r orderInputRecord) error {
	unlock, err := lockInputDir(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer unlock()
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
	unlock, err := lockInputDir(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer unlock()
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
	stops := stopLedgerAt(d.DataRoot)
	registerStopReconciliation(app, d, stops)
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
	cleanup := func(now int64) {
		if control.halted.Load() {
			return
		}
		last := control.lastCleanup.Load()
		if now-last < orderInputFreshnessSeconds || !control.lastCleanup.CompareAndSwap(last, now) {
			return
		}
		if pruneInputRecords(control.root, now) != nil {
			control.halt()
		}
	}
	cleanup(n18Now(d).Unix())
	app.Post("/internal/watch-bot/order", func(c *fiber.Ctx) error {
		raw := append([]byte(nil), c.Body()...)
		if len(raw) > orderguard.MaxCommandBytes || d.FillStream == nil || len(d.FillStream.key) < 32 {
			return inputUnknown(c, 503, "order_input_auth_unavailable")
		}
		signature := strings.Clone(c.Get(orderInputSignature))
		if !orderguard.Verify(d.FillStream.key, orderInputPurpose, raw, signature) {
			return inputUnknown(c, 403, "order_input_auth_failed")
		}
		var envelope orderInputEnvelope
		if orderguard.StrictDecode(raw, &envelope) != nil || envelope.RequestID == "" || len(envelope.RequestID) > 256 {
			return inputUnknown(c, 400, "order_input_invalid")
		}
		if control.root == "" {
			return inputUnknown(c, 503, "order_input_evidence_unavailable")
		}
		now := n18Now(d).Unix()
		cleanup(now)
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
		// A purged ID may have been dispatched in the past. Expired requests
		// therefore remain unknown, never strong sent=false or a new claim.
		if envelope.IssuedAt <= 0 || envelope.IssuedAt < now-orderInputFreshnessSeconds || envelope.IssuedAt > now+orderInputFreshnessSeconds {
			return inputUnknown(c, 422, "order_input_auth_expired")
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
		var stopScope string
		finish := func() error {
			record.RetainThrough = n18Now(d).Unix()
			for _, until := range []int64{envelope.IssuedAt + orderInputFreshnessSeconds, envelope.SessionEnd, envelope.InputEnd} {
				if until > record.RetainThrough {
					record.RetainThrough = until
				}
			}
			record.Phase = "complete"
			record.Status = c.Response().StatusCode()
			record.Body = append([]byte(nil), c.Response().Body()...)
			if stopScope != "" && stops.finish(envelope.OperationID, stopScope, record.Body, false) != nil {
				return inputUnknown(c, 503, "stop_receipt_unavailable")
			}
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
		if envelope.Version != 1 || envelope.Profile != "prod" || (envelope.Provider != "kis" && envelope.Provider != "kiwoom" && envelope.Provider != "ls" && envelope.Provider != "toss") || (envelope.Market != "kr" && envelope.Market != "us") || envelope.UserID == "" || len(envelope.UserID) > 128 || strings.ContainsAny(envelope.UserID, "\r\n\x00") {
			return reject("order_input_invalid", "내부 주문 요청을 확인할 수 없어 전송하지 않았습니다")
		}
		if orderguard.StrictJSON(envelope.Order) != nil || !bytes.HasPrefix(bytes.TrimSpace(envelope.Order), []byte("{")) {
			return reject("order_input_unavailable", "주문 판정 입력의 유효 시각을 확인할 수 없어 전송하지 않았습니다")
		}
		bounds := trustedInputBounds{envelope.SessionEnd, envelope.InputEnd, envelope.Reason}
		switch envelope.Reason {
		case orderguard.DecisionInput:
			if err := bounds.checkDecision(n18Now(d)); err != nil {
				var denial *orderguard.Denial
				if errors.As(err, &denial) {
					return reject(denial.Code, denial.Message)
				}
				return inputUnknown(c, 503, "order_input_evidence_unavailable")
			}
		case orderguard.DependentStopCancel, "orphan_cancel":
			if !brokerStopSpecFor(envelope.Provider, envelope.Market).Supported || envelope.OperationID == "" ||
				(envelope.Reason == orderguard.DependentStopCancel && envelope.InputEnd <= 0) ||
				(envelope.Reason == "orphan_cancel" && envelope.InputEnd != 0) {
				return reject("order_input_invalid", "보호 주문 취소 요청을 확인할 수 없어 전송하지 않았습니다")
			}
		case orderguard.StopRestore:
			if !brokerStopSpecFor(envelope.Provider, envelope.Market).Supported || envelope.OperationID == "" ||
				envelope.InputEnd != 0 || envelope.SessionEnd <= 0 {
				return reject("order_input_invalid", "보호 주문 복원 요청을 확인할 수 없어 전송하지 않았습니다")
			}
		default:
			return reject("order_input_invalid", "주문 판정 목적을 확인할 수 없어 전송하지 않았습니다")
		}
		state := &orderguard.SubmissionState{}
		if envelope.OperationID != "" {
			scope, err := stops.verifyEnvelope(envelope, n18Now(d))
			if err != nil {
				return reject("stop_registration_unverified", "보호 주문의 등록 근거를 확인할 수 없어 전송하지 않았습니다")
			}
			owner, err := parseStopScope(scope)
			if err != nil || !stopAccountMatches(d, owner) {
				return reject("stop_account_unverified", "보호 주문의 실행 계좌를 확인할 수 없어 전송하지 않았습니다")
			}
			stopScope = scope
			state.PersistAttempt = func() error {
				if !stopAccountMatches(d, owner) {
					return orderguard.InputUnavailable()
				}
				return stops.claimAttempt(envelope.OperationID, stopScope, n18Now(d))
			}
			c.Locals(stopEvidenceKey{}, stopEgress{stops, envelope.OperationID, stopScope})
		}
		ctx := orderguard.WithSubmissionState(c.UserContext(), state)
		ctx = orderguard.WithSubmissionID(ctx, "watchbot-"+orderguard.Digest([]byte(envelope.RequestID)))
		c.SetUserContext(ctx)
		c.Locals(orderInputKey{}, bounds)
		c.Locals(watchBotOrderKey{}, watchBotOrder{UserID: envelope.UserID})
		if envelope.Provider == "kis" {
			c.Locals(orderInputRoundtripKey{}, orderInputRoundtrip{base64.StdEncoding.EncodeToString(raw), signature})
		}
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
		if envelope.Reason == orderguard.DependentStopCancel || envelope.Reason == "orphan_cancel" {
			target = "/api/domestic-stock/order/cancel"
		}
		if envelope.Market == "us" {
			target = "/api/overseas-stock/order/order"
			if envelope.Reason == orderguard.DependentStopCancel || envelope.Reason == "orphan_cancel" {
				// A signed US stop cancellation is ust20003 via order-rvsecncl (operation revise-cancel).
				target = stopCancelRoute("us")
			} else {
				var order map[string]any
				_ = json.Unmarshal(envelope.Order, &order)
				if order["session"] == "daytime" {
					target = "/api/overseas-stock/order/daytime-order"
				}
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
				code := asString(body["code"])
				if code == "" {
					code = asString(body["error_code"])
				}
				if code == "" {
					code = "order_input_admission_rejected"
				}
				message := asString(body["message"])
				if message == "" {
					message = "주문 전송 전 점검에서 중단했습니다"
				}
				_ = c.Status(c.Response().StatusCode()).JSON(fiber.Map{
					"status": "error", "sent": false, "blocked": true,
					"phase": "admission_rejected", "code": code, "message": message,
				})
				return finish()
			} else if _, exists := body["sent"]; !exists {
				body["sent"] = nil
				if _, kisProof := c.Locals(orderInputRoundtripKey{}).(orderInputRoundtrip); kisProof {
					body["outcome"] = "outcome_unknown"
					body["error_code"] = "result_indeterminate"
					body["message"] = "주문 전송 결과를 확인할 수 없습니다. 주문 내역을 확인해 주세요."
				}
			}
			status := c.Response().StatusCode()
			_ = c.Status(status).JSON(body)
		}
		if stopScope != "" && envelope.Provider == "kiwoom" && json.Unmarshal(c.Response().Body(), &body) == nil {
			// Native cancellation bytes stay in the private N21 record.
			if envelope.Reason == orderguard.DependentStopCancel || envelope.Reason == "orphan_cancel" {
				if decision := stopReceiptDecision(c.Response().Body()); decision.Supported() {
					delete(body, "kiwoom")
					body["order_response"] = decision.PublicProjection()
					_ = c.Status(c.Response().StatusCode()).JSON(body)
				}
			}
		}
		return finish()
	})
}
