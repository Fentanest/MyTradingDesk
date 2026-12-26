package handlers

// One authenticated gateway issuer owns challenge-bound command authority.
// Remote egress preparation freezes credentials before approval. General order
// routes never consult this controller, so no global armed state exists.
import (
	"encoding/json"
	"errors"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/fentanest/mytradingdesk/pkg/svckit/hmacauth"
	"github.com/gofiber/fiber/v2"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type n18PreparedRecord struct {
	prepared    orderguard.Prepared
	command     orderguard.Command
	idempotency string
	challenge   string
	submitting  bool
	result      *orderguard.Result
}
type N18Control struct {
	bindings *orderguard.Bindings
	mu       sync.Mutex
	issuer   *orderguard.Issuer
	book     *orderguard.PreparedBook
	key      []byte
	records  map[string]*n18PreparedRecord
	failure  string
	http     *http.Client
}

func ConfigureN18(d *Deps) {
	c := &N18Control{records: map[string]*n18PreparedRecord{}, http: &http.Client{Timeout: 30 * time.Second}}
	d.N18 = c
	path := os.Getenv("LS_COORDINATOR_AUTH_SECRET_FILE")
	if path == "" {
		path = "/run/secrets/ls_coordinator_api_gateway"
	}
	key, e := hmacauth.LoadSecretFile(path)
	if e != nil {
		c.failure = "internal_auth_unavailable"
		return
	}
	c.key = key
	clock := orderguard.NewClock()
	c.issuer, e = orderguard.NewIssuer(orderguard.DefaultPolicy(), clock)
	if e != nil {
		c.failure = "issuer_unavailable"
		return
	}
	store, e := orderguard.NewEvidenceStore(filepath.Join(d.DataRoot, "n18-supervised-evidence"), clock)
	if e != nil {
		c.failure = "evidence_unavailable"
		return
	}
	c.book = orderguard.NewPreparedBook(store)
	c.bindings, e = orderguard.NewBindings(filepath.Join(d.DataRoot, "n18-supervised-bindings"))
	if e != nil {
		c.failure = "binding_unavailable"
	}
}
func (c *N18Control) available() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.failure == "" && c.issuer != nil && c.book.Available() && c.bindings != nil && c.bindings.Available() && len(c.key) >= 32
}
func (c *N18Control) Readiness() map[string]any {
	if c == nil {
		return map[string]any{"available": false}
	}
	return map[string]any{"available": c.available(), "reason": c.failure}
}
func RegisterN18Internal(app *fiber.App, d *Deps) {
	app.Post("/internal/n18/consume", func(ctx *fiber.Ctx) error {
		c := d.N18
		if !c.available() {
			return ctx.SendStatus(503)
		}
		raw := append([]byte(nil), ctx.Body()...)
		if len(raw) > orderguard.MaxCommandBytes || !orderguard.Verify(c.key, "consume", raw, ctx.Get("X-N18-Signature")) {
			return ctx.SendStatus(403)
		}
		var q orderguard.Claim
		err := orderguard.StrictDecode(raw, &q)
		if err == nil {
			err = c.issuer.Consume(q)
		}
		payload, signature := orderguard.RPCResponse(c.key, "consume", raw, map[string]bool{"consumed": err == nil}, err)
		ctx.Set("X-N18-Signature", signature)
		ctx.Type("json")
		return ctx.Send(payload)
	})
}

type n18PrepareBody struct {
	IdempotencyKey string           `json:"idempotency_key"`
	Order          orderguard.Draft `json:"order"`
}
type n18SubmitBody struct {
	PreparedID     string `json:"prepared_id"`
	CommandDigest  string `json:"command_digest"`
	IdempotencyKey string `json:"idempotency_key"`
	ChallengeID    string `json:"challenge_id"`
}

func n18Preview(book *orderguard.PreparedBook, command orderguard.Command) map[string]any {
	preview := command.Preview()
	if book != nil {
		preview["account_ref"] = book.AccountRef(command)
	}
	preview["original_order"] = command.OriginalOrder
	return preview
}

