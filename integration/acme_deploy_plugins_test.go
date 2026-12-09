package integration

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/certimate-go/certimate/pkg/plugin"
)

func TestAcmeDeployPlugins(t *testing.T) {
	providers := []string{"gitlab-pages", "fritzbox", "ikuai", "peplink", "shelly", "unifios"}
	dir := os.Getenv("CERTIMATE_ACME_DEPLOY_BINARIES")
	if dir == "" {
		dir = t.TempDir()
		stageStandaloneProviders(t, dir, providers, runtime.GOOS, runtime.GOARCH)
	}
	cfg := plugin.PluginConfig{PluginDir: dir, StartTimeout: 10 * time.Second, ProcessTimeout: 20 * time.Second}
	discovered, failures := plugin.Discover(t.Context(), cfg)
	if len(failures) != 0 {
		t.Fatal(failures)
	}
	manager := plugin.NewManager(cfg, slog.New(slog.DiscardHandler))
	for _, provider := range providers {
		t.Run(provider, func(t *testing.T) {
			var selected *plugin.DiscoveredPlugin
			for _, entry := range discovered {
				if entry.Manifest.ProviderType == provider {
					selected = entry
				}
			}
			if selected == nil {
				t.Fatal("plugin was not discovered")
			}
			meta, schema, err := manager.Bootstrap(t.Context(), selected)
			if err != nil {
				t.Fatal(err)
			}
			validateSchema(t, schema, provider, provider, meta)
			if meta.ProviderType != provider || meta.AccessProviderType != provider ||
				meta.ProtocolVersion != plugin.ProtocolVersion || meta.Capability != plugin.CapabilityDeploy {
				t.Fatalf("unexpected metadata: %+v", meta)
			}

			cert, key, _ := makeCertificate(t, []string{"example.test"}, false)
			fixture := &acmeDeployFixture{t: t, provider: provider, rejected: true, cert: cert, key: key}
			server := httptest.NewTLSServer(http.HandlerFunc(fixture.handle))
			t.Cleanup(server.Close)
			access := map[string]any{
				"serverUrl": server.URL, "allowInsecureConnections": true, "username": "admin",
				"password": "fixture-password", "apiToken": "fixture-token",
			}
			options := map[string]any{
				"projectId": "team/site", "domain": "example.test", "certificateType": "portal",
			}
			jsonString := func(data map[string]any) string {
				value, err := json.Marshal(data)
				if err != nil {
					t.Fatal(err)
				}
				return string(value)
			}
			req := &plugin.Request{
				Capability: plugin.CapabilityDeploy, AccessConfigJSON: jsonString(access),
				ExtendedConfigJSON: jsonString(options), ExecutionID: "acme-deploy-fixture",
				Deploy: &plugin.DeployPayload{CertificatePEM: cert, PrivateKeyPEM: key},
			}
			run := func() (*plugin.Result, error) {
				return deployViaSession(t.Context(), manager, selected, req, slog.New(slog.DiscardHandler))
			}
			if os.Getenv("CERTIMATE_B1_CORE_BINARY") != "" && provider != "gitlab-pages" {
				workflowRun := newB1WorkflowDeployer(t, dir, provider, workflowLifecycleTarget{failureOnly: true})
				run = func() (*plugin.Result, error) { return workflowRun(t.Context(), req) }
			}
			if result, err := run(); err == nil || result != nil {
				t.Fatalf("expected the first deployment to fail, got %v", err)
			} else if strings.Contains(err.Error(), "fixture-password") || strings.Contains(err.Error(), "fixture-token") ||
				strings.Contains(err.Error(), "BEGIN PRIVATE KEY") {
				t.Fatal("deployment error exposed credentials or certificate material")
			}
			fixture.mu.Lock()
			if fixture.writes != 0 {
				t.Error("fixture must reject deployment before activation")
			}
			fixture.rejected = false
			fixture.mu.Unlock()
			if result, err := run(); err != nil || result == nil || result.Deploy == nil {
				t.Fatalf("retry failed: %v", err)
			}
			fixture.mu.Lock()
			defer fixture.mu.Unlock()
			if fixture.writes != 1 {
				t.Fatalf("activated %d certificates after retry, want 1", fixture.writes)
			}
			if provider == "unifios" && fixture.uploads != 1 {
				t.Fatalf("UniFi OS created %d entries for the same fingerprint", fixture.uploads)
			}
		})
	}
}

