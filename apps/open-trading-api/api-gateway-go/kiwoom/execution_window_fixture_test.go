package kiwoom

import (
	"context"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
)

// Fake admission for transport-focused tests. Calendar-boundary regressions
// supply their own exact window instead of this independent fixture.
func fixtureOrderContext() context.Context {
	return orderguard.WithExecutionWindow(context.Background(), orderguard.ExecutionWindow{StartUTC: 1767225600, EndUTC: 1798761600})
}
