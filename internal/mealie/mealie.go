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

// Foods returns every food in the Mealie at base.
func Foods(ctx context.Context, base, token string) ([]Food, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	address, err := url.JoinPath(base, "api/foods")
	if err != nil {
		return nil, fmt.Errorf("read foods from Mealie: %w", err)
	}
	// Mealie returns everything on one page when perPage is -1.
	request, err := http.NewRequestWithContext(ctx, "GET", address+"?perPage=-1", nil)
	if err != nil {
		return nil, fmt.Errorf("read foods from Mealie: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("read foods from Mealie: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("read foods from Mealie: %s", response.Status)
	}
	var page struct {
		Total int    `json:"total"`
		Items []Food `json:"items"`
	}
	if err := json.NewDecoder(response.Body).Decode(&page); err != nil {
		return nil, fmt.Errorf("read foods from Mealie: %w", err)
	}
	if len(page.Items) != page.Total {
		return nil, fmt.Errorf("read foods from Mealie: got %d of %d", len(page.Items), page.Total)
	}
	return page.Items, nil
}
