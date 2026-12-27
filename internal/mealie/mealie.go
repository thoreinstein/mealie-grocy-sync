// Package mealie reads from the Mealie API.
package mealie

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// Food is an ingredient food.
type Food struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Event is a cook logged on a recipe's timeline.
type Event struct {
	ID       string `json:"id"`
	RecipeID string `json:"recipeId"`
	// Type is "info", or "comment" from Mealie's "I Made This" button.
	Type string `json:"eventType"`
	// Message can be nil.
	Message *string `json:"eventMessage"`
	// Timestamp is when the recipe was cooked. It can be backdated.
	Timestamp time.Time `json:"timestamp"`
	CreatedAt time.Time `json:"createdAt"`
}

// Foods returns every food in the Mealie at base.
func Foods(ctx context.Context, base, token string) ([]Food, error) {
	foods, err := list[Food](ctx, base, token, "api/foods", url.Values{})
	if err != nil {
		return nil, fmt.Errorf("read foods from Mealie: %w", err)
	}
	return foods, nil
}

// Ingredient is one line of a recipe.
type Ingredient struct {
	// Food and Unit are nil on a line that has none. A line without a food is
	// not parsed, or is a section header.
	Food     *Food    `json:"food"`
	Unit     *Unit    `json:"unit"`
	Quantity *float64 `json:"quantity"`
	// Display is the whole line as Mealie shows it.
	Display string `json:"display"`
}

// Unit is the unit of an ingredient.
type Unit struct {
	ID string `json:"id"`
}

// HasQuantity reports whether the line says how much. Mealie saves a line
// without a quantity as either null or zero.
func (i Ingredient) HasQuantity() bool { return i.Quantity != nil && *i.Quantity > 0 }

// Ingredients returns the ingredient lines of the recipe with an ID.
func Ingredients(ctx context.Context, base, token, id string) ([]Ingredient, error) {
	var recipe struct {
		Ingredients []Ingredient `json:"recipeIngredient"`
	}
	if err := get(ctx, base, token, "api/recipes/"+url.PathEscape(id), nil, &recipe); err != nil {
		return nil, fmt.Errorf("read the ingredients of recipe %s from Mealie: %w", id, err)
	}
	return recipe.Ingredients, nil
}

// CookEvents returns the cooks logged at or after since, in no set order.
func CookEvents(ctx context.Context, base, token, since string) ([]Event, error) {
	events, err := list[Event](ctx, base, token, "api/recipes/timeline/events", url.Values{
		"queryFilter": {fmt.Sprintf(`eventType IN ["info", "comment"] AND createdAt >= "%s"`, since)},
	})
	if err != nil {
		return nil, fmt.Errorf("read cook events from Mealie: %w", err)
	}
	return events, nil
}

// RecipeSlug returns the slug of the recipe with an ID.
func RecipeSlug(ctx context.Context, base, token, id string) (string, error) {
	var recipe struct {
		Slug string `json:"slug"`
	}
	if err := get(ctx, base, token, "api/recipes/"+url.PathEscape(id), nil, &recipe); err != nil {
		return "", fmt.Errorf("read recipe %s from Mealie: %w", id, err)
	}
	return recipe.Slug, nil
}

// list returns every item of a paged endpoint.
func list[T any](ctx context.Context, base, token, path string, query url.Values) ([]T, error) {
	// Mealie returns everything on one page when perPage is -1.
	query.Set("perPage", "-1")
	var page struct {
		Total int `json:"total"`
		Items []T `json:"items"`
	}
	if err := get(ctx, base, token, path, query, &page); err != nil {
		return nil, err
	}
	if len(page.Items) != page.Total {
		return nil, fmt.Errorf("got %d of %d", len(page.Items), page.Total)
	}
	return page.Items, nil
}

func get(ctx context.Context, base, token, path string, query url.Values, result any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	address, err := url.JoinPath(base, path)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, "GET", address+"?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("%s", response.Status)
	}
	return json.NewDecoder(response.Body).Decode(result)
}
