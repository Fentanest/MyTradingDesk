package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptrace"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

func TestN51GatewayRequestMetadataSurvivesKeepAliveReuse(t *testing.T) {
	config := gatewayFiberConfig()
	config.DisableStartupMessage = true
	app := fiber.New(config)
	const lanes = 4
	type metadata struct{ code, query string }
	var readAfterOverwrite [lanes]chan struct{}
	var saved [lanes]chan metadata
	for i := range saved {
		readAfterOverwrite[i] = make(chan struct{})
		saved[i] = make(chan metadata, 1)
	}
	app.Get("/api/markets/realtime/daily-candles/:code", func(c *fiber.Ctx) error {
		lane := c.QueryInt("lane")
		code, query := c.Params("code"), c.Query("q")
		go func() {
			<-readAfterOverwrite[lane]
			saved[lane] <- metadata{code, query}
		}()
		return c.SendStatus(http.StatusNoContent)
	})
	app.Get("/internal/candle-ingestion/history-cache/:code", func(c *fiber.Ctx) error {
		_ = c.Query("q") // Parse a replacement into the same fasthttp query slots.
		return c.SendStatus(http.StatusNoContent)
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan error, 1)
	go func() { stopped <- app.Listener(ln) }()
	t.Cleanup(func() {
		if err := app.ShutdownWithTimeout(time.Second); err != nil {
			t.Error(err)
		}
		if err := <-stopped; err != nil {
			t.Error(err)
		}
	})

	results := make(chan error, lanes)
	for i := range lanes {
		go func() {
			defer close(readAfterOverwrite[i])
			transport := &http.Transport{MaxConnsPerHost: 1}
			defer transport.CloseIdleConnections()
			client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
			get := func(path string, requireReuse bool) error {
				req, err := http.NewRequest(http.MethodGet, "http://"+ln.Addr().String()+path, nil)
				if err != nil {
					return err
				}
				reused := false
				trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) { reused = info.Reused }}
				resp, err := client.Do(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
				if err != nil {
					return err
				}
				_, err = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				if err != nil {
					return err
				}
				if resp.StatusCode != http.StatusNoContent || requireReuse && !reused {
					return fmt.Errorf("%s: status=%d reused=%v", path, resp.StatusCode, reused)
				}
				return nil
			}
			err := get("/api/markets/realtime/daily-candles/000660?q=before&lane="+strconv.Itoa(i), false)
			if err == nil {
				err = get("/internal/candle-ingestion/history-cache/005930?q=AFTER!", true)
			}
			results <- err
		}()
	}
	for range lanes {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	if t.Failed() {
		return
	}
	for i := range saved {
		if got := <-saved[i]; got != (metadata{"000660", "before"}) {
			t.Errorf("lane %d metadata after request reuse = %#v", i, got)
		}
	}
}

func TestN51EveryProductionFiberAppIsImmutable(t *testing.T) {
	files := token.NewFileSet()
	hasImmutable := func(expr ast.Expr, qualifier string) bool {
		literal, ok := expr.(*ast.CompositeLit)
		if !ok {
			return false
		}
		selector, ok := literal.Type.(*ast.SelectorExpr)
		if !ok || selector.Sel.Name != "Config" {
			return false
		}
		pkg, ok := selector.X.(*ast.Ident)
		if !ok || pkg.Name != qualifier {
			return false
		}
		for _, item := range literal.Elts {
			field, ok := item.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, keyOK := field.Key.(*ast.Ident)
			value, valueOK := field.Value.(*ast.Ident)
			if keyOK && key.Name == "Immutable" && valueOK && value.Name == "true" && value.Obj == nil {
				return true
			}
		}
		return false
	}
	apps := 0
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		file, err := parser.ParseFile(files, path, nil, 0)
		if err != nil {
			return err
		}
		for _, spec := range file.Imports {
			importPath, _ := strconv.Unquote(spec.Path.Value)
			if importPath != "github.com/gofiber/fiber/v2" {
				continue
			}
			qualifier := "fiber"
			if spec.Name != nil {
				qualifier = spec.Name.Name
			}
			if qualifier == "." {
				t.Errorf("%s: use a named Fiber import so app construction can be checked", path)
				continue
			}
			verified := make(map[*ast.SelectorExpr]bool)
			ast.Inspect(file, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok || len(call.Args) != 1 {
					return true
				}
				selector, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || selector.Sel.Name != "New" {
					return true
				}
				arg := call.Args[0]
				verified[selector] = hasImmutable(arg, qualifier)
				if helper, ok := arg.(*ast.CallExpr); ok && path == "main.go" {
					name, named := helper.Fun.(*ast.Ident)
					if named && name.Name == "gatewayFiberConfig" && name.Obj != nil && len(helper.Args) == 0 {
						decl, declared := name.Obj.Decl.(*ast.FuncDecl)
						if declared && decl.Body != nil && len(decl.Body.List) == 1 {
							ret, returns := decl.Body.List[0].(*ast.ReturnStmt)
							verified[selector] = returns && len(ret.Results) == 1 && hasImmutable(ret.Results[0], qualifier)
						}
					}
				}
				return true
			})
			// Inspect New even when a caller takes it as a function value.
			ast.Inspect(file, func(node ast.Node) bool {
				selector, ok := node.(*ast.SelectorExpr)
				if !ok || selector.Sel.Name != "New" {
					return true
				}
				pkg, ok := selector.X.(*ast.Ident)
				if ok && pkg.Name == qualifier && pkg.Obj == nil {
					apps++
					if !verified[selector] {
						t.Errorf("%s: fiber.New requires Immutable: true", files.Position(selector.Pos()))
					}
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if apps == 0 {
		t.Fatal("no production fiber.New found")
	}
}
