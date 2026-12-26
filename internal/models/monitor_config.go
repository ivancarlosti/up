package models

import (
	"encoding/json"
	"strings"
)

// Header is a single HTTP header (used by HTTP monitors and by webhooks).
type Header struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// ResponseHeaderRule is one assertion on a response header of an HTTP(s) or
// keyword monitor. Match is one of ResponseHeaderMatches; Value is required for
// every mode except "present"; Invert flips the assertion (the header must NOT
// match).
type ResponseHeaderRule struct {
	Header string `json:"header"`
	Match  string `json:"match"`
	Value  string `json:"value,omitempty"`
	Invert bool   `json:"invert,omitempty"`
}

// Response header match modes.
const (
	ResponseHeaderPresent  = "present"
	ResponseHeaderEquals   = "equals"
	ResponseHeaderContains = "contains"
	ResponseHeaderRegex    = "regex"
	ResponseHeaderURLHost  = "url_host"
)

// ResponseHeaderMatches lists the match modes accepted by header rules.
var ResponseHeaderMatches = []string{
	ResponseHeaderPresent, ResponseHeaderEquals, ResponseHeaderContains,
	ResponseHeaderRegex, ResponseHeaderURLHost,
}

// MonitorConfig holds every type specific option of a monitor. A single flat
// struct is used on purpose: it keeps the JSON column, the API payload and the
// UI form in sync, and Go simply ignores the fields that do not apply to the
// current monitor type.
type MonitorConfig struct {
	// --- HTTP(s) and HTTP(s) Keyword -------------------------------------
	// URL, Headers, the auth triplet and IgnoreTLS are also the WebSocket
	// options: the upgrade is an HTTP request, so a ws/wss monitor carries the
	// same URL, headers, credentials and TLS switch.
	URL          string   `json:"url,omitempty"`
	Method       string   `json:"method,omitempty"`    // GET POST PUT PATCH DELETE HEAD OPTIONS
	Encoding     string   `json:"encoding,omitempty"`  // json | form | raw | xml
	Body         string   `json:"body,omitempty"`      // request body
	Headers      []Header `json:"headers,omitempty"`   // dynamic key/value list
	AuthType     string   `json:"auth_type,omitempty"` // none | basic | bearer
	BasicUser    string   `json:"basic_user,omitempty"`
	BasicPass    string   `json:"basic_pass,omitempty"`
	BearerToken  string   `json:"bearer_token,omitempty"`
	IgnoreTLS    bool     `json:"ignore_tls,omitempty"`    // ignore TLS/SSL errors
	MaxRedirects int      `json:"max_redirects,omitempty"` // 0 = no redirect, default 10 when omitted
	// maxRedirectsSet distinguishes an explicit max_redirects:0 (no redirect)
	// from an omitted field (default 10). It is set by UnmarshalJSON.
	maxRedirectsSet     bool
	CacheBuster         bool   `json:"cache_buster,omitempty"`          // append a random up_cachebuster parameter
	AcceptedStatusCodes string `json:"accepted_status_codes,omitempty"` // "200-299,301"

	// --- Keyword and response header assertions ---------------------------
	Keyword       string               `json:"keyword,omitempty"`
	InvertKeyword bool                 `json:"invert_keyword,omitempty"`
	CaseSensitive bool                 `json:"case_sensitive,omitempty"`
	HeaderRules   []ResponseHeaderRule `json:"header_rules,omitempty"` // shared by HTTP and Keyword

	// --- Lighthouse web performance ---------------------------------------
	// LighthouseStrategy selects how PageSpeed Insights renders the page when
	// the monitor measures it (Monitor.LighthouseEnabled): "mobile" (default)
	// or "desktop". The two strategies are two different targets, so the job
	// performs one API call for each of them.
	LighthouseStrategy string `json:"lighthouse_strategy,omitempty"`
	// LighthouseInterval is how often the page is measured: hourly, 6h, 12h,
	// daily (default) or weekly. It travels with the monitor (and with a
	// template) like the strategy; an empty value means "the cadence of the job"
	// and keeps a monitor written before the field existed on the documented
	// default.
	LighthouseInterval string `json:"lighthouse_interval,omitempty"`

	// --- TCP and WebSocket ------------------------------------------------
	// Host and Port are the TCP dial target; Send and Expect are shared with the
	// WebSocket probe (the text frame written after the upgrade and the
	// substring expected in the answer).
	Host   string `json:"host,omitempty"`
	Port   int    `json:"port,omitempty"`
	Send   string `json:"send,omitempty"`   // optional payload written after connect
	Expect string `json:"expect,omitempty"` // optional expected response (substring)

	// --- DNS --------------------------------------------------------------
	Hostname       string `json:"hostname,omitempty"`        // name to resolve
	ResolverServer string `json:"resolver_server,omitempty"` // 1.1.1.1 or 8.8.8.8:53
	RecordType     string `json:"record_type,omitempty"`     // A AAAA CNAME MX TXT NS SOA
	ExpectedValue  string `json:"expected_value,omitempty"`  // expected value / keyword
	InvertCheck    bool   `json:"invert_check,omitempty"`

	// --- SSL / TLS --------------------------------------------------------
	// ServerName is the SNI sent on the handshake of a ssl monitor (useful when
	// the certificate names a virtual host that the IP alone does not identify).
	ServerName string `json:"server_name,omitempty"`

	// --- every type -------------------------------------------------------
	// IPFamily is the address family the probe prefers: "auto" (default, no
	// preference at all - the dialer's happy eyeballs decide, see
	// models.IPFamily), "alternate" (flips between IPv4 and IPv6 on every
	// execution) or a hard "ipv4"/"ipv6" pin.
	IPFamily string `json:"ip_family,omitempty"`
}

