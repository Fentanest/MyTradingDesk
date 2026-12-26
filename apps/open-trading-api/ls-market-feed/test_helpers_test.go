package main

import (
	"testing"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/testkit"
)

func testWaitLimit(t *testing.T) time.Duration {
	t.Helper()
	return testkit.WaitLimit(t)
}
