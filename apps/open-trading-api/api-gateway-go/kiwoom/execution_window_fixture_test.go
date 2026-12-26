package kiwoom

import (
	"context"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/fentanest/mytradingdesk/pkg/svckit/testkit"
)

// Fake admission for transport-focused tests. Calendar-boundary regressions
// supply their own exact window instead of this independent fixture.
func fixtureOrderContext() context.Context {
	startUTC, endUTC := testkit.FixtureExecutionWindow()
	return orderguard.WithExecutionWindow(context.Background(), orderguard.ExecutionWindow{StartUTC: startUTC, EndUTC: endUTC})
}
