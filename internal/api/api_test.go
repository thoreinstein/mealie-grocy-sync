package api

import (
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/thoreinstein/mealie-grocy-sync/internal/deduct"
	"github.com/thoreinstein/mealie-grocy-sync/internal/store"
)

type fixture struct {
	t        *testing.T
	db       *sql.DB
	deductor *deduct.Deductor
	mux      *http.ServeMux
	// answer is what Grocy does. calls are the requests it got.
	answer http.HandlerFunc
	mu     sync.Mutex
	calls  []string
}

func setUp(t *testing.T) *fixture {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f := &fixture{t: t, db: db, mux: http.NewServeMux(), answer: func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `[{"transaction_id":"t1"}]`)
	}}
	grocy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.calls = append(f.calls, r.URL.Path+" "+string(body))
		f.mu.Unlock()
		f.answer(w, r)
	}))
	t.Cleanup(grocy.Close)
	f.deductor = &deduct.Deductor{DB: db, GrocyURL: grocy.URL, GrocyAPIKey: "x"}
	Add(f.mux, f.deductor)
	f.exec(`INSERT INTO processed_events (mealie_event_id, recipe_id, local_date, event_created_at, automatic) VALUES ('e1', 'r1', '2026-12-23', '2026-12-24T00:00:00.000000Z', 0)`)
	f.exec(`INSERT INTO review_queue (mealie_event_id, recipe_id, recipe_slug, event_timestamp, ingredient_line, quantity, reason, mealie_food_id, mealie_unit_id) VALUES
		('e1', 'r1', 'pie', '2026-12-23T22:30:00.000000Z', '2 cups milk', 2, 'unmapped_food', 'milk', 'cup'),
		('e1', 'r1', 'pie', '2026-12-23T22:30:00.000000Z', NULL, NULL, 'substitution_note', NULL, NULL)`)
	return f
}

func (f *fixture) exec(query string) {
	f.t.Helper()
	if _, err := f.db.Exec(query); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) request(method, path, body string) (int, string) {
	f.t.Helper()
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequestWithContext(f.t.Context(), method, path, strings.NewReader(body)))
	if got := w.Header().Get("Content-Type"); got != "application/json" {
		f.t.Errorf("%s %s: Content-Type = %q", method, path, got)
	}
	return w.Code, strings.TrimSpace(w.Body.String())
}

func (f *fixture) want(method, path, body string, status int, answer string) {
	f.t.Helper()
	code, got := f.request(method, path, body)
	if code != status || !strings.Contains(got, answer) {
		f.t.Errorf("%s %s %s = %d %s, want %d %s", method, path, body, code, got, status, answer)
	}
}

// row returns one row with its columns joined by spaces.
func (f *fixture) row(query string) string {
	f.t.Helper()
	var got string
	if err := f.db.QueryRow(query).Scan(&got); err != nil {
		f.t.Fatal(err)
	}
	return got
}

func (f *fixture) wantRow(query, want string) {
	f.t.Helper()
	if got := f.row(query); got != want {
		f.t.Errorf("%s = %q, want %q", query, got, want)
	}
}

const (
	reviewRow = `SELECT status || ' ' || reason FROM review_queue WHERE id = 1`
	logRow    = `SELECT mealie_event_id || ' ' || recipe_id || ' ' || local_date || ' ' || ifnull(mealie_food_id, '-') || ' ' || grocy_product_id || ' ' || amount || ' ' || status || ' ' || ifnull(grocy_transaction_id, '-') FROM deduction_log ORDER BY id DESC LIMIT 1`
	consume   = `{"action":"consume","grocy_product_id":7,"amount":0.5}`
)

func TestReview(t *testing.T) {
	f := setUp(t)
	code, got := f.request("GET", "/review", "")
	want := `[{"id":1,"recipe_slug":"pie","ingredient_line":"2 cups milk","quantity":2,"event_timestamp":"2026-12-23T22:30:00.000000Z","reason":"unmapped_food","mealie_food_id":"milk","mealie_unit_id":"cup"},` +
		`{"id":2,"recipe_slug":"pie","ingredient_line":null,"quantity":null,"event_timestamp":"2026-12-23T22:30:00.000000Z","reason":"substitution_note","mealie_food_id":null,"mealie_unit_id":null}]`
	if code != 200 || got != want {
		t.Errorf("review = %d %s, want %s", code, got, want)
	}
	f.want("POST", "/review/1/resolve", `{"action":"dismiss"}`, 200, `{"status":"dismissed"}`)
	f.want("POST", "/review/2/resolve", `{"action":"mark_resolved"}`, 200, `{"status":"resolved"}`)
	if code, got := f.request("GET", "/review", ""); code != 200 || got != "[]" {
		t.Errorf("review = %d %s, want an empty list", code, got)
	}
	f.want("POST", "/review/1/resolve", consume, 409, "already dismissed")
	if len(f.calls) != 0 {
		t.Errorf("Grocy got %q", f.calls)
	}
}

