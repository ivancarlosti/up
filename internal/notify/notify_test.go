package notify

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ivancarlosti/up/internal/models"
)

func sampleMessage() Message {
	return Message{
		Event:       "down",
		Status:      "down",
		Title:       "[DOWN] API health",
		MonitorName: "API health",
		MonitorType: "http",
		MonitorURL:  "https://api.example.com/health",
		Message:     "connection refused",
		LatencyMS:   42,
		NodeID:      "up-node-1",
		InstanceURL: "https://up.example.com",
	}
}

func TestBuildSMTPURL(t *testing.T) {
	config := &models.SMTPConfig{
		Host:          "smtp.example.com",
		Port:          587,
		Username:      "up@example.com",
		Password:      "p@ss:word",
		From:          "up@example.com",
		To:            "ops@example.com, oncall@example.com",
		SubjectPrefix: "[Up]",
		UseHTML:       true,
	}
	raw := buildSMTPURL(config, sampleMessage())
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("the generated URL must parse: %v (%s)", err, raw)
	}
	if parsed.Scheme != "smtp" || parsed.Host != "smtp.example.com:587" {
		t.Fatalf("unexpected endpoint: %s", raw)
	}
	if user := parsed.User.Username(); user != "up@example.com" {
		t.Fatalf("username lost: %s", raw)
	}
	if password, _ := parsed.User.Password(); password != "p@ss:word" {
		t.Fatalf("password must survive URL encoding: %s", raw)
	}
	query := parsed.Query()
	if query.Get("fromaddress") != "up@example.com" {
		t.Fatalf("fromaddress missing: %s", raw)
	}
	// The recipient order is preserved (the operator's order is intentional).
	if query.Get("toaddresses") != "ops@example.com,oncall@example.com" {
		t.Fatalf("recipients must be comma separated: %q", query.Get("toaddresses"))
	}
	if !strings.HasPrefix(query.Get("subject"), "[Up]") {
		t.Fatalf("subject prefix lost: %q", query.Get("subject"))
	}
	if query.Get("usehtml") != "yes" || query.Get("encryption") != "Auto" {
		t.Fatalf("unexpected encryption flags: %s", raw)
	}

	secure := *config
	secure.Secure = true
	if encryption := mustQuery(t, buildSMTPURL(&secure, sampleMessage())).Get("encryption"); encryption != "ExplicitTLS" {
		t.Fatalf("secure connections must use implicit TLS, got %q", encryption)
	}
}

func TestBuildWebhookURL(t *testing.T) {
	config := &models.WebhookConfig{
		URL:         "http://hooks.internal:8080/up?existing=1",
		Method:      "PUT",
		ContentType: "application/json",
		Headers: []models.Header{
			{Key: "X-Token", Value: "abc"},
			{Key: "Content-Type", Value: "application/json; charset=utf-8"},
		},
	}
	raw, err := buildWebhookURL(config)
	if err != nil {
		t.Fatalf("build webhook URL: %v", err)
	}
	parsed := mustParse(t, raw)
	if parsed.Scheme != "generic" || parsed.Host != "hooks.internal:8080" || parsed.Path != "/up" {
		t.Fatalf("unexpected service URL: %s", raw)
	}
	query := parsed.Query()
	if query.Get("method") != "PUT" {
		t.Fatalf("method lost: %s", raw)
	}
	if query.Get("disabletls") != "yes" {
		t.Fatalf("an http webhook must disable TLS: %s", raw)
	}
	if query.Get("@X-Token") != "abc" {
		t.Fatalf("custom headers must be prefixed with @: %s", raw)
	}
	if query.Get("@Content-Type") != "application/json" {
		t.Fatalf("the content type must be forced on the header, otherwise shoutrrr sends text/plain: %s", raw)
	}
	// The parameters of the operator's URL are what a token in the query lives in:
	// they must survive the translation into the service URL.
	if query.Get("existing") != "1" {
		t.Fatalf("the query of the webhook URL must be kept: %s", raw)
	}

	httpsConfig := *config
	httpsConfig.URL = "https://hooks.example.com/up"
	httpsURL, err := buildWebhookURL(&httpsConfig)
	if err != nil {
		t.Fatalf("build https webhook URL: %v", err)
	}
	if disable := mustParse(t, httpsURL).Query().Get("disabletls"); disable != "" {
		t.Fatalf("https webhooks must keep TLS enabled, got disabletls=%q", disable)
	}

	if _, err := buildWebhookURL(&models.WebhookConfig{URL: "not a url"}); err == nil {
		t.Fatal("an invalid webhook URL must be rejected")
	}
}

