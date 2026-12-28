// Package poll finds newly logged cooks in Mealie and decides which of them
// can be deducted without a person looking.
package poll

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/thoreinstein/mealie-grocy-sync/internal/mealie"
)

// automaticDelay is how long a meal plan event waits for a cook note, which is
// often written the next morning.
const automaticDelay = 24 * time.Hour

// timeFormat has a fixed width, so that times sort as text.
const timeFormat = "2006-01-02T15:04:05.000000Z"

// Cook is a recipe that was cooked.
type Cook struct {
	EventID    string
	RecipeID   string
	RecipeSlug string
	LocalDate  string
	// SwapNote is the cook note if it mentions a swap. It is up to Deduct whether
	// the swap changes what to deduct.
	SwapNote string
}

// Review is something a person has to settle.
type Review struct {
	// Line is an ingredient line, or empty when the whole cook needs review.
	Line     string
	Quantity *float64
	Reason   string
	// FoodID and UnitID are the line's Mealie IDs, or empty.
	FoodID, UnitID string
}

// Poller reads cook events from Mealie.
type Poller struct {
	DB          *sql.DB
	MealieURL   string
	MealieToken string
	// Location decides which local day a cook belongs to.
	Location *time.Location
	// StartAfter is where the first poll begins.
	StartAfter time.Time
	// Deduct handles a cook that needs no review, and returns the ingredients
	// that do. It runs again for the same event if it fails or the service
	// stops before the event is recorded.
	Deduct func(context.Context, Cook) ([]Review, error)
	// now replaces the clock in tests.
	now func() time.Time
}

// CheckStart reports an error if there is nowhere to begin polling from.
func (p *Poller) CheckStart(ctx context.Context) error {
	_, err := p.since(ctx)
	return err
}

// since returns the time after which an event may not have been handled yet.
func (p *Poller) since(ctx context.Context) (time.Time, error) {
	var oldest, newest sql.NullString
	if err := p.DB.QueryRowContext(ctx, `SELECT min(event_created_at), max(event_created_at) FROM processed_events`).Scan(&oldest, &newest); err != nil {
		return time.Time{}, fmt.Errorf("read the last event: %w", err)
	}
	if !newest.Valid {
		if p.StartAfter.IsZero() {
			return time.Time{}, errors.New("START_AFTER_CREATED_AT is required until a first event has been handled")
		}
		return p.StartAfter, nil
	}
	start := p.StartAfter
	if start.IsZero() {
		var err error
		if start, err = time.Parse(timeFormat, oldest.String); err != nil {
			return time.Time{}, err
		}
	}
	last, err := time.Parse(timeFormat, newest.String)
	if err != nil {
		return time.Time{}, err
	}
	// A meal plan event can still be waiting while newer events are handled.
	if last = last.Add(-automaticDelay); last.After(start) {
		return last, nil
	}
	return start, nil
}

// automatic reports whether the nightly meal plan job logged the event. Only
// that job logs an info event without a message.
func automatic(event mealie.Event) bool {
	return event.Type == "info" && event.Message == nil
}

// due returns when an event can be handled.
func due(event mealie.Event) time.Time {
	if automatic(event) {
		return event.CreatedAt.Add(automaticDelay)
	}
	return event.CreatedAt
}

// Poll handles the new cook events that are due, in the order they became due.
// It stops at the first failure, so that the next poll starts again from that
// event.
func (p *Poller) Poll(ctx context.Context) error {
	since, err := p.since(ctx)
	if err != nil {
		return err
	}
	events, err := mealie.CookEvents(ctx, p.MealieURL, p.MealieToken, since.UTC().Format(timeFormat))
	if err != nil {
		return err
	}
	slices.SortStableFunc(events, func(a, b mealie.Event) int {
		return cmp.Or(due(a).Compare(due(b)), cmp.Compare(a.ID, b.ID))
	})
	now := time.Now()
	if p.now != nil {
		now = p.now()
	}
	for _, event := range events {
		if due(event).After(now) {
			break
		}
		if !event.CreatedAt.After(p.StartAfter) {
			continue
		}
		if err := p.handle(ctx, event); err != nil {
			return fmt.Errorf("event %s: %w", event.ID, err)
		}
	}
	return nil
}

