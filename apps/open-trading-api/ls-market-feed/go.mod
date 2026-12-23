module github.com/koreainvestment/open-trading-api/ls-market-feed

go 1.22.2

require (
	github.com/alicebob/miniredis/v2 v2.33.0
	github.com/fentanest/mytradingdesk/pkg/svckit v0.0.0
	github.com/gorilla/websocket v1.5.3
	github.com/koreainvestment/open-trading-api/api-gateway-go v0.0.0
	github.com/redis/go-redis/v9 v9.7.0
)

require (
	github.com/alicebob/gopher-json v0.0.0-20200520072559-a9ecdc9d1d3a // indirect
	github.com/andybalholm/brotli v1.0.5 // indirect
	github.com/cespare/xxhash/v2 v2.2.0 // indirect
	github.com/dgryski/go-rendezvous v0.0.0-20200823014737-9f7001d12a5f // indirect
	github.com/fasthttp/websocket v1.5.7 // indirect
	github.com/fentanest/mytradingdesk/order-guard-go v0.0.0 // indirect
	github.com/gofiber/contrib/websocket v1.3.0 // indirect
	github.com/gofiber/fiber/v2 v2.52.5 // indirect
	github.com/google/uuid v1.5.0 // indirect
	github.com/joho/godotenv v1.5.1 // indirect
	github.com/klauspost/compress v1.17.3 // indirect
	github.com/mattn/go-colorable v0.1.13 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	github.com/mattn/go-runewidth v0.0.15 // indirect
	github.com/rivo/uniseg v0.2.0 // indirect
	github.com/savsgio/gotils v0.0.0-20230208104028-c358bd845dee // indirect
	github.com/valyala/bytebufferpool v1.0.0 // indirect
	github.com/valyala/fasthttp v1.51.0 // indirect
	github.com/valyala/tcplisten v1.0.0 // indirect
	github.com/yuin/gopher-lua v1.1.1 // indirect
	golang.org/x/net v0.18.0 // indirect
	golang.org/x/sys v0.15.0 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)

replace github.com/koreainvestment/open-trading-api/api-gateway-go => ../api-gateway-go

replace github.com/fentanest/mytradingdesk/order-guard-go => ../order-guard-go

replace github.com/fentanest/mytradingdesk/pkg/svckit => ../pkg/svckit