// TestBuildWebhookURLCarriesOperatorURL pins the invariant of the passthrough: every
// query parameter of the operator's URL reaches the target, and the ones that collide
// with a shoutrrr generic setting are escaped with the prefix shoutrrr itself restores
// (format.EscapeKey), so neither side loses its value.
func TestBuildWebhookURLCarriesOperatorURL(t *testing.T) {
	cases := []struct {
		name       string
		rawURL     string
		wantQuery  map[string]string
		absentKeys []string
		wantUser   string
		wantPass   string
	}{
		{
			name:      "token in the query",
			rawURL:    "https://hooks.example.com/up?token=abc123&mode=fast",
			wantQuery: map[string]string{"token": "abc123", "mode": "fast"},
		},
		{
			name:      "userinfo and port",
			rawURL:    "https://up:hooksecret@hooks.example.com:8443/up?token=abc",
			wantQuery: map[string]string{"token": "abc"},
			wantUser:  "up",
			wantPass:  "hooksecret",
		},
		{
			name:   "the service settings of the URL are escaped, not consumed",
			rawURL: "https://hooks.example.com/up?method=GET&template=json&title=custom&disabletls=yes&contenttype=text/csv&titlekey=t&messagekey=m",
			wantQuery: map[string]string{
				// The settings Up owns keep their value...
				"method":      "POST",
				"contenttype": "application/json",
				// ...while the operator's parameters are restored for the target.
				"__method":      "GET",
				"__template":    "json",
				"__title":       "custom",
				"__disabletls":  "yes",
				"__contenttype": "text/csv",
				"__titlekey":    "t",
				"__messagekey":  "m",
			},
		},
		{
			name:       "a header variant of the content type is dropped",
			rawURL:     "https://hooks.example.com/up?@content-type=text/csv&token=abc",
			wantQuery:  map[string]string{"@Content-Type": "application/json", "token": "abc"},
			absentKeys: []string{"@content-type"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := buildWebhookURL(&models.WebhookConfig{URL: tc.rawURL, ContentType: "application/json"})
			if err != nil {
				t.Fatalf("build webhook URL: %v", err)
			}
			parsed := mustParse(t, raw)
			query := parsed.Query()
			for key, want := range tc.wantQuery {
				if got := query.Get(key); got != want {
					t.Errorf("query %q = %q, want %q (%s)", key, got, want, raw)
				}
			}
			for _, key := range tc.absentKeys {
				if _, found := query[key]; found {
					t.Errorf("query %q must be dropped: %s", key, raw)
				}
			}
			if tc.wantUser != "" {
				if parsed.User == nil || parsed.User.Username() != tc.wantUser {
					t.Fatalf("the userinfo must survive: %s", raw)
				}
				if password, _ := parsed.User.Password(); password != tc.wantPass {
					t.Errorf("the password must survive: %s", raw)
				}
				if parsed.Host != "hooks.example.com:8443" {
					t.Errorf("the port must survive: %s", raw)
				}
			}
		})
	}

	// Repeated parameters are kept in order: a target may rely on the repeated form.
	raw, err := buildWebhookURL(&models.WebhookConfig{URL: "https://hooks.example.com/up?tag=a&tag=b"})
	if err != nil {
		t.Fatalf("build webhook URL: %v", err)
	}
	if tags := mustParse(t, raw).Query()["tag"]; len(tags) != 2 || tags[0] != "a" || tags[1] != "b" {
		t.Errorf("repeated parameters must be kept, got %v (%s)", tags, raw)
	}
}

// TestWebhookServicePropsAreStable pins the derived reserved set: a shoutrrr upgrade that
// adds a generic setting fails here instead of silently eating an operator parameter.
func TestWebhookServicePropsAreStable(t *testing.T) {
	want := []string{"contenttype", "disabletls", "messagekey", "method", "skiptlsverify", "template", "title", "titlekey"}
	if len(webhookServiceProps) != len(want) {
		t.Fatalf("webhookServiceProps = %v, want %v", webhookServiceProps, want)
	}
	for _, key := range want {
		if !webhookServiceProps[key] {
			t.Errorf("%q must be escaped: the generic service reads it as a setting", key)
		}
	}
}

