// Package config reads the service's settings from the environment.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"
)

// Config holds the service's settings.
type Config struct {
	MealieURL    string
	MealieToken  string
	GrocyURL     string
	GrocyAPIKey  string
	PollInterval time.Duration
	DryRun       bool
	DBPath       string
	// StartAfter is where the first poll begins. It is zero when unset.
	StartAfter time.Time
	// Location decides which local day a cook belongs to.
	Location *time.Location
}

// Load reads the settings through getenv, normally os.Getenv. Its error names
// every variable that is missing or invalid, and never shows a URL or secret.
func Load(getenv func(string) string) (Config, error) {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	require := func(name string) string {
		value := getenv(name)
		if value == "" {
			fail("%s is required", name)
		}
		return value
	}
	requireURL := func(name string) string {
		value := require(name)
		u, err := url.Parse(value)
		if value != "" && (err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "") {
			fail("%s must be an http or https URL", name)
		}
		return value
	}

	c := Config{
		MealieURL:    requireURL("MEALIE_URL"),
		MealieToken:  require("MEALIE_TOKEN"),
		GrocyURL:     requireURL("GROCY_URL"),
		GrocyAPIKey:  require("GROCY_API_KEY"),
		PollInterval: 600 * time.Second,
		DryRun:       true,
		DBPath:       "/data/mealie-grocy-sync.db",
	}
	if value := getenv("POLL_INTERVAL_SECONDS"); value != "" {
		seconds, err := strconv.Atoi(value)
		if err != nil || seconds <= 0 {
			fail("POLL_INTERVAL_SECONDS must be a whole number above 0, not %q", value)
		}
		c.PollInterval = time.Duration(seconds) * time.Second
	}
	switch value := getenv("DRY_RUN"); value {
	case "", "true":
	case "false":
		c.DryRun = false
	default:
		fail("DRY_RUN must be true or false, not %q", value)
	}
	if value := getenv("DB_PATH"); value != "" {
		c.DBPath = value
	}
	if value := getenv("START_AFTER_CREATED_AT"); value != "" {
		start, err := time.Parse(time.RFC3339, value)
		if err != nil {
			fail("START_AFTER_CREATED_AT must look like 2026-12-26T00:00:00Z, not %q", value)
		}
		c.StartAfter = start
	}
	// Without TZ a container runs in UTC, and an evening cook lands on the
	// wrong day.
	if value := require("TZ"); value != "" {
		location, err := time.LoadLocation(value)
		if err != nil {
			fail("TZ must be a zone such as America/New_York, not %q", value)
		}
		c.Location = location
	}
	if err := errors.Join(errs...); err != nil {
		return Config{}, err
	}
	return c, nil
}
