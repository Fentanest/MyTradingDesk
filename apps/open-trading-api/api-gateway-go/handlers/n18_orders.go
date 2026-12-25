package handlers

// N18 admission runs before account/OAuth/original-order work. The client and
// LC boundaries independently recheck after waits; trusting this timestamp or
// a capability revision as a future transmission permit was rejected.
import (
	"errors"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
	"strings"
	"time"
)

const gtpStopConflictCode = "gtp_stop_conflict"

func rejectGTPStopConflict(intent string, stopPrice int, useBrokerStop bool) error {
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(intent)), "_gtp") && (stopPrice > 0 || useBrokerStop) {
		return fiber.NewError(fiber.StatusBadRequest, gtpStopConflictCode)
	}
	return nil
}

func gtpStopConflictJSON(c *fiber.Ctx) error {
	return writeJSONStatus(c, fiber.StatusBadRequest, fiber.Map{
		"status": "error", "blocked": true, "code": gtpStopConflictCode,
		"message": "GTP 주문과 브로커 스톱을 동시에 지정할 수 없습니다.", "sent": false,
	})
}

func clockNow(d *Deps) time.Time {
	if d != nil && d.OrderAuthority != nil {
		return d.OrderAuthority.now()
	}
	return time.Now().UTC()
}
func n18Check(d *Deps, operation orderguard.Operation) error {
	return orderguard.DefaultPolicy().Check(clockNow(d), orderguard.Domestic, operation)
}
func n18Error(c *fiber.Ctx, err error) error {
	var denial *orderguard.Denial
	if errors.As(err, &denial) {
		return writeJSONStatus(c, fiber.StatusUnprocessableEntity, fiber.Map{"status": "error", "blocked": true, "code": denial.Code, "message": denial.Message, "policy_revision": denial.PolicyRevision, "sent": false})
	}
	return errJSON(c, 400, "주문 요청을 확인할 수 없어 전송하지 않았습니다")
}
func n18CancelOperation(body map[string]any) (orderguard.Operation, error) {
	for key, value := range body {
		if strings.EqualFold(key, "rvse_cncl_dvsn_cd") && key != "rvse_cncl_dvsn_cd" {
			return "", orderguard.Invalid()
		}
		switch value.(type) {
		case map[string]any, []any:
			return "", orderguard.Invalid()
		}
	}
	value, exists := body["rvse_cncl_dvsn_cd"]
	if !exists {
		body["rvse_cncl_dvsn_cd"] = "02"
		return orderguard.Cancel, nil
	}
	switch value {
	case "01":
		return orderguard.Revise, nil
	case "02":
		return orderguard.Cancel, nil
	default:
		return "", orderguard.Invalid()
	}
}
