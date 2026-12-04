package prom

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	promapi "github.com/prometheus/client_golang/api"
	promv1 "github.com/prometheus/client_golang/api/prometheus/v1"
)

// Options configures how the client authenticates to and verifies the
// Prometheus server. The zero value behaves exactly like New.
//
// Secrets are only taken from files. They are re-read on every request, so a
// rotated token or password is picked up without restarting grom.
type Options struct {
	// BearerTokenFile holds a token sent as "Authorization: Bearer <token>".
	BearerTokenFile string
	// BasicAuthUser and BasicAuthPasswordFile enable HTTP basic auth. Both
	// must be set together; they are mutually exclusive with BearerTokenFile.
	BasicAuthUser         string
	BasicAuthPasswordFile string
	// CAFile is a PEM bundle used instead of the system roots to verify the
	// server certificate.
	CAFile string
	// Headers are added to every request, e.g. X-Scope-OrgID for
	// multi-tenant backends such as Mimir, Cortex or Thanos.
	Headers http.Header
}

// NewWithOptions creates a client for addr using the auth, TLS and header
// settings in o. Credential files are checked once up front so a typo fails
// at startup rather than on the first refresh.
func NewWithOptions(addr string, o Options) (*Client, error) {
	if err := o.validate(); err != nil {
		return nil, err
	}
	rt, err := o.roundTripper()
	if err != nil {
		return nil, err
	}
	c, err := promapi.NewClient(promapi.Config{Address: addr, RoundTripper: rt})
	if err != nil {
		return nil, fmt.Errorf("prometheus client %q: %w", addr, err)
	}
	return &Client{api: promv1.NewAPI(c)}, nil
}

func (o Options) validate() error {
	basic := o.BasicAuthUser != "" || o.BasicAuthPasswordFile != ""
	if o.BearerTokenFile != "" && basic {
		return errors.New("bearer token and basic auth are mutually exclusive")
	}
	if basic && (o.BasicAuthUser == "" || o.BasicAuthPasswordFile == "") {
		return errors.New("basic auth needs both a user and a password file")
	}
	for name := range o.Headers {
		if name == "" || strings.ContainsAny(name, " \t\r\n:") {
			return fmt.Errorf("invalid header name %q", name)
		}
		if o.hasAuth() && http.CanonicalHeaderKey(name) == "Authorization" {
			return errors.New("an authorization header conflicts with the bearer/basic auth options")
		}
	}
	for _, f := range []string{o.BearerTokenFile, o.BasicAuthPasswordFile} {
		if f == "" {
			continue
		}
		if _, err := readSecret(f); err != nil {
			return err
		}
	}
	return nil
}

func (o Options) hasAuth() bool { return o.BearerTokenFile != "" || o.BasicAuthUser != "" }

func (o Options) roundTripper() (http.RoundTripper, error) {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, errors.New("unexpected http.DefaultTransport type")
	}
	tr := base.Clone()
	if o.CAFile != "" {
		pem, err := os.ReadFile(o.CAFile)
		if err != nil {
			return nil, fmt.Errorf("read CA file: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("CA file %q: no PEM certificates found", o.CAFile)
		}
		tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	return &authTransport{opts: o, next: tr}, nil
}

// authTransport injects headers and credentials into each request.
type authTransport struct {
	opts Options
	next http.RoundTripper
}

func (t *authTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context()) // RoundTrippers must not mutate the caller's request
	for name, vals := range t.opts.Headers {
		req.Header.Del(name)
		for _, v := range vals {
			req.Header.Add(name, v)
		}
	}
	switch {
	case t.opts.BearerTokenFile != "":
		tok, err := readSecret(t.opts.BearerTokenFile)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
	case t.opts.BasicAuthUser != "":
		pw, err := readSecret(t.opts.BasicAuthPasswordFile)
		if err != nil {
			return nil, err
		}
		req.SetBasicAuth(t.opts.BasicAuthUser, pw)
	}
	return t.next.RoundTrip(req)
}

// readSecret returns the trimmed contents of a credential file. The error
// names the file but never includes its contents.
func readSecret(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read credential file: %w", err)
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return "", fmt.Errorf("credential file %q is empty", path)
	}
	return s, nil
}
