package handlers

import "github.com/gofiber/fiber/v2"

// ProductBroker extends the existing domestic-stock contract without adding
// broker APIs. The generated route supplies its exact operation and KIS proxy;
// only the KIS adapter may invoke that proxy. No path matching or fall-through.
type ProductBroker interface {
	ProductOrder(*fiber.Ctx, *Deps, BrokerProduct, string, fiber.Handler) error
	ProductAccount(*fiber.Ctx, *Deps, BrokerProduct, string, fiber.Handler) error
}
type BrokerProduct string

const (
	OverseasStock        BrokerProduct = "overseas_stock"
	DomesticFutureOption BrokerProduct = "domestic_futureoption"
	DomesticBond         BrokerProduct = "domestic_bond"
	OverseasFutureOption BrokerProduct = "overseas_futureoption"
)

type ProductCapabilities struct {
	Order        bool `json:"order"`
	ReviseCancel bool `json:"revise_cancel"`
	Balance      bool `json:"balance"`
	History      bool `json:"history"`
	Pending      bool `json:"pending"`
	// DepositOrderable is the existing cash/orderable query, not a new cash API.
	DepositOrderable bool `json:"deposit_orderable"`
}

func productCapabilities(kis, overseas bool) map[BrokerProduct]ProductCapabilities {
	return map[BrokerProduct]ProductCapabilities{
		OverseasStock:        {Order: overseas, ReviseCancel: overseas, Balance: overseas, History: overseas, Pending: overseas, DepositOrderable: overseas},
		DomesticFutureOption: {Order: kis, ReviseCancel: kis, Balance: kis, History: kis, Pending: kis, DepositOrderable: kis},
		DomesticBond:         {Order: kis, ReviseCancel: kis, Balance: kis, History: kis, Pending: kis, DepositOrderable: kis},
		OverseasFutureOption: {Order: kis, ReviseCancel: kis, Balance: kis, History: kis, Pending: kis, DepositOrderable: kis},
	}
}
func unsupportedProduct(c *fiber.Ctx, provider string, product BrokerProduct, operation string) error {
	return c.Status(fiber.StatusNotImplemented).JSON(fiber.Map{"status": "error", "error_code": "broker_feature_unsupported", "broker": provider, "product": product, "operation": operation, "message": "selected broker does not implement this product operation"})
}
func brokerProductOrder(d *Deps, product BrokerProduct, operation string, kis fiber.Handler) fiber.Handler {
	return func(c *fiber.Ctx) error {
		return brokerFor(executionProvider(c, d)).ProductOrder(c, d, product, operation, kis)
	}
}
func brokerProductAccount(d *Deps, product BrokerProduct, operation string, kis fiber.Handler) fiber.Handler {
	return func(c *fiber.Ctx) error {
		return brokerFor(executionProvider(c, d)).ProductAccount(c, d, product, operation, kis)
	}
}
func (b kisBroker) ProductOrder(c *fiber.Ctx, d *Deps, product BrokerProduct, operation string, kis fiber.Handler) error {
	if !b.Capabilities().Products[product].Order {
		return unsupportedProduct(c, b.Name(), product, operation)
	}
	return kis(c)
}
func (b kisBroker) ProductAccount(c *fiber.Ctx, d *Deps, product BrokerProduct, operation string, kis fiber.Handler) error {
	if !b.Capabilities().Products[product].Balance {
		return unsupportedProduct(c, b.Name(), product, operation)
	}
	return kis(c)
}
func (b unavailableBroker) ProductOrder(c *fiber.Ctx, d *Deps, product BrokerProduct, operation string, kis fiber.Handler) error {
	return unsupportedProduct(c, b.provider, product, operation)
}
func (b unavailableBroker) ProductAccount(c *fiber.Ctx, d *Deps, product BrokerProduct, operation string, kis fiber.Handler) error {
	return unsupportedProduct(c, b.provider, product, operation)
}
