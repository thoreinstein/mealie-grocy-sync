package config

import (
	"maps"
	"strings"
	"testing"
	"time"
)

func required() map[string]string {
	return map[string]string{
		"MEALIE_URL":    "http://mealie:9000",
		"MEALIE_TOKEN":  "mealie-secret",
		"GROCY_URL":     "http://grocy",
		"GROCY_API_KEY": "grocy-secret",
		"TZ":            "America/New_York",
	}
}

func load(changes map[string]string) (Config, error) {
	env := required()
	maps.Copy(env, changes)
	return Load(func(name string) string { return env[name] })
}

func TestLoadUsesDefaults(t *testing.T) {
	c, err := load(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !c.DryRun {
		t.Error("DryRun = false, want true")
	}
	if c.PollInterval != 600*time.Second {
		t.Errorf("PollInterval = %v, want 10m", c.PollInterval)
	}
	if c.DBPath != "/data/mealie-grocy-sync.db" {
		t.Errorf("DBPath = %q", c.DBPath)
	}
	if !c.StartAfter.IsZero() {
		t.Errorf("StartAfter = %v, want zero", c.StartAfter)
	}
}

func TestLoadReadsEveryVariable(t *testing.T) {
	c, err := load(map[string]string{
		"POLL_INTERVAL_SECONDS":  "30",
		"DRY_RUN":                "false",
		"DB_PATH":                "/tmp/x.db",
		"START_AFTER_CREATED_AT": "2026-12-26T00:00:00-05:00",
	})
	if err != nil {
		t.Fatal(err)
	}
	if c.MealieURL != "http://mealie:9000" || c.MealieToken != "mealie-secret" ||
		c.GrocyURL != "http://grocy" || c.GrocyAPIKey != "grocy-secret" {
		t.Errorf("connection settings are wrong")
	}
	if c.PollInterval != 30*time.Second {
		t.Errorf("PollInterval = %v, want 30s", c.PollInterval)
	}
	if c.DryRun {
		t.Error("DryRun = true, want false")
	}
	if c.DBPath != "/tmp/x.db" {
		t.Errorf("DBPath = %q", c.DBPath)
	}
	if want := time.Date(2026, 12, 26, 5, 0, 0, 0, time.UTC); !c.StartAfter.Equal(want) {
		t.Errorf("StartAfter = %v, want %v", c.StartAfter, want)
	}
	if c.Location == nil || c.Location.String() != "America/New_York" {
		t.Errorf("Location = %v", c.Location)
	}
}

func TestLoadNamesEveryMissingVariable(t *testing.T) {
	_, err := Load(func(string) string { return "" })
	if err == nil {
		t.Fatal("no error")
	}
	for name := range required() {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error does not name %s: %v", name, err)
		}
	}
}

func TestLoadRejectsBadValues(t *testing.T) {
	for _, test := range []struct{ name, value string }{
		{"MEALIE_URL", "mealie:9000"},
		{"GROCY_URL", "ftp://grocy"},
		{"POLL_INTERVAL_SECONDS", "ten"},
		{"POLL_INTERVAL_SECONDS", "0"},
		{"DRY_RUN", "no"},
		{"DRY_RUN", "0"},
		{"START_AFTER_CREATED_AT", "2026-12-26"},
		{"TZ", "Eastern"},
	} {
		t.Run(test.name+"="+test.value, func(t *testing.T) {
			_, err := load(map[string]string{test.name: test.value})
			if err == nil || !strings.Contains(err.Error(), test.name) {
				t.Errorf("error = %v, want one naming %s", err, test.name)
			}
		})
	}
}

func TestLoadErrorsLeaveOutSecrets(t *testing.T) {
	_, err := load(map[string]string{"TZ": "Eastern"})
	if err == nil {
		t.Fatal("no error")
	}
	if strings.Contains(err.Error(), "secret") {
		t.Errorf("error shows a secret: %v", err)
	}
}