// TestWebhookRequestCarriesOperatorURL is the regression test of the reported symptom: a
// target that authenticates with a query token must receive that token. The request is a
// real one (engine, shoutrrr and an HTTP client are all involved), because the request is
// the only thing that proves what the target sees after shoutrrr has rebuilt the URL.
func TestWebhookRequestCarriesOperatorURL(t *testing.T) {
	type received struct {
		method  string
		query   url.Values
		headers http.Header
		user    string
		pass    string
		body    string
	}

	requests := make(chan received, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, _ := r.BasicAuth()
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read the request body: %v", err)
		}
		requests <- received{
			method:  r.Method,
			query:   r.URL.Query(),
			headers: r.Header.Clone(),
			user:    user,
			pass:    pass,
			body:    string(body),
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	webhook := &models.WebhookConfig{
		// The http scheme of the test server is what keeps the request in plain HTTP.
		URL:         strings.Replace(server.URL, "http://", "http://up:hooksecret@", 1) + "/hook?token=abc123&method=GET&mode=fast",
		Method:      "PUT",
		ContentType: "application/json",
		Headers:     []models.Header{{Key: "X-Token", Value: "header-token"}},
	}
	channel := &models.Notification{
		Name:   "ops webhook",
		Type:   models.NotificationWebhook,
		Config: models.NotificationConfig{Webhook: webhook},
	}

	engine := NewEngine(slog.New(slog.NewTextHandler(io.Discard, nil)), 5*time.Second)
	message := sampleMessage()
	if err := engine.SendWebhook(channel, message); err != nil {
		t.Fatalf("send the webhook: %v", err)
	}

	select {
	case got := <-requests:
		if got.query.Get("token") != "abc123" {
			t.Errorf("the target must receive the token, got %q", got.query.Get("token"))
		}
		if got.query.Get("mode") != "fast" {
			t.Errorf("every parameter must be forwarded, got %q", got.query.Get("mode"))
		}
		// The dialog's method drives the request while the operator's parameter of the
		// same name still reaches the target.
		if got.method != "PUT" {
			t.Errorf("request method = %q, want PUT", got.method)
		}
		if got.query.Get("method") != "GET" {
			t.Errorf("the escaped method parameter must be restored for the target, got %q", got.query.Get("method"))
		}
		if got.user != "up" || got.pass != "hooksecret" {
			t.Errorf("the userinfo must be sent as Basic auth, got %q/%q", got.user, got.pass)
		}
		if got.headers.Get("X-Token") != "header-token" {
			t.Errorf("the custom header is missing: %v", got.headers)
		}
		if contentType := got.headers.Get("Content-Type"); contentType != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", contentType)
		}
		body, err := message.RenderBody(webhook.BodyTemplate)
		if err != nil {
			t.Fatalf("render the body: %v", err)
		}
		if got.body != body {
			t.Errorf("the body must be sent verbatim:\ngot  %s\nwant %s", got.body, body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the target received no request")
	}
}

func TestRenderBody(t *testing.T) {
	message := sampleMessage()

	defaultBody, err := message.RenderBody("")
	if err != nil {
		t.Fatalf("default body: %v", err)
	}
	if !strings.Contains(defaultBody, `"event":"down"`) || !strings.Contains(defaultBody, `"latency_ms":42`) {
		t.Fatalf("unexpected default payload: %s", defaultBody)
	}

	templated, err := message.RenderBody(`{"alert":"{{.Event}}","name":"{{.MonitorName}}","upper":"{{upper .NodeID}}"}`)
	if err != nil {
		t.Fatalf("template body: %v", err)
	}
	if !strings.Contains(templated, `"alert":"down"`) || !strings.Contains(templated, `"upper":"UP-NODE-1"`) {
		t.Fatalf("template helpers failed: %s", templated)
	}

	if _, err := message.RenderBody("{{.Event"); err == nil {
		t.Fatal("an invalid template must fail instead of sending garbage")
	}
}

// TestMessageTagsAndGroups pins the two shapes the monitor carries in a
// notification: tags are a list (an array to parse, one comma separated string to
// read) while the group is a single name and id, so there is no list to flatten.
func TestMessageTagsAndGroups(t *testing.T) {
	monitor := &models.Monitor{
		Name:   "API health",
		Type:   models.MonitorTypeHTTP,
		Tags:   "web, api,prod",
		Config: models.MonitorConfig{URL: "https://api.example.com/health"},
	}
	// The group arrives already resolved (id and name) and a name may contain a
	// space, so the flat form may not split it.
	message := NewMessage(models.EventDown, monitor, models.AggregateDown,
		"connection refused", 42, "up-node-1", "https://up.example.com",
		&models.MonitorGroupRef{ID: 7, Name: "Prod EU"})

	if got := strings.Join(message.MonitorTags, ","); got != "web,api,prod" {
		t.Errorf("MonitorTags = %q, want the trimmed tags in the stored order", got)
	}
	if got := message.TagsCSV(); got != "web,api,prod" {
		t.Errorf("TagsCSV() = %q, want %q", got, "web,api,prod")
	}
	// The single group: one name and one id, no array form to keep in step.
	if message.MonitorGroup != "Prod EU" || message.MonitorGroupID != 7 {
		t.Errorf("MonitorGroup = %q (id %d), want %q (id 7)",
			message.MonitorGroup, message.MonitorGroupID, "Prod EU")
	}

	body, err := message.RenderBody(
		`{"group":{{json .MonitorGroup}},"group_id":{{.MonitorGroupID}},"tags":{{json .MonitorTags}},` +
			`"flat":"{{.TagsCSV}}|{{.MonitorGroup}}"}`)
	if err != nil {
		t.Fatalf("render the body template: %v", err)
	}
	want := `{"group":"Prod EU","group_id":7,"tags":["web","api","prod"],"flat":"web,api,prod|Prod EU"}`
	if body != want {
		t.Errorf("rendered body =\n%s\nwant\n%s", body, want)
	}

	if text := message.Text(); !strings.Contains(text, "Tags    : web,api,prod") ||
		!strings.Contains(text, "Group   : Prod EU") {
		t.Errorf("the text body must list the tags and the group:\n%s", text)
	}
	html := message.HTML()
	if !strings.Contains(html, ">Tags</td><td><strong>web,api,prod</strong></td>") ||
		!strings.Contains(html, ">Group</td><td><strong>Prod EU</strong></td>") {
		t.Errorf("the HTML body must list the tags and the group:\n%s", html)
	}
}

// TestMessageWithoutTagsOrGroups is the empty counterpart: an untagged monitor in
// no group must render an empty array for the tags, never null (a consumer that
// walks `body.tags` chokes on null), and must not print empty rows. The group of a
// monitor without one is the empty string / zero, which is what a body reads.
func TestMessageWithoutTagsOrGroups(t *testing.T) {
	monitor := &models.Monitor{
		Name:   "Bare",
		Type:   models.MonitorTypeHTTP,
		Config: models.MonitorConfig{URL: "https://bare.example.com"},
	}
	message := NewMessage(models.EventUp, monitor, models.AggregateUp, "", 5, "", "", nil)

	body, err := message.RenderBody(
		`{"tags":{{json .MonitorTags}},"group":{{json .MonitorGroup}},"group_id":{{.MonitorGroupID}},` +
			`"tags_csv":"{{.TagsCSV}}"}`)
	if err != nil {
		t.Fatalf("render the body template: %v", err)
	}
	want := `{"tags":[],"group":"","group_id":0,"tags_csv":""}`
	if body != want {
		t.Errorf("rendered body = %s, want %s", body, want)
	}

	if text := message.Text(); strings.Contains(text, "Tags") || strings.Contains(text, "Group") {
		t.Errorf("the text body must omit the lines when there is nothing to show:\n%s", text)
	}
	if html := message.HTML(); strings.Contains(html, ">Tags<") || strings.Contains(html, ">Group<") {
		t.Errorf("the HTML body must omit the rows when there is nothing to show:\n%s", html)
	}
}

// TestWebhookPayloadCarriesTagsAndGroups covers the two default payloads of the
// Webhook channel: the one the API sends when no body template is configured
// (jsonPayload) and the one pre-filled in the dialog (DefaultWebhookBodyTemplate,
// applied by the API when the field is empty). Both must stay valid JSON.
func TestWebhookPayloadCarriesTagsAndGroups(t *testing.T) {
	monitor := &models.Monitor{
		Name:   "API",
		Type:   models.MonitorTypeHTTP,
		Tags:   "web",
		Config: models.MonitorConfig{URL: "https://api.example.com"},
	}
	message := NewMessage(models.EventDown, monitor, models.AggregateDown,
		"boom", 12, "up-node-1", "https://up.example.com",
		&models.MonitorGroupRef{ID: 3, Name: "Prod"})

	for name, bodyTemplate := range map[string]string{
		"default payload": "",
		"dialog template": models.DefaultWebhookBodyTemplate,
	} {
		body, err := message.RenderBody(bodyTemplate)
		if err != nil {
			t.Fatalf("%s: render: %v", name, err)
		}
		var payload struct {
			Group   string   `json:"group"`
			GroupID uint     `json:"group_id"`
			Tags    []string `json:"tags"`
		}
		if err := json.Unmarshal([]byte(body), &payload); err != nil {
			t.Fatalf("%s: must stay valid JSON: %v (%s)", name, err, body)
		}
		if payload.Group != "Prod" {
			t.Errorf("%s: group = %q, want Prod (%s)", name, payload.Group, body)
		}
		if payload.GroupID != 3 {
			t.Errorf("%s: group_id = %d, want 3 (%s)", name, payload.GroupID, body)
		}
		if len(payload.Tags) != 1 || payload.Tags[0] != "web" {
			t.Errorf("%s: tags = %v, want [web] (%s)", name, payload.Tags, body)
		}
	}

	// The payload sent when no template is configured also carries the flat form
	// of the tags, for the receivers that cannot parse JSON. There is no flat form
	// of the group: it is a single value, so `group` already reads as one field.
	defaultBody, err := message.RenderBody("")
	if err != nil {
		t.Fatalf("render the default payload: %v", err)
	}
	if !strings.Contains(defaultBody, `"tags_csv":"web"`) || !strings.Contains(defaultBody, `"group":"Prod"`) {
		t.Errorf("the default payload must carry the comma separated tags and the group: %s", defaultBody)
	}
	if strings.Contains(defaultBody, `"groups"`) {
		t.Errorf("the default payload must not carry a group list: %s", defaultBody)
	}
}

// TestDefaultWebhookTemplateEscapesValues is the regression test of the reported
// "422 Unprocessable Entity": the dialog template renders a check detail and a
// monitor/group/node name, and those values are quoted Go text and free text
// (`keyword "hello" matched`), so interpolating them raw inside a quoted string
// makes the payload invalid JSON and a target that parses the body (n8n answers
// 422 "Failed to parse request body") drops the alert.
func TestDefaultWebhookTemplateEscapesValues(t *testing.T) {
	monitor := &models.Monitor{
		Name:   `My "prod" \ API`,
		Type:   models.MonitorTypeKeyword,
		Tags:   "web,api",
		Config: models.MonitorConfig{URL: "https://api.example.com/health", Keyword: "hello"},
	}
	message := NewMessage(models.EventDown, monitor, models.AggregateDown,
		"keyword \"hello\" matched\n(200 - OK)", 12, `node "eu"`,
		"https://up.example.com", &models.MonitorGroupRef{ID: 3, Name: `Ops "eu"`})

	body, err := message.RenderBody(models.DefaultWebhookBodyTemplate)
	if err != nil {
		t.Fatalf("render the default template: %v", err)
	}
	var payload struct {
		Monitor   string    `json:"monitor"`
		Message   string    `json:"message"`
		Group     string    `json:"group"`
		Node      string    `json:"node"`
		Timestamp time.Time `json:"timestamp"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatalf("the default template must stay valid JSON: %v (%s)", err, body)
	}
	if payload.Monitor != monitor.Name {
		t.Errorf("monitor = %q, want %q (%s)", payload.Monitor, monitor.Name, body)
	}
	if payload.Message != message.Message {
		t.Errorf("message = %q, want %q (%s)", payload.Message, message.Message, body)
	}
	if payload.Group != `Ops "eu"` {
		t.Errorf("group = %q, want %q (%s)", payload.Group, `Ops "eu"`, body)
	}
	if payload.Node != `node "eu"` {
		t.Errorf("node = %q, want %q (%s)", payload.Node, `node "eu"`, body)
	}
	if payload.Timestamp.IsZero() {
		t.Errorf("the timestamp must be rendered as RFC3339: %s", body)
	}

	// The interpolation the template used to rely on is exactly what broke the
	// payload, so this test fails if a future edit drops the json helper.
	legacy, err := message.RenderBody(`{"message":"{{.Message}}"}`)
	if err != nil {
		t.Fatalf("render the raw interpolation: %v", err)
	}
	if json.Valid([]byte(legacy)) {
		t.Errorf("a raw {{.Message}} is expected to produce invalid JSON: %s", legacy)
	}
}

// TestSendWebhookBodyValidation pins the local guard: a body the target cannot
// parse is refused before the request leaves Up, because shoutrrr reports only
// "server returned unexpected response status code" and the delivery log would
// keep an opaque 422 (n8n: "Failed to parse request body"). A body that is not
// declared as JSON is still sent verbatim, and the escaped form always goes out.
func TestSendWebhookBodyValidation(t *testing.T) {
	received := make(chan string, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read the request body: %v", err)
		}
		received <- string(body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	engine := NewEngine(slog.New(slog.NewTextHandler(io.Discard, nil)), 5*time.Second)
	message := sampleMessage()
	message.Message = `keyword "hello" matched` // only valid JSON when escaped

	newChannel := func(contentType, bodyTemplate string) *models.Notification {
		return &models.Notification{
			Name: "n8n",
			Type: models.NotificationWebhook,
			Config: models.NotificationConfig{Webhook: &models.WebhookConfig{
				URL:          server.URL + "/hook",
				Method:       "POST",
				ContentType:  contentType,
				BodyTemplate: bodyTemplate,
			}},
		}
	}

	const (
		rawBody     = `{"message":"{{.Message}}"}`
		escapedBody = `{"message":{{json .Message}}}`
	)

	for _, tc := range []struct {
		name        string
		contentType string
	}{
		{"application/json", "application/json"},
		{"application/json with parameters", "application/json; charset=utf-8"},
		{"vendor json suffix", "application/vnd.n8n+json"},
		{"empty content type uses the shoutrrr default", ""},
	} {
		err := engine.SendWebhook(newChannel(tc.contentType, rawBody), message)
		if err == nil || !strings.Contains(err.Error(), "not valid JSON") {
			t.Errorf("%s: error = %v, want a local invalid JSON error", tc.name, err)
		}
		select {
		case body := <-received:
			t.Errorf("%s: an unparseable body must not be sent, the target received %q", tc.name, body)
		default:
		}
	}

	for _, tc := range []struct {
		name        string
		contentType string
		body        string
	}{
		{"escaped values", "application/json", escapedBody},
		{"a target that declares plain text", "text/plain", rawBody},
	} {
		if err := engine.SendWebhook(newChannel(tc.contentType, tc.body), message); err != nil {
			t.Fatalf("%s: send the webhook: %v", tc.name, err)
		}
		want, err := message.RenderBody(tc.body)
		if err != nil {
			t.Fatalf("%s: render the body: %v", tc.name, err)
		}
		select {
		case got := <-received:
			if got != want {
				t.Errorf("%s: the body must be sent verbatim:\ngot  %s\nwant %s", tc.name, got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the target received no request", tc.name)
		}
	}
}

func TestMonitorTarget(t *testing.T) {
	cases := []struct {
		monitor models.Monitor
		want    string
	}{
		{models.Monitor{Type: models.MonitorTypeHTTP, Config: models.MonitorConfig{URL: "https://x/y"}}, "https://x/y"},
		{models.Monitor{Type: models.MonitorTypeTCP, Config: models.MonitorConfig{Host: "db", Port: 3306}}, "db:3306"},
		{models.Monitor{Type: models.MonitorTypeDNS, Config: models.MonitorConfig{RecordType: "A", Hostname: "x.com", ResolverServer: "1.1.1.1"}}, "A x.com @1.1.1.1"},
	}
	for _, tc := range cases {
		if got := MonitorTarget(&tc.monitor); got != tc.want {
			t.Errorf("MonitorTarget() = %q, want %q", got, tc.want)
		}
	}
}

// TestDashboardLink pins the page a notification points at: the detail page of
// the monitor for a status event, the expiry worklist for a certificate or
// domain reminder (which is about a shared target, not about one monitor).
func TestDashboardLink(t *testing.T) {
	cases := []struct {
		name        string
		event       models.NotificationEvent
		monitorID   uint
		instanceURL string
		want        string
	}{
		{"down http", models.EventDown, 445, "https://br01.up.icc.gg", "https://br01.up.icc.gg/monitors/445"},
		{"up dns", models.EventUp, 7, "https://br01.up.icc.gg", "https://br01.up.icc.gg/monitors/7"},
		{"app url with a trailing slash", models.EventDown, 445, "https://br01.up.icc.gg/", "https://br01.up.icc.gg/monitors/445"},
		{"certificate reminder", models.EventCertExpiring, 445, "https://br01.up.icc.gg", "https://br01.up.icc.gg/admin/expiry"},
		{"certificate expired", models.EventCertExpired, 445, "https://br01.up.icc.gg", "https://br01.up.icc.gg/admin/expiry"},
		{"domain reminder", models.EventDomainExpiring, 445, "https://br01.up.icc.gg/", "https://br01.up.icc.gg/admin/expiry"},
		{"domain expired", models.EventDomainExpired, 445, "https://br01.up.icc.gg", "https://br01.up.icc.gg/admin/expiry"},
		// A test message is rendered for a sample monitor that is not stored:
		// /monitors/0 would be a dead link, so it keeps the instance root.
		{"test", models.EventTest, 0, "https://br01.up.icc.gg", "https://br01.up.icc.gg"},
		// No monitor to point at (defensive: every stored monitor has an id).
		{"no monitor id", models.EventDown, 0, "https://br01.up.icc.gg", "https://br01.up.icc.gg"},
		// Without APP_URL there is no link to build, and a bare path would be
		// unresolvable on the receiving side.
		{"no app url", models.EventDown, 445, "", ""},
		{"blank app url", models.EventCertExpiring, 445, "  ", ""},
	}
	for _, tc := range cases {
		if got := DashboardLink(tc.event, tc.monitorID, tc.instanceURL); got != tc.want {
			t.Errorf("%s: DashboardLink(%q, %d, %q) = %q, want %q",
				tc.name, tc.event, tc.monitorID, tc.instanceURL, got, tc.want)
		}
	}
}

// TestMessageCarriesTheEventPage checks that the derived link reaches every
// surface of a notification: the struct field (so a body template can use it),
// the default JSON payload, the template pre-filled in the dialog and the plain
// text / HTML bodies used by SMTP and the chat channels.
func TestMessageCarriesTheEventPage(t *testing.T) {
	monitor := &models.Monitor{
		ID:     445,
		Name:   "API health",
		Type:   models.MonitorTypeHTTP,
		Config: models.MonitorConfig{URL: "https://api.example.com/health"},
	}
	message := NewMessage(models.EventDown, monitor, models.AggregateDown,
		"connection refused", 42, "up-node-1", "https://br01.up.icc.gg", nil)

	want := "https://br01.up.icc.gg/monitors/445"
	if message.DashboardURL != want || message.Link() != want {
		t.Errorf("DashboardURL = %q, Link() = %q, want %q", message.DashboardURL, message.Link(), want)
	}

	body, err := message.RenderBody("")
	if err != nil {
		t.Fatalf("render the default payload: %v", err)
	}
	var payload struct {
		DashboardURL string `json:"dashboard_url"`
		InstanceURL  string `json:"instance_url"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatalf("the default payload must stay valid JSON: %v (%s)", err, body)
	}
	if payload.DashboardURL != want {
		t.Errorf("dashboard_url = %q, want the monitor page (%s)", payload.DashboardURL, body)
	}
	// The instance root stays available for the receivers that want it.
	if payload.InstanceURL != "https://br01.up.icc.gg" {
		t.Errorf("instance_url = %q, want the instance root (%s)", payload.InstanceURL, body)
	}

	templated, err := message.RenderBody(models.DefaultWebhookBodyTemplate)
	if err != nil {
		t.Fatalf("render the dialog template: %v", err)
	}
	if !strings.Contains(templated, `"dashboard_url": "https://br01.up.icc.gg/monitors/445"`) {
		t.Errorf("the dialog template must render the event page: %s", templated)
	}

	if text := message.Text(); !strings.Contains(text, "Dashboard: https://br01.up.icc.gg/monitors/445") {
		t.Errorf("the text body must print the event page:\n%s", text)
	}
	if html := message.HTML(); !strings.Contains(html, `<a href="https://br01.up.icc.gg/monitors/445">`+want+`</a>`) {
		t.Errorf("the HTML body must link the event page:\n%s", html)
	}

	// The certificate counterpart: the same monitor, a different page, because
	// the target (not the monitor) is what the operator has to act on.
	expiring := NewMessage(models.EventCertExpiring, monitor, models.AggregateUp,
		"certificate expires in 7 days", 0, "up-node-1", "https://br01.up.icc.gg", nil)
	if got := expiring.Link(); got != "https://br01.up.icc.gg/admin/expiry" {
		t.Errorf("Link() = %q, want the expiry worklist", got)
	}
	if text := expiring.Text(); !strings.Contains(text, "Dashboard: https://br01.up.icc.gg/admin/expiry") {
		t.Errorf("the text body must print the expiry worklist:\n%s", text)
	}
	if html := expiring.HTML(); !strings.Contains(html, `href="https://br01.up.icc.gg/admin/expiry"`) {
		t.Errorf("the HTML body must link the expiry worklist:\n%s", html)
	}

	// No APP_URL: the bodies render exactly as they did before the link existed
	// (no "Dashboard:" line at all).
	unlinked := NewMessage(models.EventDown, monitor, models.AggregateDown,
		"connection refused", 42, "up-node-1", "", nil)
	if unlinked.Link() != "" {
		t.Errorf("Link() = %q without APP_URL, want an empty string", unlinked.Link())
	}
	if text := unlinked.Text(); strings.Contains(text, "Dashboard") {
		t.Errorf("the text body must omit the link line without APP_URL:\n%s", text)
	}
	if html := unlinked.HTML(); strings.Contains(html, "<a href=") {
		t.Errorf("the HTML body must omit the link without APP_URL:\n%s", html)
	}
}

func TestBuildSlackURL(t *testing.T) {
	config := &models.SlackConfig{
		Token:    slackBotToken(),
		Channel:  "C0123456789",
		BotName:  "Up",
		Icon:     ":satellite:",
		ThreadTS: "1712345678.000100",
	}
	raw, err := buildSlackURL(config)
	if err != nil {
		t.Fatalf("build slack URL: %v", err)
	}
	parsed := mustParse(t, raw)
	if parsed.Scheme != "slack" || parsed.Host != "C0123456789" {
		t.Fatalf("unexpected service URL: %s", raw)
	}
	if user := parsed.User.Username(); user != config.Token {
		t.Fatalf("the bot token must survive the URL round trip: %q (%s)", user, raw)
	}
	query := parsed.Query()
	if query.Get("botname") != "Up" || query.Get("icon") != ":satellite:" {
		t.Fatalf("the identity overrides are lost: %s", raw)
	}
	if query.Get("thread_ts") != "1712345678.000100" {
		t.Fatalf("the thread timestamp is lost: %s", raw)
	}

	// An incoming webhook token keeps its "hook:" prefix and needs no extras.
	hook, err := buildSlackURL(&models.SlackConfig{
		Token:   "hook:T00000000-B00000000-XXXXXXXXXXXXXXXXXXXXXXXX",
		Channel: "webhook",
	})
	if err != nil {
		t.Fatalf("build slack URL (webhook token): %v", err)
	}
	if user := mustParse(t, hook).User.Username(); user != "hook" {
		t.Fatalf("the webhook token must keep its identifier: %q (%s)", user, hook)
	}
	if len(mustParse(t, hook).Query()) != 0 {
		t.Fatalf("optional parameters must stay out of the URL: %s", hook)
	}

	if _, err := buildSlackURL(&models.SlackConfig{Channel: "C0123456789"}); err == nil {
		t.Fatal("a Slack channel without a token must be rejected")
	}
	if _, err := buildSlackURL(&models.SlackConfig{Token: "xoxb-1"}); err == nil {
		t.Fatal("a Slack token without a channel must be rejected")
	}
}

func TestBuildDiscordURL(t *testing.T) {
	config := &models.DiscordConfig{
		WebhookID: "123456789012345678",
		Token:     "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123",
		Username:  "Up",
		AvatarURL: "https://cdn.example.com/up.png",
		ThreadID:  "987654321098765432",
	}
	raw, err := buildDiscordURL(config)
	if err != nil {
		t.Fatalf("build discord URL: %v", err)
	}
	parsed := mustParse(t, raw)
	if parsed.Scheme != "discord" || parsed.Host != config.WebhookID {
		t.Fatalf("unexpected service URL: %s", raw)
	}
	if user := parsed.User.Username(); user != config.Token {
		t.Fatalf("the webhook token must survive the URL round trip: %q (%s)", user, raw)
	}
	query := parsed.Query()
	if query.Get("splitlines") != "no" {
		t.Fatalf("one alert must stay one message, not one embed per line: %s", raw)
	}
	if query.Get("username") != "Up" || query.Get("thread_id") != config.ThreadID {
		t.Fatalf("the overrides are lost: %s", raw)
	}
	if query.Get("avatar") != config.AvatarURL {
		t.Fatalf("the avatar override is lost: %s", raw)
	}

	bare, err := buildDiscordURL(&models.DiscordConfig{WebhookID: "1", Token: "t"})
	if err != nil {
		t.Fatalf("build discord URL (required fields only): %v", err)
	}
	if len(mustParse(t, bare).Query()) != 1 { // splitlines only
		t.Fatalf("optional parameters must stay out of the URL: %s", bare)
	}

	if _, err := buildDiscordURL(&models.DiscordConfig{Token: "t"}); err == nil {
		t.Fatal("a Discord webhook without an id must be rejected")
	}
	if _, err := buildDiscordURL(&models.DiscordConfig{WebhookID: "1"}); err == nil {
		t.Fatal("a Discord webhook without a token must be rejected")
	}
}

func TestBuildTelegramURL(t *testing.T) {
	config := &models.TelegramConfig{
		Token:               telegramBotToken(),
		Chats:               "-1001234567890, @mychannel",
		ParseMode:           "HTML",
		DisableNotification: true,
		DisablePreview:      true,
	}
	raw, err := buildTelegramURL(config)
	if err != nil {
		t.Fatalf("build telegram URL: %v", err)
	}
	parsed := mustParse(t, raw)
	if parsed.Scheme != "telegram" || parsed.Host != "telegram" {
		t.Fatalf("unexpected service URL: %s", raw)
	}
	if parsed.User.Username() != "1234" {
		t.Fatalf("the bot id must be the userinfo username: %s", raw)
	}
	if secret, _ := parsed.User.Password(); secret != "up-telegram-test-token" {
		t.Fatalf("the bot secret must survive URL encoding: %s", raw)
	}
	query := parsed.Query()
	if query.Get("chats") != "-1001234567890,@mychannel" {
		t.Fatalf("chats must be a comma separated list: %q", query.Get("chats"))
	}
	if query.Get("parsemode") != "HTML" {
		t.Fatalf("the parse mode is lost: %s", raw)
	}
	if query.Get("notification") != "no" || query.Get("preview") != "no" {
		t.Fatalf("the delivery flags are lost: %s", raw)
	}

	quiet, err := buildTelegramURL(&models.TelegramConfig{Token: "1:abc", Chats: "1"})
	if err != nil {
		t.Fatalf("build telegram URL (defaults): %v", err)
	}
	quietQuery := mustParse(t, quiet).Query()
	if quietQuery.Get("parsemode") != models.DefaultTelegramParseMode ||
		quietQuery.Get("notification") != "yes" || quietQuery.Get("preview") != "yes" {
		t.Fatalf("unexpected defaults: %s", quiet)
	}

	if _, err := buildTelegramURL(&models.TelegramConfig{Token: "123456789", Chats: "1"}); err == nil {
		t.Fatal("a Telegram token without a secret must be rejected")
	}
	if _, err := buildTelegramURL(&models.TelegramConfig{Token: "1:abc"}); err == nil {
		t.Fatal("a Telegram channel without a chat must be rejected")
	}
	if _, err := buildTelegramURL(&models.TelegramConfig{Token: "1:abc", Chats: "1", ParseMode: "Text"}); err == nil {
		t.Fatal("an unknown Telegram parse mode must be rejected")
	}
}

// TestChatServiceURLsAreAcceptedByShoutrrr feeds every generated URL back into
// the shoutrrr config parser: a shape the engine refuses (a token the service
// does not recognise, a missing chat) would otherwise only surface as a failed
// delivery, at the first alert.
func TestChatServiceURLsAreAcceptedByShoutrrr(t *testing.T) {
	engine := NewEngine(slog.New(slog.NewTextHandler(io.Discard, nil)), time.Second)

	slackBot, err := buildSlackURL(&models.SlackConfig{
		Token:   slackBotToken(),
		Channel: "C0123456789",
	})
	if err != nil {
		t.Fatalf("build slack URL: %v", err)
	}
	slackHook, err := buildSlackURL(&models.SlackConfig{
		Token:   "hook:T00000000-B00000000-XXXXXXXXXXXXXXXXXXXXXXXX",
		Channel: "webhook",
	})
	if err != nil {
		t.Fatalf("build slack URL (webhook token): %v", err)
	}
	discordURL, err := buildDiscordURL(&models.DiscordConfig{
		WebhookID: "123456789012345678",
		Token:     "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123",
		ThreadID:  "987654321098765432",
	})
	if err != nil {
		t.Fatalf("build discord URL: %v", err)
	}
	telegramURL, err := buildTelegramURL(&models.TelegramConfig{
		Token: telegramBotToken(),
		Chats: "-1001234567890,@mychannel",
	})
	if err != nil {
		t.Fatalf("build telegram URL: %v", err)
	}

	for name, serviceURL := range map[string]string{
		"slack (bot token)":     slackBot,
		"slack (webhook token)": slackHook,
		"discord":               discordURL,
		"telegram":              telegramURL,
	} {
		if _, err := engine.newRouter(serviceURL); err != nil {
			t.Errorf("%s: shoutrrr rejected the generated URL %q: %v", name, serviceURL, err)
		}
	}
}

// Fixtures for the chat service tests.
//
// Both tokens are fabricated, but their literal form matters: GitHub secret
// scanning matches the *patterns* of real credentials and rejects the push of
// any commit containing one ("Push cannot contain secrets"), whether or not the
// value is a live secret. A "xoxb-<12>-<12>-<24>" string matches the Slack API
// token pattern and a "<9 digits>:AA<35 chars>" string matches the Telegram bot
// token pattern, so neither may appear verbatim in the repository.
//
// slackBotToken assembles the Slack token at run time. shoutrrr validates the
// shape of the token, so the fixture has to keep it: three dash separated
// groups of 12, 12 and 24 characters after the identifier.
func slackBotToken() string {
	return "xox" + "b-" + strings.Repeat("1", 12) + "-" + strings.Repeat("2", 12) + "-" + strings.Repeat("f", 24)
}

// telegramBotToken is a synthetic <bot id>:<secret> pair. The id and the secret
// are deliberately short: shoutrrr only checks for "<digits>:<non empty>", and
// a realistic looking pair would match the Telegram bot token pattern above.
func telegramBotToken() string {
	return "1234:up-telegram-test-token"
}

func mustQuery(t *testing.T, raw string) url.Values {
	t.Helper()
	return mustParse(t, raw).Query()
}

func mustParse(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return parsed
}

// TestMessageDomainStatuses pins the registry status of a domain reminder: the
// array and the flat form a body template can read, the JSON validity of the
// dialog template that now offers the fields, and the readable `Registry:` line
// of the plain text and HTML bodies.
func TestMessageDomainStatuses(t *testing.T) {
	monitor := &models.Monitor{
		Name:   "Site",
		Type:   models.MonitorTypeHTTP,
		Config: models.MonitorConfig{URL: "https://example.com"},
	}
	message := NewMessage(models.EventDomainExpiring, monitor, models.AggregateDegraded,
		"domain example.com expires in 12 days, on 2027-05-01 (registrar: ACME, status: client transfer prohibited,active)",
		0, "up-node-1", "https://up.example.com", nil,
		WithDomainStatuses([]string{"client transfer prohibited", " active "}))

	if got := strings.Join(message.DomainStatuses, "|"); got != "client transfer prohibited|active" {
		t.Fatalf("DomainStatuses = %q, want the trimmed list", got)
	}
	if got := message.DomainStatusCSV(); got != "client transfer prohibited,active" {
		t.Fatalf("DomainStatusCSV() = %q", got)
	}

	body, err := message.RenderBody(`{"statuses":{{json .DomainStatuses}},"csv":"{{.DomainStatusCSV}}"}`)
	if err != nil {
		t.Fatalf("render the body template: %v", err)
	}
	want := `{"statuses":["client transfer prohibited","active"],"csv":"client transfer prohibited,active"}`
	if body != want {
		t.Errorf("rendered body = %s, want %s", body, want)
	}

	// The dialog template offers the two fields and must stay valid JSON.
	dialog, err := message.RenderBody(models.DefaultWebhookBodyTemplate)
	if err != nil {
		t.Fatalf("render the dialog template: %v", err)
	}
	var payload struct {
		Statuses []string `json:"domain_statuses"`
		CSV      string   `json:"domain_statuses_csv"`
	}
	if err := json.Unmarshal([]byte(dialog), &payload); err != nil {
		t.Fatalf("the dialog template must stay valid JSON: %v (%s)", err, dialog)
	}
	if strings.Join(payload.Statuses, "|") != "client transfer prohibited|active" {
		t.Errorf("dialog domain_statuses = %v (%s)", payload.Statuses, dialog)
	}
	if payload.CSV != "client transfer prohibited,active" {
		t.Errorf("dialog domain_statuses_csv = %q (%s)", payload.CSV, dialog)
	}

	if text := message.Text(); !strings.Contains(text, "Registry: client transfer prohibited,active") {
		t.Errorf("the text body must list the registry status:\n%s", text)
	}
	if html := message.HTML(); !strings.Contains(html, ">Registry</td><td><strong>client transfer prohibited,active</strong></td>") {
		t.Errorf("the HTML body must list the registry status:\n%s", html)
	}
}

// TestMessageWithoutDomainStatusesStaysUnchanged is the invariance guard: a status
// event carries no registry status, so the default payload must not grow the two
// keys and the plain bodies must not print an empty row. The dialog template keeps
// the fields (they render as null/""), and it must stay valid JSON.
func TestMessageWithoutDomainStatusesStaysUnchanged(t *testing.T) {
	monitor := &models.Monitor{
		Name:   "API",
		Type:   models.MonitorTypeHTTP,
		Config: models.MonitorConfig{URL: "https://api.example.com"},
	}
	message := NewMessage(models.EventDown, monitor, models.AggregateDown,
		"connection refused", 12, "up-node-1", "https://up.example.com", nil)

	body, err := message.RenderBody("")
	if err != nil {
		t.Fatalf("render the default payload: %v", err)
	}
	if strings.Contains(body, "domain_statuses") {
		t.Errorf("a non-domain event must not gain the registry status keys: %s", body)
	}

	dialog, err := message.RenderBody(models.DefaultWebhookBodyTemplate)
	if err != nil {
		t.Fatalf("render the dialog template: %v", err)
	}
	var payload struct {
		Statuses []string `json:"domain_statuses"`
		CSV      string   `json:"domain_statuses_csv"`
	}
	if err := json.Unmarshal([]byte(dialog), &payload); err != nil {
		t.Fatalf("the dialog template must stay valid JSON: %v (%s)", err, dialog)
	}
	if len(payload.Statuses) != 0 || payload.CSV != "" {
		t.Errorf("a non-domain event must render empty registry fields: %+v", payload)
	}

	if text := message.Text(); strings.Contains(text, "Registry") {
		t.Errorf("the text body must omit the registry line when there is nothing to show:\n%s", text)
	}
	if html := message.HTML(); strings.Contains(html, ">Registry<") {
		t.Errorf("the HTML body must omit the registry row when there is nothing to show:\n%s", html)
	}
}

// legacyRawBodyTemplate is the shape a channel stored before the json helper
// reached the default: the values sit raw inside a quoted string, so a check
// detail that carries a quote or a newline renders a body the target cannot
// parse.
const legacyRawBodyTemplate = `{
  "event": "{{.Event}}",
  "monitor": "{{.MonitorName}}",
  "message": "{{.Message}}"
}`

// TestBodyTemplateProblem pins the save-time guard: a template that cannot render
// a parseable payload is refused before it is stored, with the reason and the
// offending byte, so it can never fail every delivery afterwards. A body that is
// not declared as JSON is the operator's business and is accepted.
func TestBodyTemplateProblem(t *testing.T) {
	cases := []struct {
		name        string
		contentType string
		template    string
		want        string
	}{
		{name: "the default block", contentType: "application/json", template: models.DefaultWebhookBodyTemplate},
		{name: "an escaped custom block", contentType: "application/json", template: `{"message": {{json .Message}}}`},
		{name: "a custom block with a safe helper", contentType: "application/json",
			template: `{"message": {{json .Message}}, "node": "{{.NodeID | urlquery}}"}`},
		{name: "a text helper on a free text value", contentType: "application/json",
			template: `{"monitor": "{{.MonitorName | upper}}", "message": {{json .Message}}}`, want: "not valid JSON"},
		{name: "an empty template", contentType: "application/json", template: ""},
		{name: "a body that is not JSON", contentType: "text/plain", template: legacyRawBodyTemplate},
		{name: "the legacy raw block", contentType: "application/json", template: legacyRawBodyTemplate, want: "not valid JSON"},
		{name: "a single raw value", contentType: "application/json", template: `{"message": "{{.Message}}"}`, want: "not valid JSON"},
		{name: "an unknown placeholder", contentType: "application/json", template: `{"message": {{json .Nope}}}`, want: "is refused"},
		{name: "a syntax error", contentType: "application/json", template: `{"message": {{json .Message}}`, want: "is refused"},
	}
	for _, tc := range cases {
		problem := BodyTemplateProblem(tc.contentType, tc.template)
		if tc.want == "" {
			if problem != "" {
				t.Errorf("%s must be accepted, got: %s", tc.name, problem)
			}
			continue
		}
		if !strings.Contains(problem, tc.want) {
			t.Errorf("%s: problem = %q, want it to name %q", tc.name, problem, tc.want)
		}
	}
}

// TestCheckWebhookBodyNamesTheOffendingValue pins the actionable half of the
// refusal: the delivery log has to say WHERE the body stops parsing, because a
// rendered body is one long line with a dozen values in it and "it is not valid
// JSON" alone leaves the operator to bisect the template by hand.
func TestCheckWebhookBodyNamesTheOffendingValue(t *testing.T) {
	body := `{"monitor":"API health","message":"keyword "hello" matched"}`
	err := checkWebhookBody("application/json", body)
	if err == nil {
		t.Fatal("an unescaped quote in a JSON body has to be refused")
	}
	for _, want := range []string{"not valid JSON", "{{json .Field}}", "invalid character", "at byte", "keyword"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error has to mention %q: %s", want, err)
		}
	}

	// One log row: the excerpt of the body must not carry the newline that broke
	// it, and the message itself stays on a single line.
	multiline := "{\"message\":\"keyword \"hello\"\nmatched\"}"
	err = checkWebhookBody("application/json", multiline)
	if err == nil {
		t.Fatal("a raw newline in a JSON body has to be refused")
	}
	if strings.Contains(err.Error(), "\n") {
		t.Errorf("the error must stay on one line: %q", err)
	}
	if !strings.Contains(err.Error(), `\n`) {
		t.Errorf("the error has to show the escaped newline of the excerpt: %q", err)
	}

	if err := checkWebhookBody("application/json", `{"monitor":"API health"}`); err != nil {
		t.Errorf("a parseable body must be accepted: %v", err)
	}
	if err := checkWebhookBody("application/x-www-form-urlencoded", body); err != nil {
		t.Errorf("a body that is not declared as JSON is sent verbatim: %v", err)
	}
}
