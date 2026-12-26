package checkers

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ivancarlosti/up/internal/models"
	"github.com/ivancarlosti/up/internal/utils"
)

// maxBodyBytes caps how much of the response body is read (and searched by the
// keyword checker) to keep memory usage predictable. The WebSocket checker caps
// the frames of an answer with it as well.
const maxBodyBytes = 512 * 1024

// probeUserAgent identifies the probe on the wire. The WebSocket handshake is an
// HTTP request, so both probes introduce themselves the same way and a server
// that filters on the agent sees one client.
const probeUserAgent = "Up-Uptime-Monitor/1.0"

// cacheBusterParam is the query parameter appended to every request of a
// monitor with cache_buster enabled. A cache or proxy rule aimed at this
// monitor can match the parameter by name.
const cacheBusterParam = "up_cachebuster"

// cacheBusterValue returns a fresh random value for the cache buster
// parameter. The entropy source is the shared one (crypto/rand); when it is
// unavailable the clock is used instead, because a cache buster must never be
// the reason a probe is skipped.
func cacheBusterValue() string {
	if value, err := utils.RandomHex(8); err == nil {
		return value
	}
	return strconv.FormatInt(time.Now().UnixNano(), 36)
}

// checkHTTP performs the HTTP(s) probe and validates the optional response
// header assertions. An http monitor without header rules is the simple status
// check it always was; adding a rule lets it inspect response headers without
// selecting the keyword type.
func checkHTTP(ctx context.Context, monitor *models.Monitor, plan probePlan) Result {
	result, _, headers := httpRequest(ctx, monitor, plan)
	if result.Status != models.StatusUp {
		return result
	}
	problems := matchResponseHeaderRules(monitor.Config.URL, headers, monitor.Config.HeaderRules)
	if len(problems) > 0 {
		result.Status = models.StatusDown
		result.Message = fmt.Sprintf("%s (%s)", strings.Join(problems, "; "), result.Message)
		return result
	}
	if len(monitor.Config.HeaderRules) > 0 {
		result.Message = fmt.Sprintf("%d header rule(s) matched (%s)",
			len(monitor.Config.HeaderRules), result.Message)
	}
	return result
}

// httpRequest executes the request described by the monitor configuration.
func httpRequest(ctx context.Context, monitor *models.Monitor, plan probePlan) (Result, string, http.Header) {
	cfg := monitor.Config

	ranges, err := models.ParseStatusRanges(cfg.AcceptedStatusCodes)
	if err != nil {
		return Result{Status: models.StatusDown, Message: err.Error()}, "", nil
	}

	body, contentType, err := encodeBody(cfg)
	if err != nil {
		return Result{Status: models.StatusDown, Message: err.Error()}, "", nil
	}

	// The URL is the untrusted value of the probe: it is matched against the
	// shape of a dialable URL before the request exists (see probeURLPattern),
	// and the trimmed value is the one that is dialed, so the guard and the
	// request cannot disagree about what is being fetched.
	rawURL := strings.TrimSpace(cfg.URL)
	if !probeURLPattern.MatchString(rawURL) {
		return Result{Status: models.StatusDown, Message: invalidProbeURLMessage(rawURL, "http:// or https://")}, "", nil
	}

	req, err := http.NewRequestWithContext(ctx, cfg.Method, rawURL, body)
	if err != nil {
		return Result{Status: models.StatusDown, Message: "invalid request: " + err.Error()}, "", nil
	}
	// The cache buster is appended through url.Values so a query string the
	// operator typed in the URL is preserved next to it.
	if cfg.CacheBuster {
		query := req.URL.Query()
		query.Set(cacheBusterParam, cacheBusterValue())
		req.URL.RawQuery = query.Encode()
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("User-Agent", probeUserAgent)
	for key, value := range cfg.HeaderMap() {
		req.Header.Set(key, value)
	}
	switch cfg.AuthType {
	case "basic":
		req.SetBasicAuth(cfg.BasicUser, cfg.BasicPass)
	case "bearer":
		req.Header.Set("Authorization", "Bearer "+cfg.BearerToken)
	}

	maxRedirects := cfg.MaxRedirects
	if maxRedirects < 0 {
		maxRedirects = 10
	}
	client := &http.Client{
		Timeout: timeoutFromContext(ctx),
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			// The plan is bound to the TRANSPORT, not to the request, so every
			// connection the probe opens - redirects, connection reuse - uses the
			// family of this execution.
			DialContext: func(dialCtx context.Context, _, address string) (net.Conn, error) {
				return dialProbe(dialCtx, plan, address, timeoutFromContext(dialCtx))
			},
			TLSClientConfig:       &tls.Config{InsecureSkipVerify: cfg.IgnoreTLS}, //nolint:gosec // explicit operator opt-in
			TLSHandshakeTimeout:   timeoutFromContext(ctx),
			ResponseHeaderTimeout: timeoutFromContext(ctx),
			ForceAttemptHTTP2:     true,
		},
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}

	started := time.Now()
	resp, err := client.Do(req)
	latency := time.Since(started).Milliseconds()
	if err != nil {
		result := Result{
			Status:    models.StatusDown,
			LatencyMS: latency,
			Message:   describeRequestError(err),
		}
		// A TLS failure still tells us which certificate the target presented
		// (expired, self signed, wrong name): the certificate watcher must be
		// able to report it instead of staying blind.
		if monitor.CertWatch && monitor.Type.SupportsCertificate() {
			result.Certificate = certificateFromError(err, time.Now().UTC())
		}
		return result, "", nil
	}
	defer func() { _ = resp.Body.Close() }()
	headers := resp.Header.Clone()

	var certificate *models.CertificateInfo
	if monitor.CertWatch && monitor.Type.SupportsCertificate() {
		certificate = captureCertificate(resp.TLS, time.Now().UTC())
	}

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	bodyText := string(raw)

	if !models.StatusAccepted(ranges, resp.StatusCode) {
		return Result{
			Status:      models.StatusDown,
			LatencyMS:   latency,
			StatusCode:  resp.StatusCode,
			Message:     fmt.Sprintf("%d %s (accepted: %s)", resp.StatusCode, http.StatusText(resp.StatusCode), cfg.AcceptedStatusCodes),
			Certificate: certificate,
		}, bodyText, headers
	}

	return Result{
		Status:      models.StatusUp,
		LatencyMS:   latency,
		StatusCode:  resp.StatusCode,
		Message:     fmt.Sprintf("%d %s", resp.StatusCode, http.StatusText(resp.StatusCode)),
		Certificate: certificate,
	}, bodyText, headers
}

