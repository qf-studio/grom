package prom

import (
	"context"
	"net/http"
	"net/http/httptest"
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
