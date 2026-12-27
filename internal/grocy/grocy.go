// Package grocy takes stock out of Grocy through its API.
package grocy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Errors that mean Grocy took nothing. After any other error it may have.
var (
	ErrInsufficientStock = errors.New("insufficient stock")
	ErrRejected          = errors.New("rejected by Grocy")
)

// Consume takes an amount, in stock units, of a product and returns the
// transaction ID that undoes it.
//
// Grocy 4.7.1 answers with one row per stock entry it took from. All of them
// share the transaction ID, and undoing that ID undoes every row:
//
//	200 [{"id": 4, "product_id": 1, "amount": -0.75, "transaction_id": "6b3062fcbe2ea", ...},
//	     {"id": 5, "product_id": 1, "amount": -0.25, "transaction_id": "6b3062fcbe2ea", ...}]
//	400 {"error_message": "Amount to be consumed cannot be > current stock amount (...)"}
//	401 with no body, for a bad key
//
// It compares the amount with the stock rounded to two decimals, and takes
// what there is when they round to the same.
func Consume(ctx context.Context, base, key string, product int64, amount float64) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	address, err := url.JoinPath(base, "api/stock/products", strconv.FormatInt(product, 10), "consume")
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(map[string]float64{"amount": amount})
	if err != nil {
		return "", err
	}
	request, err := http.NewRequestWithContext(ctx, "POST", address, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	request.Header.Set("GROCY-API-KEY", key)
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		if dial := (*net.OpError)(nil); errors.As(err, &dial) && dial.Op == "dial" {
			return "", fmt.Errorf("%w: %w", ErrRejected, err)
		}
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode >= 400 && response.StatusCode < 500 {
		var problem struct {
			Message string `json:"error_message"`
		}
		// A 401 has no body, so the status has to do.
		_ = json.NewDecoder(response.Body).Decode(&problem)
		kind := ErrRejected
		// Grocy gives the second message when nothing is left and the amount
		// rounds to zero.
		if strings.Contains(problem.Message, "current stock amount") || strings.HasPrefix(problem.Message, "No transaction was found") {
			kind = ErrInsufficientStock
		}
		return "", fmt.Errorf("%w: %s: %s", kind, response.Status, problem.Message)
	}
	if response.StatusCode != http.StatusOK {
		return "", errors.New(response.Status)
	}
	var rows []struct {
		TransactionID string `json:"transaction_id"`
	}
	if err := json.NewDecoder(response.Body).Decode(&rows); err != nil {
		return "", fmt.Errorf("read the transaction: %w", err)
	}
	if len(rows) == 0 || rows[0].TransactionID == "" {
		return "", errors.New("no transaction ID in the answer")
	}
	return rows[0].TransactionID, nil
}
