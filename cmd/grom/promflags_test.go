package main

import (
	"strings"
	"testing"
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

func TestPromFlagsPlainClientWhenNoOptions(t *testing.T) {
	f := promFlags{addr: "http://localhost:9090"}
	if _, err := f.client(); err != nil {
		t.Fatalf("client: %v", err)
	}
	f.basicUser = "only-user"
	if _, err := f.client(); err == nil {
		t.Fatal("want error for user without password file")
	}
}
