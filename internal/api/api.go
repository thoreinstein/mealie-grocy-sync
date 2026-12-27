// Package api serves the endpoints that settle what the service could not.
package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"sync"

	"github.com/thoreinstein/mealie-grocy-sync/internal/deduct"
	"github.com/thoreinstein/mealie-grocy-sync/internal/grocy"
	"github.com/thoreinstein/mealie-grocy-sync/internal/poll"
)

type api struct {
	*deduct.Deductor
	// settling keeps a request that is sent twice from deducting twice.
	settling sync.Mutex
}

// problem is an error with the status that reports it.
type problem struct {
	status  int
	message string
}

func (p problem) Error() string { return p.message }

func refuse(status int, format string, args ...any) error {
	return problem{status, fmt.Sprintf(format, args...)}
}

// Add adds the endpoints to mux.
func Add(mux *http.ServeMux, d *deduct.Deductor) {
	a := &api{Deductor: d}
	mux.HandleFunc("GET /review", answer(a.review))
	// A web page open in a browser on the network must not change anything.
	sameSite := http.NewCrossOriginProtection()
	sameSite.SetDenyHandler(answer(func(context.Context, *http.Request) (any, error) {
		return nil, refuse(http.StatusForbidden, "requests from other sites are refused")
	}))
	mux.Handle("POST /review/{id}/resolve", sameSite.Handler(answer(a.resolve)))
	mux.Handle("POST /mappings", sameSite.Handler(answer(a.saveMapping)))
	mux.Handle("POST /deductions/{id}/undo", sameSite.Handler(answer(a.undo)))
}

// answer writes what f returns as JSON.
func answer(f func(context.Context, *http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// A change that has begun is finished even if the client goes away.
		result, err := f(context.WithoutCancel(r.Context()), r)
		status := http.StatusOK
		if err != nil {
			var p problem
			if !errors.As(err, &p) {
				slog.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
				p = problem{http.StatusInternalServerError, "internal error"}
			}
			status = p.status
			result = map[string]string{"error": p.message}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if err := json.NewEncoder(w).Encode(result); err != nil {
			slog.Error("write the answer", "error", err)
		}
	}
}

// read decodes the body. A misspelled field is an error, so that it is not
// silently left out.
func read(r *http.Request, into any) error {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return refuse(http.StatusBadRequest, "read the request: %v", err)
	}
	return nil
}

func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return 0, refuse(http.StatusNotFound, "no item %q", r.PathValue("id"))
	}
	return id, nil
}

type item struct {
	ID             int64    `json:"id"`
	RecipeSlug     string   `json:"recipe_slug"`
	IngredientLine *string  `json:"ingredient_line"`
	Quantity       *float64 `json:"quantity"`
	EventTimestamp string   `json:"event_timestamp"`
	Reason         string   `json:"reason"`
	MealieFoodID   *string  `json:"mealie_food_id"`
	MealieUnitID   *string  `json:"mealie_unit_id"`
}

