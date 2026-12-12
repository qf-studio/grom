package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/prometheus/common/config"
	"github.com/spf13/cobra"

	"github.com/qf-studio/grom/internal/datasource/prom"
)

// promFlags holds the connection options for the Prometheus datasource.
// Secrets are only accepted by file path so they never land in shell history
// or `ps` output.
type promFlags struct {
	addr              string
	bearerFile        string
	basicUser         string
	basicPasswordFile string
	caFile            string
	headers           []string
}

func (f *promFlags) register(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringVar(&f.addr, "prom", "http://localhost:9090", "Prometheus base URL")
	fl.StringVar(&f.bearerFile, "prom-bearer-file", "", "file holding a bearer token for Prometheus")
	fl.StringVar(&f.basicUser, "prom-basic-auth-user", "", "basic auth username for Prometheus")
	fl.StringVar(&f.basicPasswordFile, "prom-basic-auth-password-file", "", "file holding the basic auth password")
	fl.StringVar(&f.caFile, "prom-ca-file", "", "PEM CA bundle to verify the Prometheus server certificate")
	fl.StringArrayVar(&f.headers, "prom-header", nil,
		`extra request header as "Name: value", repeatable (e.g. "X-Scope-OrgID: team-a")`)
}

func (f *promFlags) empty() bool {
	return f.bearerFile == "" && f.basicUser == "" && f.basicPasswordFile == "" &&
		f.caFile == "" && len(f.headers) == 0
}

// client builds the datasource. With no connection options it uses the plain
// client exactly as before, so existing invocations are unaffected.
func (f *promFlags) client() (*prom.Client, error) {
	if f.empty() {
		return prom.New(f.addr)
	}
	cfg, err := f.httpClientConfig()
	if err != nil {
		return nil, err
	}
	rt, err := config.NewRoundTripperFromConfig(cfg, "grom")
	if err != nil {
		return nil, fmt.Errorf("prometheus connection: %w", err)
	}
	return prom.NewWithRoundTripper(f.addr, rt)
}

// httpClientConfig maps the flags onto prometheus/common's HTTPClientConfig,
// the same structure Prometheus uses for scrape and remote-read clients.
// Credential files are checked once here so a typo fails at startup; the
// round tripper then re-reads them on every request.
func (f *promFlags) httpClientConfig() (config.HTTPClientConfig, error) {
	cfg := config.DefaultHTTPClientConfig
	// Keep honouring HTTP(S)_PROXY / NO_PROXY like the default transport does.
	cfg.ProxyFromEnvironment = true

	basic := f.basicUser != "" || f.basicPasswordFile != ""
	if f.bearerFile != "" && basic {
		return cfg, errors.New("--prom-bearer-file and --prom-basic-auth-* are mutually exclusive")
	}
	if basic && (f.basicUser == "" || f.basicPasswordFile == "") {
		return cfg, errors.New("basic auth needs both --prom-basic-auth-user and --prom-basic-auth-password-file")
	}
	if f.bearerFile != "" {
		if err := checkSecretFile(f.bearerFile); err != nil {
			return cfg, err
		}
		cfg.Authorization = &config.Authorization{Type: "Bearer", CredentialsFile: f.bearerFile}
	}
	if basic {
		if err := checkSecretFile(f.basicPasswordFile); err != nil {
			return cfg, err
		}
		cfg.BasicAuth = &config.BasicAuth{Username: f.basicUser, PasswordFile: f.basicPasswordFile}
	}
	if f.caFile != "" {
		// A CA has no effect on plain HTTP; fail rather than ignore it.
		if u, err := url.Parse(f.addr); err == nil && u.Scheme == "http" {
			return cfg, errors.New("--prom-ca-file needs an https:// --prom URL")
		}
		cfg.TLSConfig.CAFile = f.caFile
	}

	h, err := parseHeaders(f.headers)
	if err != nil {
		return cfg, err
	}
	if len(h) > 0 {
		hs := make(map[string]config.Header, len(h))
		for name, vals := range h {
			hs[name] = config.Header{Values: vals}
		}
		cfg.HTTPHeaders = &config.Headers{Headers: hs}
	}

	if err := cfg.Validate(); err != nil {
		return cfg, fmt.Errorf("prometheus connection: %w", err)
	}
	return cfg, nil
}

// checkSecretFile verifies a credential file is readable and not empty.
// The error names the file but never includes its contents.
func checkSecretFile(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read credential file: %w", err)
	}
	if strings.TrimSpace(string(b)) == "" {
		return fmt.Errorf("credential file %q is empty", path)
	}
	return nil
}

// parseHeaders turns repeated "Name: value" flags into an http.Header.
// Repeating a name adds another value.
func parseHeaders(raw []string) (http.Header, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	h := http.Header{}
	for _, r := range raw {
		name, value, ok := strings.Cut(r, ":")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if !ok || name == "" || strings.ContainsAny(name, " \t\r\n") {
			return nil, fmt.Errorf(`--prom-header %q: want "Name: value"`, r)
		}
		h.Add(name, value)
	}
	return h, nil
}
