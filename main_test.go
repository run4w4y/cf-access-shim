package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNewProxyValidation(t *testing.T) {
	for _, bad := range []string{"", "not-a-url", "ftp://example.com", "https://", "://missing"} {
		if _, err := newProxy(bad, "id", "secret"); err == nil {
			t.Errorf("newProxy(%q): expected error, got nil", bad)
		}
	}
	if _, err := newProxy("https://nomad.example.com", "id", "secret"); err != nil {
		t.Fatalf("newProxy valid URL: %v", err)
	}
}

func TestProxyAttachesAccessHeadersAndPreservesRequest(t *testing.T) {
	var gotMethod, gotPath, gotQuery, gotBody, gotID, gotSecret, gotToken, gotHost string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotBody = string(body)
		gotID = r.Header.Get("CF-Access-Client-Id")
		gotSecret = r.Header.Get("CF-Access-Client-Secret")
		gotToken = r.Header.Get("X-Nomad-Token")
		gotHost = r.Host
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("proxied-ok"))
	}))
	defer upstream.Close()

	t.Setenv("NOMAD_ADDR", upstream.URL)
	t.Setenv("CF_ACCESS_SHIM_NOMAD_PORT", "")

	localAddr, srv, err := startRoute(routeSpecs[0], true, "client-id", "client-secret")
	if err != nil {
		t.Fatalf("startRoute: %v", err)
	}
	defer srv.Close()

	req, err := http.NewRequest(http.MethodPost, localAddr+"/v1/jobs?namespace=default", strings.NewReader("payload"))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("X-Nomad-Token", "native-token")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusCreated || string(respBody) != "proxied-ok" {
		t.Fatalf("unexpected response: %d %q", resp.StatusCode, respBody)
	}
	if gotMethod != http.MethodPost || gotPath != "/v1/jobs" || gotQuery != "namespace=default" || gotBody != "payload" {
		t.Fatalf("unexpected upstream request: %s %s?%s body=%q", gotMethod, gotPath, gotQuery, gotBody)
	}
	if gotID != "client-id" || gotSecret != "client-secret" {
		t.Fatalf("missing CF Access headers: id=%q secret=%q", gotID, gotSecret)
	}
	if gotToken != "native-token" {
		t.Fatalf("missing native token header: %q", gotToken)
	}
	if gotHost != strings.TrimPrefix(upstream.URL, "http://") {
		t.Fatalf("unexpected Host header: got %q, want %q", gotHost, strings.TrimPrefix(upstream.URL, "http://"))
	}
}

func TestRunHelpAndInvalidArgs(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := run([]string{"--help"}, &out, &errBuf); code != 0 {
		t.Fatalf("--help exit = %d, want 0", code)
	}
	if !strings.Contains(out.String(), "Usage: cf-access-shim") {
		t.Fatalf("expected usage text on stdout, got %q", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := run([]string{"--"}, &out, &errBuf); code != 2 {
		t.Fatalf("bare -- exit = %d, want 2", code)
	}
}

func TestRunVersion(t *testing.T) {
	orig := version
	t.Cleanup(func() { version = orig })

	version = "dev"
	var out, errBuf bytes.Buffer
	if code := run([]string{"-v"}, &out, &errBuf); code != 0 {
		t.Fatalf("-v exit = %d, want 0", code)
	}
	if strings.TrimSpace(out.String()) != "cf-access-shim dev" {
		t.Fatalf("unexpected default version output: %q", out.String())
	}

	version = "v0.1.0"
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"--version"}, &out, &errBuf); code != 0 {
		t.Fatalf("--version exit = %d, want 0", code)
	}
	if strings.TrimSpace(out.String()) != "cf-access-shim v0.1.0" {
		t.Fatalf("unexpected overridden version output: %q", out.String())
	}
}

func TestRunMissingEnv(t *testing.T) {
	t.Setenv("CF_ACCESS_CLIENT_ID", "")
	t.Setenv("CF_ACCESS_CLIENT_SECRET", "")
	t.Setenv("NOMAD_ADDR", "")
	t.Setenv("VAULT_ADDR", "")
	t.Setenv("CONSUL_HTTP_ADDR", "")

	var out, errBuf bytes.Buffer
	if code := run([]string{"--", "true"}, &out, &errBuf); code != 1 {
		t.Fatalf("missing creds exit = %d, want 1", code)
	}

	t.Setenv("CF_ACCESS_CLIENT_ID", "id")
	t.Setenv("CF_ACCESS_CLIENT_SECRET", "secret")
	errBuf.Reset()
	if code := run([]string{"--", "true"}, &out, &errBuf); code != 1 {
		t.Fatalf("missing addr exit = %d, want 1", code)
	}
}

func TestRunWrapsCommandAndPropagatesExitCode(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("CF-Access-Client-Id") != "id-1" || r.Header.Get("CF-Access-Client-Secret") != "sec-1" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	t.Setenv("CF_ACCESS_CLIENT_ID", "id-1")
	t.Setenv("CF_ACCESS_CLIENT_SECRET", "sec-1")
	t.Setenv("NOMAD_ADDR", upstream.URL)
	t.Setenv("VAULT_ADDR", "")
	t.Setenv("CONSUL_HTTP_ADDR", "")
	t.Setenv("CF_ACCESS_SHIM_NOMAD_PORT", "")

	var out, errBuf bytes.Buffer
	code := run([]string{"--", "sh", "-c", `printf '%s' "$NOMAD_ADDR"`}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%q)", code, errBuf.String())
	}
	rewritten := out.String()
	if !strings.HasPrefix(rewritten, "http://127.0.0.1:") || rewritten == upstream.URL {
		t.Fatalf("expected rewritten loopback NOMAD_ADDR, got %q", rewritten)
	}

	out.Reset()
	errBuf.Reset()
	code = run([]string{"--", "sh", "-c", "exit 42"}, &out, &errBuf)
	if code != 42 {
		t.Fatalf("expected exit 42, got %d", code)
	}
}
