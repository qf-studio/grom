package main

import (
	"fmt"
	"net/http"
	"strings"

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

// options translates the flags into datasource options.
func (f *promFlags) options() (prom.Options, error) {
	h, err := parseHeaders(f.headers)
	if err != nil {
		return prom.Options{}, err
	}
	return prom.Options{
		BearerTokenFile:       f.bearerFile,
		BasicAuthUser:         f.basicUser,
		BasicAuthPasswordFile: f.basicPasswordFile,
		CAFile:                f.caFile,
		Headers:               h,
	}, nil
}

// client builds the datasource. With no connection options it uses the plain
// client exactly as before, so existing invocations are unaffected.
func (f *promFlags) client() (*prom.Client, error) {
	o, err := f.options()
	if err != nil {
		return nil, err
	}
	if o.BearerTokenFile == "" && o.BasicAuthUser == "" && o.BasicAuthPasswordFile == "" &&
		o.CAFile == "" && len(o.Headers) == 0 {
		return prom.New(f.addr)
	}
	return prom.NewWithOptions(f.addr, o)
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
		if !ok || name == "" {
			return nil, fmt.Errorf(`--prom-header %q: want "Name: value"`, r)
		}
		h.Add(name, value)
	}
	return h, nil
}
