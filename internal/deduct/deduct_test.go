package deduct

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/thoreinstein/mealie-grocy-sync/internal/poll"
	"github.com/thoreinstein/mealie-grocy-sync/internal/store"
)

var cook = poll.Cook{EventID: "e1", RecipeID: "r1", RecipeSlug: "pie", LocalDate: "2026-12-23"}

// fixture has a Mealie with one recipe and a Grocy that records each request.
type fixture struct {
	*Deductor
	lines    []string
	consumed []string
	// ids are the food and unit of each line sent to review.
	ids []string
	// answer replaces Grocy's usual answer for a product.
	answer map[string]func(http.ResponseWriter)
}

func line(food, unit, quantity, display string) string {
	id := func(id string) string {
		if id == "" {
			return "null"
		}
		return fmt.Sprintf(`{"id":%q}`, id)
	}
	return fmt.Sprintf(`{"food":%s,"unit":%s,"quantity":%s,"display":%q,"note":%q}`, id(food), id(unit), quantity, display, display)
}

func setUp(t *testing.T, lines ...string) *fixture {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.ExecContext(t.Context(), `INSERT INTO ingredient_mappings
		(mealie_food_id, mealie_food_name, mealie_unit_id, grocy_product_id, factor, is_tracked) VALUES
		('butter', 'butter', 'tbsp', 7, 0.03125, 1),
		('butter', 'butter', 'cup',  7, 0.5,     1),
		('butter', 'butter', NULL,   7, NULL,    1),
		('egg',    'egg',    NULL,   8, 0.1,     1),
		('water',  'water',  NULL,   NULL, NULL, 0),
		('milk',   'milk',   NULL,   NULL, NULL, 1),
		('milk',   'milk',   'cup',  6, 0.25,    1),
		('new',    'new',    NULL,   NULL, NULL, 1)`); err != nil {
		t.Fatal(err)
	}
	f := &fixture{lines: lines, answer: map[string]func(http.ResponseWriter){}}
	mealie := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/recipes/r1" {
			t.Errorf("Mealie request = %s", r.URL)
		}
		fmt.Fprintf(w, `{"recipeIngredient":[%s]}`, strings.Join(f.lines, ","))
	}))
	t.Cleanup(mealie.Close)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/stock/products/{id}/consume", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Amount float64 }
		json.NewDecoder(r.Body).Decode(&body)
		id := r.PathValue("id")
		f.consumed = append(f.consumed, fmt.Sprint(id, " ", body.Amount))
		if answer := f.answer[id]; answer != nil {
			answer(w)
			return
		}
		fmt.Fprintf(w, `[{"transaction_id":"t%s"}]`, id)
	})
	grocy := httptest.NewServer(mux)
	t.Cleanup(grocy.Close)
	f.Deductor = &Deductor{DB: db, MealieURL: mealie.URL, MealieToken: "x", GrocyURL: grocy.URL, GrocyAPIKey: "x"}
	return f
}

// check deducts and compares the requests to Grocy so far, the lines sent to
// review and the deduction log.
func (f *fixture) check(t *testing.T, consumed, review, log []string) {
	t.Helper()
	got, err := f.Deduct(t.Context(), cook)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, r := range got {
		quantity := "none"
		if r.Quantity != nil {
			quantity = fmt.Sprint(*r.Quantity)
		}
		lines = append(lines, r.Line+" | "+quantity+" | "+r.Reason)
		f.ids = append(f.ids, r.FoodID+"/"+r.UnitID)
	}
	if !slices.Equal(lines, review) {
		t.Errorf("review = %q, want %q", lines, review)
	}
	if !slices.Equal(f.consumed, consumed) {
		t.Errorf("consumed = %q, want %q", f.consumed, consumed)
	}
	if got := logRows(t, f.DB); !slices.Equal(got, log) {
		t.Errorf("log = %q, want %q", got, log)
	}
}

func logRows(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT mealie_food_id, amount, status, ifnull(grocy_transaction_id, '-') FROM deduction_log ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var all []string
	for rows.Next() {
		var food, status, transaction string
		var amount float64
		if err := rows.Scan(&food, &amount, &status, &transaction); err != nil {
			t.Fatal(err)
		}
		all = append(all, fmt.Sprint(food, " ", amount, " ", status, " ", transaction))
	}
	return all
}

func TestDeductConvertsUnits(t *testing.T) {
	f := setUp(t, line("butter", "tbsp", "4", "4 tbsp butter"), line("egg", "", "3", "3 eggs"))
	f.check(t, []string{"7 0.125", "8 0.3"}, nil, []string{"butter 0.125 consumed t7", "egg 0.3 consumed t8"})
	// The same cook again, as after a stop before the event was recorded.
	f.check(t, []string{"7 0.125", "8 0.3"}, nil, []string{"butter 0.125 consumed t7", "egg 0.3 consumed t8"})
}