func (a *api) review(ctx context.Context, _ *http.Request) (any, error) {
	rows, err := a.DB.QueryContext(ctx, `SELECT id, recipe_slug, ingredient_line, quantity, event_timestamp, reason, mealie_food_id, mealie_unit_id
		FROM review_queue WHERE status = 'needs_review' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []item{}
	for rows.Next() {
		var i item
		if err := rows.Scan(&i.ID, &i.RecipeSlug, &i.IngredientLine, &i.Quantity, &i.EventTimestamp, &i.Reason, &i.MealieFoodID, &i.MealieUnitID); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	return items, rows.Err()
}

type resolved struct {
	Status      string `json:"status"`
	DeductionID int64  `json:"deduction_id,omitempty"`
	// SentToReview counts the ingredients that could not be deducted.
	SentToReview int `json:"sent_to_review,omitempty"`
}

func (a *api) resolve(ctx context.Context, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var request struct {
		Action         string   `json:"action"`
		GrocyProductID *int64   `json:"grocy_product_id"`
		Amount         *float64 `json:"amount"`
	}
	if err := read(r, &request); err != nil {
		return nil, err
	}
	result := resolved{Status: "resolved"}
	switch request.Action {
	case "dismiss", "mark_resolved", "deduct":
		if request.GrocyProductID != nil || request.Amount != nil {
			return nil, refuse(http.StatusBadRequest, "grocy_product_id and amount are only for consume")
		}
		if request.Action == "dismiss" {
			result.Status = "dismissed"
		}
	case "consume":
		// Amounts are sent to Grocy with six decimals.
		if request.GrocyProductID == nil || *request.GrocyProductID < 1 || request.Amount == nil || *request.Amount < 1e-6 {
			return nil, refuse(http.StatusBadRequest, "consume needs a grocy_product_id and an amount above 0")
		}
	default:
		return nil, refuse(http.StatusBadRequest, "action must be dismiss, mark_resolved, consume or deduct")
	}

	a.settling.Lock()
	defer a.settling.Unlock()
	var status, reason string
	err = a.DB.QueryRowContext(ctx, `SELECT status, reason FROM review_queue WHERE id = ?`, id).Scan(&status, &reason)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, refuse(http.StatusNotFound, "no review item %d", id)
	}
	if err != nil {
		return nil, err
	}
	if status != "needs_review" {
		return nil, refuse(http.StatusConflict, "review item %d is already %s", id, status)
	}
	switch request.Action {
	case "consume":
		if result.DeductionID, err = a.consume(ctx, id, *request.GrocyProductID, *request.Amount); err != nil {
			return nil, err
		}
	case "deduct":
		result.SentToReview, err = a.deduct(ctx, id)
		return result, err
	}
	return result, a.update(ctx, id, result.Status, reason)
}

// deduct deducts a whole cook as its recipe is written and closes its item.
// Ingredients that cannot be deducted become items of their own. After a
// failure it can be sent again, because nothing is deducted twice.
func (a *api) deduct(ctx context.Context, id int64) (int, error) {
	if a.DryRun {
		return 0, refuse(http.StatusConflict, "DRY_RUN is on, so nothing can be deducted")
	}
	var cook poll.Cook
	var timestamp string
	var line sql.NullString
	if err := a.DB.QueryRowContext(ctx, `SELECT mealie_event_id, recipe_id, recipe_slug, local_date, event_timestamp, ingredient_line
		FROM review_queue JOIN processed_events USING (mealie_event_id, recipe_id) WHERE id = ?`, id).
		Scan(&cook.EventID, &cook.RecipeID, &cook.RecipeSlug, &cook.LocalDate, &timestamp, &line); err != nil {
		return 0, err
	}
	if line.Valid {
		return 0, refuse(http.StatusConflict, "deduct is for a whole cook, and item %d is one ingredient", id)
	}
	reviews, err := a.Deduct(ctx, cook)
	if err != nil {
		slog.Error("deduct", "review", id, "error", err)
		return 0, refuse(http.StatusBadGateway, "not finished, send it again: %v", err)
	}
	tx, err := a.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE review_queue SET status = 'resolved' WHERE id = ?`, id); err != nil {
		return 0, err
	}
	for _, review := range reviews {
		if err := poll.AddReview(ctx, tx, cook, timestamp, review); err != nil {
			return 0, err
		}
	}
	return len(reviews), tx.Commit()
}

// consume deducts an amount for a review item. The item stays open if Grocy
// does not confirm it, with what went wrong as its reason.
func (a *api) consume(ctx context.Context, id, product int64, amount float64) (int64, error) {
	if a.DryRun {
		return 0, refuse(http.StatusConflict, "DRY_RUN is on, so nothing can be consumed")
	}
	x := deduct.Deduction{Product: product, Amount: amount}
	var food sql.NullString
	if err := a.DB.QueryRowContext(ctx, `SELECT mealie_event_id, recipe_id, recipe_slug, local_date, mealie_food_id
		FROM review_queue JOIN processed_events USING (mealie_event_id, recipe_id) WHERE id = ?`, id).
		Scan(&x.Cook.EventID, &x.Cook.RecipeID, &x.Cook.RecipeSlug, &x.Cook.LocalDate, &food); err != nil {
		return 0, err
	}
	x.Food = food.String
	// If the service stops during the call, this is what the item will say.
	if err := a.update(ctx, id, "needs_review", deduct.Unconfirmed); err != nil {
		return 0, err
	}
	deduction, status, err := a.Take(ctx, x)
	if err != nil {
		return 0, err
	}
	if status == deduct.Consumed {
		return deduction, nil
	}
	if err := a.update(ctx, id, "needs_review", status); err != nil {
		return 0, err
	}
	code := http.StatusBadGateway
	if status == deduct.InsufficientStock {
		code = http.StatusConflict
	}
	return 0, refuse(code, "not deducted: %s", status)
}

