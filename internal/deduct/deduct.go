// Package deduct takes the ingredients of a cook out of Grocy stock.
package deduct

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"

	"github.com/thoreinstein/mealie-grocy-sync/internal/grocy"
	"github.com/thoreinstein/mealie-grocy-sync/internal/mealie"
	"github.com/thoreinstein/mealie-grocy-sync/internal/poll"
)

// Reasons an ingredient goes to the review queue. The last three are also the
// status of its row in deduction_log.
const (
	unlinked        = "unlinked_ingredient"
	unmapped        = "unmapped_food"
	noConversion    = "missing_unit_conversion"
	missingQuantity = "missing_quantity"

	InsufficientStock = "insufficient_stock"
	GrocyError        = "grocy_error"
	// Unconfirmed means that Grocy may or may not have taken the stock.
	Unconfirmed = "unconfirmed"
)

// Other statuses in deduction_log.
const (
	pending  = "pending"
	Consumed = "consumed"
	dryRun   = "dry_run"
)

// Deductor deducts cooks from Grocy.
type Deductor struct {
	DB          *sql.DB
	MealieURL   string
	MealieToken string
	GrocyURL    string
	GrocyAPIKey string
	// DryRun logs deductions without sending them to Grocy.
	DryRun bool
}

// deduction is what a cook takes of one food from one product. A recipe can
// list the food on several lines and in several units.
type deduction struct {
	food    string
	product int64
	amount  float64
	lines   []mealie.Ingredient
}

// Deduct deducts every ingredient it can and returns those a person has to
// settle. If a swap may change what to deduct, it deducts nothing and returns the
// whole cook. Calling it again for the same cook deducts nothing twice and returns
// the same reviews. After an error, call it again to finish the cook.
func (d *Deductor) Deduct(ctx context.Context, cook poll.Cook) ([]poll.Review, error) {
	ingredients, err := mealie.Ingredients(ctx, d.MealieURL, d.MealieToken, cook.RecipeID)
	if err != nil {
		return nil, err
	}
	var reviews []poll.Review
	var deductions []*deduction
	var tracked, untracked []string
	for _, line := range ingredients {
		m, reason, err := d.match(ctx, line)
		if err != nil {
			return nil, err
		}
		if reason != "" {
			reviews = append(reviews, review(reason, line))
		}
		name := line.Display
		if line.Food != nil {
			name = line.Food.Name
		}
		if m != nil || reason != "" {
			tracked = append(tracked, name)
		} else {
			untracked = append(untracked, name)
		}
		if m == nil {
			continue
		}
		var same *deduction
		for _, other := range deductions {
			if other.food == m.food && other.product == m.product {
				same = other
			}
		}
		if same == nil {
			deductions = append(deductions, m)
			continue
		}
		same.amount += m.amount
		same.lines = append(same.lines, line)
	}
	if cook.SwapNote != "" && swapMatters(cook.SwapNote, tracked, untracked) {
		return []poll.Review{{Reason: poll.Substitution}}, nil
	}
	for _, x := range deductions {
		status, err := d.consume(ctx, cook, x)
		if err != nil {
			return nil, err
		}
		if status != Consumed && status != dryRun {
			reviews = append(reviews, review(status, x.lines...))
		}
	}
	return reviews, nil
}

// review describes lines of one food that need a person. Several lines have no
// quantity or unit in common, so those are left out.
func review(reason string, lines ...mealie.Ingredient) poll.Review {
	var text []string
	for _, line := range lines {
		text = append(text, line.Display)
	}
	r := poll.Review{Line: strings.Join(text, "; "), Reason: reason}
	if len(lines) == 1 && lines[0].HasQuantity() {
		r.Quantity = lines[0].Quantity
	}
	if lines[0].Food != nil {
		r.FoodID = lines[0].Food.ID
	}
	if len(lines) == 1 && lines[0].Unit != nil {
		r.UnitID = lines[0].Unit.ID
	}
	return r
}

