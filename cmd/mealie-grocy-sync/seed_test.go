package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/thoreinstein/mealie-grocy-sync/internal/store"
)

func TestSeedFoods(t *testing.T) {
	foods := `{"total":3,"items":[{"id":"f1","name":"butter"},{"id":"f2","name":"water"},{"id":"f3","name":"eggs"}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, foods) }))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "sync.db")
	env := map[string]string{
		"MEALIE_URL": server.URL, "MEALIE_TOKEN": "x",
		"GROCY_URL": "http://grocy", "GROCY_API_KEY": "x",
		"TZ": "America/New_York", "DB_PATH": path,
	}
	seed := func(want string) {
		t.Helper()
		var out strings.Builder
		if err := seedFoods(t.Context(), func(name string) string { return env[name] }, &out); err != nil {
			t.Fatal(err)
		}
		if out.String() != want {
			t.Errorf("output = %q, want %q", out.String(), want)
		}
	}
	db, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	check := func(want ...string) {
		t.Helper()
		rows, err := db.QueryContext(t.Context(), `SELECT concat_ws(' ', mealie_food_id, mealie_food_name, 'unit=' || ifnull(mealie_unit_id, ''),
			'product=' || ifnull(grocy_product_id, ''), 'factor=' || ifnull(factor, ''), 'tracked=' || is_tracked)
			FROM ingredient_mappings ORDER BY 1`)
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
		if !slices.Equal(got, want) {
			t.Errorf("mappings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}

	seed("3 foods in Mealie, 3 added\n")
	check("f1 butter unit= product= factor= tracked=1", "f2 water unit= product= factor= tracked=1", "f3 eggs unit= product= factor= tracked=1")

	// Fill in some rows by hand. Another run adds only the new food.
	if _, err := db.ExecContext(t.Context(), `
		UPDATE ingredient_mappings SET grocy_product_id = 7, factor = 0.5 WHERE mealie_food_id = 'f1';
		UPDATE ingredient_mappings SET is_tracked = 0 WHERE mealie_food_id = 'f2';
		INSERT INTO ingredient_mappings (mealie_food_id, mealie_food_name, mealie_unit_id, grocy_product_id, factor) VALUES ('f1', 'butter', 'u1', 7, 0.125)`); err != nil {
		t.Fatal(err)
	}
	foods = `{"total":4,"items":[{"id":"f1","name":"salted butter"},{"id":"f2","name":"water"},{"id":"f3","name":"eggs"},{"id":"f4","name":"milk"}]}`
	want := []string{
		"f1 butter unit= product=7 factor=0.5 tracked=1", "f1 butter unit=u1 product=7 factor=0.125 tracked=1",
		"f2 water unit= product= factor= tracked=0", "f3 eggs unit= product= factor= tracked=1", "f4 milk unit= product= factor= tracked=1",
	}
	seed("4 foods in Mealie, 1 added\n")
	check(want...)
	seed("4 foods in Mealie, 0 added\n")
	check(want...)
}

func TestCommandRefusesUnknownArguments(t *testing.T) {
	for _, args := range [][]string{{"seed-food"}, {"seed-foods", "extra"}} {
		if err := command(t.Context(), args, func(string) string { return "" }); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Errorf("%v: error = %v, want usage", args, err)
		}
	}
}