func TestResolveRefuses(t *testing.T) {
	f := setUp(t)
	for _, test := range []struct {
		path, body string
		status     int
	}{
		{"/review/99/resolve", `{"action":"dismiss"}`, 404},
		{"/review/x/resolve", `{"action":"dismiss"}`, 404},
		{"/review/1/resolve", `not JSON`, 400},
		{"/review/1/resolve", `{"action":"eat"}`, 400},
		{"/review/1/resolve", `{"action":"dismiss","ammount":1}`, 400},
		{"/review/1/resolve", `{"action":"dismiss","amount":1}`, 400},
		{"/review/1/resolve", `{"action":"consume"}`, 400},
		{"/review/1/resolve", `{"action":"consume","grocy_product_id":7}`, 400},
		{"/review/1/resolve", `{"action":"consume","grocy_product_id":7,"amount":-1}`, 400},
		{"/review/1/resolve", `{"action":"consume","grocy_product_id":7,"amount":0.0000001}`, 400},
		{"/review/1/resolve", `{"action":"consume","amount":1}`, 400},
	} {
		f.want("POST", test.path, test.body, test.status, `{"error":`)
	}
	f.wantRow(reviewRow, "needs_review unmapped_food")
	if len(f.calls) != 0 {
		t.Errorf("Grocy got %q", f.calls)
	}
}

func TestResolveConsumes(t *testing.T) {
	f := setUp(t)
	f.want("POST", "/review/1/resolve", consume, 200, `{"status":"resolved","deduction_id":1}`)
	f.wantRow(logRow, "e1 r1 2026-12-23 milk 7 0.5 consumed t1")
	// The original reason is kept.
	f.wantRow(reviewRow, "resolved unmapped_food")
	f.want("POST", "/review/1/resolve", consume, 409, "already resolved")
	f.want("POST", "/review/2/resolve", consume, 200, `"deduction_id":2`)
	f.wantRow(logRow, "e1 r1 2026-12-23 - 7 0.5 consumed t1")
	if len(f.calls) != 2 {
		t.Errorf("Grocy got %q", f.calls)
	}
}

func TestResolveConsumesOnceWhenSentTwice(t *testing.T) {
	f := setUp(t)
	var wait sync.WaitGroup
	for range 5 {
		wait.Go(func() { f.request("POST", "/review/1/resolve", consume) })
	}
	wait.Wait()
	if len(f.calls) != 1 {
		t.Errorf("Grocy got %q", f.calls)
	}
}

func TestResolveKeepsAFailedConsumeOpen(t *testing.T) {
	for _, test := range []struct {
		answer http.HandlerFunc
		status int
		reason string
	}{
		{func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(400)
			io.WriteString(w, `{"error_message":"Amount to be consumed cannot be > current stock amount"}`)
		}, 409, "insufficient_stock"},
		{func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) }, 502, "grocy_error"},
		{func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }, 502, "unconfirmed"},
	} {
		f := setUp(t)
		works := f.answer
		f.answer = test.answer
		f.want("POST", "/review/1/resolve", consume, test.status, test.reason)
		f.wantRow(reviewRow, "needs_review "+test.reason)
		f.wantRow(logRow, "e1 r1 2026-12-23 milk 7 0.5 "+test.reason+" -")
		f.answer = works
		f.want("POST", "/review/1/resolve", consume, 200, "resolved")
	}
}

func TestResolveIsUnconfirmedDuringTheCall(t *testing.T) {
	f := setUp(t)
	var during string
	f.answer = func(w http.ResponseWriter, _ *http.Request) {
		during = f.row(reviewRow)
		io.WriteString(w, `[{"transaction_id":"t1"}]`)
	}
	f.want("POST", "/review/1/resolve", consume, 200, "resolved")
	if during != "needs_review unconfirmed" {
		t.Errorf("review during the call = %q", during)
	}
}

