package models

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMonitorConfigExplicitZeroRedirects(t *testing.T) {
	var omitted MonitorConfig
	if err := json.Unmarshal([]byte(`{"url":"https://example.com"}`), &omitted); err != nil {
		t.Fatal(err)
	}
	omitted.Normalize(MonitorTypeHTTP)
	if omitted.MaxRedirects != 10 {
		t.Fatalf("omitted max_redirects = %d, want default 10", omitted.MaxRedirects)
	}

	var explicit MonitorConfig
	if err := json.Unmarshal([]byte(`{"url":"https://example.com","max_redirects":0}`), &explicit); err != nil {
		t.Fatal(err)
	}
	explicit.Normalize(MonitorTypeKeyword)
	if explicit.MaxRedirects != 0 {
		t.Fatalf("explicit zero max_redirects = %d, want 0", explicit.MaxRedirects)
	}
	encoded, err := json.Marshal(explicit)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"max_redirects":0`) {
		t.Fatalf("explicit zero was not stored: %s", encoded)
	}
	var reloaded MonitorConfig
	if err := json.Unmarshal(encoded, &reloaded); err != nil {
		t.Fatal(err)
	}
	reloaded.Normalize(MonitorTypeKeyword)
	if reloaded.MaxRedirects != 0 {
		t.Fatalf("reloaded zero max_redirects = %d, want 0", reloaded.MaxRedirects)
	}
	pruned := explicit.PruneToType(MonitorTypeKeyword)
	pruned.Normalize(MonitorTypeKeyword)
	if pruned.MaxRedirects != 0 {
		t.Fatalf("pruned zero max_redirects = %d, want 0", pruned.MaxRedirects)
	}
}

func TestMonitorConfigKeywordHeaderRulesNormalizeAndValidate(t *testing.T) {
	config := MonitorConfig{
		URL: "https://example.com/old", Method: "GET", Encoding: "json", AuthType: "none",
		HeaderRules: []ResponseHeaderRule{
			{Header: "  Location  ", Match: " URL_HOST ", Value: " target.example.com "},
			{Header: "X-Health", Value: "ok"},
			{Header: "   ", Match: "equals", Value: "ignored"},
		},
	}
	config.Normalize(MonitorTypeKeyword)
	if len(config.HeaderRules) != 2 {
		t.Fatalf("header rules = %+v, want 2 after dropping blank rows", config.HeaderRules)
	}
	if config.HeaderRules[0].Match != ResponseHeaderURLHost || config.HeaderRules[0].Value != "target.example.com" {
		t.Fatalf("first rule not normalized: %+v", config.HeaderRules[0])
	}
	if config.HeaderRules[1].Match != ResponseHeaderEquals {
		t.Fatalf("empty match must default to equals: %+v", config.HeaderRules[1])
	}
	// A header-only check is valid and does not require a body keyword.
	if problem := config.Validate(MonitorTypeKeyword); problem != "" {
		t.Fatalf("header-only keyword monitor rejected: %s", problem)
	}
	// Without keyword and without rules it is invalid.
	if problem := (&MonitorConfig{URL: "https://example.com", Method: "GET", Encoding: "json"}).Validate(MonitorTypeKeyword); problem == "" {
		t.Fatal("keyword monitor without keyword or rules must be invalid")
	}
	// HEAD has no body: invalid with a keyword, valid when header-only.
	headKeyword := MonitorConfig{URL: "https://example.com", Method: "HEAD", Encoding: "json", Keyword: "ok"}
	headKeyword.Normalize(MonitorTypeKeyword)
	if problem := headKeyword.Validate(MonitorTypeKeyword); !strings.Contains(problem, "HEAD") {
		t.Fatalf("HEAD with body keyword must be rejected, got %q", problem)
	}
	headOnly := MonitorConfig{URL: "https://example.com", Method: "HEAD", Encoding: "json",
		HeaderRules: []ResponseHeaderRule{{Header: "Location", Match: ResponseHeaderURLHost, Value: "target.example.com"}}}
	headOnly.Normalize(MonitorTypeKeyword)
	if problem := headOnly.Validate(MonitorTypeKeyword); problem != "" {
		t.Fatalf("HEAD header-only monitor rejected: %s", problem)
	}
	badRule := MonitorConfig{URL: "https://example.com", Method: "GET", Encoding: "json",
		HeaderRules: []ResponseHeaderRule{{Header: "X", Match: ResponseHeaderRegex, Value: "["}}}
	badRule.Normalize(MonitorTypeKeyword)
	if problem := badRule.Validate(MonitorTypeKeyword); !strings.Contains(problem, "regular expression") {
		t.Fatalf("invalid regex accepted: %q", problem)
	}
	// Header rules are shared by HTTP monitors: a header-only check needs no
	// keyword, and invalid rules are rejected on both types.
	httpConfig := MonitorConfig{URL: "https://example.com", Method: "GET", Encoding: "json",
		HeaderRules: []ResponseHeaderRule{{Header: "  X  ", Match: " Equals ", Value: " 1 "}}}
	httpConfig.Normalize(MonitorTypeHTTP)
	if len(httpConfig.HeaderRules) != 1 || httpConfig.HeaderRules[0].Header != "X" ||
		httpConfig.HeaderRules[0].Match != ResponseHeaderEquals || httpConfig.HeaderRules[0].Value != "1" {
		t.Fatalf("HTTP header rules not normalized: %+v", httpConfig.HeaderRules)
	}
	if problem := httpConfig.Validate(MonitorTypeHTTP); problem != "" {
		t.Fatalf("HTTP monitor with header rules rejected: %s", problem)
	}
	badHTTP := MonitorConfig{URL: "https://example.com", Method: "GET", Encoding: "json",
		HeaderRules: []ResponseHeaderRule{{Header: "X", Match: ResponseHeaderRegex, Value: "["}}}
	badHTTP.Normalize(MonitorTypeHTTP)
	if problem := badHTTP.Validate(MonitorTypeHTTP); !strings.Contains(problem, "regular expression") {
		t.Fatalf("invalid HTTP regex accepted: %q", problem)
	}
}
