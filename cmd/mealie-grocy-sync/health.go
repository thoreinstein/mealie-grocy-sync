package main

import (
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"
)

// newHandler serves the health check. lastPoll holds the time of the last successful
// poll, and nil before the first one.
func newHandler(db *sql.DB, lastPoll *atomic.Pointer[time.Time]) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		health := struct {
			Status             string     `json:"status"`
			LastSuccessfulPoll *time.Time `json:"last_successful_poll"`
		}{Status: "ok"}
		code := http.StatusOK
		if err := db.PingContext(r.Context()); err != nil {
			slog.Error("health check", "error", err)
			health.Status, code = "database unavailable", http.StatusServiceUnavailable
		}
		if polled := lastPoll.Load(); polled != nil {
			utc := polled.UTC()
			health.LastSuccessfulPoll = &utc
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		if err := json.NewEncoder(w).Encode(health); err != nil {
			slog.Error("write health", "error", err)
		}
	})
	return mux
}
