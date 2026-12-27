package store

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
)

func open(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func mustExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func TestOpenCreatesTables(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), "sync.db"))
	rows, err := db.QueryContext(t.Context(), `SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		got = append(got, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []string{"deduction_log", "ingredient_mappings", "processed_events", "review_queue"}
	if !slices.Equal(got, want) {
		t.Errorf("tables = %v, want %v", got, want)
	}
}

func TestOpenAgainKeepsData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sync.db")
	first := open(t, path)
	mustExec(t, first, `INSERT INTO ingredient_mappings (mealie_food_id, mealie_food_name, grocy_product_id, is_tracked) VALUES ('f1', 'butter', 7, 0)`)
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	var product, tracked int
	if err := open(t, path).QueryRowContext(t.Context(), `SELECT grocy_product_id, is_tracked FROM ingredient_mappings`).Scan(&product, &tracked); err != nil {
		t.Fatal(err)
	}
	if product != 7 || tracked != 0 {
		t.Errorf("mapping = %d, %d, want 7, 0", product, tracked)
	}
}

func TestOpenFailsWithoutDirectory(t *testing.T) {
	if _, err := Open(t.Context(), filepath.Join(t.TempDir(), "missing", "sync.db")); err == nil {
		t.Error("no error")
	}
}

func TestMappingsAreUniquePerFoodAndUnit(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), "sync.db"))
	insert := func(food string, unit any) error {
		_, err := db.ExecContext(t.Context(), `INSERT INTO ingredient_mappings (mealie_food_id, mealie_food_name, mealie_unit_id) VALUES (?, 'x', ?)`, food, unit)
		return err
	}
	for _, test := range []struct {
		name     string
		food     string
		unit     any
		accepted bool
	}{
		{"first without a unit", "f1", nil, true},
		{"second without a unit", "f1", nil, false},
		{"same food with a unit", "f1", "u1", true},
		{"same food and unit", "f1", "u1", false},
		{"same food with another unit", "f1", "u2", true},
		{"another food without a unit", "f2", nil, true},
	} {
		if err := insert(test.food, test.unit); (err == nil) != test.accepted {
			t.Errorf("%s: error = %v, want accepted = %v", test.name, err, test.accepted)
		}
	}
}

func TestNewMappingIsTrackedAndUnmapped(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), "sync.db"))
	mustExec(t, db, `INSERT INTO ingredient_mappings (mealie_food_id, mealie_food_name) VALUES ('f1', 'butter')`)
	var tracked bool
	var product sql.NullInt64
	var factor sql.NullFloat64
	if err := db.QueryRowContext(t.Context(), `SELECT is_tracked, grocy_product_id, factor FROM ingredient_mappings`).Scan(&tracked, &product, &factor); err != nil {
		t.Fatal(err)
	}
	if !tracked || product.Valid || factor.Valid {
		t.Errorf("tracked = %v, product = %v, factor = %v", tracked, product, factor)
	}
}

func TestEventIsProcessedOnce(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), "sync.db"))
	const insert = `INSERT INTO processed_events (mealie_event_id, recipe_id, local_date, event_created_at, automatic) VALUES (?, 'r1', '2026-12-23', '2026-12-24T04:45:01Z', 1)`
	mustExec(t, db, insert, "e1")
	if _, err := db.ExecContext(t.Context(), insert, "e1"); err == nil {
		t.Error("the same event was accepted twice")
	}
	// One cook can have an automatic event and a cook note.
	mustExec(t, db, insert, "e2")
}

func TestDeductionStartsPending(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), "sync.db"))
	mustExec(t, db, `INSERT INTO deduction_log (mealie_event_id, recipe_id, local_date, mealie_food_id, grocy_product_id, amount) VALUES ('e1', 'r1', '2026-12-23', 'f1', 7, 0.25)`)
	var status string
	var transaction sql.NullString
	if err := db.QueryRowContext(t.Context(), `SELECT status, grocy_transaction_id FROM deduction_log`).Scan(&status, &transaction); err != nil {
		t.Fatal(err)
	}
	if status != "pending" || transaction.Valid {
		t.Errorf("status = %q, transaction = %v", status, transaction)
	}
}

func TestReviewItemNeedsReview(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), "sync.db"))
	mustExec(t, db, `INSERT INTO review_queue (mealie_event_id, recipe_id, recipe_slug, event_timestamp, reason) VALUES ('e1', 'r1', 'chili', '2026-12-23T22:30:00Z', 'substitution_note')`)
	var status string
	if err := db.QueryRowContext(t.Context(), `SELECT status FROM review_queue`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "needs_review" {
		t.Errorf("status = %q", status)
	}
}
