package main

import (
	"context"
	"fmt"
	"io"

	"github.com/thoreinstein/mealie-grocy-sync/internal/config"
	"github.com/thoreinstein/mealie-grocy-sync/internal/mealie"
	"github.com/thoreinstein/mealie-grocy-sync/internal/store"
)

// seedFoods adds a mapping without a unit or Grocy product for every Mealie
// food that has none. It never changes an existing mapping.
func seedFoods(ctx context.Context, getenv func(string) string, out io.Writer) error {
	c, err := config.Load(getenv)
	if err != nil {
		return err
	}
	foods, err := mealie.Foods(ctx, c.MealieURL, c.MealieToken)
	if err != nil {
		return err
	}
	db, err := store.Open(ctx, c.DBPath)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("seed foods: %w", err)
	}
	defer tx.Rollback()
	var added int64
	for _, food := range foods {
		result, err := tx.ExecContext(ctx, `INSERT INTO ingredient_mappings (mealie_food_id, mealie_food_name) VALUES (?, ?)
			ON CONFLICT (mealie_food_id, COALESCE(mealie_unit_id, '')) DO NOTHING`, food.ID, food.Name)
		if err != nil {
			return fmt.Errorf("seed %s: %w", food.Name, err)
		}
		n, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("seed %s: %w", food.Name, err)
		}
		added += n
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("seed foods: %w", err)
	}
	_, err = fmt.Fprintf(out, "%d foods in Mealie, %d added\n", len(foods), added)
	return err
}
