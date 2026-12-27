package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thoreinstein/mealie-grocy-sync/internal/store"
)

func TestHealth(t *testing.T) {
	polled := time.Date(2026, 12, 26, 15, 4, 5, 0, time.FixedZone("EST", -5*60*60))
	for _, test := range []struct {
		name     string
		lastPoll *time.Time
		closed   bool
		status   int
		body     string
	}{
		{"before the first poll", nil, false, 200, `{"status":"ok","last_successful_poll":null}`},
		{"after a poll", &polled, false, 200, `{"status":"ok","last_successful_poll":"2026-12-26T20:04:05Z"}`},
		{"without a database", nil, true, 503, `{"status":"database unavailable","last_successful_poll":null}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "sync.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if test.closed {
				db.Close()
			}
			var lastPoll atomic.Pointer[time.Time]
			lastPoll.Store(test.lastPoll)

			w := httptest.NewRecorder()
			newHandler(db, &lastPoll).ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/health", nil))
			if w.Code != test.status {
				t.Errorf("status = %d, want %d", w.Code, test.status)
			}
			if got := strings.TrimSpace(w.Body.String()); got != test.body {
				t.Errorf("body = %s, want %s", got, test.body)
			}
			if got := w.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q", got)
			}
		})
	}
}

func TestRunServesUntilStopped(t *testing.T) {
	mealie := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"total":0,"items":[]}`)
	}))
	defer mealie.Close()
	env := map[string]string{
		"START_AFTER_CREATED_AT": "2026-12-26T00:00:00Z",
		"MEALIE_URL":             mealie.URL, "MEALIE_TOKEN": "x",
		"GROCY_URL": "http://grocy", "GROCY_API_KEY": "x",
		"TZ": "America/New_York", "DB_PATH": filepath.Join(t.TempDir(), "sync.db"),
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	done := make(chan error, 1)
	go func() { done <- run(ctx, func(name string) string { return env[name] }, listener) }()

	// Health shows the first poll once it is done.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		response, err := http.Get("http://" + listener.Addr().String() + "/health")
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != 200 {
			t.Errorf("status = %d", response.StatusCode)
		}
		if !strings.Contains(string(body), `"last_successful_poll":null`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no poll")
		}
	}

	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("run = %v after a stop, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not stop")
	}
}

func TestRunRefusesBadConfig(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := run(t.Context(), func(string) string { return "" }, listener); err == nil {
		t.Error("no error")
	}
}

func TestRunNeedsAStartingPoint(t *testing.T) {
	env := map[string]string{
		"MEALIE_URL": "http://mealie", "MEALIE_TOKEN": "x",
		"GROCY_URL": "http://grocy", "GROCY_API_KEY": "x",
		"TZ": "America/New_York", "DB_PATH": filepath.Join(t.TempDir(), "sync.db"),
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), func(name string) string { return env[name] }, listener); err == nil || !strings.Contains(err.Error(), "START_AFTER_CREATED_AT") {
		t.Errorf("error = %v", err)
	}
}
