package checkers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ivancarlosti/up/internal/models"
)

func monitorFromJSON(t *testing.T, monitorType models.MonitorType, raw string) *models.Monitor {
	t.Helper()
	var config models.MonitorConfig
	if err := json.Unmarshal([]byte(raw), &config); err != nil {
		t.Fatalf("unmarshalling monitor config: %v", err)
	}
	config.Normalize(monitorType)
	monitor := &models.Monitor{
		Name: string(monitorType), Type: monitorType, TimeoutSeconds: 5, Config: config,
	}
	if problem := config.Validate(monitorType); problem != "" {
		t.Fatalf("test config is invalid: %s", problem)
	}
	return monitor
}

func keywordMonitorFromJSON(t *testing.T, raw string) *models.Monitor {
	t.Helper()
	return monitorFromJSON(t, models.MonitorTypeKeyword, raw)
}

func TestCheckKeywordRedirectHeaderRules(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/absolute":
			w.Header().Set("Location", "https://target.example.com/new")
			w.WriteHeader(http.StatusFound)
		case "/relative":
			w.Header().Set("Location", "/login")
			w.WriteHeader(http.StatusMovedPermanently)
		case "/evil":
			w.Header().Set("Location", "https://evil-example.com/new")
			w.WriteHeader(http.StatusFound)
		case "/headers":
			w.Header().Set("X-Health", "status=green")
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	base, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parsing server url: %v", err)
	}

	t.Run("302 with Location host matches using HEAD and no body keyword", func(t *testing.T) {
		raw := fmt.Sprintf(`{
			"url": %q,
			"method": "HEAD",
			"accepted_status_codes": "301,302",
			"max_redirects": 0,
			"header_rules": [{"header":"Location","match":"url_host","value":"target.example.com"}]
		}`, server.URL+"/absolute")
		result := Check(context.Background(), keywordMonitorFromJSON(t, raw), "")
		if result.Status != models.StatusUp || result.StatusCode != http.StatusFound {
			t.Fatalf("result = %+v, want up 302", result)
		}
	})

	t.Run("wrong Location host is down", func(t *testing.T) {
		raw := fmt.Sprintf(`{
			"url": %q,
			"method": "GET",
			"accepted_status_codes": "301,302",
			"max_redirects": 0,
			"header_rules": [{"header":"Location","match":"url_host","value":"target.example.com"}]
		}`, server.URL+"/evil")
		result := Check(context.Background(), keywordMonitorFromJSON(t, raw), "")
		if result.Status != models.StatusDown {
			t.Fatalf("result = %+v, want down", result)
		}
		if !strings.Contains(result.Message, "header Location does not match url_host") {
			t.Fatalf("message = %q", result.Message)
		}
	})

	t.Run("relative Location resolves against the request URL", func(t *testing.T) {
		raw := fmt.Sprintf(`{
			"url": %q,
			"method": "HEAD",
			"accepted_status_codes": "301",
			"max_redirects": 0,
			"header_rules": [{"header":"Location","match":"url_host","value":%q}]
		}`, server.URL+"/relative", base.Hostname())
		result := Check(context.Background(), keywordMonitorFromJSON(t, raw), "")
		if result.Status != models.StatusUp {
			t.Fatalf("result = %+v, want up", result)
		}
	})

	t.Run("present contains regex and invert are ANDed", func(t *testing.T) {
		raw := fmt.Sprintf(`{
			"url": %q,
			"method": "GET",
			"accepted_status_codes": "200",
			"header_rules": [
				{"header":"X-Health","match":"present"},
				{"header":"X-Health","match":"contains","value":"green"},
				{"header":"X-Health","match":"regex","value":"^status=(green|yellow)$"},
				{"header":"X-Missing","match":"present","invert":true}
			]
		}`, server.URL+"/headers")
		result := Check(context.Background(), keywordMonitorFromJSON(t, raw), "")
		if result.Status != models.StatusUp {
			t.Fatalf("result = %+v, want up", result)
		}
		if !strings.Contains(result.Message, "4 header rule(s) matched") {
			t.Fatalf("message = %q", result.Message)
		}

		raw = fmt.Sprintf(`{
			"url": %q,
			"method": "GET",
			"accepted_status_codes": "200",
			"header_rules": [
				{"header":"X-Health","match":"equals","value":"status=red"}
			]
		}`, server.URL+"/headers")
		result = Check(context.Background(), keywordMonitorFromJSON(t, raw), "")
		if result.Status != models.StatusDown {
			t.Fatalf("result = %+v, want down", result)
		}
	})

	t.Run("keyword and header rule are both checked", func(t *testing.T) {
		raw := fmt.Sprintf(`{
			"url": %q,
			"method": "GET",
			"accepted_status_codes": "200",
			"keyword": "ok",
			"header_rules": [{"header":"X-Health","match":"equals","value":"status=green"}]
		}`, server.URL+"/headers")
		result := Check(context.Background(), keywordMonitorFromJSON(t, raw), "")
		if result.Status != models.StatusDown || !strings.Contains(result.Message, "keyword not found") {
			t.Fatalf("result = %+v, want keyword failure", result)
		}
	})
}

