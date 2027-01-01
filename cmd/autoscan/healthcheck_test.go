package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// runMainEnv makes the test binary run main, so that a test can check the
// exit code and the side effects of a real autoscan process.
const runMainEnv = "AUTOSCAN_TEST_RUN_MAIN"

// TestMain runs main directly when runMainEnv is set so subprocess tests can exercise the CLI entry point.
func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

// runHealthcheckProcess runs "autoscan --healthcheck args..." with home as
// the home directory. It returns the exit code and the output.
func runHealthcheckProcess(t *testing.T, home string, env []string, args ...string) (int, string) {
	t.Helper()
	return runProcess(t, home, env, append([]string{"--healthcheck"}, args...)...)
}

// runProcess executes the test binary in main mode with an isolated environment and returns exit code and output.
func runProcess(t *testing.T, home string, env []string, args ...string) (int, string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], args...)
	// Only these variables, so no AUTOSCAN_* value of the caller applies.
	// A test binary built with -cover prints a warning without GOCOVERDIR.
	cmd.Env = append([]string{runMainEnv + "=1", "HOME=" + home, "GOCOVERDIR=" + t.TempDir()}, env...)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output

	err := cmd.Run()
	if exitErr := new(exec.ExitError); err != nil && !errors.As(err, &exitErr) {
		t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), output.String()
}

// writeTestConfig writes content to a temporary config.yml file and returns its path.
func writeTestConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// listenTest serves handler on address and returns the port.
func listenTest(t *testing.T, address string, handler http.HandlerFunc) string {
	t.Helper()
	ln, err := net.Listen("tcp", address)
	if err != nil {
		t.Skipf("cannot listen on %s: %v", address, err)
	}
	srv := &httptest.Server{Listener: ln, Config: &http.Server{Handler: handler}}
	srv.Start()
	t.Cleanup(srv.Close)
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

// healthOnly answers like the server: 200 for GET /health without
// authentication, and 503 for /status.
func healthOnly(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || r.URL.Path != "/health" {
		rw.WriteHeader(http.StatusServiceUnavailable)
	}
}

// TestHealthcheckFindsListenAddress verifies healthcheck probes IPv4, IPv6, wildcard, and explicit-port listeners.
func TestHealthcheckFindsListenAddress(t *testing.T) {
	for name, tc := range map[string]struct {
		listen string
		config string // %s is the port of the server
	}{
		"no host":                {":0", "port: %s\n"},
		"empty host":             {":0", "port: %s\nhost: ['']\n"},
		"IPv4 wildcard":          {"0.0.0.0:0", "port: %s\nhost: [0.0.0.0]\n"},
		"IPv6 wildcard":          {"[::]:0", "port: %s\nhost: ['::']\n"},
		"wildcard with port":     {":0", "port: 1\nhost: ['0.0.0.0:%s']\n"},
		"specific IPv4":          {"127.0.0.2:0", "port: %s\nhost: [127.0.0.2]\n"},
		"specific IPv4 and port": {"127.0.0.2:0", "port: 1\nhost: ['127.0.0.2:%s']\n"},
		"specific IPv6":          {"[::1]:0", "port: %s\nhost: ['::1']\n"},
		"specific IPv6 and port": {"[::1]:0", "port: 1\nhost: ['[::1]:%s']\n"},
	} {
		t.Run(name, func(t *testing.T) {
			port := listenTest(t, tc.listen, healthOnly)
			path := writeTestConfig(t, fmt.Sprintf(tc.config, port))

			if err := healthcheck(t.Context(), path); err != nil {
				t.Errorf("healthcheck: %v", err)
			}
			if code, output := runHealthcheckProcess(t, t.TempDir(), nil, "--config", path); code != 0 {
				t.Errorf("exit code = %d, want 0, output: %s", code, output)
			}
		})
	}
}

// The server accepts a service name as the port, but a test cannot listen on
// port 80, so this test checks only the URL.
func TestHealthURLResolvesServiceName(t *testing.T) {
	for listen, want := range map[string]string{
		"[::1]:http": "http://[::1]:80/health",
		"[::]:http":  "http://127.0.0.1:80/health",
		":http":      "http://127.0.0.1:80/health",
	} {
		if got, err := healthURL(t.Context(), listen); err != nil || got != want {
			t.Errorf("healthURL(%q) = %q, %v, want %q", listen, got, err, want)
		}
	}
}

// Go never uses a proxy for a loopback address, so this test needs another
// address of this machine.
func TestHealthcheckIgnoresProxy(t *testing.T) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(addrs, func(addr net.Addr) bool {
		ipNet, ok := addr.(*net.IPNet)
		return ok && ipNet.IP.To4() != nil && !ipNet.IP.IsLoopback()
	})
	if i < 0 {
		t.Skip("this machine has only loopback addresses")
	}
	host, _, _ := strings.Cut(addrs[i].String(), "/")

	port := listenTest(t, net.JoinHostPort(host, "0"), healthOnly)
	path := writeTestConfig(t, fmt.Sprintf("port: %s\nhost: [%s]\n", port, host))
	env := []string{"HTTP_PROXY=http://127.0.0.1:1"}
	if code, output := runHealthcheckProcess(t, t.TempDir(), env, "--config", path); code != 0 {
		t.Errorf("exit code = %d, want 0, output: %s", code, output)
	}
}

