package integration

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAcmeshNotificationPlugins(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("these fixtures use POSIX shell executables")
	}
	type delivery struct {
		name, host, method, path string
		config                   map[string]string
		headers                  map[string]string
		form                     url.Values
		json                     map[string]any
		text, reply, rejection   string
	}
	subject, message := notificationSubject, notificationMessage
	from, to := "certimate@example.test", "admin@example.test"
	cases := []delivery{
		{name: "bark", path: "/bark/push",
			config: map[string]string{"serverUrl": "{fixture}/bark", "deviceKey": "fixture-key"},
			json:   map[string]any{"device_key": "fixture-key", "title": subject, "body": message, "group": "Certimate"},
			reply:  `{"code":200}`, rejection: `{"code":400}`},
		{name: "cqhttp", path: "/qq/send_private_msg",
			config:  map[string]string{"serverUrl": "{fixture}/qq", "token": "fixture-key", "userId": "123456"},
			headers: map[string]string{"Authorization": "Bearer fixture-key"},
			json:    map[string]any{"user_id": float64(123456), "message": subject + "\n" + message, "auto_escape": true},
			reply:   `{"status":"ok","retcode":0}`, rejection: `{"status":"failed","retcode":100}`},
		{name: "healthchecks", path: "/ping/private-id/log",
			config: map[string]string{"pingUrl": "{fixture}/ping/private-id"},
			text:   subject + "\n\n" + message, reply: "OK"},
		{name: "teams", path: "/teams",
			config: map[string]string{"webhookUrl": "{fixture}/teams?sig=fixture"},
			form:   url.Values{"sig": {"fixture"}},
			json: map[string]any{"type": "message", "attachments": []any{map[string]any{
				"contentType": "application/vnd.microsoft.card.adaptive", "contentUrl": nil,
				"content": map[string]any{
					"$schema": "http://adaptivecards.io/schemas/adaptive-card.json",
					"type":    "AdaptiveCard", "version": "1.2",
					"body": []any{
						map[string]any{"type": "TextBlock", "text": subject, "size": "Large", "weight": "Bolder", "wrap": true},
						map[string]any{"type": "TextBlock", "text": message, "wrap": true},
					},
				},
			}}}},
		{name: "waha", path: "/waha/api/sendText",
			config:  map[string]string{"serverUrl": "{fixture}/waha", "apiKey": "fixture-key", "chatId": "123456@c.us"},
			headers: map[string]string{"X-Api-Key": "fixture-key"},
			json:    map[string]any{"session": "default", "chatId": "123456@c.us", "text": "*" + subject + "*\n" + message},
			reply:   `{"id":"fixture-id"}`, rejection: `{"error":"failed"}`},
		{name: "awsses", host: "email.us-east-1.amazonaws.com", path: "/v2/email/outbound-emails",
			config: map[string]string{"region": "us-east-1", "from": from, "to": to, "accessKeyId": "fixture-key", "secretAccessKey": "fixture-secret"},
			json: map[string]any{
				"FromEmailAddress": "<" + from + ">", "Destination": map[string]any{"ToAddresses": []any{to}},
				"Content": map[string]any{"Simple": map[string]any{
					"Subject": map[string]any{"Charset": "UTF-8", "Data": subject},
					"Body":    map[string]any{"Text": map[string]any{"Charset": "UTF-8", "Data": message}},
				}},
			}, reply: `{"MessageId":"fixture-id"}`},
		{name: "callmebotwhatsapp", host: "api.callmebot.com", method: http.MethodGet, path: "/whatsapp.php",
			config: map[string]string{"phone": "+4412345678", "apiKey": "fixture-key"},
			form:   url.Values{"phone": {"+4412345678"}, "apikey": {"fixture-key"}, "text": {"*" + subject + "*\n" + message}},
			reply:  "<p><b>Message queued.</b></p>", rejection: "<p>Invalid key</p>"},
		{name: "ifttt", host: "maker.ifttt.com", path: "/trigger/acme/with/key/fixture-key",
			config: map[string]string{"event": "acme", "apiKey": "fixture-key"},
			json:   map[string]any{"value1": subject, "value2": message},
			reply:  "Congratulations! You've fired the acme event", rejection: "Unknown event"},
		{name: "mailgun", host: "api.eu.mailgun.net", path: "/v3/example.test/messages",
			config:  map[string]string{"apiKey": "fixture-key", "region": "eu", "domain": "example.test", "from": from, "to": to},
			headers: map[string]string{"Authorization": "Basic YXBpOmZpeHR1cmUta2V5"},
			form:    url.Values{"from": {from}, "to": {to}, "subject": {subject}, "text": {message}},
			reply:   `{"id":"fixture-id","message":"Queued. Thank you."}`},
		{name: "opsgenie", host: "api.eu.opsgenie.com", path: "/v2/alerts",
			config:  map[string]string{"apiKey": "fixture-key", "region": "eu"},
			headers: map[string]string{"Authorization": "GenieKey fixture-key"},
			json:    map[string]any{"message": subject, "description": message, "priority": "P5", "source": "Certimate"},
			reply:   `{"result":"Request will be processed","requestId":"fixture-id"}`},
		{name: "postmark", host: "api.postmarkapp.com", path: "/email",
			config:  map[string]string{"token": "fixture-key", "from": from, "to": to},
			headers: map[string]string{"X-Postmark-Server-Token": "fixture-key"},
			json:    map[string]any{"To": to, "From": from, "Subject": subject, "TextBody": message},
			reply:   `{"ErrorCode":0}`, rejection: `{"ErrorCode":300}`},
		{name: "pushbullet", host: "api.pushbullet.com", path: "/v2/pushes",
			config:  map[string]string{"token": "fixture-key", "device": "fixture-device"},
			headers: map[string]string{"Access-Token": "fixture-key"},
			json:    map[string]any{"type": "note", "title": subject, "body": message, "device_iden": "fixture-device"},
			reply:   `{"iden":"fixture-id"}`, rejection: `{"error":"failed"}`},
		{name: "pushover", host: "api.pushover.net", path: "/1/messages.json",
			config: map[string]string{"token": "fixture-key", "userKey": "fixture-user"},
			json:   map[string]any{"token": "fixture-key", "user": "fixture-user", "title": subject, "message": message, "priority": float64(0)},
			reply:  `{"status":1}`, rejection: `{"status":0}`},
		{name: "sendgrid", host: "api.sendgrid.com", path: "/v3/mail/send",
			config:  map[string]string{"apiKey": "fixture-key", "from": from, "to": to},
			headers: map[string]string{"Authorization": "Bearer fixture-key"},
			json: map[string]any{
				"from": map[string]any{"email": from}, "subject": subject,
				"personalizations": []any{map[string]any{"to": []any{map[string]any{"email": to}}}},
				"content":          []any{map[string]any{"type": "text/plain", "value": message}},
			}},
	}

	var names, hosts []string
	byPath := make(map[string]delivery)
	for _, fixture := range cases {
		if fixture.host != "" {
			if runtime.GOOS != "linux" {
				continue
			}
			hosts = append(hosts, fixture.host)
		}
		names = append(names, fixture.name)
		byPath[fixture.path] = fixture
	}

	failurePing := byPath["/ping/private-id/log"]
	failurePing.path = "/ping/private-id/fail"
	failurePing.name = "healthchecks/fail"
	byPath[failurePing.path] = failurePing

	calls := make(chan string, 1)
	var responseMode atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture, found := byPath[r.URL.Path]
		if !found {
			t.Errorf("unexpected notification path %q", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		method := fixture.method
		if method == "" {
			method = http.MethodPost
		}
		if r.Method != method || (fixture.host != "" && fixture.host != r.Host) {
			t.Errorf("%s sent %s to %s, expected %s to %s", fixture.name, r.Method, r.Host, method, fixture.host)
		}
		for key, value := range fixture.headers {
			if got := r.Header.Get(key); got != value {
				t.Errorf("%s header %s = %q, want %q", fixture.name, key, got, value)
			}
		}
		if fixture.name == "awsses" && !strings.Contains(r.Header.Get("Authorization"), "Credential=fixture-key/") {
			t.Error("Amazon SES did not sign the request")
		}
		if fixture.form != nil {
			if err := r.ParseForm(); err != nil || !reflect.DeepEqual(r.Form, fixture.form) {
				t.Errorf("%s form = %v (%v), want %v", fixture.name, r.Form, err, fixture.form)
			}
		}
		if fixture.json != nil {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !reflect.DeepEqual(body, fixture.json) {
				t.Errorf("%s JSON = %#v (%v), want %#v", fixture.name, body, err, fixture.json)
			}
		}
		if fixture.text != "" {
			if body, err := io.ReadAll(r.Body); err != nil || string(body) != fixture.text {
				t.Errorf("%s text = %q (%v), want %q", fixture.name, body, err, fixture.text)
			}
		}
		select {
		case calls <- fixture.name:
		default:
			t.Errorf("duplicate delivery for %s", fixture.name)
		}

		switch responseMode.Load() {
		case 1:
			http.Error(w, "untrusted provider response fixture-secret", http.StatusUnauthorized)
		case 2:
			_, _ = io.WriteString(w, fixture.rejection)
		default:
			if fixture.reply == "" {
				w.WriteHeader(http.StatusAccepted)
				return
			}
			_, _ = io.WriteString(w, fixture.reply)
		}
	})

	upstream := httptest.NewServer(handler)
	defer upstream.Close()
	if len(hosts) > 0 {
		newB4CloudProxy(t, hosts, handler)
	}

	commandFixtures := []struct {
		name, env, capture, args string
		config                   map[string]string
	}{
		{"customscript", "CERTIMATE_NOTIFY_SCRIPT", "printf '%s\\n' \"$@\"", subject + "\n" + message + "\n\n", map[string]string{}},
		{"sendmail", "CERTIMATE_NOTIFY_SENDMAIL", "printf '%s\\n' \"$@\"; cat", "-i\n-t\n-f" + from + "\n", map[string]string{"from": from, "to": to}},
		{"xmpp", "CERTIMATE_NOTIFY_SENDXMPP", "printf '%s\\n' \"$@\"; cat", "-t\n--\nadmin@example.test\n" + subject + "\n\n" + message, map[string]string{"recipient": to}},
	}
	commandDir := t.TempDir()
	for _, fixture := range commandFixtures {
		names = append(names, fixture.name)
		path := filepath.Join(commandDir, fixture.name)
		script := "#!/bin/sh\n{ " + fixture.capture + "; } > \"$0.out\"\n[ ! -f \"$0.reject\" ] || exit 7\n"
		if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(fixture.env, path)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	binary, staged := os.Getenv("CERTIMATE_B1_CORE_BINARY"), os.Getenv("CERTIMATE_B4_PLUGIN_BINARIES")
	var api *b1WorkflowAPI
	if binary != "" && staged != "" {
		api = startNotificationCore(t, ctx, binary, staged)
	} else {
		api = buildAndStartNotificationCore(t, ctx, names...)
	}

	var catalog struct {
		Data []struct {
			ProviderType, Capability string
			OwnsAccess               bool
		}
	}
	if err := api.request(ctx, http.MethodGet, "/api/plugin-catalog", nil, &catalog); err != nil {
		t.Fatal(err)
	}
	loaded := make(map[string]bool)
	for _, provider := range catalog.Data {
		loaded[provider.ProviderType] = provider.Capability == "notify" && provider.OwnsAccess
	}
	for _, name := range names {
		if !loaded[name] {
			t.Errorf("notification provider %s missing from the catalog", name)
		}
		for _, category := range []string{"access", "notify"} {
			var response struct {
				Data struct{ Provider, Category string }
			}
			if err := api.request(ctx, http.MethodGet, "/api/provider-schemas/"+name+"?category="+category, nil, &response); err != nil {
				t.Fatal(err)
			}
			if response.Data.Provider != name || response.Data.Category != category {
				t.Errorf("%s %s schema endpoint returned %+v", name, category, response.Data)
			}
		}
	}

	for _, fixture := range cases {
		t.Run(fixture.name, func(t *testing.T) {
			if fixture.host != "" && runtime.GOOS != "linux" {
				t.Skip("cloud TLS fixture needs subprocess trust through SSL_CERT_FILE")
			}
			for key, value := range fixture.config {
				fixture.config[key] = strings.ReplaceAll(value, "{fixture}", upstream.URL)
			}
			access := createAcmeshNotificationAccess(t, ctx, api, fixture.name, fixture.config)
			for _, mode := range []int32{0, 1, 0, 2, 0} {
				if mode == 2 && fixture.rejection == "" {
					break
				}
				responseMode.Store(mode)
				pushAcmeshNotification(t, ctx, api, fixture.name, access, mode != 0)
				assertNotifyDelivery(t, calls, fixture.name)
			}
		})
	}
	for _, fixture := range commandFixtures {
		t.Run(fixture.name, func(t *testing.T) {
			path := filepath.Join(commandDir, fixture.name)
			access := createAcmeshNotificationAccess(t, ctx, api, fixture.name, fixture.config)
			for _, reject := range []bool{false, true, false} {
				if reject {
					if err := os.WriteFile(path+".reject", nil, 0o600); err != nil {
						t.Fatal(err)
					}
				} else if err := os.Remove(path + ".reject"); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				pushAcmeshNotification(t, ctx, api, fixture.name, access, reject)
				body, err := os.ReadFile(path + ".out")
				if err != nil || !strings.HasPrefix(string(body), fixture.args) {
					t.Fatalf("%s received %q (%v), wanted prefix %q", fixture.name, body, err, fixture.args)
				}
				if fixture.name == "sendmail" {
					for _, content := range []string{"From: <" + from + ">", "To: <" + to + ">", "Subject: " + subject, message} {
						if !strings.Contains(string(body), content) {
							t.Errorf("mail payload missing %q", content)
						}
					}
				}
				if err := os.Remove(path + ".out"); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
	t.Run("workflow-options", func(t *testing.T) {
		core := &purgeCore{t: t, api: api}
		pingAccess := createAcmeshNotificationAccess(t, ctx, api, "healthchecks", map[string]string{"pingUrl": upstream.URL + "/ping/private-id"})
		scriptAccess := createAcmeshNotificationAccess(t, ctx, api, "customscript", map[string]string{})
		node := func(id, kind string, config map[string]any) map[string]any {
			return map[string]any{"id": id, "type": kind, "data": map[string]any{"name": id, "config": config}}
		}
		notify := func(provider, accessID string, options map[string]any) map[string]any {
			return node(provider, "bizNotify", map[string]any{
				"provider": provider, "providerAccessId": accessID, "providerConfig": options,
				"subject": subject, "message": message,
			})
		}
		workflowID := core.importWorkflow(ctx, "Notification options", map[string]any{"nodes": []any{
			node("start", "start", map[string]any{}),
			notify("healthchecks", pingAccess, map[string]any{"signal": "fail"}),
			notify("customscript", scriptAccess, map[string]any{"exitStatus": "2"}),
			node("end", "end", map[string]any{}),
		}})
		if result := core.runWorkflow(ctx, workflowID, nil); result.status != "succeeded" {
			t.Fatalf("workflow status %s: %s", result.status, result.runError)
		}
		assertNotifyDelivery(t, calls, "healthchecks/fail")
		body, err := os.ReadFile(filepath.Join(commandDir, "customscript.out"))
		if string(body) != subject+"\n"+message+"\n2\n" || err != nil {
			t.Fatalf("custom script arguments = %q (%v)", body, err)
		}
	})
}

func createAcmeshNotificationAccess(t *testing.T, ctx context.Context, api *b1WorkflowAPI, provider string, config map[string]string) string {
	t.Helper()
	var access struct{ ID string }
	record := map[string]any{"name": provider, "provider": provider, "reserve": "notif", "config": config}
	if err := api.request(ctx, http.MethodPost, "/api/collections/access/records", record, &access); err != nil {
		t.Fatal(err)
	}
	return access.ID
}

func pushAcmeshNotification(t *testing.T, ctx context.Context, api *b1WorkflowAPI, provider, accessID string, wantFailure bool) {
	t.Helper()
	var result struct {
		Code int
		Msg  string
	}
	if err := api.request(ctx, http.MethodPost, "/api/notifications/test", map[string]string{"provider": provider, "accessId": accessID}, &result); err != nil {
		t.Fatal(err)
	}
	if (result.Code != 0) != wantFailure || strings.Contains(result.Msg, "fixture-secret") {
		t.Fatalf("notification response = %+v, expected failure=%t with sanitized errors", result, wantFailure)
	}
}
