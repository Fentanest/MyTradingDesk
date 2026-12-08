package kis

// HALT-1 is a PROD-only status read. It shares PROD's collection lease/rate
// budget with MK-4 but does not extend MK-4's two key-selecting candle tuples.
import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
)

const haltStatusPath = "/uapi/domestic-stock/v1/quotations/inquire-price"
const haltStatusTR = "FHKST01010100"

func haltStatusTuple(origin, method, path, tr string) bool {
	return origin == "ingestion" && method == http.MethodGet && path == haltStatusPath && tr == haltStatusTR
}

func (c *Client) HaltStatusReady(ctx context.Context) error {
	if c == nil || c.auth == nil {
		return fmt.Errorf("KIS status authentication unavailable")
	}
	if err := c.auth.CollectionTokenReady(); err != nil {
		return err
	}
	_, err := c.auth.Token(auth.WithKISOrigin(ctx, "ingestion"), "default", "prod")
	return err
}

func (c *Client) HaltStatus(ctx context.Context, symbol string) ([]byte, error) {
	raw, _, err := c.statusSnapshotResponse(ctx, "J", symbol)
	return raw, err
}

// ErrVIStatusBudget marks a status read that hit the shared PROD rate limit.
var ErrVIStatusBudget = errors.New("KIS VI snapshot rate limit")

func (c *Client) VIStatusSnapshot(ctx context.Context, marketDivCode, symbol string) ([]byte, error) {
	switch marketDivCode {
	case "J", "NX", "UN":
	default:
		return nil, fmt.Errorf("invalid VI status market division")
	}
	raw, headers, err := c.statusSnapshotResponse(ctx, marketDivCode, symbol)
	if headers.Get("X-MTD-HTTP-Status") == "429" || isKISRateLimitCode(extractMsgCD(raw)) {
		return nil, ErrVIStatusBudget
	}
	return raw, err
}

func (c *Client) statusSnapshotResponse(ctx context.Context, marketDivCode, symbol string) ([]byte, http.Header, error) {
	if len(symbol) != 6 {
		return nil, nil, fmt.Errorf("invalid status symbol")
	}
	for _, ch := range symbol {
		if !(ch >= '0' && ch <= '9' || ch >= 'A' && ch <= 'Z') {
			return nil, nil, fmt.Errorf("invalid status symbol")
		}
	}
	return c.callWithHeadersLimitHook(context.WithValue(auth.WithKISOrigin(ctx, "ingestion"), haltStatusContextKey{}, true), "default", "prod", http.MethodGet,
		haltStatusPath, haltStatusTR, map[string]string{"FID_COND_MRKT_DIV_CODE": marketDivCode, "FID_INPUT_ISCD": symbol}, nil, nil, 1, nil)
}

type haltStatusContextKey struct{}