// TestHealthcheckFailsWithoutHealthyAnswer verifies non-200 statuses, redirects, and timeouts fail within Docker's
// 10s healthcheck budget.
func TestHealthcheckFailsWithoutHealthyAnswer(t *testing.T) {
	t.Parallel()
	for name, handler := range map[string]http.HandlerFunc{
		"error status": func(rw http.ResponseWriter, _ *http.Request) { rw.WriteHeader(http.StatusInternalServerError) },
		"other 2xx":    func(rw http.ResponseWriter, _ *http.Request) { rw.WriteHeader(http.StatusNoContent) },
		"redirect to a page that works": func(rw http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/health" {
				http.Redirect(rw, r, "/login", http.StatusFound)
			}
		},
		"timeout": func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			port := listenTest(t, "127.0.0.1:0", handler)
			path := writeTestConfig(t, fmt.Sprintf("port: %s\n", port))

			start := time.Now()
			expectUnhealthy(t, "--config", path)
			if elapsed := time.Since(start); elapsed >= 9*time.Second {
				t.Errorf("check took %v, want less than the 10s timeout of Docker", elapsed)
			}
		})
	}
}

// TestHealthcheckChecksEveryHost verifies healthcheck fails and names the unreachable host when one listener is down.
func TestHealthcheckChecksEveryHost(t *testing.T) {
	port := listenTest(t, "127.0.0.1:0", healthOnly)
	// Nothing listens on the second address.
	path := writeTestConfig(t, fmt.Sprintf("port: %s\nhost: [127.0.0.1, 127.0.0.2]\n", port))

	if err := healthcheck(t.Context(), path); err == nil || !strings.Contains(err.Error(), "127.0.0.2") {
		t.Errorf("healthcheck = %v, want the address that does not answer", err)
	}
	output := expectUnhealthy(t, "--config", path)
	if !strings.Contains(output, "127.0.0.2") {
		t.Errorf("output = %q, want the address that does not answer", output)
	}
}

// TestHealthcheckHealthyWhileServerWaitsForConfig verifies a missing or empty config exits healthy immediately.
func TestHealthcheckHealthyWhileServerWaitsForConfig(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "config.yml")
	for name, path := range map[string]string{
		"missing": missing,
		"empty":   writeTestConfig(t, ""),
	} {
		start := time.Now()
		if code, output := runHealthcheckProcess(t, t.TempDir(), nil, "--config", path); code != 0 || output != "" {
			t.Errorf("%s config: exit code = %d, output = %q, want 0 and no output", name, code, output)
		}
		if elapsed := time.Since(start); elapsed >= 4*time.Second {
			t.Errorf("%s config: check took %v, want no wait for the file", name, elapsed)
		}
	}
}

// The configs point to a server that answers, so only the config can make
// the check fail.
func TestHealthcheckRejectsInvalidConfigWithoutItsValues(t *testing.T) {
	port := listenTest(t, "127.0.0.1:0", healthOnly)
	const secret = "s3cret"
	for name, config := range map[string]string{
		"not decodable":  "authentication: " + secret + "\n",
		"duration":       "scan-delay: " + secret + "\n",
		"unknown key":    secret + ": 1\n",
		"no host":        "host: []\n",
		"host port":      "host: ['127.0.0.1:" + secret + "']\n",
		"host name":      "host: ['" + secret + " x']\n",
		"trigger name":   "triggers: {sonarr: [{name: /" + secret + "}]}\n",
		"target URL":     "targets: {plex: [{url: 'ftp://user:" + secret + "@plex', token: " + secret + "}]}\n",
		"webhook rule":   "triggers: {sonarr: [{name: sonarr, rewrite: [{from: '(" + secret + "'}]}]}\n",
		"inotify config": "triggers: {inotify: [{paths: [{path: '', rewrite: [{from: " + secret + "}]}]}]}\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := writeTestConfig(t, fmt.Sprintf("port: %s\n%s", port, config))
			if err := healthcheck(t.Context(), path); !errors.Is(err, errInvalidConfig) {
				t.Errorf("healthcheck = %v, want the redacted config error", err)
			}
			output := expectUnhealthy(t, "--config", path)
			if !strings.Contains(output, errInvalidConfig.Error()) {
				t.Errorf("output = %q, want the config error", output)
			}
			if strings.Contains(output, secret) {
				t.Errorf("output = %q, want no value from the config", output)
			}
		})
	}
}

