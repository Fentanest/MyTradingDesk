// AUTH-06 browser fixture: real Go auth, ephemeral localhost TLS, local UI only.
// nginx admission is covered separately by the unchanged AUTH-03 run.sh.
// Run with named-file go build; never launch production main or load .env.
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"math/big"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/adaptor"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/handlers"
)

func must(err error) {
	if err != nil {
		panic(err)
	}
}
func main() {
	root, work := os.Args[1], os.Args[2]
	const origin = "https://127.0.0.1:18443"
	upstream, err := url.Parse(os.Args[3])
	must(err)
	if upstream.Scheme != "http" || upstream.Host != "127.0.0.1:18080" {
		panic("isolated N13 upstream required")
	}
	must(os.MkdirAll(work, 0700))
	secretPath := filepath.Join(work, "operator-fixture")
	must(os.WriteFile(secretPath, []byte(strings.Repeat("a", 64)), 0600))
	defer os.Remove(secretPath)
	op := handlers.NewOperatorControl(secretPath, filepath.Join(work, "data"))
	sessions := handlers.NewWebSessions(op, origin)
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	app.Use(func(c *fiber.Ctx) error { c.Set("Cache-Control", "no-store"); return c.Next() })
	app.Get("/health/live", func(c *fiber.Ctx) error { return c.SendStatus(204) })
	html := filepath.Join(root, "apps/web-gateway/html")
	app.Get("/login", func(c *fiber.Ctx) error { return c.SendFile(filepath.Join(html, "login.html")) })
	app.Get("/_gateway/login.js", func(c *fiber.Ctx) error { return c.SendFile(filepath.Join(html, "login.js")) })
	app.Get("/_gateway/login.css", func(c *fiber.Ctx) error {
		var css []byte
		for _, p := range []string{"apps/open-trading-api/frontend-shared/src/design/tokens.css", "apps/open-trading-api/frontend-shared/src/design/primitives.css", "apps/web-gateway/html/login.css"} {
			b, err := os.ReadFile(filepath.Join(root, p))
			must(err)
			css = append(css, b...)
		}
		c.Type("css")
		return c.Send(css)
	})
	// Internal verify is never reachable from this browser fixture's public listener.
	app.Use("/internal", func(c *fiber.Ctx) error { return c.SendStatus(404) })
	handlers.RegisterWebSessions(app, &handlers.Deps{Operator: op, WebSessions: sessions})
	app.Use(func(c *fiber.Ctx) error {
		session, err := sessions.Validate(c, c.Method(), c.Get("Upgrade"))
		if session == nil {
			return err
		}
		return c.Next()
	})
	app.All("/api/fixture", op.RequireOperator, func(c *fiber.Ctx) error { return c.SendStatus(204) })
	proxy := httputil.NewSingleHostReverseProxy(upstream)
	app.Use(func(c *fiber.Ctx) error {
		if c.Method() != "GET" || (!strings.HasPrefix(c.Path(), "/trading") && !strings.HasPrefix(c.Path(), "/watch-live")) || strings.Contains(c.Path(), "/api/") {
			return c.SendStatus(404)
		}
		return adaptor.HTTPHandler(proxy)(c)
	})
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(err)
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	must(err)
	listener, err := net.Listen("tcp", "127.0.0.1:18443")
	must(err)
	tlsListener := tls.NewListener(listener, &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}})
	must(http.Serve(tlsListener, adaptor.FiberApp(app)))
}
