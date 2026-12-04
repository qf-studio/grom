package prom

import (
	"context"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/qf-studio/grom/internal/datasource"
)

const emptyVector = `{"status":"success","data":{"resultType":"vector","result":[]}}`

// headerRecorder is a Prometheus-shaped server that records the headers of
// the last request it saw.
type headerRecorder struct {
	mu   sync.Mutex
	last http.Header
}

func (h *headerRecorder) handler(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	h.last = r.Header.Clone()
	h.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(emptyVector))
}

func (h *headerRecorder) get() http.Header {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.last
}

func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func query(t *testing.T, c *Client) error {
	t.Helper()
	_, err := c.QueryInstant(context.Background(), datasource.Instant{Expr: "up"})
	return err
}

func TestNewWithOptionsSendsCredentialsAndHeaders(t *testing.T) {
	token := writeFile(t, "token", "s3cr3t-token\n") // trailing newline is trimmed
	pass := writeFile(t, "pass", "hunter2")

	tests := []struct {
		name string
		opts Options
		want map[string][]string
	}{
		{
			name: "bearer token from file",
			opts: Options{BearerTokenFile: token},
			want: map[string][]string{"Authorization": {"Bearer s3cr3t-token"}},
		},
		{
			name: "basic auth",
			opts: Options{BasicAuthUser: "grom", BasicAuthPasswordFile: pass},
			// base64("grom:hunter2")
			want: map[string][]string{"Authorization": {"Basic Z3JvbTpodW50ZXIy"}},
		},
		{
			name: "tenant header",
			opts: Options{Headers: http.Header{"X-Scope-Orgid": {"team-a"}}},
			want: map[string][]string{"X-Scope-Orgid": {"team-a"}},
		},
		{
			name: "multi-value header plus bearer",
			opts: Options{
				BearerTokenFile: token,
				Headers:         http.Header{"X-Scope-Orgid": {"team-a", "team-b"}},
			},
			want: map[string][]string{
				"Authorization": {"Bearer s3cr3t-token"},
				"X-Scope-Orgid": {"team-a", "team-b"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &headerRecorder{}
			srv := httptest.NewServer(http.HandlerFunc(rec.handler))
			defer srv.Close()

			c, err := NewWithOptions(srv.URL, tt.opts)
			if err != nil {
				t.Fatalf("NewWithOptions: %v", err)
			}
			if err := query(t, c); err != nil {
				t.Fatalf("query: %v", err)
			}
			got := rec.get()
			for k, want := range tt.want {
				if g := got.Values(k); strings.Join(g, ",") != strings.Join(want, ",") {
					t.Errorf("header %s = %q, want %q", k, g, want)
				}
			}
		})
	}
}

func TestNewWithOptionsRereadsRotatedToken(t *testing.T) {
	rec := &headerRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(rec.handler))
	defer srv.Close()

	token := writeFile(t, "token", "old")
	c, err := NewWithOptions(srv.URL, Options{BearerTokenFile: token})
	if err != nil {
		t.Fatalf("NewWithOptions: %v", err)
	}
	if err := query(t, c); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(token, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := query(t, c); err != nil {
		t.Fatal(err)
	}
	if got := rec.get().Get("Authorization"); got != "Bearer new" {
		t.Errorf("after rotation Authorization = %q, want %q", got, "Bearer new")
	}
}

func TestNewWithOptionsCAFile(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc((&headerRecorder{}).handler))
	defer srv.Close()

	// Without the CA the self-signed test cert must be rejected.
	c, err := NewWithOptions(srv.URL, Options{})
	if err != nil {
		t.Fatalf("NewWithOptions: %v", err)
	}
	if err := query(t, c); err == nil {
		t.Fatal("query without CA: want certificate error, got nil")
	}

	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	c, err = NewWithOptions(srv.URL, Options{CAFile: writeFile(t, "ca.pem", string(caPEM))})
	if err != nil {
		t.Fatalf("NewWithOptions with CA: %v", err)
	}
	if err := query(t, c); err != nil {
		t.Fatalf("query with CA: %v", err)
	}
}

func TestNewWithOptionsErrors(t *testing.T) {
	token := writeFile(t, "token", "x")
	empty := writeFile(t, "empty", "  \n")
	notPEM := writeFile(t, "ca.pem", "not a certificate")
	missing := filepath.Join(t.TempDir(), "missing")

	tests := []struct {
		name    string
		opts    Options
		wantErr string
	}{
		{"bearer and basic", Options{BearerTokenFile: token, BasicAuthUser: "u", BasicAuthPasswordFile: token}, "mutually exclusive"},
		{"user without password", Options{BasicAuthUser: "u"}, "both a user and a password file"},
		{"password without user", Options{BasicAuthPasswordFile: token}, "both a user and a password file"},
		{"missing token file", Options{BearerTokenFile: missing}, "read credential file"},
		{"empty token file", Options{BearerTokenFile: empty}, "is empty"},
		{"bad CA file", Options{CAFile: notPEM}, "no PEM certificates"},
		{"missing CA file", Options{CAFile: missing}, "read CA file"},
		{"bad header name", Options{Headers: http.Header{"Bad Name": {"v"}}}, "invalid header name"},
		{"authorization header with auth", Options{BearerTokenFile: token, Headers: http.Header{"Authorization": {"x"}}}, "conflicts"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewWithOptions("http://localhost:9090", tt.opts)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestCredentialErrorsDoNotLeakSecrets(t *testing.T) {
	// A file that exists but is empty after trimming must not echo its content;
	// a readable secret must never appear in any error we return.
	secret := "do-not-print-me"
	p := writeFile(t, "token", secret)
	_, err := NewWithOptions("http://localhost:9090", Options{BearerTokenFile: p, BasicAuthUser: "u", BasicAuthPasswordFile: p})
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaks secret: %v", err)
	}
}