// TestHealthcheckFailsIfConfigCannotBeRead verifies unreadable config paths fail with an open-config error.
func TestHealthcheckFailsIfConfigCannotBeRead(t *testing.T) {
	// The parent of this path is a file, so the server stops with an error.
	path := filepath.Join(writeTestConfig(t, "port: 1\n"), "config.yml")
	if err := healthcheck(t.Context(), path); err == nil || !strings.Contains(err.Error(), "open config") {
		t.Errorf("healthcheck = %v, want an open error", err)
	}
	expectUnhealthy(t, "--config", path)
}

// TestHealthcheckUsesDefaultConfigWithoutSideEffects verifies default config lookup creates no directories or files
// and validates existing default config.
func TestHealthcheckUsesDefaultConfigWithoutSideEffects(t *testing.T) {
	home := t.TempDir()
	configHome := filepath.Join(home, "xdg")
	// os.UserConfigDir uses HOME on darwin and XDG_CONFIG_HOME on Linux.
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", configHome)
	userConfigDir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"XDG_CONFIG_HOME=" + configHome}
	if got, want := healthcheckConfigPath(), filepath.Join(getBinaryPath(), "config.yml"); got != want {
		t.Errorf("missing config directory: got %q, want %q", got, want)
	}

	if code, output := runHealthcheckProcess(t, home, env); code != 0 {
		t.Errorf("exit code without config = %d, want 0, output: %s", code, output)
	}
	if files := listFiles(t, home); len(files) != 0 {
		t.Fatalf("check without config created %v", files)
	}

	dir := filepath.Join(userConfigDir, "autoscan")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	port := listenTest(t, "127.0.0.1:0", healthOnly)
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), fmt.Appendf(nil, "port: %s\n", port), 0o600); err != nil {
		t.Fatal(err)
	}
	before := listFiles(t, home)
	if code, output := runHealthcheckProcess(t, home, env); code != 0 {
		t.Errorf("exit code with default config = %d, want 0, output: %s", code, output)
	}
	if after := listFiles(t, home); !slices.Equal(after, before) {
		t.Errorf("files after the check = %v, want %v", after, before)
	}

	// An invalid config proves that the check reads this file.
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte("host: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := healthcheck(t.Context(), ""); !errors.Is(err, errInvalidConfig) {
		t.Errorf("default config: got %v, want invalid config", err)
	}
	if code, _ := runHealthcheckProcess(t, home, env); code == 0 {
		t.Error("exit code with an invalid default config = 0, want a failure")
	}
}

// expectUnhealthy runs healthcheck in a subprocess, asserts exit code 1 with an unhealthy prefix, and returns output.
func expectUnhealthy(t *testing.T, args ...string) string {
	t.Helper()
	code, output := runHealthcheckProcess(t, t.TempDir(), nil, args...)
	if code != 1 || !strings.Contains(output, "autoscan: unhealthy: ") {
		t.Errorf("exit code = %d, output = %q, want 1 and a message", code, output)
	}
	return output
}

// listFiles returns every path below dir.
func listFiles(t *testing.T, dir string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error {
		if path != dir {
			files = append(files, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// TestHealthcheckReportsHTTPStatus verifies healthcheck reports non-200 HTTP status codes and context cancellation.
func TestHealthcheckReportsHTTPStatus(t *testing.T) {
	port := listenTest(t, "127.0.0.1:0", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	path := writeTestConfig(t, "port: "+port+"\n")
	if err := healthcheck(t.Context(), path); err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Errorf("healthcheck = %v, want the HTTP failure", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := healthcheck(ctx, path); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled healthcheck = %v, want cancellation", err)
	}
}
