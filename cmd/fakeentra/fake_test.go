//go:build entratest

package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"testing"
)

func TestDiscoveryAndGraph(t *testing.T) {
	f, err := NewFake(DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(f.CAPEM()) {
		t.Fatal("bad CA")
	}
	c := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}}
	cfg := DefaultConfig()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, f.URL()+"/"+cfg.Tenant+"/v2.0/.well-known/openid-configuration", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var doc struct{ Issuer string }
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	if want := f.URL() + "/" + cfg.Tenant + "/v2.0"; doc.Issuer != want {
		t.Fatalf("issuer %q, want %q", doc.Issuer, want)
	}
	out, err := f.Ctl([]string{"disable", "sam"})
	if err != nil || out == "" {
		t.Fatalf("disable: %q %v", out, err)
	}
	if _, err := f.Ctl([]string{"disable", "nobody"}); err == nil {
		t.Fatal("an unknown person must be refused")
	}
}
