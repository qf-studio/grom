package main

import (
	"context"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/qf-studio/grom/internal/datasource"
	"github.com/qf-studio/grom/internal/datasource/prom"
)

func TestParseHeaders(t *testing.T) {
	tests := []struct {
		name    string
		in      []string
		want    map[string]string // canonical name -> comma-joined values
		wantErr bool
	}{
		{name: "none", in: nil, want: map[string]string{}},
		{name: "tenant", in: []string{"X-Scope-OrgID: team-a"}, want: map[string]string{"X-Scope-Orgid": "team-a"}},
		{name: "trims spaces", in: []string{"  X-Foo :  bar  "}, want: map[string]string{"X-Foo": "bar"}},
		{name: "value with colon", in: []string{"X-Url: http://a:1"}, want: map[string]string{"X-Url": "http://a:1"}},
		{name: "repeated name adds value", in: []string{"X-A: 1", "x-a: 2"}, want: map[string]string{"X-A": "1,2"}},
		{name: "empty value allowed", in: []string{"X-Empty:"}, want: map[string]string{"X-Empty": ""}},
		{name: "missing colon", in: []string{"X-Scope-OrgID team-a"}, wantErr: true},
		{name: "empty name", in: []string{": v"}, wantErr: true},
		{name: "space in name", in: []string{"Bad Name: v"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, err := parseHeaders(tt.in)
			if tt.wantErr {
				if err == nil {
					t.Fatal("want error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("parseHeaders: %v", err)
			}
			if len(h) != len(tt.want) {
				t.Fatalf("got %d headers %v, want %d", len(h), h, len(tt.want))
			}
			for k, v := range tt.want {
				if got := strings.Join(h.Values(k), ","); got != v {
					t.Errorf("%s = %q, want %q", k, got, v)
				}
			}
		})
	}
}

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

func query(t *testing.T, c *prom.Client) error {
	t.Helper()
	_, err := c.QueryInstant(context.Background(), datasource.Instant{Expr: "up"})
	return err
}

func TestPromFlagsNoOptionsSendsPlainRequest(t *testing.T) {
	rec := &headerRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(rec.handler))
	defer srv.Close()

	f := promFlags{addr: srv.URL}
	c, err := f.client()
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	if err := query(t, c); err != nil {
		t.Fatalf("query: %v", err)
	}
	if got := rec.get().Get("Authorization"); got != "" {
		t.Errorf("Authorization = %q, want none", got)
	}
}

func TestPromFlagsSendCredentialsAndHeaders(t *testing.T) {
	token := writeFile(t, "token", "s3cr3t-token\n") // trailing newline is trimmed
	pass := writeFile(t, "pass", "hunter2")

	tests := []struct {
		name  string
		flags promFlags
		want  map[string][]string
	}{
		{
			name:  "bearer token from file",
			flags: promFlags{bearerFile: token},
			want:  map[string][]string{"Authorization": {"Bearer s3cr3t-token"}},
		},
		{
			name:  "basic auth",
			flags: promFlags{basicUser: "grom", basicPasswordFile: pass},
			// base64("grom:hunter2")
			want: map[string][]string{"Authorization": {"Basic Z3JvbTpodW50ZXIy"}},
		},
		{
			name:  "tenant header",
			flags: promFlags{headers: []string{"X-Scope-OrgID: team-a"}},
			want:  map[string][]string{"X-Scope-Orgid": {"team-a"}},
		},
		{
			name: "multi-value header plus bearer",
			flags: promFlags{
				bearerFile: token,
				headers:    []string{"X-Scope-OrgID: team-a", "X-Scope-OrgID: team-b"},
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

			f := tt.flags
			f.addr = srv.URL
			c, err := f.client()
			if err != nil {
				t.Fatalf("client: %v", err)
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

func TestPromFlagsRereadRotatedToken(t *testing.T) {
	rec := &headerRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(rec.handler))
	defer srv.Close()

	token := writeFile(t, "token", "old")
	f := promFlags{addr: srv.URL, bearerFile: token}
	c, err := f.client()
	if err != nil {
		t.Fatalf("client: %v", err)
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

func TestPromFlagsCAFile(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc((&headerRecorder{}).handler))
	defer srv.Close()

	// Without the CA the self-signed test cert must be rejected. A header is
	// set so the HTTPClientConfig path is taken rather than prom.New.
	f := promFlags{addr: srv.URL, headers: []string{"X-Scope-OrgID: t"}}
	c, err := f.client()
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	if err := query(t, c); err == nil {
		t.Fatal("query without CA: want certificate error, got nil")
	}

	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	f.caFile = writeFile(t, "ca.pem", string(caPEM))
	c, err = f.client()
	if err != nil {
		t.Fatalf("client with CA: %v", err)
	}
	if err := query(t, c); err != nil {
		t.Fatalf("query with CA: %v", err)
	}
}

func TestPromFlagsErrors(t *testing.T) {
	token := writeFile(t, "token", "x")
	empty := writeFile(t, "empty", "  \n")
	notPEM := writeFile(t, "ca.pem", "not a certificate")
	missing := filepath.Join(t.TempDir(), "missing")

	tests := []struct {
		name    string
		flags   promFlags
		wantErr string
	}{
		{"bearer and basic", promFlags{bearerFile: token, basicUser: "u", basicPasswordFile: token}, "mutually exclusive"},
		{"user without password", promFlags{basicUser: "u"}, "needs both"},
		{"password without user", promFlags{basicPasswordFile: token}, "needs both"},
		{"missing token file", promFlags{bearerFile: missing}, "read credential file"},
		{"empty token file", promFlags{bearerFile: empty}, "is empty"},
		{"missing password file", promFlags{basicUser: "u", basicPasswordFile: missing}, "read credential file"},
		{"CA file with http URL", promFlags{addr: "http://localhost:9090", caFile: notPEM}, "needs an https://"},
		{"bad CA file", promFlags{caFile: notPEM}, "unable to use specified CA cert"},
		{"missing CA file", promFlags{caFile: missing}, "unable to read CA cert"},
		{"bad header", promFlags{headers: []string{"no colon"}}, `want "Name: value"`},
		{"reserved authorization header", promFlags{headers: []string{"Authorization: Bearer x"}}, "not allowed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := tt.flags
			if f.addr == "" {
				f.addr = "https://localhost:9090"
			}
			_, err := f.client()
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestPromFlagsErrorsDoNotLeakSecrets(t *testing.T) {
	secret := "do-not-print-me"
	p := writeFile(t, "token", secret)

	// Rejected at startup.
	f := promFlags{addr: "http://localhost:9090", bearerFile: p, basicUser: "u", basicPasswordFile: p}
	if _, err := f.client(); err == nil {
		t.Fatal("want error")
	} else if strings.Contains(err.Error(), secret) {
		t.Fatalf("startup error leaks secret: %v", err)
	}

	// Failing at request time (file removed after startup).
	srv := httptest.NewServer(http.HandlerFunc((&headerRecorder{}).handler))
	defer srv.Close()
	f = promFlags{addr: srv.URL, bearerFile: p}
	c, err := f.client()
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	err = query(t, c)
	if err == nil {
		t.Fatal("query with removed token: want error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("request error leaks secret: %v", err)
	}
}

func TestPromFlagsCredentialsDoNotFollowCrossHostRedirect(t *testing.T) {
	var hits atomic.Int32
	target := &headerRecorder{}
	dst := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		target.handler(w, r)
	}))
	defer dst.Close()
	// Same listener under another host name: 127.0.0.1 -> localhost.
	dstURL := strings.Replace(dst.URL, "127.0.0.1", "localhost", 1)
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, dstURL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer src.Close()

	token := writeFile(t, "token", "tok")
	pass := writeFile(t, "pass", "hunter2")
	for _, tt := range []struct {
		name  string
		flags promFlags
	}{
		{"bearer", promFlags{bearerFile: token}},
		{"basic auth", promFlags{basicUser: "grom", basicPasswordFile: pass}},
		{"header", promFlags{headers: []string{"X-Scope-OrgID: team-a"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			hits.Store(0)
			f := tt.flags
			f.addr = src.URL
			c, err := f.client()
			if err != nil {
				t.Fatalf("client: %v", err)
			}
			err = query(t, c)
			if n := hits.Load(); n != 0 {
				t.Errorf("redirect target got %d request(s), headers %v", n, target.get())
			}
			if err == nil || !strings.Contains(err.Error(), "refusing redirect") {
				t.Errorf("err = %v, want a refused redirect", err)
			}
		})
	}

	t.Run("no options still follows", func(t *testing.T) {
		hits.Store(0)
		f := promFlags{addr: src.URL}
		c, err := f.client()
		if err != nil {
			t.Fatalf("client: %v", err)
		}
		if err := query(t, c); err != nil {
			t.Fatalf("query: %v", err)
		}
		if hits.Load() == 0 {
			t.Error("redirect was not followed")
		}
	})
}
