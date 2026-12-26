package marketdata

import (
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/testkit"
)

func kstAt(y int, m time.Month, d, h, min int) time.Time {
	return testkit.KST(y, m, d, h, min, 0)
}

func etAt(y int, m time.Month, d, h, min int) time.Time {
	return testkit.ET(nil, y, m, d, h, min, 0)
}
