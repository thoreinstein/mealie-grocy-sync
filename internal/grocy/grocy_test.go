package grocy

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func serve(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/stock/products/7/consume" {
			t.Errorf("request = %s %s", r.Method, r.URL)
		}
		if got := r.Header.Get("GROCY-API-KEY"); got != "secret" {
			t.Errorf("key = %q", got)
		}
		// Grocy ignores a body that is not declared as JSON.
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q", got)
		}
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request["amount"] != 0.25 {
			t.Errorf("body = %v, %v", request, err)
		}
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server
}

func TestConsume(t *testing.T) {
	// Taking stock from two entries makes two rows in one transaction.
	server := serve(t, 200, `[{"id":4,"amount":-0.2,"transaction_id":"6b30"},{"id":5,"amount":-0.05,"transaction_id":"6b30"}]`)
	for _, base := range []string{server.URL, server.URL + "/"} {
		got, err := Consume(t.Context(), base, "secret", 7, 0.25)
		if err != nil || got != "6b30" {
			t.Errorf("transaction = %q, %v", got, err)
		}
	}
}

func TestConsumeFails(t *testing.T) {
	stopped := httptest.NewServer(nil)
	stopped.Close()
	for _, test := range []struct {
		name, url string
		want      error
	}{
		{"too little stock", serve(t, 400, `{"error_message":"Amount to be consumed cannot be > current stock amount (if supplied, at the desired location)"}`).URL, ErrInsufficientStock},
		{"no stock and a tiny amount", serve(t, 400, `{"error_message":"No transaction was found by the given transaction id"}`).URL, ErrInsufficientStock},
		{"unknown product", serve(t, 400, `{"error_message":"Product does not exist or is inactive"}`).URL, ErrRejected},
		{"bad key", serve(t, 401, ``).URL, ErrRejected},
		{"not running", stopped.URL, ErrRejected},
		{"server error", serve(t, 500, `{}`).URL, nil},
		{"not JSON", serve(t, 200, `<html>`).URL, nil},
		{"no rows", serve(t, 200, `[]`).URL, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := Consume(t.Context(), test.url, "secret", 7, 0.25)
			if err == nil {
				t.Fatal("no error")
			}
			for _, kind := range []error{ErrInsufficientStock, ErrRejected} {
				if got := errors.Is(err, kind); got != (kind == test.want) {
					t.Errorf("%v: is %v = %t", err, kind, got)
				}
			}
		})
	}
}

func TestUndo(t *testing.T) {
	for _, test := range []struct {
		status int
		body   string
		ok     bool
	}{
		{204, "", true},
		{400, `{"error_message":"This transaction was not found or already undone"}`, true},
		{400, `{"error_message":"Booking has subsequent dependent bookings, undo not possible"}`, false},
		{401, "", false},
		{500, "", false},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.URL.Path != "/api/stock/transactions/6b30/undo" || r.Header.Get("GROCY-API-KEY") != "secret" {
				t.Errorf("request = %s %s", r.Method, r.URL)
			}
			w.WriteHeader(test.status)
			w.Write([]byte(test.body))
		}))
		if err := Undo(t.Context(), server.URL, "secret", "6b30"); (err == nil) != test.ok {
			t.Errorf("%d %s: error = %v", test.status, test.body, err)
		}
		server.Close()
	}
}
