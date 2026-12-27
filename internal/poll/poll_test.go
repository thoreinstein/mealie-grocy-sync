package poll

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thoreinstein/mealie-grocy-sync/internal/store"
)

type event struct {
	ID        string  `json:"id"`
	RecipeID  string  `json:"recipeId"`
	Type      string  `json:"eventType"`
	Message   *string `json:"eventMessage"`
	Timestamp string  `json:"timestamp"`
	CreatedAt string  `json:"createdAt"`
}

// fixture is a poller on an empty database and a Mealie that returns events.
type fixture struct {
	*Poller
	db       *sql.DB
	events   []event
	filter   string
	deducted []string
	review   []Review
}

func setUp(t *testing.T) *fixture {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f := &fixture{db: db}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/recipes/timeline/events", func(w http.ResponseWriter, r *http.Request) {
		f.filter = r.URL.Query().Get("queryFilter")
		json.NewEncoder(w).Encode(map[string]any{"total": len(f.events), "items": f.events})
	})
	mux.HandleFunc("GET /api/recipes/{id}", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"slug": "slug-" + r.PathValue("id")})
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	location, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	f.Poller = &Poller{
		DB: db, MealieURL: server.URL, MealieToken: "x", Location: location,
		StartAfter: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		Deduct: func(_ context.Context, cook Cook) ([]Review, error) {
			f.deducted = append(f.deducted, cook.EventID+" "+cook.RecipeID+" "+cook.LocalDate)
			return f.review, nil
		},
	}
	return f
}