type acmeDeployFixture struct {
	t               *testing.T
	mu              sync.Mutex
	provider        string
	rejected        bool
	cert, key       string
	certUploaded    bool
	uploads, writes int
}

func (f *acmeDeployFixture) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	respond := func(code int, body string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}
	require := func(condition bool, detail string) {
		if !condition {
			f.t.Errorf("%s: %s", f.provider, detail)
		}
	}
	checkForms := func(certificate, key string) {
		require(certificate == f.cert && key == f.key, "incorrect certificate data")
	}
	switch f.provider {
	case "gitlab-pages":
		require(r.Method == "PUT" && r.URL.EscapedPath() == "/api/v4/projects/team%2Fsite/pages/domains/example.test", "wrong Pages domain API route")
		require(r.Header.Get("Private-Token") == "fixture-token", "missing authentication")
		require(r.ParseForm() == nil, "invalid form data")
		checkForms(r.Form.Get("certificate"), r.Form.Get("key"))
		if f.rejected {
			respond(403, `{"error":"fixture-token"}`)
			return
		}
	case "fritzbox":
		switch r.URL.Path {
		case "/login_sid.lua":
			challenge, answer := "2$24$cafebabe$30$abba1234", "abba1234$9d493b5566aa966efde14921819c24391d8a2d39605c89e0a5f1c2a5d0f3fdb8"
			if f.rejected {
				challenge, answer = "1234567z", "1234567z-937923d31c73190790e6878a146dce35"
			}
			require(r.URL.Query().Get("version") == "2", "missing login protocol version")
			if r.Method == http.MethodGet {
				respond(200, `<SessionInfo><SID>0000000000000000</SID><Challenge>`+challenge+`</Challenge><BlockTime>0</BlockTime></SessionInfo>`)
				return
			}
			require(r.Method == http.MethodPost && r.ParseForm() == nil && r.Form.Get("username") == "admin", "invalid login")
			require(r.Form.Get("response") == answer, "incorrect challenge answer")
			respond(200, `<SessionInfo><SID>5678abcdef012345</SID></SessionInfo>`)
			return
		case "/cgi-bin/firmwarecfg":
			require(r.Method == http.MethodPost && r.ParseMultipartForm(1<<20) == nil, "invalid certificate upload")
			file, _, err := r.FormFile("BoxCertImportFile")
			if err != nil {
				require(false, "missing certificate attachment")
				respond(400, "{}")
				return
			}
			defer file.Close()
			data, _ := io.ReadAll(file)
			require(r.FormValue("sid") == "5678abcdef012345" && string(data) == f.key+f.cert, "invalid session or PEM bundle")
			if f.rejected {
				respond(200, "<p>Could not import the SSL certificate.</p>")
				return
			}
			f.writes++
			respond(200, "<p>Import of the SSL certificate was successful.</p>")
			return
		default:
			require(false, "unexpected API route")
		}
	case "ikuai":
		var body struct {
			Username string
			Passwd   string
			Pass     string
			Function string `json:"func_name"`
			Action   string
			Param    struct {
				CA  string
				Key string
				ID  int
			}
		}
		require(r.Method == http.MethodPost && json.NewDecoder(r.Body).Decode(&body) == nil, "invalid JSON request")
		if r.URL.Path == "/Action/login" {
			require(body.Username == "admin" && body.Pass == "c2FsdF8xMWZpeHR1cmUtcGFzc3dvcmQ=" && body.Passwd == "c8bb92c7cea0c507b569cf2ddc73896c", "invalid login")
			http.SetCookie(w, &http.Cookie{Name: "sess_key", Value: "fixture-session"})
			respond(200, `{"ErrMsg":"Success"}`)
			return
		}
		require(r.URL.Path == "/Action/call" && body.Function == "key_manager" && body.Action == "save" && body.Param.ID == 1, "wrong action")
		require(strings.Contains(r.Header.Get("Cookie"), "sess_key=fixture-session") && strings.Contains(r.Header.Get("Cookie"), "login=1"), "missing session")
		decoder := strings.NewReplacer("@", "\n", "#", " ")
		checkForms(decoder.Replace(body.Param.CA), decoder.Replace(body.Param.Key))
		if f.rejected {
			respond(200, `{"ErrMsg":"Rejected"}`)
			return
		}
		f.writes++
		respond(200, `{"ErrMsg":"Success"}`)
		return
	case "peplink":
		require(r.Method == http.MethodPost && r.ParseForm() == nil, "invalid API request")
		if r.URL.Path == "/cgi-bin/MANGA/api.cgi" {
			require(r.Form.Get("func") == "login" && r.Form.Get("username") == "admin" && r.Form.Get("password") == "fixture-password", "invalid login")
			http.SetCookie(w, &http.Cookie{Name: "bauth", Value: "fixture-session"})
			respond(200, "{}")
			return
		}
		require(r.URL.Path == "/cgi-bin/MANGA/admin.cgi" && r.Form.Get("section") == "CERT_modify" && r.Form.Get("cert_type") == "portal", "wrong Peplink certificate destination")
		require(r.Header.Get("Cookie") == "bauth=fixture-session" && r.Header.Get("X-Requested-With") == "XMLHttpRequest", "missing session headers")
		checkForms(r.Form.Get("cert_pem"), r.Form.Get("key_pem"))
		if f.rejected {
			respond(200, "Error")
			return
		}
		f.writes++
		respond(200, "Success")
		return
	case "shelly":
		var body struct {
			Method string
			Params struct{ Data string }
		}
		require(r.Method == http.MethodPost && r.URL.Path == "/rpc" && json.NewDecoder(r.Body).Decode(&body) == nil, "invalid RPC call")
		auth := r.Header.Get("Authorization")
		if auth == "" {
			w.Header().Set("WWW-Authenticate", `Digest realm="fixture", nonce="test-nonce", algorithm=SHA-256, qop="auth"`)
			respond(401, "{}")
			return
		}
		require(strings.Contains(auth, `algorithm=SHA-256`) && strings.Contains(auth, `uri="/rpc"`), "incorrect Digest authentication")
		switch body.Method {
		case "Shelly.PutHTTPServerCert":
			f.certUploaded = true
			require(body.Params.Data == f.cert && strings.Contains(auth, "nc=00000001"), "incorrect certificate upload")
		case "Shelly.PutHTTPServerKey":
			require(body.Params.Data == f.key && f.certUploaded && strings.Contains(auth, "nc=00000002"), "incorrect private-key upload")
			if f.rejected {
				respond(200, `{"id":1,"error":{"code":-103,"message":"rejected"}}`)
				return
			}
		case "Shelly.Reboot":
			require(!f.rejected && strings.Contains(auth, "nc=00000003"), "premature restart")
			f.writes++
		default:
			require(false, "unexpected RPC method")
		}
		respond(200, `{"id":1,"result":{}}`)
		return
	case "unifios":
		const endpoint = "/api/userCertificates"
		if r.URL.Path == "/api/auth/login" {
			token := "header." + base64.RawURLEncoding.EncodeToString([]byte(`{"csrfToken":"fixture-csrf"}`)) + ".sig"
			http.SetCookie(w, &http.Cookie{Name: "TOKEN", Value: token})
			respond(200, "{}")
			return
		}
		require(strings.HasPrefix(r.Header.Get("Cookie"), "TOKEN=") && r.Header.Get("X-CSRF-Token") == "fixture-csrf", "missing UniFi OS session headers")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == endpoint:
			if f.uploads == 0 {
				respond(200, "[]")
				return
			}
			block, _ := pem.Decode([]byte(f.cert))
			signature := sha1.Sum(block.Bytes)
			respond(200, fmt.Sprintf(`[{"id":"certificate-id","fingerprint":"%s"}]`, hex.EncodeToString(signature[:])))
			return
		case r.Method == http.MethodPost && r.URL.Path == endpoint:
			var data struct{ Name, Key, Cert string }
			require(json.NewDecoder(r.Body).Decode(&data) == nil && strings.HasPrefix(data.Name, "Certimate-"), "invalid upload")
			checkForms(data.Cert, data.Key)
			if f.uploads > 0 {
				respond(400, `{"code":"USER_CERTIFICATE_DUPLICATE"}`)
				return
			}
			f.uploads++
			respond(201, `{"id":"certificate-id"}`)
			return
		case r.Method == http.MethodPut && r.URL.Path == endpoint+"/certificate-id/status":
			var data struct{ Active bool }
			require(json.NewDecoder(r.Body).Decode(&data) == nil && data.Active, "missing activation")
			if f.rejected {
				respond(503, "{}")
				return
			}
		default:
			require(false, "unexpected API call")
		}
	}
	f.writes++
	respond(200, "{}")
}