// match looks up what a line takes from Grocy. It returns a reason if the line
// needs review, and neither if there is nothing to deduct.
func (d *Deductor) match(ctx context.Context, line mealie.Ingredient) (*deduction, string, error) {
	if line.Food == nil {
		// Section headers are saved as lines of their own.
		if !line.HasQuantity() && strings.HasSuffix(strings.TrimSpace(line.Display), ":") {
			return nil, "", nil
		}
		return nil, unlinked, nil
	}
	var unit sql.NullString
	if line.Unit != nil {
		unit = sql.NullString{String: line.Unit.ID, Valid: true}
	}
	// The row for the line's own unit comes first. The row without a unit
	// still says whether the food is tracked at all.
	var product sql.NullInt64
	var factor sql.NullFloat64
	var tracked, exact, mapped bool
	err := d.DB.QueryRowContext(ctx, `SELECT grocy_product_id, factor, is_tracked, mealie_unit_id IS ?2,
			EXISTS (SELECT 1 FROM ingredient_mappings WHERE mealie_food_id = ?1 AND grocy_product_id IS NOT NULL)
		FROM ingredient_mappings WHERE mealie_food_id = ?1 AND (mealie_unit_id IS ?2 OR mealie_unit_id IS NULL)
		ORDER BY mealie_unit_id IS ?2 DESC LIMIT 1`, line.Food.ID, unit).Scan(&product, &factor, &tracked, &exact, &mapped)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, unmapped, nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("look up a mapping: %w", err)
	}
	switch {
	case !tracked:
		return nil, "", nil
	case !mapped:
		return nil, unmapped, nil
	case !line.HasQuantity():
		return nil, missingQuantity, nil
	case !exact || !product.Valid || !factor.Valid:
		return nil, noConversion, nil
	}
	return &deduction{line.Food.ID, product.Int64, *line.Quantity * factor.Float64, []mealie.Ingredient{line}}, "", nil
}

// consume makes one deduction, unless the cook already has it, and returns its
// status. A row still pending from an earlier call may have reached Grocy, so
// it is never sent again.
func (d *Deductor) consume(ctx context.Context, cook poll.Cook, x *deduction) (string, error) {
	// A deduction that has begun is finished even if the service is stopping.
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ctx = context.WithoutCancel(ctx)

	var id int64
	var status string
	err := d.DB.QueryRowContext(ctx, `SELECT id, status FROM deduction_log WHERE mealie_event_id = ? AND mealie_food_id = ? AND grocy_product_id = ?`,
		cook.EventID, x.food, x.product).Scan(&id, &status)
	switch {
	case err == nil && status == pending:
		return Unconfirmed, d.finish(ctx, id, Unconfirmed, "")
	case err == nil:
		return status, nil
	case !errors.Is(err, sql.ErrNoRows):
		return "", fmt.Errorf("read the deduction log: %w", err)
	}
	_, status, err = d.Take(ctx, Deduction{cook, x.food, x.product, x.amount})
	return status, err
}

// Deduction is an amount of a product, in stock units, to take for a cook.
// Food is empty when it is not known.
type Deduction struct {
	Cook    poll.Cook
	Food    string
	Product int64
	Amount  float64
}

// Take logs a deduction, sends it to Grocy and returns its ID and status in
// deduction_log. It does not check whether the cook already has it.
func (d *Deductor) Take(ctx context.Context, x Deduction) (int64, string, error) {
	// Adding up fractions leaves noise that Grocy would keep as stock.
	amount := math.Round(x.Amount*1e6) / 1e6
	var id int64
	status := pending
	if d.DryRun {
		status = dryRun
	}
	if err := d.DB.QueryRowContext(ctx, `INSERT INTO deduction_log (mealie_event_id, recipe_id, local_date, mealie_food_id, grocy_product_id, amount, status) VALUES (?, ?, ?, NULLIF(?, ''), ?, ?, ?) RETURNING id`,
		x.Cook.EventID, x.Cook.RecipeID, x.Cook.LocalDate, x.Food, x.Product, amount, status).Scan(&id); err != nil {
		return 0, "", fmt.Errorf("write the deduction log: %w", err)
	}
	log := slog.With("deduction", id, "recipe", x.Cook.RecipeSlug, "date", x.Cook.LocalDate, "product", x.Product, "amount", amount)
	if d.DryRun {
		log.Info("would deduct")
		return id, status, nil
	}

	transaction, err := grocy.Consume(ctx, d.GrocyURL, d.GrocyAPIKey, x.Product, amount)
	switch {
	case err == nil:
		status = Consumed
		log.Info("deducted", "transaction", transaction)
	case errors.Is(err, grocy.ErrInsufficientStock):
		status = InsufficientStock
	case errors.Is(err, grocy.ErrRejected):
		status = GrocyError
	default:
		status = Unconfirmed
	}
	if err != nil {
		log.Error("not deducted", "reason", status, "error", err)
	}
	return id, status, d.finish(ctx, id, status, transaction)
}

func (d *Deductor) finish(ctx context.Context, id int64, status, transaction string) error {
	if _, err := d.DB.ExecContext(ctx, `UPDATE deduction_log SET status = ?, grocy_transaction_id = NULLIF(?, '') WHERE id = ?`, status, transaction, id); err != nil {
		return fmt.Errorf("update the deduction log: %w", err)
	}
	return nil
}