func (a *api) update(ctx context.Context, id int64, status, reason string) error {
	_, err := a.DB.ExecContext(ctx, `UPDATE review_queue SET status = ?, reason = ? WHERE id = ?`, status, reason, id)
	return err
}

func (a *api) saveMapping(ctx context.Context, r *http.Request) (any, error) {
	var m struct {
		FoodID    string   `json:"mealie_food_id"`
		FoodName  string   `json:"mealie_food_name"`
		UnitID    *string  `json:"mealie_unit_id"`
		ProductID *int64   `json:"grocy_product_id"`
		Factor    *float64 `json:"factor"`
		Tracked   *bool    `json:"is_tracked"`
	}
	if err := read(r, &m); err != nil {
		return nil, err
	}
	tracked := m.Tracked == nil || *m.Tracked
	switch {
	case m.FoodID == "":
		return nil, refuse(http.StatusBadRequest, "mealie_food_id is required")
	case m.UnitID != nil && *m.UnitID == "":
		return nil, refuse(http.StatusBadRequest, "leave mealie_unit_id out for a line without a unit")
	case tracked && (m.ProductID == nil || m.Factor == nil):
		return nil, refuse(http.StatusBadRequest, "a tracked food needs a grocy_product_id and a factor")
	case m.ProductID != nil && *m.ProductID < 1, m.Factor != nil && *m.Factor <= 0:
		return nil, refuse(http.StatusBadRequest, "grocy_product_id and factor must be above 0")
	}
	if m.FoodName == "" {
		err := a.DB.QueryRowContext(ctx, `SELECT mealie_food_name FROM ingredient_mappings WHERE mealie_food_id = ? LIMIT 1`, m.FoodID).Scan(&m.FoodName)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, refuse(http.StatusBadRequest, "mealie_food_name is required for a food without a mapping")
		}
		if err != nil {
			return nil, err
		}
	}
	var id int64
	err := a.DB.QueryRowContext(ctx, `INSERT INTO ingredient_mappings (mealie_food_id, mealie_food_name, mealie_unit_id, grocy_product_id, factor, is_tracked) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (mealie_food_id, COALESCE(mealie_unit_id, '')) DO UPDATE SET mealie_food_name = excluded.mealie_food_name,
			grocy_product_id = excluded.grocy_product_id, factor = excluded.factor, is_tracked = excluded.is_tracked
		RETURNING id`, m.FoodID, m.FoodName, m.UnitID, m.ProductID, m.Factor, tracked).Scan(&id)
	return map[string]int64{"id": id}, err
}

func (a *api) undo(ctx context.Context, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	if a.DryRun {
		return nil, refuse(http.StatusConflict, "DRY_RUN is on, so nothing can be undone")
	}
	var status string
	var transaction sql.NullString
	err = a.DB.QueryRowContext(ctx, `SELECT status, grocy_transaction_id FROM deduction_log WHERE id = ?`, id).Scan(&status, &transaction)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, refuse(http.StatusNotFound, "no deduction %d", id)
	}
	if err != nil {
		return nil, err
	}
	if status != deduct.Consumed {
		return nil, refuse(http.StatusConflict, "deduction %d is %s, so there is nothing to undo", id, status)
	}
	// Undoing twice is harmless, so after a failure it can be sent again.
	if err := grocy.Undo(ctx, a.GrocyURL, a.GrocyAPIKey, transaction.String); err != nil {
		slog.Error("undo", "deduction", id, "error", err)
		return nil, refuse(http.StatusBadGateway, "not undone: %v", err)
	}
	if _, err := a.DB.ExecContext(ctx, `UPDATE deduction_log SET status = 'undone' WHERE id = ?`, id); err != nil {
		return nil, err
	}
	return resolved{Status: "undone"}, nil
}