func (f *fixture) poll(t *testing.T, events ...event) {
	t.Helper()
	f.events = events
	if err := f.Poll(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) check(t *testing.T, deducted, review []string) {
	t.Helper()
	if !slices.Equal(f.deducted, deducted) {
		t.Errorf("deducted = %q, want %q", f.deducted, deducted)
	}
	rows, err := f.db.QueryContext(t.Context(), `SELECT mealie_event_id || ' ' || recipe_slug || ' ' || reason || ' ' || status FROM review_queue ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var row string
		if err := rows.Scan(&row); err != nil {
			t.Fatal(err)
		}
		got = append(got, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, review) {
		t.Errorf("review queue = %q, want %q", got, review)
	}
}

// The meal plan job logs at 23:45 New York time, which is the next day in UTC.
func automatic(id string) event {
	return event{id, "r1", "info", nil, "2026-12-24T04:45:00.993515Z", "2026-12-24T04:45:01.068566Z"}
}

func note(id, text, createdAt string) event {
	return event{id, "r1", "info", &text, "2026-12-23T22:30:00Z", createdAt}
}

// Mealie's "I Made This" button logs a comment, dated at the end of the day.
func button(text *string) event {
	return event{"button", "r1", "comment", text, "2026-12-24T04:59:59Z", nextDay}
}

const evening, nextDay = "2026-12-23T23:58:27.1Z", "2026-12-24T14:00:00Z"

func TestPollSortsCooks(t *testing.T) {
	clean := []string{"note r1 2026-12-23"}
	pressed := []string{"button r1 2026-12-23"}
	swapped := "Milk instead of cream."
	for _, test := range []struct {
		name             string
		events           []event
		deducted, review []string
	}{
		{"cook note", []event{note("note", "As written.", evening)}, clean, nil},
		{"empty cook note", []event{note("note", "", evening)}, clean, nil},
		{"automatic only", []event{automatic("auto")}, nil, []string{"auto slug-r1 automatic_only needs_review"}},
		{"two automatic", []event{automatic("auto"), automatic("auto2")}, nil, []string{"auto slug-r1 automatic_only needs_review"}},
		{"note, then automatic", []event{note("note", "As written.", evening), automatic("auto")}, clean, nil},
		{"automatic, then note", []event{automatic("auto"), note("note", "As written.", nextDay)}, clean, []string{"auto slug-r1 automatic_only superseded"}},
		{"newest first", []event{automatic("auto"), note("note", "As written.", evening)}, clean, nil},
		{"two notes", []event{note("note", "As written.", evening), note("note2", "More.", nextDay)}, clean, nil},
		{"substitution", []event{note("note", "Milk instead of cream.", evening), automatic("auto")}, nil, []string{"note slug-r1 substitution_note needs_review"}},
		{"scaling", []event{automatic("auto"), note("note", "Scaled up to 1.3x.", nextDay)}, nil,
			[]string{"auto slug-r1 automatic_only superseded", "note slug-r1 scaling_note needs_review"}},
		{"button without a note", []event{button(nil)}, pressed, nil},
		{"automatic, then button", []event{automatic("auto"), button(nil)}, pressed, []string{"auto slug-r1 automatic_only superseded"}},
		{"note, then button", []event{note("note", "As written.", evening), button(nil)}, clean, nil},
		{"button with a substitution", []event{button(&swapped)}, nil, []string{"button slug-r1 substitution_note needs_review"}},
		{"at the starting point", []event{note("old", "As written.", "2026-12-01T00:00:00Z")}, nil, nil},
	} {
		t.Run(test.name+", one poll", func(t *testing.T) {
			f := setUp(t)
			f.poll(t, test.events...)
			f.check(t, test.deducted, test.review)
			f.poll(t, test.events...)
			f.check(t, test.deducted, test.review)
		})
		if test.name == "newest first" {
			continue
		}
		t.Run(test.name+", a poll each", func(t *testing.T) {
			f := setUp(t)
			for i := range test.events {
				f.poll(t, test.events[:i+1]...)
			}
			f.check(t, test.deducted, test.review)
		})
	}
}

func TestPollSeparatesDaysAndRecipes(t *testing.T) {
	f := setUp(t)
	text := "As written."
	f.poll(t,
		event{"a", "r1", "info", &text, "2026-12-23T22:30:00Z", "2026-12-23T23:00:00Z"},
		event{"b", "r2", "info", &text, "2026-12-23T22:30:00Z", "2026-12-23T23:01:00Z"},
		event{"c", "r1", "info", &text, "2026-12-24T22:30:00Z", "2026-12-24T23:00:00Z"})
	f.check(t, []string{"a r1 2026-12-23", "b r2 2026-12-23", "c r1 2026-12-24"}, nil)
}

func TestPollFilter(t *testing.T) {
	f := setUp(t)
	// The cook is backdated, so only its creation time may move the watermark.
	text := "As written."
	f.poll(t, event{"a", "r1", "info", &text, "2026-12-02T22:30:00Z", "2026-12-20T17:35:29.5Z"})
	if want := `eventType IN ["info", "comment"] AND createdAt >= "2026-12-01T00:00:00.000000Z"`; f.filter != want {
		t.Errorf("first filter = %s, want %s", f.filter, want)
	}
	f.poll(t)
	if want := `eventType IN ["info", "comment"] AND createdAt >= "2026-12-20T17:35:29.500000Z"`; f.filter != want {
		t.Errorf("second filter = %s, want %s", f.filter, want)
	}
}

func TestPollRetriesAFailedDeduction(t *testing.T) {
	f := setUp(t)
	deduct := f.Deduct
	f.Deduct = func(context.Context, Cook) ([]Review, error) { return nil, errors.New("no Mealie") }
	f.events = []event{note("note", "As written.", evening), automatic("auto")}
	if err := f.Poll(t.Context()); err == nil || !strings.Contains(err.Error(), "no Mealie") {
		t.Fatalf("error = %v", err)
	}
	f.check(t, nil, nil)
	f.Deduct = deduct
	f.poll(t, f.events...)
	f.check(t, []string{"note r1 2026-12-23"}, nil)
}

func TestPollSkipsACookDeductedAfterReview(t *testing.T) {
	f := setUp(t)
	f.poll(t, automatic("auto"))
	if _, err := f.db.ExecContext(t.Context(), `INSERT INTO deduction_log (mealie_event_id, recipe_id, local_date, mealie_food_id, grocy_product_id, amount) VALUES ('auto', 'r1', '2026-12-23', 'f1', 7, 1)`); err != nil {
		t.Fatal(err)
	}
	f.poll(t, automatic("auto"), note("note", "As written.", nextDay))
	f.check(t, nil, []string{"auto slug-r1 automatic_only needs_review"})
}

func TestPollNeedsAStart(t *testing.T) {
	f := setUp(t)
	f.StartAfter = time.Time{}
	if err := f.CheckStart(t.Context()); err == nil || !strings.Contains(err.Error(), "START_AFTER_CREATED_AT") {
		t.Errorf("error = %v on an empty database", err)
	}
	f.StartAfter = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	f.poll(t, automatic("auto"))
	f.StartAfter = time.Time{}
	if err := f.CheckStart(t.Context()); err != nil {
		t.Errorf("error = %v after a poll", err)
	}
}

func TestPollQueuesLinesOfADeductedCook(t *testing.T) {
	f := setUp(t)
	quantity := 2.0
	f.review = []Review{{Line: "2 cups milk", Quantity: &quantity, Reason: "unmapped_food", FoodID: "milk", UnitID: "cup"}, {Line: "salt", Reason: "missing_quantity"}}
	for range 2 {
		f.poll(t, note("note", "As written.", evening))
		f.check(t, []string{"note r1 2026-12-23"}, []string{"note slug-r1 unmapped_food needs_review", "note slug-r1 missing_quantity needs_review"})
	}
	var line, timestamp, ids string
	var got float64
	if err := f.db.QueryRowContext(t.Context(), `SELECT ingredient_line, quantity, event_timestamp, mealie_food_id || mealie_unit_id FROM review_queue WHERE id = 1`).Scan(&line, &got, &timestamp, &ids); err != nil {
		t.Fatal(err)
	}
	if line != "2 cups milk" || got != 2 || timestamp != "2026-12-23T22:30:00.000000Z" || ids != "milkcup" {
		t.Errorf("row = %q, %v, %q", line, got, timestamp)
	}
}
