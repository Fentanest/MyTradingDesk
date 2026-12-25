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

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/fentanest/mytradingdesk/pkg/svckit/httperr"
)

func main() {
	if err := orderguard.CheckResponseContract(); err != nil {
		log.Fatalf("order response contract startup validation failed: %v", err)
	}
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

	port := os.Getenv("PORT")
	if port == "" {
		port = "2996"
	}
	server := &http.Server{Addr: ":" + port, Handler: coordinatorHandler(coordinator, egress), ReadHeaderTimeout: 5 * time.Second}
	log.Printf("LS provider-wide coordinator listening on :%s (ledger=%s)", port, ledger)
	serverErrors := make(chan error, 1)
	go func() {
		serverErrors <- server.ListenAndServe()
	}()
	watchdogErrors := startWatchdog(coordinator.stop, 2*time.Second, coordinator.watchdogReady)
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
		coordinator.stopScheduling()
		shutdownContext, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownContext); err != nil {
			log.Printf("LS coordinator graceful shutdown: %v", err)
		}
	}
}

func coordinatorHandler(coordinator *Coordinator, egress *Egress) http.Handler {
	mux := http.NewServeMux()
	egress.registerN18(mux)
	egress.registerWSSessions(mux)
	mux.HandleFunc("GET /v2/capabilities", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, egress.Capabilities())
	})
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "live"})
	})
	mux.HandleFunc("GET /health/ready", func(w http.ResponseWriter, _ *http.Request) {
		if !egress.orderGuard.Policy.Supported {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ledger": coordinator.LedgerStatus(), "ws_sessions": egress.wsSessionSnapshot(), "status": "not_ready", "temporary_order_policy": egress.orderGuard.Policy.Readiness()})
			return
		}
		if err := egress.Ready(); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ledger": coordinator.LedgerStatus(), "ws_sessions": egress.wsSessionSnapshot(), "status": "not_ready", "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ledger": coordinator.LedgerStatus(), "ws_sessions": egress.wsSessionSnapshot(), "status": "ready", "rate_table": len(coordinator.rates), "transport_contracts": len(egress.contracts), "temporary_order_policy": egress.orderGuard.Policy.Readiness(), "n18_supervised": egress.n18Readiness()})
	})
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		if !egress.orderGuard.Policy.Supported {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ledger": coordinator.LedgerStatus(), "ws_sessions": egress.wsSessionSnapshot(), "status": "not_ready", "temporary_order_policy": egress.orderGuard.Policy.Readiness()})
			return
		}
		if err := egress.Ready(); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ledger": coordinator.LedgerStatus(), "ws_sessions": egress.wsSessionSnapshot(), "status": "not_ready", "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ledger": coordinator.LedgerStatus(), "ws_sessions": egress.wsSessionSnapshot(), "status": "ready", "rate_table": len(coordinator.rates), "transport_contracts": len(egress.contracts), "temporary_order_policy": egress.orderGuard.Policy.Readiness(), "n18_supervised": egress.n18Readiness()})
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
			var denial *orderguard.Denial
			if errors.As(err, &denial) {
				writeJSON(w, http.StatusOK, sessionBlocked(request, denial))
				return
			}
			var unavailable executeUnavailable
			var invalid executeInvalid
			status := http.StatusInternalServerError
			switch {
			case errors.Is(err, context.DeadlineExceeded):
				status = http.StatusGatewayTimeout
			case errors.Is(err, context.Canceled), errors.As(err, &unavailable):
				status = http.StatusServiceUnavailable
			case errors.As(err, &invalid):
				status = http.StatusUnprocessableEntity
			}
			writeJSON(w, status, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, response)
	})
	mux.HandleFunc("POST /v2/ws-token", egress.serveWSToken)
	return httperr.StandardizeHTTPErrors(mux)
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

// serveWSToken authenticates the signed caller before token issuance.
func (e *Egress) serveWSToken(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	var request struct {
		Caller  string `json:"caller"`
		Profile string `json:"profile"`
		// Secret feedback, covered by the same signature as the caller.
		RejectedToken string `json:"rejected_token"`
		// Key selects a realtime subscription key (F1); 0 is the order key. It
		// is part of the signed body, never a query parameter.
		Key             int    `json:"key"`
		WSSessionSchema int    `json:"ws_session_schema_version"`
		ProcessBootID   string `json:"process_boot_id"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid LS WS token request"})
		return
	}
	if !e.Authenticate(body, r.Header.Get("X-LS-Signature"), request.Caller) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "invalid LS caller signature"})
		return
	}
	if !validWSOwner(request.Caller) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "caller is not authorized for an LS WS token"})
		return
	}
	if snapshot, reason := e.validateWSTokenSessionContract(request.Caller, request.ProcessBootID, request.WSSessionSchema); reason != "" {
		status := http.StatusConflict
		if reason == "ws_session_owner_unconfirmed" {
			status = http.StatusServiceUnavailable
		}
		writeWSSessionFailure(w, status, reason, snapshot)
		return
	}
	response, err := e.wsTokenForKey(r.Context(), request.Caller, request.Profile, request.Key, request.RejectedToken)
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, response)
}