// checkKeyword runs an HTTP probe and validates the configured assertions: the
// optional body keyword and the response header rules. At least one of them is
// required by the monitor validation (a header-only check is allowed, which is
// what lets a 301/302 + Location monitor work with an empty body and HEAD).
func checkKeyword(ctx context.Context, monitor *models.Monitor, plan probePlan) Result {
	cfg := monitor.Config
	result, body, headers := httpRequest(ctx, monitor, plan)

	// A failed request can never match a keyword or a header assertion.
	if result.Status != models.StatusUp {
		return result
	}

	problems := make([]string, 0, len(cfg.HeaderRules)+1)
	keywordChecked := cfg.Keyword != ""
	if keywordChecked {
		haystack := body
		needle := cfg.Keyword
		if !cfg.CaseSensitive {
			haystack = strings.ToLower(haystack)
			needle = strings.ToLower(needle)
		}
		found := strings.Contains(haystack, needle)
		if cfg.InvertKeyword {
			found = !found
		}
		if !found {
			if cfg.InvertKeyword {
				problems = append(problems, fmt.Sprintf("keyword found but invert is enabled: %q", cfg.Keyword))
			} else {
				problems = append(problems, fmt.Sprintf("keyword not found: %q", cfg.Keyword))
			}
		}
	}
	problems = append(problems, matchResponseHeaderRules(cfg.URL, headers, cfg.HeaderRules)...)

	if len(problems) > 0 {
		result.Status = models.StatusDown
		result.Message = fmt.Sprintf("%s (%s)", strings.Join(problems, "; "), result.Message)
		return result
	}
	switch {
	case keywordChecked && len(cfg.HeaderRules) > 0:
		result.Message = fmt.Sprintf("keyword %q and %d header rule(s) matched (%s)",
			cfg.Keyword, len(cfg.HeaderRules), result.Message)
	case keywordChecked:
		result.Message = fmt.Sprintf("keyword %q matched (%s)", cfg.Keyword, result.Message)
	default:
		result.Message = fmt.Sprintf("%d header rule(s) matched (%s)", len(cfg.HeaderRules), result.Message)
	}
	return result
}

