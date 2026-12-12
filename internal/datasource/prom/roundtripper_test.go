package prom

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/qf-studio/grom/internal/datasource"
)

// tagRT adds a marker header so the test can see it was used.
type tagRT struct{ next http.RoundTripper }

func (t tagRT) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("X-Grom-Test", "via-rt")
	return t.next.RoundTrip(req)
}

func TestNewWithRoundTripperUsesTransport(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("X-Grom-Test")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
	}))
	defer srv.Close()

	for _, tt := range []struct {
		name string
		rt   http.RoundTripper
		want string
	}{
		{"custom transport", tagRT{next: http.DefaultTransport}, "via-rt"},
		{"nil behaves like New", nil, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got = ""
			c, err := NewWithRoundTripper(srv.URL, tt.rt)
			if err != nil {
				t.Fatalf("NewWithRoundTripper: %v", err)
			}
			if _, err := c.QueryInstant(context.Background(), datasource.Instant{Expr: "up"}); err != nil {
				t.Fatalf("query: %v", err)
			}
			if got != tt.want {
				t.Errorf("X-Grom-Test = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCheckRedirect(t *testing.T) {
	tests := []struct {
		name    string
		hops    []string // requests already made, oldest first
		to      string
		wantErr string
	}{
		{"same host", []string{"http://prom.example/a"}, "http://prom.example/b", ""},
		{"host case ignored", []string{"http://prom.example/a"}, "http://PROM.example/a", ""},
		{"http to https", []string{"http://prom.example/a"}, "https://prom.example/a", ""},
		{"http to https with ports", []string{"http://prom.example:8080/a"}, "https://prom.example:8443/a", ""},
		{"other host", []string{"https://prom.example/a"}, "https://evil.example/a", "refusing redirect"},
		{"subdomain", []string{"https://prom.example/a"}, "https://x.prom.example/a", "refusing redirect"},
		{"https to http", []string{"https://prom.example/a"}, "http://prom.example/a", "refusing redirect"},
		{"downgrade after upgrade", []string{"http://prom.example/a", "https://prom.example/a"}, "http://prom.example/b", "refusing redirect"},
		{"too many", slices.Repeat([]string{"http://prom.example/a"}, 10), "http://prom.example/a", "10 redirects"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var via []*http.Request
			for _, u := range tt.hops {
				via = append(via, httptest.NewRequest(http.MethodGet, u, nil))
			}
			err := checkRedirect(httptest.NewRequest(http.MethodGet, tt.to, nil), via)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("checkRedirect: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
			}
		})
	}
}
