package integration

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/certimate-go/certimate/pkg/plugin"
)

func TestBunnyScopedDNS(t *testing.T) {
	if os.Getenv("CERTIMATE_B1_CORE_BINARY") == "" {
		t.Skip("set CERTIMATE_B1_CORE_BINARY for the isolated DNS fixture")
	}
	if runtime.GOOS != "linux" {
		runB4CloudInLinux(t, []string{"bunny-dns"})
		return
	}
	dir := os.Getenv("CERTIMATE_B4_PLUGIN_BINARIES")
	if dir == "" {
		dir = t.TempDir()
		stageStandaloneProviders(t, dir, []string{"bunny-dns"}, runtime.GOOS, runtime.GOARCH)
	}

	var mu sync.Mutex
	var deleted []string
	var values []string
	newB4CloudProxy(t, []string{"api.bunny.net"}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /dnszone/resolve":
			switch r.URL.Query().Get("domain") {
			case "_acme-challenge.alias.example.co.uk":
				w.WriteHeader(http.StatusForbidden)
			case "alias.example.co.uk":
				w.WriteHeader(http.StatusNotFound)
			case "example.co.uk":
				fmt.Fprint(w, `{"Id":17}`)
			default:
				t.Errorf("unexpected zone lookup: %s", r.URL)
				w.WriteHeader(http.StatusBadRequest)
			}
		case "PUT /dnszone/17/records":
			var record struct {
				Type, Ttl   int
				Name, Value string
			}
			if json.NewDecoder(r.Body).Decode(&record) != nil || record.Type != 3 || record.Name != "_acme-challenge.alias" ||
				record.Ttl != 120 || record.Value == "" {
				t.Error("unexpected TXT record")
			}
			if r.Header.Get("AccessKey") == "read-only" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			values = append(values, record.Value)
			if len(values) == 1 {
				fmt.Fprint(w, `{"Id":1}`)
			} else {
				// No ID in the create response. Cleanup must match the second value.
				fmt.Fprint(w, `{}`)
			}
		case "GET /dnszone/17":
			if len(values) != 2 {
				t.Error("unexpected lookup before both records were created")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			fmt.Fprintf(w, `{"Records":[
				{"Id":1,"Name":"_acme-challenge.alias","Type":3,"Value":%q},
				{"Id":2,"Name":"_acme-challenge.alias","Type":3,"Value":%q}
			]}`, values[0], values[1])
		case "DELETE /dnszone/17/records/1", "DELETE /dnszone/17/records/2":
			deleted = append(deleted, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected Bunny request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))

	cfg := plugin.PluginConfig{PluginDir: dir, StartTimeout: 10 * time.Second, ProcessTimeout: 20 * time.Second}
	discovered, failures := plugin.Discover(t.Context(), cfg)
	if len(failures) != 0 || len(discovered) != 1 {
		t.Fatalf("expected only Bunny DNS, got %d plugins and %v", len(discovered), failures)
	}
	logger := slog.New(slog.DiscardHandler)
	manager := plugin.NewManager(cfg, logger)
	session, err := manager.StartSession(t.Context(), discovered[0])
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	present := func(key, token string) string {
		t.Helper()
		keyAuth := token + ".key"
		hash := sha256.Sum256([]byte(keyAuth))
		req := &plugin.Request{
			Capability:         plugin.CapabilityDns,
			Dns:                &plugin.DnsPayload{Domain: "source.example", Token: token, KeyAuth: keyAuth},
			AccessConfigJSON:   fmt.Sprintf(`{"apiKey":%q}`, key),
			ExtendedConfigJSON: fmt.Sprintf(`{"recordName":"_acme-challenge.alias.example.co.uk.","recordValue":%q,"ttl":120}`, base64.RawURLEncoding.EncodeToString(hash[:])),
		}
		result, err := session.Process(t.Context(), req, logger)
		if key == "read-only" {
			if err == nil {
				t.Fatal("expected creation to be denied")
			}
		} else if err != nil || result.Dns == nil {
			t.Fatalf("create TXT: %v", err)
		}
		return req.ExecutionID
	}
	cleanup := func(id string) {
		t.Helper()
		if err := session.PostProcess(t.Context(), id, logger); err != nil {
			t.Fatal(err)
		}
	}
	cleanup(present("read-only", "denied"))
	first := present("zone-key", "first")
	second := present("zone-key", "second")
	cleanup(second)
	cleanup(first)
	mu.Lock()
	defer mu.Unlock()
	if len(values) != 2 || values[0] == values[1] || !slices.Equal(deleted, []string{"/dnszone/17/records/2", "/dnszone/17/records/1"}) {
		t.Fatalf("got %d writes and deletes %v", len(values), deleted)
	}
}