func TestCheckHTTPHeaderRules(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/headers":
			w.Header().Set("X-Health", "status=green")
			w.WriteHeader(http.StatusOK)
		case "/redirect":
			w.Header().Set("Location", "https://target.example.com/new")
			w.WriteHeader(http.StatusFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	t.Run("http monitor checks a header without a keyword", func(t *testing.T) {
		raw := fmt.Sprintf(`{
			"url": %q,
			"method": "GET",
			"accepted_status_codes": "200",
			"header_rules": [
				{"header":"X-Health","match":"equals","value":"status=green"}
			]
		}`, server.URL+"/headers")
		result := Check(context.Background(), monitorFromJSON(t, models.MonitorTypeHTTP, raw), "")
		if result.Status != models.StatusUp || !strings.Contains(result.Message, "1 header rule(s) matched") {
			t.Fatalf("result = %+v, want up with header rule message", result)
		}
	})

	t.Run("failed header rule makes the http monitor down", func(t *testing.T) {
		raw := fmt.Sprintf(`{
			"url": %q,
			"method": "GET",
			"accepted_status_codes": "200",
			"header_rules": [
				{"header":"X-Health","match":"equals","value":"status=red"}
			]
		}`, server.URL+"/headers")
		result := Check(context.Background(), monitorFromJSON(t, models.MonitorTypeHTTP, raw), "")
		if result.Status != models.StatusDown || !strings.Contains(result.Message, "header X-Health does not match equals") {
			t.Fatalf("result = %+v, want down header failure", result)
		}
	})

	t.Run("http monitor inspects redirect Location with HEAD and zero redirects", func(t *testing.T) {
		raw := fmt.Sprintf(`{
			"url": %q,
			"method": "HEAD",
			"accepted_status_codes": "301,302",
			"max_redirects": 0,
			"header_rules": [{"header":"Location","match":"url_host","value":"target.example.com"}]
		}`, server.URL+"/redirect")
		result := Check(context.Background(), monitorFromJSON(t, models.MonitorTypeHTTP, raw), "")
		if result.Status != models.StatusUp || result.StatusCode != http.StatusFound {
			t.Fatalf("result = %+v, want up 302", result)
		}
	})

	t.Run("http monitor without rules keeps the status-only message", func(t *testing.T) {
		raw := fmt.Sprintf(`{"url": %q, "method": "GET", "accepted_status_codes": "200"}`, server.URL+"/headers")
		result := Check(context.Background(), monitorFromJSON(t, models.MonitorTypeHTTP, raw), "")
		if result.Status != models.StatusUp || strings.Contains(result.Message, "header rule") {
			t.Fatalf("result = %+v, want plain status result", result)
		}
	})
}