func TestDeductAddsUpAFoodListedTwice(t *testing.T) {
	f := setUp(t, line("butter", "tbsp", "4", "4 tbsp butter"), line("egg", "", "1", "1 egg"), line("butter", "cup", "1", "1 cup butter"))
	f.check(t, []string{"7 0.625", "8 0.1"}, nil, []string{"butter 0.625 consumed t7", "egg 0.1 consumed t8"})
}

func TestDeductSortsLines(t *testing.T) {
	for _, test := range []struct{ name, line, reason string }{
		{"header", line("", "", "null", "For the crust:"), ""},
		{"header with a zero quantity", line("", "", "0", "For the crust: "), ""},
		{"not linked", line("", "", "null", "a knob of butter"), "x | none | unlinked_ingredient"},
		{"not linked, with an amount", line("", "", "2", "2 of these:"), "x | 2 | unlinked_ingredient"},
		{"not seeded", line("other", "", "1", "1 other"), "x | 1 | unmapped_food"},
		{"no product", line("new", "", "1", "1 new"), "x | 1 | unmapped_food"},
		{"no product, with a unit", line("new", "cup", "1", "1 cup new"), "x | 1 | unmapped_food"},
		{"unit without a mapping", line("butter", "stick", "1", "1 stick butter"), "x | 1 | missing_unit_conversion"},
		{"mapped only for another unit", line("milk", "tbsp", "1", "1 tbsp milk"), "x | 1 | missing_unit_conversion"},
		{"mapped only with a unit", line("milk", "", "1", "1 milk"), "x | 1 | missing_unit_conversion"},
		{"no factor", line("butter", "", "1", "1 butter"), "x | 1 | missing_unit_conversion"},
		{"no quantity", line("egg", "", "null", "egg"), "x | none | missing_quantity"},
		{"zero quantity", line("egg", "", "0", "egg"), "x | none | missing_quantity"},
		{"not tracked", line("water", "", "1", "1 water"), ""},
		{"not tracked, no quantity", line("water", "", "null", "water"), ""},
		{"not tracked, in any unit", line("water", "cup", "2", "2 cups water"), ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := setUp(t, test.line, line("egg", "", "1", "1 egg"))
			var review []string
			if test.reason != "" {
				var l struct{ Display string }
				if err := json.Unmarshal([]byte(test.line), &l); err != nil {
					t.Fatal(err)
				}
				review = []string{l.Display + strings.TrimPrefix(test.reason, "x")}
			}
			// The other ingredient is always deducted.
			f.check(t, []string{"8 0.1"}, review, []string{"egg 0.1 consumed t8"})
		})
	}
}

func TestDeductUnitMappingOverridesUntracked(t *testing.T) {
	f := setUp(t, line("water", "bottle", "2", "2 bottles water"))
	if _, err := f.DB.Exec(`INSERT INTO ingredient_mappings (mealie_food_id, mealie_food_name, mealie_unit_id, grocy_product_id, factor) VALUES ('water', 'water', 'bottle', 9, 1)`); err != nil {
		t.Fatal(err)
	}
	f.check(t, []string{"9 2"}, nil, []string{"water 2 consumed t9"})
}

func TestDeductReviewsGrocyFailures(t *testing.T) {
	for _, test := range []struct {
		reason string
		answer func(http.ResponseWriter)
	}{
		{"insufficient_stock", func(w http.ResponseWriter) {
			w.WriteHeader(400)
			io.WriteString(w, `{"error_message":"Amount to be consumed cannot be > current stock amount (if supplied, at the desired location)"}`)
		}},
		{"grocy_error", func(w http.ResponseWriter) { w.WriteHeader(401) }},
		{"unconfirmed", func(w http.ResponseWriter) { w.WriteHeader(502) }},
		{"unconfirmed", func(http.ResponseWriter) { panic(http.ErrAbortHandler) }},
	} {
		f := setUp(t, line("butter", "tbsp", "4", "4 tbsp butter"), line("butter", "cup", "1", "1 cup butter"), line("egg", "", "1", "1 egg"))
		f.answer["7"] = test.answer
		review := []string{"4 tbsp butter; 1 cup butter | none | " + test.reason}
		log := []string{"butter 0.625 " + test.reason + " -", "egg 0.1 consumed t8"}
		f.check(t, []string{"7 0.625", "8 0.1"}, review, log)
		// Even if Grocy would now accept it, it is left to a person.
		delete(f.answer, "7")
		f.check(t, []string{"7 0.625", "8 0.1"}, review, log)
	}
}