// HTTPMethods lists the methods accepted by the HTTP and Keyword monitors.
var HTTPMethods = []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"}

// HTTPEncodings lists the body encodings accepted by the HTTP monitors.
var HTTPEncodings = []string{"json", "form", "raw", "xml"}

// DNSRecordTypes lists the record types supported by the DNS monitor.
var DNSRecordTypes = []string{"A", "AAAA", "CNAME", "MX", "TXT", "NS", "SOA"}

// UnmarshalJSON records whether max_redirects was explicitly present. A JSON
// payload with "max_redirects": 0 asks for no redirect following, while an
// omitted field keeps the historical default of 10 (applied by Normalize).
func (c *MonitorConfig) UnmarshalJSON(data []byte) error {
	type plain MonitorConfig
	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*c = MonitorConfig(decoded)
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if raw, ok := fields["max_redirects"]; ok && len(raw) > 0 && string(raw) != "null" {
		c.maxRedirectsSet = true
	}
	return nil
}

// MarshalJSON keeps an explicit max_redirects:0 in the stored JSON (omitempty
// would drop it), so the setting survives a reload without being read back as
// the omitted default of 10.
func (c MonitorConfig) MarshalJSON() ([]byte, error) {
	type plain MonitorConfig
	encoded, err := json.Marshal(plain(c))
	if err != nil {
		return nil, err
	}
	if c.MaxRedirects != 0 || !c.maxRedirectsSet {
		return encoded, nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &object); err != nil {
		return nil, err
	}
	object["max_redirects"] = json.RawMessage("0")
	return json.Marshal(object)
}

// Normalize fills in the defaults of the optional fields so the checkers, the
// notifier and the UI can rely on them.
func (c *MonitorConfig) Normalize(monitorType MonitorType) {
	if c.Headers == nil {
		c.Headers = []Header{}
	}
	// The address family applies to every type, so it is normalized before the
	// switch: a stored monitor (or an old client payload) without the field keeps
	// the default preference (auto) instead of leaving the checkers without one.
	c.IPFamily = NormalizeIPFamily(c.IPFamily)
	switch monitorType {
	case MonitorTypeHTTP, MonitorTypeKeyword:
		c.URL = strings.TrimSpace(c.URL)
		c.Method = strings.ToUpper(strings.TrimSpace(c.Method))
		if c.Method == "" {
			c.Method = "GET"
		}
		if c.Encoding == "" {
			c.Encoding = "json"
		}
		if c.AuthType == "" {
			c.AuthType = "none"
		}
		if c.MaxRedirects == 0 && !c.maxRedirectsSet {
			c.MaxRedirects = 10
		}
		if strings.TrimSpace(c.AcceptedStatusCodes) == "" {
			c.AcceptedStatusCodes = "200-299"
		}
		c.LighthouseStrategy = NormalizeLighthouseStrategy(c.LighthouseStrategy)
		c.LighthouseInterval = NormalizeLighthouseInterval(c.LighthouseInterval)
		// Header assertions are shared by both HTTP(s) types: an http monitor can
		// check headers without a keyword, and a keyword monitor can combine them
		// with its body assertion.
		c.HeaderRules = normalizeResponseHeaderRules(c.HeaderRules)
	case MonitorTypeDNS:
		c.Hostname = strings.TrimSpace(c.Hostname)
		c.RecordType = strings.ToUpper(strings.TrimSpace(c.RecordType))
		if c.RecordType == "" {
			c.RecordType = "A"
		}
		if strings.TrimSpace(c.ResolverServer) == "" {
			c.ResolverServer = "1.1.1.1"
		}
	case MonitorTypeTCP:
		c.Host = strings.TrimSpace(c.Host)
	case MonitorTypeSSL:
		c.Host = strings.TrimSpace(c.Host)
		c.ServerName = strings.TrimSpace(c.ServerName)
		if c.Port == 0 {
			c.Port = DefaultSSLPort
		}
	case MonitorTypeWebSocket:
		c.URL = strings.TrimSpace(c.URL)
		if c.AuthType == "" {
			c.AuthType = "none"
		}
	}
}

