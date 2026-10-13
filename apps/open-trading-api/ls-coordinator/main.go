package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func main() {
	dataRoot := os.Getenv("DATA_ROOT")
	if dataRoot == "" {
		dataRoot = "/app/data"
	}
	ledger := filepath.Join(dataRoot, "repair-ledger", "ls-request-ledger.jsonl")
	coordinator := NewCoordinator(ledger, nil)
	defer coordinator.Close()
	egress, err := NewEgress(coordinator, dataRoot)
	if err != nil {
		log.Fatalf("LS central egress initialization failed: %v", err)
	}

	mux := http.NewServeMux()
	egress.registerN18(mux)
	mux.HandleFunc("GET /v2/capabilities", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, egress.Capabilities())
	})
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "live"})
	})
	mux.HandleFunc("GET /health/ready", func(w http.ResponseWriter, _ *http.Request) {
		if !egress.orderGuard.Policy.Supported {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "not_ready", "temporary_order_policy": egress.orderGuard.Policy.Readiness()})
			return
		}
		if err := egress.Ready(); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "not_ready", "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "ready", "rate_table": len(coordinator.rates), "transport_contracts": len(egress.contracts), "temporary_order_policy": egress.orderGuard.Policy.Readiness(), "n18_supervised": egress.n18Readiness()})
	})
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		if !egress.orderGuard.Policy.Supported {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "not_ready", "temporary_order_policy": egress.orderGuard.Policy.Readiness()})
			return
		}
		if err := egress.Ready(); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "not_ready", "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "ready", "rate_table": len(coordinator.rates), "transport_contracts": len(egress.contracts), "temporary_order_policy": egress.orderGuard.Policy.Readiness(), "n18_supervised": egress.n18Readiness()})
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = w.Write([]byte(coordinator.Metrics()))
	})
	mux.HandleFunc("GET /diagnostics/credential-identity", func(w http.ResponseWriter, _ *http.Request) {
		// Non-secret by construction; this endpoint performs no OAuth or broker I/O.
		writeJSON(w, http.StatusOK, egress.CredentialIdentity())
	})
	mux.HandleFunc("GET /diagnostics/credential-status", func(w http.ResponseWriter, _ *http.Request) {
		// Sanitized owner output only; this endpoint never performs OAuth or REST I/O.
		writeJSON(w, http.StatusOK, egress.CredentialStatus())
	})
	mux.HandleFunc("POST /v2/execute", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		var request ExecuteRequest
		if err := json.Unmarshal(body, &request); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if !egress.Authenticate(body, r.Header.Get("X-LS-Signature"), request.Caller) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "invalid LS caller signature"})
			return
		}
		response, err := egress.Execute(r.Context(), request)
		if err != nil {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, response)
	})
	mux.HandleFunc("POST /v2/ws-token", egress.serveWSToken)

	port := os.Getenv("PORT")
	if port == "" {
		port = "2996"
	}
	server := &http.Server{Addr: ":" + port, Handler: standardizeHTTPErrors(mux), ReadHeaderTimeout: 5 * time.Second}
	log.Printf("LS provider-wide coordinator listening on :%s (ledger=%s)", port, ledger)
	serverErrors := make(chan error, 1)
	go func() {
		serverErrors <- server.ListenAndServe()
	}()
	watchdogErrors := startWatchdog(coordinator.stop, 2*time.Second, coordinator.Ready)
	signalContext, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()
	select {
	case err := <-serverErrors:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Printf("LS coordinator server stopped: %v", err)
		}
	case err := <-watchdogErrors:
		log.Printf("LS coordinator watchdog terminating unhealthy process: %v", err)
		os.Exit(70)
	case <-signalContext.Done():
		// Resolve queued permits first so active HTTP handlers can return a
		// controlled error while Server.Shutdown drains them.
		coordinator.Close()
		shutdownContext, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownContext); err != nil {
			log.Printf("LS coordinator graceful shutdown: %v", err)
		}
	}
}

func startWatchdog(stop <-chan struct{}, interval time.Duration, ready func() error) <-chan error {
	errors := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if err := ready(); err != nil {
					errors <- err
					return
				}
			case <-stop:
				return
			}
		}
	}()
	return errors
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// serveWSToken keeps authentication before transport-peer admission. Only
// RemoteAddr is passed to egress; JSON and forwarded headers are not identity.
func (e *Egress) serveWSToken(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	var request struct {
		Caller  string `json:"caller"`
		Profile string `json:"profile"`
		// Key selects a realtime subscription key (F1); 0 is the order key. It
		// is part of the signed body, never a query parameter.
		Key int `json:"key"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if !e.Authenticate(body, r.Header.Get("X-LS-Signature"), request.Caller) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "invalid LS caller signature"})
		return
	}
	response, err := e.WSTokenForKey(r.Context(), request.Caller, request.Profile, r.RemoteAddr, request.Key)
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, response)
}