func RegisterN18Supervised(g fiber.Router, d *Deps) {
	g.Post("/n18/orders/prepare", func(ctx *fiber.Ctx) error {
		if rejectDisabledLiveOrder(ctx, false) {
			return nil
		}
		c := d.N18
		if !c.available() {
			return n18Unavailable(ctx)
		}
		var input n18PrepareBody
		if orderguard.StrictDecode(ctx.Body(), &input) != nil || input.Order.Validate() != nil {
			return n18Error(ctx, orderguard.Invalid())
		}
		binding := OperatorBinding{OperationClass: "n18_supervised_order", Scope: OperatorScope{RequestID: "prepared"}, IdempotencyKey: input.IdempotencyKey}
		if _, err := binding.normalized(); err != nil {
			return n18Error(ctx, err)
		}
		draftBytes, _ := json.Marshal(input.Order)
		old, bindingErr := c.bindings.Load(input.IdempotencyKey)
		if bindingErr != nil {
			return n18Unavailable(ctx)
		}
		if old != nil {
			if old.DraftDigest != orderguard.Digest(draftBytes) {
				return n18Error(ctx, orderguard.Invalid())
			}
			ctx.Type("json")
			return ctx.Send(old.Preview)
		}
		c.mu.Lock()
		for id, r := range c.records {
			if !time.Now().UTC().Before(r.command.ExpiresAt) && !r.submitting {
				delete(c.records, id)
			}
		}
		if len(c.records) >= orderguard.MaxPrepared {
			c.mu.Unlock()
			return n18Unavailable(ctx)
		}
		for _, r := range c.records {
			if r.idempotency == input.IdempotencyKey {
				preview := n18Preview(c.book, r.command)
				c.mu.Unlock()
				return ctx.JSON(preview)
			}
		}
		c.mu.Unlock()
		if _, err := d.Operator.AllowOperation(operatorPrincipalFrom(ctx), "n18_supervised_order"); err != nil {
			return operatorError(ctx, 429, "operator_rate_limited", "rate_limit", "감독 주문 준비 횟수 제한에 도달했습니다", false)
		}
		prepareContext := ctx.UserContext()
		if input.Order.Provider != "kis" {
			var err error
			prepareContext, err = orderWindowContext(ctx, d, input.Order.Provider, "kr", input.Order.Venue, input.Order.OrderType, input.Order.Operation)
			if err != nil {
				return n18Error(ctx, err)
			}
		}
		var p orderguard.Prepared
		var err error
		switch input.Order.Provider {
		case "toss":
			if d.Toss == nil {
				return n18Unavailable(ctx)
			}
			p, err = d.Toss.PrepareSupervised(prepareContext, c.book, input.Order)
		case "kiwoom":
			if d.Kiwoom == nil {
				return n18Unavailable(ctx)
			}
			p, err = d.Kiwoom.PrepareSupervised(prepareContext, c.book, input.Order)
		case "ls":
			if d.LS == nil {
				return n18Unavailable(ctx)
			}
			p, err = d.LS.PrepareSupervised(prepareContext, input.Order)
		case "kis":
			err = orderguard.CallRPC(ctx.UserContext(), c.http, d.RustEngine, "prepare", c.key, input.Order, &p)
		default:
			err = orderguard.Invalid()
		}
		if err != nil {
			return n18Error(ctx, err)
		}
		command, err := c.issuer.Prepare(p.Command)
		if err != nil {
			return n18Error(ctx, err)
		}
		preview, _ := json.Marshal(n18Preview(c.book, command))
		if err = c.bindings.Bind(input.IdempotencyKey, orderguard.Binding{DraftDigest: orderguard.Digest(draftBytes), PreparedID: command.ID, Preview: preview}); err != nil {
			return n18Error(ctx, err)
		}
		c.mu.Lock()
		c.records[command.ID] = &n18PreparedRecord{prepared: p, command: command, idempotency: input.IdempotencyKey}
		c.mu.Unlock()
		return ctx.Status(201).JSON(n18Preview(c.book, command))
	})
	g.Post("/n18/orders/challenge", func(ctx *fiber.Ctx) error {
		c := d.N18
		if !c.available() {
			return n18Unavailable(ctx)
		}
		var input n18SubmitBody
		if orderguard.StrictDecode(ctx.Body(), &input) != nil || input.ChallengeID != "" {
			return n18Error(ctx, orderguard.Invalid())
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		r := c.records[input.PreparedID]
		if r == nil || r.command.Digest() != input.CommandDigest || r.idempotency != input.IdempotencyKey || r.challenge != "" || !time.Now().UTC().Before(r.command.ExpiresAt) {
			return n18Error(ctx, orderguard.Invalid())
		}
		binding := OperatorBinding{OperationClass: "n18_supervised_order", Scope: OperatorScope{RequestID: r.command.ID}, IdempotencyKey: r.idempotency}
		challenge, err := d.Operator.IssueChallenge(operatorPrincipalFrom(ctx), binding)
		if err != nil {
			return n18Error(ctx, err)
		}
		r.challenge = challenge.ID
		// The generic operator challenge may live longer; its N18 display must
		// show the already-frozen command deadline and cannot extend that grant.
		challenge.ExpiresAt = r.command.ExpiresAt.UTC().Format(time.RFC3339Nano)
		challenge.TTL = int(time.Until(r.command.ExpiresAt) / time.Second)
		return ctx.Status(201).JSON(challenge)
	})
	g.Post("/n18/orders/submit", func(ctx *fiber.Ctx) error {
		if rejectDisabledLiveOrder(ctx, false) {
			return nil
		}
		c := d.N18
		if c == nil || c.bindings == nil {
			return n18Unavailable(ctx)
		}
		var input n18SubmitBody
		if orderguard.StrictDecode(ctx.Body(), &input) != nil {
			return n18Error(ctx, orderguard.Invalid())
		}
		binding := OperatorBinding{OperationClass: "n18_supervised_order", Scope: OperatorScope{RequestID: input.PreparedID}, IdempotencyKey: input.IdempotencyKey}
		stored, e := c.bindings.Load(input.IdempotencyKey)
		var preview map[string]any
		if e != nil || stored == nil || stored.PreparedID != input.PreparedID || json.Unmarshal(stored.Preview, &preview) != nil || preview["command_digest"] != input.CommandDigest {
			return n18Error(ctx, orderguard.Invalid())
		}
		if raw, e := c.bindings.Result(input.PreparedID); e != nil {
			return n18Unavailable(ctx)
		} else if raw != nil {
			ctx.Type("json")
			return ctx.Send(raw)
		}
		if replay := d.Operator.n18Replay(binding); replay != nil {
			if !c.bindings.Available() {
				return ctx.JSON(orderguard.Result{ID: input.PreparedID, Outcome: "outcome_unknown"})
			}
			return writeOperatorReplay(ctx, replay)
		}
		if !c.available() {
			return n18Unavailable(ctx)
		}
		c.mu.Lock()
		r := c.records[input.PreparedID]
		if r == nil || r.command.Digest() != input.CommandDigest || r.idempotency != input.IdempotencyKey || r.challenge != input.ChallengeID || r.submitting {
			c.mu.Unlock()
			return n18Error(ctx, orderguard.Invalid())
		}
		if result := r.result; result != nil {
			// A concurrent submit can persist its result after our first disk lookup.
			c.mu.Unlock()
			return ctx.JSON(result)
		}
		r.submitting = true
		c.mu.Unlock()
		release := true
		defer func() {
			if release {
				c.mu.Lock()
				r.submitting = false
				c.mu.Unlock()
			}
		}()
		if r.command.Operation != orderguard.Cancel {
			if err := r.command.ExecutionWindow.Check(clockNow(d)); err != nil {
				var denial *orderguard.Denial
				if !errors.As(err, &denial) {
					return n18Error(ctx, err)
				}
				result := orderguard.Result{ID: r.command.ID, Phase: "admission_rejected", Outcome: "not_sent", Code: denial.Code, Message: denial.Message, CompletedAt: clockNow(d).UTC().Format(time.RFC3339Nano)}
				if c.bindings.SaveResult(result) != nil {
					c.bindings.Halt()
					return n18Unavailable(ctx)
				}
				c.mu.Lock()
				r.result = &result
				c.mu.Unlock()
				return ctx.JSON(result)
			}
		}
		requestID, replay, ok := authorizeOperatorOperation(ctx, d, binding, input.ChallengeID)
		if !ok {
			return nil
		}
		if replay != nil {
			return writeOperatorReplay(ctx, replay)
		}
		if err := c.issuer.Arm(orderguard.ClaimFor(r.command)); err != nil {
			_ = d.Operator.RecordLedgerResult(operatorPrincipalFrom(ctx), binding, input.ChallengeID, requestID, "not_sent")
			return n18Error(ctx, err)
		}
		// After arming, release the slot only once the terminal result is durable.
		release = false
		s := orderguard.Submission{Handle: r.prepared.Handle, Command: r.command}
		var result orderguard.Result
		var err error
		switch r.command.Provider {
		case "toss":
			result, err = d.Toss.SubmitSupervised(ctx.UserContext(), c.book, s, c.issuer.Consume)
		case "kiwoom":
			result, err = d.Kiwoom.SubmitSupervised(ctx.UserContext(), c.book, s, c.issuer.Consume)
		case "ls":
			result, err = d.LS.SubmitSupervised(ctx.UserContext(), s)
		case "kis":
			err = orderguard.CallRPC(ctx.UserContext(), c.http, d.RustEngine, "submit", c.key, s, &result)
		}
		var denial *orderguard.Denial
		if errors.As(err, &denial) && (denial.Code == "order_session_ended" || denial.Code == "order_session_unavailable" || denial.Code == "order_input_expired" || denial.Code == "order_input_unavailable") {
			result = orderguard.Result{ID: r.command.ID, Phase: "pre_send_rejected", Outcome: "not_sent", Code: denial.Code, Message: denial.Message}
			err = nil
		}
		if err != nil {
			c.issuer.Halt()
			c.bindings.Halt()
			if result.Outcome == "" {
				result = orderguard.Result{ID: r.command.ID, Outcome: "outcome_unknown"}
			}
		}
		if e := d.Operator.RecordLedgerResult(operatorPrincipalFrom(ctx), binding, input.ChallengeID, requestID, result.Outcome); e != nil {
			c.issuer.Halt()
			c.bindings.Halt()
			result.Outcome = "outcome_unknown"
		}
		if result.Outcome == "outcome_unknown" && !result.EvidencePersisted {
			// D2: only an unknown with complete, hash-verified evidence is a
			// symbol-scoped lock (held by the evidence store). Anything else is
			// damaged/absent evidence and halts the whole connection.
			c.issuer.Halt()
			c.bindings.Halt()
		}
		if e := c.bindings.SaveResult(result); e != nil {
			c.issuer.Halt()
			c.bindings.Halt()
			result.Outcome = "outcome_unknown"
		} else {
			release = true
		}
		c.mu.Lock()
		r.result = &result
		c.mu.Unlock()
		return ctx.JSON(result)
	})
}
func n18Unavailable(c *fiber.Ctx) error {
	return operatorError(c, 503, "n18_supervised_unavailable", "availability", "감독 주문 준비·인증·증거 저장 경로를 사용할 수 없습니다", false)
}
func (o *OperatorControl) n18Replay(binding OperatorBinding) *OperatorIdempotencyReplay {
	normalized, e := binding.normalized()
	if e != nil || !o.operationsReady() {
		return nil
	}
	key, e := operatorLedgerKey(normalized)
	if e != nil {
		return nil
	}
	o.ledgerMu.Lock()
	defer o.ledgerMu.Unlock()
	if r, ok := o.idempotency[key]; ok {
		return &OperatorIdempotencyReplay{RequestID: r.RequestID, Phase: r.Phase, ResultClass: r.ResultClass}
	}
	return nil
}