func TestDeductDoesNotRetryAPendingRow(t *testing.T) {
	f := setUp(t, line("butter", "tbsp", "4", "4 tbsp butter"), line("egg", "", "1", "1 egg"))
	if _, err := f.DB.Exec(`INSERT INTO deduction_log (mealie_event_id, recipe_id, local_date, mealie_food_id, grocy_product_id, amount) VALUES ('e1', 'r1', '2026-12-23', 'butter', 7, 0.125)`); err != nil {
		t.Fatal(err)
	}
	f.check(t, []string{"8 0.1"}, []string{"4 tbsp butter | 4 | unconfirmed"}, []string{"butter 0.125 unconfirmed -", "egg 0.1 consumed t8"})
}

func TestDeductWritesPendingBeforeCallingGrocy(t *testing.T) {
	f := setUp(t, line("butter", "tbsp", "4", "4 tbsp butter"))
	var during []string
	f.answer["7"] = func(w http.ResponseWriter) {
		during = logRows(t, f.DB)
		io.WriteString(w, `[{"transaction_id":"t7"}]`)
	}
	f.check(t, []string{"7 0.125"}, nil, []string{"butter 0.125 consumed t7"})
	if want := []string{"butter 0.125 pending -"}; !slices.Equal(during, want) {
		t.Errorf("log during the call = %q, want %q", during, want)
	}
}

func TestDeductStoppedMidway(t *testing.T) {
	f := setUp(t, line("butter", "tbsp", "4", "4 tbsp butter"), line("egg", "", "1", "1 egg"))
	ctx, stop := context.WithCancel(t.Context())
	f.answer["7"] = func(w http.ResponseWriter) {
		stop()
		io.WriteString(w, `[{"transaction_id":"t7"}]`)
	}
	if _, err := f.Deduct(ctx, cook); err == nil {
		t.Error("no error after a stop")
	}
	// The call in progress was finished and recorded, and no new one started.
	if got, want := logRows(t, f.DB), []string{"butter 0.125 consumed t7"}; !slices.Equal(got, want) {
		t.Errorf("log = %q, want %q", got, want)
	}
	f.check(t, []string{"7 0.125", "8 0.1"}, nil, []string{"butter 0.125 consumed t7", "egg 0.1 consumed t8"})
}

func TestDeductDryRun(t *testing.T) {
	f := setUp(t, line("butter", "tbsp", "4", "4 tbsp butter"), line("new", "", "1", "1 new"))
	f.DryRun = true
	for range 2 {
		f.check(t, nil, []string{"1 new | 1 | unmapped_food"}, []string{"butter 0.125 dry_run -"})
	}
}

func TestDeductSendsIDsToReview(t *testing.T) {
	f := setUp(t, line("butter", "stick", "1", "1 stick butter"), line("new", "", "1", "1 new"), line("", "", "null", "a knob"),
		line("butter", "tbsp", "1", "1 tbsp butter"), line("butter", "cup", "1", "1 cup butter"))
	f.answer["7"] = func(w http.ResponseWriter) { w.WriteHeader(401) }
	if _, err := f.Deduct(t.Context(), cook); err != nil {
		t.Fatal(err)
	}
	f.check(t, f.consumed, []string{"1 stick butter | 1 | missing_unit_conversion", "1 new | 1 | unmapped_food", "a knob | none | unlinked_ingredient",
		"1 tbsp butter; 1 cup butter | none | grocy_error"}, []string{"butter 0.53125 grocy_error -"})
	if want := []string{"butter/stick", "new/", "/", "butter/"}; !slices.Equal(f.ids, want) {
		t.Errorf("ids = %q, want %q", f.ids, want)
	}
}

func TestDeductSwapNote(t *testing.T) {
	named := func(food, line string) string {
		return strings.Replace(line, `{"id":"`+food+`"}`, `{"id":"`+food+`","name":"`+food+`"}`, 1)
	}
	butter := named("butter", line("butter", "tbsp", "4", "4 tbsp butter"))
	water := named("water", line("water", "cup", "1", "1 cup water"))
	cook := cook
	for note, deducts := range map[string]bool{"Milk instead of water.": true, "Oil instead of butter.": false} {
		f := setUp(t, butter, water)
		cook.SwapNote = note
		reviews, err := f.Deduct(t.Context(), cook)
		if err != nil {
			t.Fatal(err)
		}
		if deducts != (len(f.consumed) == 1) || deducts != (len(reviews) == 0) {
			t.Errorf("%q: consumed = %q, reviews = %v", note, f.consumed, reviews)
		}
		if !deducts && (len(reviews) != 1 || reviews[0] != (poll.Review{Reason: poll.Substitution})) {
			t.Errorf("%q: reviews = %v", note, reviews)
		}
	}
}