func (p *Poller) handle(ctx context.Context, event mealie.Event) error {
	var note string
	if event.Message != nil {
		note = *event.Message
	}
	automatic := automatic(event)
	date := event.Timestamp.In(p.Location).Format(time.DateOnly)

	// A cook note settles its recipe and day. The meal plan can be a day off from
	// the note, so a note on the day before or after makes the event doubtful.
	var done, settled, doubtful bool
	if err := p.DB.QueryRowContext(ctx, `SELECT
		EXISTS (SELECT 1 FROM processed_events WHERE mealie_event_id = ?1),
		EXISTS (SELECT 1 FROM processed_events WHERE recipe_id = ?2 AND local_date = ?3 AND (?4 OR NOT automatic))
		OR EXISTS (SELECT 1 FROM deduction_log WHERE recipe_id = ?2 AND local_date = ?3 AND mealie_event_id <> ?1),
		EXISTS (SELECT 1 FROM processed_events WHERE recipe_id = ?2 AND local_date IN (date(?3, '-1 day'), date(?3, '+1 day')) AND ?4 AND NOT automatic)`,
		event.ID, event.RecipeID, date, automatic).Scan(&done, &settled, &doubtful); err != nil {
		return err
	}
	if done {
		return nil
	}
	var reviews []Review
	var slug string
	if !settled {
		reason := noteReason(note)
		if doubtful {
			reason = automaticOnly
		}
		var err error
		if slug, err = mealie.RecipeSlug(ctx, p.MealieURL, p.MealieToken, event.RecipeID); err != nil {
			return err
		}
		cook := Cook{EventID: event.ID, RecipeID: event.RecipeID, RecipeSlug: slug, LocalDate: date}
		if reason == Substitution {
			cook.SwapNote, reason = note, ""
		}
		if reason != "" {
			reviews = []Review{{Reason: reason}}
		} else if reviews, err = p.Deduct(ctx, cook); err != nil {
			return fmt.Errorf("deduct: %w", err)
		}
	}

	tx, err := p.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if !settled && !automatic {
		if _, err := tx.ExecContext(ctx, `UPDATE review_queue SET status = 'superseded'
			WHERE status = 'needs_review' AND reason = ? AND mealie_event_id IN
				(SELECT mealie_event_id FROM processed_events WHERE recipe_id = ? AND local_date = ?)`,
			automaticOnly, event.RecipeID, date); err != nil {
			return err
		}
	}
	for _, review := range reviews {
		if err := AddReview(ctx, tx, Cook{EventID: event.ID, RecipeID: event.RecipeID, RecipeSlug: slug}, event.Timestamp.UTC().Format(timeFormat), review); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO processed_events (mealie_event_id, recipe_id, local_date, event_created_at, automatic) VALUES (?, ?, ?, ?, ?)`,
		event.ID, event.RecipeID, date, event.CreatedAt.UTC().Format(timeFormat), automatic); err != nil {
		return err
	}
	return tx.Commit()
}

// AddReview puts something about a cook in the review queue. The timestamp is
// that of the cook's event.
func AddReview(ctx context.Context, tx *sql.Tx, cook Cook, timestamp string, review Review) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO review_queue (mealie_event_id, recipe_id, recipe_slug, event_timestamp, ingredient_line, quantity, reason, mealie_food_id, mealie_unit_id) VALUES (?, ?, ?, ?, NULLIF(?, ''), ?, ?, NULLIF(?, ''), NULLIF(?, ''))`,
		cook.EventID, cook.RecipeID, cook.RecipeSlug, timestamp, review.Line, review.Quantity, review.Reason, review.FoodID, review.UnitID)
	return err
}