func TestDryRunChangesNothingInGrocy(t *testing.T) {
	f := setUp(t)
	f.want("POST", "/review/1/resolve", consume, 200, "resolved")
	f.deductor.DryRun = true
	f.want("POST", "/review/2/resolve", consume, 409, "DRY_RUN")
	f.want("POST", "/deductions/1/undo", "", 409, "DRY_RUN")
	f.want("POST", "/review/2/resolve", `{"action":"dismiss"}`, 200, "dismissed")
	if len(f.calls) != 1 {
		t.Errorf("Grocy got %q", f.calls)
	}
}

func TestMappings(t *testing.T) {
	const rows = `SELECT group_concat(mealie_food_name || ' ' || ifnull(mealie_unit_id, '-') || ' ' || ifnull(grocy_product_id, '-') || ' ' || ifnull(factor, '-') || ' ' || is_tracked, '; ') FROM (SELECT * FROM ingredient_mappings ORDER BY id)`
	f := setUp(t)
	f.exec(`INSERT INTO ingredient_mappings (mealie_food_id, mealie_food_name) VALUES ('milk', 'whole milk')`)
	f.want("POST", "/mappings", `{"mealie_food_id":"milk","grocy_product_id":7,"factor":1}`, 200, `{"id":1}`)
	f.wantRow(rows, "whole milk - 7 1.0 1")
	f.want("POST", "/mappings", `{"mealie_food_id":"milk","mealie_unit_id":"cup","grocy_product_id":7,"factor":0.25}`, 200, `{"id":2}`)
	f.want("POST", "/mappings", `{"mealie_food_id":"milk","mealie_unit_id":"cup","grocy_product_id":8,"factor":0.5}`, 200, `{"id":2}`)
	f.want("POST", "/mappings", `{"mealie_food_id":"milk","is_tracked":false}`, 200, `{"id":1}`)
	f.wantRow(rows, "whole milk - - - 0; whole milk cup 8 0.5 1")
	f.want("POST", "/mappings", `{"mealie_food_id":"egg","mealie_food_name":"egg","grocy_product_id":9,"factor":0.1}`, 200, `{"id":`)
	f.wantRow(rows, "whole milk - - - 0; whole milk cup 8 0.5 1; egg - 9 0.1 1")

	before := f.row(rows)
	for _, body := range []string{
		`{}`,
		`{"grocy_product_id":7,"factor":1}`,
		`{"mealie_food_id":"new","grocy_product_id":7,"factor":1}`,
		`{"mealie_food_id":"milk","factor":1}`,
		`{"mealie_food_id":"milk","grocy_product_id":7}`,
		`{"mealie_food_id":"milk","grocy_product_id":0,"factor":1}`,
		`{"mealie_food_id":"milk","grocy_product_id":7,"factor":0}`,
		`{"mealie_food_id":"milk","mealie_unit_id":"","grocy_product_id":7,"factor":1}`,
		`{"mealie_food_id":"milk","grocy_product_id":7,"factor":1,"tracked":false}`,
	} {
		f.want("POST", "/mappings", body, 400, `{"error":`)
	}
	f.wantRow(rows, before)
}

func TestUndo(t *testing.T) {
	f := setUp(t)
	f.want("POST", "/review/1/resolve", consume, 200, `"deduction_id":1`)
	f.answer = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }
	f.want("POST", "/deductions/1/undo", "", 502, "error")
	f.wantRow(logRow, "e1 r1 2026-12-23 milk 7 0.5 consumed t1")

	f.answer = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }
	f.want("POST", "/deductions/1/undo", "", 200, `{"status":"undone"}`)
	f.wantRow(logRow, "e1 r1 2026-12-23 milk 7 0.5 undone t1")
	if got := f.calls[len(f.calls)-1]; !strings.HasPrefix(got, "/api/stock/transactions/t1/undo ") {
		t.Errorf("Grocy got %q", got)
	}
	calls := len(f.calls)
	f.want("POST", "/deductions/1/undo", "", 409, "undone")
	f.want("POST", "/deductions/99/undo", "", 404, "error")
	f.want("POST", "/deductions/x/undo", "", 404, "error")
	for _, status := range []string{"dry_run", "insufficient_stock", "unconfirmed"} {
		f.exec(fmt.Sprintf(`UPDATE deduction_log SET status = '%s'`, status))
		f.want("POST", "/deductions/1/undo", "", 409, status)
	}
	if len(f.calls) != calls {
		t.Errorf("Grocy got %q", f.calls[calls:])
	}
}

