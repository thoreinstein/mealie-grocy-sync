package mealie

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func serve(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/foods" || r.URL.Query().Get("perPage") != "-1" {
			t.Errorf("request = %s", r.URL)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer secret" {
			t.Errorf("Authorization = %q", got)
		}
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server
}

func TestFoods(t *testing.T) {
	server := serve(t, 200, `{"total":2,"items":[{"id":"f1","name":"butter","label":null},{"id":"f2","name":"jalapeño"}]}`)
	want := []Food{{"f1", "butter"}, {"f2", "jalapeño"}}
	for _, base := range []string{server.URL, server.URL + "/"} {
		got, err := Foods(t.Context(), base, "secret")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Errorf("foods = %v, want %v", got, want)
		}
	}
}

func TestFoodsFails(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"bad token", 401, `{"detail":"Could not validate credentials"}`, "401"},
		{"not JSON", 200, `<html>`, "read foods"},
		{"part of the list", 200, `{"total":2,"items":[{"id":"f1","name":"butter"}]}`, "1 of 2"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := Foods(t.Context(), serve(t, test.status, test.body).URL, "secret")
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("error = %v, want one with %q", err, test.want)
			}
		})
	}
}
