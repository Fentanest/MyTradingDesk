// AUTH-06 browser fixture: real Go auth, local UI only.
// Legacy (no --mode): ephemeral self-signed loopback TLS, positional args.
// --mode lan: plain HTTP on a private non-loopback IPv4 (WTS_AUTH_DISABLED=false).
// --mode domain: TLS signed by a throwaway test CA written to <work>/test-ca.pem.
// nginx admission is covered separately by the unchanged AUTH-03 run.sh.
// Run with named-file go build; never launch production main or load .env.
package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"flag"
	"math/big"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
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

// dataPath mirrors nginx.conf $web_data_path: data paths never redirect.
var dataPath = regexp.MustCompile(`(?i)(^|/)(api|_next|context|health|auth|internal)(/|$)`)

func isDocumentNavigation(c *fiber.Ctx) bool {
	if c.Method() != "GET" && c.Method() != "HEAD" {
		return false
	}
	// Sec-Fetch-* may be absent on plain HTTP; Mode/Dest only need to not contradict.
	if m := c.Get("Sec-Fetch-Mode"); m != "" && m != "navigate" {
		return false
	}
	if d := c.Get("Sec-Fetch-Dest"); d != "" && d != "document" {
		return false
	}
	return strings.Contains(strings.ToLower(c.Get("Accept")), "text/html") && !dataPath.MatchString(c.Path()) &&
		c.Get("Upgrade") == "" && c.Get("RSC") == "" && c.Get("Next-Router-State-Tree") == ""
}

func writeTestCA(work, ip string, hosts []string) tls.Certificate {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(err)
	caTmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "wts124-b5 test CA"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(2 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	must(err)
	ca, err := x509.ParseCertificate(caDER)
	must(err)
	must(os.WriteFile(filepath.Join(work, "test-ca.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0600))
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(err)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "wts124-b5 test leaf"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		DNSNames: hosts, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	if parsed := net.ParseIP(ip); parsed != nil {
		leaf.IPAddresses = []net.IP{parsed}
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, ca, &leafKey.PublicKey, caKey)
	must(err)
	return tls.Certificate{Certificate: [][]byte{leafDER}, PrivateKey: leafKey}
}

func main() {
	mode := flag.String("mode", "", "lan|domain (empty = legacy loopback TLS)")
	listen := flag.String("listen", "", "ip:port")
	originFlag := flag.String("origin", "", "canonical public origin")
	rootFlag := flag.String("root", "", "repo root")
	workFlag := flag.String("work", "", "work dir")
	upstreamFlag := flag.String("upstream", "", "isolated frontend upstream")
	dummy := flag.String("dummy-port-listen", "", "lan: same-ip other-port cookie-presence probe")
	control := flag.String("control-listen", "", "loopback ip:port for POST /__fixture/expire-all")
	flag.Parse()
	root, work, upstreamArg, origin := *rootFlag, *workFlag, *upstreamFlag, *originFlag
	if *mode == "" {
		root, work, upstreamArg, origin = flag.Arg(0), flag.Arg(1), flag.Arg(2), "https://127.0.0.1:18443"
	} else if *mode != "lan" && *mode != "domain" {
		panic("mode must be lan or domain")
	} else {
		os.Setenv("WTS_AUTH_DISABLED", "false")
	}
	upstream, err := url.Parse(upstreamArg)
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
	if *mode != "" {
		sessions = handlers.NewWebSessionsForMode(op, *mode, origin)
	}
	originURL, err := url.Parse(origin)
	must(err)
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
	if *mode != "" {
		// nginx @session_required/@session_forbidden: a browser document that the session
		// layer rejects (401 stale/missing, 403 wrong Host) goes to /login; data stays JSON.
		app.Use(func(c *fiber.Ctx) error {
			err := c.Next()
			if isDocumentNavigation(c) && (c.Response().StatusCode() == 401 || c.Response().StatusCode() == 403) {
				c.Response().ResetBody()
				return c.Redirect("/login", fiber.StatusFound)
			}
			return err
		})
	}
	handlers.RegisterWebSessions(app, &handlers.Deps{Operator: op, WebSessions: sessions})
	app.Use(func(c *fiber.Ctx) error {
		// Same admission as nginx: wrong Host is 403, missing/expired session 401.
		var session *handlers.WebSession
		var err error
		if *mode != "" && string(c.Context().Host()) != originURL.Host {
			err = c.Status(403).JSON(fiber.Map{"code": "csrf_rejected", "message": "권한 없음", "details": nil})
		} else if session, err = sessions.Validate(c, c.Method(), c.Get("Upgrade")); session != nil {
			return c.Next()
		}
		return err
	})
	app.All("/api/fixture", op.RequireOperator, func(c *fiber.Ctx) error { return c.SendStatus(204) })
	proxy := httputil.NewSingleHostReverseProxy(upstream)
	app.Use(func(c *fiber.Ctx) error {
		if c.Method() != "GET" || (!strings.HasPrefix(c.Path(), "/trading") && !strings.HasPrefix(c.Path(), "/watch-live")) || strings.Contains(c.Path(), "/api/") {
			return c.SendStatus(404)
		}
		return adaptor.HTTPHandler(proxy)(c)
	})
	if *mode == "" {
		serveLegacy(app)
		return
	}
	// Test control (loopback only, never the public listener): real server-side
	// expiry by logging in and calling logout-all through the app itself.
	if *control != "" {
		ctl := fiber.New(fiber.Config{DisableStartupMessage: true})
		ctl.Post("/__fixture/expire-all", func(c *fiber.Ctx) error {
			login, _ := http.NewRequest("POST", "/auth/login", bytes.NewReader([]byte(`{"password":"`+strings.Repeat("a", 64)+`"}`)))
			for k, v := range map[string]string{"Host": originURL.Host, "Origin": origin, "X-WTS-Request": "1", "Content-Type": "application/json"} {
				login.Header.Set(k, v)
			}
			login.Host = originURL.Host
			resp, err := app.Test(login, -1)
			if err != nil || resp.StatusCode != 204 && resp.StatusCode != 200 {
				return c.SendStatus(502)
			}
			out, _ := http.NewRequest("POST", "/auth/logout-all", nil)
			out.Host = originURL.Host
			out.Header.Set("Origin", origin)
			out.Header.Set("X-WTS-Request", "1")
			for _, ck := range resp.Cookies() {
				out.AddCookie(ck)
			}
			if r2, err := app.Test(out, -1); err != nil || r2.StatusCode != 204 {
				return c.SendStatus(502)
			}
			return c.SendStatus(204)
		})
		go func() { must(ctl.Listen(*control)) }()
	}
	if *dummy != "" {
		// Port-shared cookie probe (RFC 6265): reports only whether any cookie arrived.
		go func() {
			must(http.ListenAndServe(*dummy, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Access-Control-Allow-Origin", "*")
				w.Header().Set("Cache-Control", "no-store")
				_, _ = w.Write([]byte(map[bool]string{true: `{"received":true}`, false: `{"received":false}`}[len(r.Cookies()) > 0]))
			})))
		}()
	}
	ln, err := net.Listen("tcp", *listen)
	must(err)
	if *mode == "domain" {
		host, _, _ := net.SplitHostPort(*listen)
		cert := writeTestCA(work, host, []string{originURL.Hostname()})
		ln = tls.NewListener(ln, &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}})
	}
	must(http.Serve(ln, adaptor.FiberApp(app)))
}

func serveLegacy(app *fiber.App) {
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