func TestUndoAlreadyDoneInGrocy(t *testing.T) {
	f := setUp(t)
	f.want("POST", "/review/1/resolve", consume, 200, "resolved")
	f.answer = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(400)
		io.WriteString(w, `{"error_message":"This transaction was not found or already undone"}`)
	}
	f.want("POST", "/deductions/1/undo", "", 200, `{"status":"undone"}`)
}

func TestOtherSitesAreRefused(t *testing.T) {
	f := setUp(t)
	for _, path := range []string{"/review/1/resolve", "/mappings", "/deductions/1/undo"} {
		r := httptest.NewRequestWithContext(t.Context(), "POST", path, strings.NewReader(`{"action":"dismiss"}`))
		r.Header.Set("Sec-Fetch-Site", "cross-site")
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, r)
		if w.Code != 403 || !strings.Contains(w.Body.String(), `{"error":`) {
			t.Errorf("%s = %d %s", path, w.Code, w.Body)
		}
	}
	f.wantRow(reviewRow, "needs_review unmapped_food")
}

// withRecipe adds a Mealie whose recipe has a mapped and an unmapped food.
func (f *fixture) withRecipe() {
	mealie := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/recipes/r1" {
			f.t.Errorf("Mealie request = %s", r.URL)
		}
		io.WriteString(w, `{"recipeIngredient":[
			{"food":{"id":"egg"},"unit":null,"quantity":2,"display":"2 eggs"},
			{"food":{"id":"milk"},"unit":{"id":"cup"},"quantity":1,"display":"1 cup milk"}]}`)
	}))
	f.t.Cleanup(mealie.Close)
	f.deductor.MealieURL = mealie.URL
	f.exec(`INSERT INTO ingredient_mappings (mealie_food_id, mealie_food_name, grocy_product_id, factor) VALUES ('egg', 'egg', 9, 0.1)`)
}

func TestResolveDeductsAWholeCook(t *testing.T) {
	f := setUp(t)
	f.withRecipe()
	f.want("POST", "/review/2/resolve", `{"action":"deduct"}`, 200, `{"status":"resolved","sent_to_review":1}`)
	f.wantRow(logRow, "e1 r1 2026-12-23 egg 9 0.2 consumed t1")
	f.wantRow(`SELECT status || ' ' || reason FROM review_queue WHERE id = 2`, "resolved substitution_note")
	f.wantRow(`SELECT mealie_event_id || ' ' || recipe_id || ' ' || recipe_slug || ' ' || event_timestamp || ' ' || ingredient_line || ' ' || quantity || ' ' || reason || ' ' || mealie_food_id || ' ' || mealie_unit_id || ' ' || status FROM review_queue WHERE id = 3`,
		"e1 r1 pie 2026-12-23T22:30:00.000000Z 1 cup milk 1.0 unmapped_food milk cup needs_review")
	f.want("POST", "/review/2/resolve", `{"action":"deduct"}`, 409, "already resolved")
	if len(f.calls) != 1 {
		t.Errorf("Grocy got %q", f.calls)
	}
}

func TestResolveDeductRefuses(t *testing.T) {
	f := setUp(t)
	// Mealie cannot be reached yet, so the cook stays open.
	f.want("POST", "/review/2/resolve", `{"action":"deduct"}`, 502, `{"error":`)
	f.withRecipe()
	f.want("POST", "/review/1/resolve", `{"action":"deduct"}`, 409, "whole cook")
	f.want("POST", "/review/2/resolve", `{"action":"deduct","amount":1}`, 400, "only for consume")
	f.deductor.DryRun = true
	f.want("POST", "/review/2/resolve", `{"action":"deduct"}`, 409, "DRY_RUN")
	f.wantRow(`SELECT status || ' ' || reason FROM review_queue WHERE id = 2`, "needs_review substitution_note")
	if len(f.calls) != 0 {
		t.Errorf("Grocy got %q", f.calls)
	}
	f.deductor.DryRun = false
	f.want("POST", "/review/2/resolve", `{"action":"deduct"}`, 200, "resolved")
}