// matchResponseHeaderRules applies every response header rule (AND) and returns
// one problem description per failed assertion.
func matchResponseHeaderRules(requestURL string, headers http.Header, rules []models.ResponseHeaderRule) []string {
	if len(rules) == 0 {
		return nil
	}
	base, _ := url.Parse(strings.TrimSpace(requestURL))
	problems := make([]string, 0)
	for _, rule := range rules {
		name := strings.TrimSpace(rule.Header)
		values := headers.Values(name)
		matched := false
		switch rule.Match {
		case models.ResponseHeaderPresent:
			matched = len(values) > 0
		case models.ResponseHeaderEquals:
			for _, value := range values {
				if value == rule.Value {
					matched = true
					break
				}
			}
		case models.ResponseHeaderContains:
			for _, value := range values {
				if strings.Contains(value, rule.Value) {
					matched = true
					break
				}
			}
		case models.ResponseHeaderRegex:
			re, err := regexp.Compile(rule.Value)
			if err != nil {
				problems = append(problems, fmt.Sprintf("header %s has an invalid regular expression: %v", name, err))
				continue
			}
			for _, value := range values {
				if re.MatchString(value) {
					matched = true
					break
				}
			}
		case models.ResponseHeaderURLHost:
			for _, value := range values {
				if headerValueMatchesURLHost(base, value, rule.Value) {
					matched = true
					break
				}
			}
		default:
			problems = append(problems, fmt.Sprintf("header %s has an unknown match mode %q", name, rule.Match))
			continue
		}
		if rule.Invert {
			matched = !matched
		}
		if matched {
			continue
		}
		switch {
		case rule.Invert:
			problems = append(problems, fmt.Sprintf("header %s %s %q matched but invert is enabled",
				name, rule.Match, rule.Value))
		case rule.Match == models.ResponseHeaderPresent:
			problems = append(problems, fmt.Sprintf("header %s is missing", name))
		default:
			problems = append(problems, fmt.Sprintf("header %s does not match %s %q",
				name, rule.Match, rule.Value))
		}
	}
	return problems
}

// headerValueMatchesURLHost resolves a Location-style header value (absolute,
// protocol-relative or relative to the request URL) and compares its hostname
// with the expected host. It avoids substring matching, so evil-example.com
// never satisfies example.com.
func headerValueMatchesURLHost(base *url.URL, raw, expected string) bool {
	reference, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	resolved := reference
	if base != nil {
		resolved = base.ResolveReference(reference)
	}
	if resolved.Hostname() == "" {
		return false
	}
	want := strings.TrimSpace(expected)
	if want == "" {
		return false
	}
	if strings.Contains(want, "://") {
		parsed, err := url.Parse(want)
		if err != nil {
			return false
		}
		want = parsed.Host
	}
	if host, _, err := net.SplitHostPort(want); err == nil {
		want = host
	} else if strings.HasPrefix(want, "[") && strings.HasSuffix(want, "]") {
		want = strings.Trim(want, "[]")
	}
	return strings.EqualFold(resolved.Hostname(), want)
}

// encodeBody renders the request body according to the configured encoding.
func encodeBody(cfg models.MonitorConfig) (io.Reader, string, error) {
	if strings.TrimSpace(cfg.Body) == "" {
		return nil, "", nil
	}
	switch cfg.Encoding {
	case "form":
		values, err := url.ParseQuery(strings.TrimSpace(cfg.Body))
		if err != nil {
			// Fall back to sending the payload verbatim.
			return strings.NewReader(cfg.Body), "application/x-www-form-urlencoded", nil
		}
		return strings.NewReader(values.Encode()), "application/x-www-form-urlencoded", nil
	case "xml":
		return strings.NewReader(cfg.Body), "application/xml", nil
	case "raw":
		return strings.NewReader(cfg.Body), "text/plain; charset=utf-8", nil
	default: // json
		return strings.NewReader(cfg.Body), "application/json", nil
	}
}

// describeRequestError shortens the network errors into a readable message.
//
// A dial error that names an address family keeps it: with `config.ip_family`
// rotating between IPv4 and IPv6, "connection refused" alone would not say which
// of the two paths refused, which is the one thing the operator needs to know.
func describeRequestError(err error) string {
	message := err.Error()
	switch {
	case strings.Contains(message, "no such host"):
		return "DNS resolution failed"
	case strings.Contains(message, "connection refused"):
		return qualifyFamily("connection refused", message)
	case strings.Contains(message, "context deadline exceeded"), strings.Contains(message, "Client.Timeout"):
		return qualifyFamily("timeout exceeded", message)
	case strings.Contains(message, "certificate"), strings.Contains(message, "x509"):
		return "TLS certificate error: " + message
	}
	return message
}

// qualifyFamily appends the family a dial error pinned to a shortened message.
func qualifyFamily(short, message string) string {
	if family := dialedFamily(message); family != "" {
		return short + " (" + family + ")"
	}
	return short
}

// dialedFamily is the network a "dial tcp4 ..." style error names, or "" when the
// error does not pin one (the plain "tcp" of a happy-eyeballs dial).
func dialedFamily(message string) string {
	for _, network := range []string{"tcp4", "tcp6", "udp4", "udp6"} {
		if strings.Contains(message, "dial "+network+" ") {
			return network
		}
	}
	return ""
}
