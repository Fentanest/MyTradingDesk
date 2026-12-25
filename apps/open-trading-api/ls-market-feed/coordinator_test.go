package main

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/httperr"
)

func TestMissingCoordinatorURLFailsClosed(t *testing.T) {
	t.Setenv("LS_COORDINATOR_URL", "")
	var response map[string]any
	err := coordinatorPost(context.Background(), "/v2/ws-token", map[string]string{"caller": "ls-market-feed"}, &response)
	if err == nil || !strings.Contains(err.Error(), "standalone LS feed REST is disabled") {
		t.Fatalf("missing coordinator did not fail closed: %v", err)
	}
}

func TestMissingCoordinatorSecretFailsClosed(t *testing.T) {
	t.Setenv("LS_COORDINATOR_URL", "http://127.0.0.1:1")
	t.Setenv("LS_COORDINATOR_AUTH_SECRET_FILE", t.TempDir()+"/missing")
	_, err := issueCoordinatorWSToken(context.Background(), 0)
	if err == nil || !strings.Contains(err.Error(), "coordinator secret") {
		t.Fatalf("missing HMAC secret did not fail closed: %v", err)
	}
}

func TestCoordinatorRetryClassification(t *testing.T) {
	tests := []struct {
		name  string
		err   error
		want  bool
		class string
	}{
		{"coordinator not ready", &coordinatorHTTPError{UpstreamStatusError: httperr.UpstreamStatusError{StatusCode: http.StatusUnprocessableEntity}}, true, "coordinator_not_ready"},
		{"rate limited", &coordinatorHTTPError{UpstreamStatusError: httperr.UpstreamStatusError{StatusCode: http.StatusTooManyRequests}}, true, "coordinator_throttled"},
		{"server error", &coordinatorHTTPError{UpstreamStatusError: httperr.UpstreamStatusError{StatusCode: http.StatusBadGateway}}, true, "coordinator_server"},
		{"unauthorized", &coordinatorHTTPError{UpstreamStatusError: httperr.UpstreamStatusError{StatusCode: http.StatusUnauthorized}}, false, "coordinator_rejected"},
		{"missing local config", &coordinatorConfigError{message: "missing"}, false, "configuration"},
		{"transport timeout", context.DeadlineExceeded, true, "coordinator_timeout"},
		{"transport", errors.New("dial failed"), true, "coordinator_transport"},
		{"shutdown", context.Canceled, false, "stopped"},
		{"catalog", &universeCatalogError{err: errors.New("missing master")}, true, "universe_catalog"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := retryableCoordinatorError(tc.err); got != tc.want {
				t.Fatalf("retryableCoordinatorError(%v)=%v want %v", tc.err, got, tc.want)
			}
			if got := coordinatorErrorClass(tc.err); got != tc.class {
				t.Fatalf("coordinatorErrorClass(%v)=%q want %q", tc.err, got, tc.class)
			}
		})
	}
}

func TestInitialShardCatalogFailureReportsClassAndRetries(t *testing.T) {
	t.Setenv("LS_FEED_DATA_ROOT", filepath.Join(t.TempDir(), "us"))
	var output bytes.Buffer
	previousOutput := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previousOutput) })
	f := newFeed(Config{}, nil, time.UTC)
	_, fetchErr := FetchUniverse(context.Background())
	if fetchErr == nil {
		t.Fatal("missing master unexpectedly loaded")
	}
	catalogErr := &universeCatalogError{err: fetchErr}
	f.setInitState("waiting_coordinator", catalogErr)
	_, class, _, _ := f.currentInitState()
	if class != "universe_catalog" {
		t.Fatalf("health error class=%q", class)
	}
	attempts := 0
	err := f.connectInitialShards(context.Background(), func(context.Context) error {
		attempts++
		if attempts == 1 {
			return catalogErr
		}
		return nil
	}, time.Millisecond, time.Millisecond)
	if err != nil || attempts != 2 || f.initRetries.Load() != 1 {
		t.Fatalf("error=%v attempts=%d retries=%d", err, attempts, f.initRetries.Load())
	}
	if !strings.Contains(output.String(), "class=universe_catalog retry=1") {
		t.Fatalf("retry log=%q", output.String())
	}
}

func TestInitialShardBuildRetriesInSameProcessThenBecomesReady(t *testing.T) {
	f := newFeed(Config{}, nil, time.UTC)
	attempts := 0
	err := f.connectInitialShards(context.Background(), func(context.Context) error {
		attempts++
		if attempts < 3 {
			return &coordinatorHTTPError{UpstreamStatusError: httperr.UpstreamStatusError{Op: "/v2/ws-token", StatusCode: http.StatusUnprocessableEntity}}
		}
		return nil
	}, time.Millisecond, 2*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	state, lastErrClass, nextRetryAt, lastSuccessAt := f.currentInitState()
	if attempts != 3 || f.initRetries.Load() != 2 || state != "streaming" || lastErrClass != "" || nextRetryAt != "" || lastSuccessAt == "" {
		t.Fatalf("attempts=%d retries=%d state=%q class=%q next=%q success=%q", attempts, f.initRetries.Load(), state, lastErrClass, nextRetryAt, lastSuccessAt)
	}
}

func TestInitialShardBuildDoesNotRetryStructuralConfig(t *testing.T) {
	f := newFeed(Config{}, nil, time.UTC)
	attempts := 0
	want := &coordinatorConfigError{message: "missing secret"}
	err := f.connectInitialShards(context.Background(), func(context.Context) error {
		attempts++
		return want
	}, time.Millisecond, time.Millisecond)
	if !errors.Is(err, want) {
		t.Fatalf("error=%v want=%v", err, want)
	}
	state, lastErrClass, _, _ := f.currentInitState()
	if attempts != 1 || f.initRetries.Load() != 0 || state != "config_error" {
		t.Fatalf("attempts=%d retries=%d state=%q", attempts, f.initRetries.Load(), state)
	}
	if lastErrClass != "configuration" {
		t.Fatalf("last error class=%q", lastErrClass)
	}
}

func TestCoordinatorHTTPErrorDoesNotExposeResponseBody(t *testing.T) {
	err := &coordinatorHTTPError{UpstreamStatusError: httperr.UpstreamStatusError{Op: "/v2/ws-token", StatusCode: http.StatusUnprocessableEntity, Body: "secret response"}}
	if strings.Contains(err.Error(), err.Body) {
		t.Fatalf("coordinator error exposed response body: %s", err)
	}
	if got := coordinatorErrorClass(err); got != "coordinator_not_ready" {
		t.Fatalf("error class=%q", got)
	}
}

func TestInitialShardRetryCancelsPromptly(t *testing.T) {
	f := newFeed(Config{}, nil, time.UTC)
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- f.connectInitialShards(ctx, func(context.Context) error {
			select {
			case <-started:
			default:
				close(started)
			}
			return &coordinatorHTTPError{UpstreamStatusError: httperr.UpstreamStatusError{StatusCode: http.StatusUnprocessableEntity}}
		}, time.Hour, time.Hour)
	}()
	<-started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel error=%v", err)
		}
	case <-time.After(testWaitLimit(t)):
		t.Fatal("retry wait ignored context cancellation")
	}
}
