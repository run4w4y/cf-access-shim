package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
)

var version = "dev"

type routeSpec struct {
	addrEnv     string
	portEnv     string
	defaultPort string
}

var routeSpecs = []routeSpec{
	{"NOMAD_ADDR", "CF_ACCESS_SHIM_NOMAD_PORT", "14646"},
	{"VAULT_ADDR", "CF_ACCESS_SHIM_VAULT_PORT", "18200"},
	{"CONSUL_HTTP_ADDR", "CF_ACCESS_SHIM_CONSUL_PORT", "18501"},
}

const usageText = `Usage: cf-access-shim [-- <command> [args...]]

Local loopback reverse proxy that attaches Cloudflare Access service-token
headers (CF-Access-Client-Id and CF-Access-Client-Secret) for CLIs without
custom HTTP header support.

Modes:
  cf-access-shim -- <command> [args...]   Start ephemeral loopback listeners,
                                          rewrite *_ADDR for <command>, and
                                          exit with its status code.
  cf-access-shim                          Run in the foreground on fixed ports
                                          and print shell export statements.

Flags:
  -h, --help      Show this help message
  -v, --version   Print version and exit

Environment:
  CF_ACCESS_CLIENT_ID         Cloudflare Access service token client ID (required)
  CF_ACCESS_CLIENT_SECRET     Cloudflare Access service token secret (required)
  NOMAD_ADDR                  Upstream Nomad URL   (default port: 14646, CF_ACCESS_SHIM_NOMAD_PORT)
  VAULT_ADDR                  Upstream Vault URL   (default port: 18200, CF_ACCESS_SHIM_VAULT_PORT)
  CONSUL_HTTP_ADDR            Upstream Consul URL  (default port: 18501, CF_ACCESS_SHIM_CONSUL_PORT)
`

func resolvedVersion() string {
	if version != "" && version != "dev" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

func newProxy(rawURL, cfID, cfSecret string) (*httputil.ReverseProxy, error) {
	target, err := url.Parse(rawURL)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		return nil, fmt.Errorf("invalid upstream URL %q", rawURL)
	}
	return &httputil.ReverseProxy{
		FlushInterval: -1,
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.Host = target.Host
			r.Out.Header.Set("CF-Access-Client-Id", cfID)
			r.Out.Header.Set("CF-Access-Client-Secret", cfSecret)
		},
	}, nil
}

func startRoute(spec routeSpec, ephemeral bool, cfID, cfSecret string) (string, *http.Server, error) {
	rawURL := strings.TrimSpace(os.Getenv(spec.addrEnv))
	if rawURL == "" {
		return "", nil, nil
	}
	proxy, err := newProxy(rawURL, cfID, cfSecret)
	if err != nil {
		return "", nil, fmt.Errorf("%s: %w", spec.addrEnv, err)
	}
	port := strings.TrimSpace(os.Getenv(spec.portEnv))
	if port == "" {
		if ephemeral {
			port = "0"
		} else {
			port = spec.defaultPort
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		return "", nil, fmt.Errorf("%s: listen 127.0.0.1:%s: %w", spec.addrEnv, port, err)
	}
	srv := &http.Server{Handler: proxy}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(os.Stderr, "cf-access-shim (%s): %v\n", spec.addrEnv, err)
		}
	}()
	return "http://" + ln.Addr().String(), srv, nil
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "-h", "--help":
			fmt.Fprint(stdout, usageText)
			return 0
		case "-v", "--version":
			fmt.Fprintf(stdout, "cf-access-shim %s\n", resolvedVersion())
			return 0
		}
	}
	var cmdArgs []string
	if len(args) > 0 {
		if args[0] != "--" || len(args) < 2 {
			fmt.Fprint(stderr, usageText)
			return 2
		}
		cmdArgs = args[1:]
	}

	cfID := os.Getenv("CF_ACCESS_CLIENT_ID")
	cfSecret := os.Getenv("CF_ACCESS_CLIENT_SECRET")
	if cfID == "" || cfSecret == "" {
		fmt.Fprintln(stderr, "cf-access-shim: set CF_ACCESS_CLIENT_ID and CF_ACCESS_CLIENT_SECRET in the environment")
		return 1
	}

	overrides := make(map[string]string)
	var servers []*http.Server
	defer func() {
		for _, srv := range servers {
			_ = srv.Close()
		}
	}()

	for _, spec := range routeSpecs {
		localAddr, srv, err := startRoute(spec, len(cmdArgs) > 0, cfID, cfSecret)
		if err != nil {
			fmt.Fprintf(stderr, "cf-access-shim: %v\n", err)
			return 1
		}
		if srv == nil {
			continue
		}
		overrides[spec.addrEnv] = localAddr
		servers = append(servers, srv)
	}
	if len(servers) == 0 {
		fmt.Fprintln(stderr, "cf-access-shim: set at least one of NOMAD_ADDR, VAULT_ADDR, or CONSUL_HTTP_ADDR")
		return 1
	}

	if len(cmdArgs) == 0 {
		for _, spec := range routeSpecs {
			if addr, ok := overrides[spec.addrEnv]; ok {
				fmt.Fprintf(stdout, "export %s=%s\n", spec.addrEnv, addr)
			}
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		<-ctx.Done()
		return 0
	}

	env := make([]string, 0, len(os.Environ())+len(overrides))
	for _, kv := range os.Environ() {
		if key, _, ok := strings.Cut(kv, "="); ok {
			if _, replaced := overrides[key]; replaced {
				continue
			}
		}
		env = append(env, kv)
	}
	for k, v := range overrides {
		env = append(env, k+"="+v)
	}

	cmd := exec.Command(cmdArgs[0], cmdArgs[1:]...)
	cmd.Env = env
	cmd.Stdin = os.Stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(stderr, "cf-access-shim: %v\n", err)
		return 1
	}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case sig := <-sigCh:
				if sig == syscall.SIGTERM && cmd.Process != nil {
					_ = cmd.Process.Signal(sig)
				}
			case <-done:
				return
			}
		}
	}()

	err := cmd.Wait()
	signal.Stop(sigCh)
	close(done)

	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode()
		}
		fmt.Fprintf(stderr, "cf-access-shim: %v\n", err)
		return 1
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