// PruneToType returns a copy of the configuration keeping only the fields the
// given type reads.
//
// It is the Go twin of `CONFIG_FIELDS` in `web/src/lib/monitor-config.ts` and is
// what lets a bulk row override the type of its template: without it the options
// of the template type would travel into a monitor of another type (the checker
// ignores them, but they would show up in the stored JSON and in the API payload
// of a monitor they do not describe).
func (c MonitorConfig) PruneToType(monitorType MonitorType) MonitorConfig {
	// The address family applies to every type, so every branch below carries it.
	switch monitorType {
	case MonitorTypeHTTP:
		return MonitorConfig{
			URL: c.URL, Method: c.Method, Encoding: c.Encoding, Body: c.Body,
			Headers: c.Headers, AuthType: c.AuthType, BasicUser: c.BasicUser,
			BasicPass: c.BasicPass, BearerToken: c.BearerToken, IgnoreTLS: c.IgnoreTLS,
			MaxRedirects: c.MaxRedirects, maxRedirectsSet: c.maxRedirectsSet,
			CacheBuster: c.CacheBuster, AcceptedStatusCodes: c.AcceptedStatusCodes,
			HeaderRules:        c.HeaderRules,
			LighthouseStrategy: c.LighthouseStrategy,
			LighthouseInterval: c.LighthouseInterval,
			IPFamily:           c.IPFamily,
		}
	case MonitorTypeKeyword:
		return MonitorConfig{
			URL: c.URL, Method: c.Method, Encoding: c.Encoding, Body: c.Body,
			Headers: c.Headers, AuthType: c.AuthType, BasicUser: c.BasicUser,
			BasicPass: c.BasicPass, BearerToken: c.BearerToken, IgnoreTLS: c.IgnoreTLS,
			MaxRedirects: c.MaxRedirects, maxRedirectsSet: c.maxRedirectsSet,
			CacheBuster: c.CacheBuster, AcceptedStatusCodes: c.AcceptedStatusCodes,
			Keyword: c.Keyword, InvertKeyword: c.InvertKeyword,
			CaseSensitive: c.CaseSensitive, HeaderRules: c.HeaderRules,
			LighthouseStrategy: c.LighthouseStrategy,
			LighthouseInterval: c.LighthouseInterval,
			IPFamily:           c.IPFamily,
		}
	case MonitorTypeTCP:
		return MonitorConfig{Host: c.Host, Port: c.Port, Send: c.Send, Expect: c.Expect, IPFamily: c.IPFamily}
	case MonitorTypeDNS:
		return MonitorConfig{
			Hostname: c.Hostname, ResolverServer: c.ResolverServer,
			RecordType: c.RecordType, ExpectedValue: c.ExpectedValue, InvertCheck: c.InvertCheck,
			IPFamily: c.IPFamily,
		}
	case MonitorTypeSSL:
		return MonitorConfig{Host: c.Host, Port: c.Port, ServerName: c.ServerName, IgnoreTLS: c.IgnoreTLS, IPFamily: c.IPFamily}
	case MonitorTypeWebSocket:
		// The upgrade is an HTTP request: the URL, the headers, the credentials
		// and the TLS switch come along, plus the optional frame exchange.
		return MonitorConfig{
			URL: c.URL, Headers: c.Headers, AuthType: c.AuthType,
			BasicUser: c.BasicUser, BasicPass: c.BasicPass, BearerToken: c.BearerToken,
			IgnoreTLS: c.IgnoreTLS, Send: c.Send, Expect: c.Expect,
			IPFamily: c.IPFamily,
		}
	}
	return MonitorConfig{}
}

// WithoutAuth returns a copy of the configuration without the HTTP
// authentication options.
//
// Authentication is a property of the MONITOR, never of a template: two monitors
// can follow the same template against the same host with different credentials
// (or none), and a template edit must never overwrite what the operator typed on
// a single monitor. The template write path (`MonitorTemplate.Normalize`) strips
// the credentials with this helper, and the apply path restores the ones of the
// monitor it writes (`withMonitorAuth` in the template service).
func (c MonitorConfig) WithoutAuth() MonitorConfig {
	c.AuthType = "none"
	c.BasicUser = ""
	c.BasicPass = ""
	c.BearerToken = ""
	return c
}

// normalizeResponseHeaderRules trims the rule fields and drops blank rows (the
// editor leaves an empty row when the operator clicks "add"). An empty match mode
// defaults to equals, the least surprising comparison for a typed value.
func normalizeResponseHeaderRules(rules []ResponseHeaderRule) []ResponseHeaderRule {
	if len(rules) == 0 {
		return nil
	}
	out := make([]ResponseHeaderRule, 0, len(rules))
	for _, rule := range rules {
		rule.Header = strings.TrimSpace(rule.Header)
		if rule.Header == "" {
			continue
		}
		rule.Match = strings.ToLower(strings.TrimSpace(rule.Match))
		if rule.Match == "" {
			rule.Match = ResponseHeaderEquals
		}
		rule.Value = strings.TrimSpace(rule.Value)
		out = append(out, rule)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// DefaultSSLPort is the port a ssl monitor dials when none is configured.
const DefaultSSLPort = 443

// HeaderMap converts the dynamic header list into a map, ignoring empty keys.
func (c *MonitorConfig) HeaderMap() map[string]string {
	out := make(map[string]string, len(c.Headers))
	for _, h := range c.Headers {
		key := strings.TrimSpace(h.Key)
		if key == "" {
			continue
		}
		out[key] = h.Value
	}
	return out
}
