package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/l3uddz/autoscan/processor"
)

// healthcheckTimeout limits all requests of one health check together.
// Docker stops a health check after 30 seconds by default, and a Compose
// file often sets 10 seconds.
const healthcheckTimeout = 5 * time.Second

// errInvalidConfig replaces the error of a config that the server rejects.
// That error can quote a value from the config, and Docker stores the output
// of a health check where docker inspect shows it.
var errInvalidConfig = errors.New("config is not valid, the autoscan log shows the reason at startup")

// healthcheck returns an error if the server that uses the config file at
// path is not healthy. It only reads that file and sends GET /health to each
// listen address. A missing or empty file is healthy, because the server
// then waits for the file and does not listen yet.
func healthcheck(ctx context.Context, path string) error {
	if path == "" {
		path = healthcheckConfigPath()
	}
	file, err := openConfig(path)
	if errors.Is(err, errConfigNotReady) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open config: %w", err)
	}
	defer file.Close()

	c, _, err := parseConfig(file)
	if err != nil || checkComponents(c) != nil {
		return errInvalidConfig
	}

	ctx, cancel := context.WithTimeout(ctx, healthcheckTimeout)
	defer cancel()
	for _, host := range c.Host {
		if err := probeHealth(ctx, listenAddr(host, c.Port)); err != nil {
			return err
		}
	}
	return nil
}

// checkComponents returns an error if the server cannot create its targets
// or triggers from c. It starts none of them.
func checkComponents(c config) error {
	_, targetsErr := buildTargets(c)
	_, watchersErr := newWatchers(c.Triggers.Inotify, nil)
	_, routerErr := getRouter(c, new(processor.Processor), nil)
	return errors.Join(targetsErr, watchersErr, routerErr)
}

// probeHealth sends GET /health to the server that listens on listen and
// returns an error unless it answers with HTTP 200.
func probeHealth(ctx context.Context, listen string) error {
	address, err := healthURL(ctx, listen)
	if err != nil {
		return errInvalidConfig
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, http.NoBody)
	if err != nil {
		return errInvalidConfig
	}

	client := http.Client{
		// The empty transport ignores HTTP_PROXY, which is for the targets.
		Transport: &http.Transport{},
		// /health never redirects, so a redirect is a wrong answer.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()

	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s returned HTTP %d, want 200", address, res.StatusCode)
	}
	return nil
}

// healthURL returns the URL of /health on the server that listens on listen.
func healthURL(ctx context.Context, listen string) (string, error) {
	host, service, err := net.SplitHostPort(listen)
	if err != nil {
		return "", err
	}
	// The server also accepts a service name such as "http", but a URL does not.
	port, err := net.DefaultResolver.LookupPort(ctx, "tcp", service)
	if err != nil {
		return "", err
	}
	// A wildcard address, also "::", accepts connections on IPv4 loopback.
	if host == "" || net.ParseIP(host).IsUnspecified() {
		host = "127.0.0.1"
	}

	address := url.URL{Scheme: "http", Host: net.JoinHostPort(host, strconv.Itoa(port)), Path: "/health"}
	return address.String(), nil
}

// healthcheckConfigPath returns the config file that the server uses if
// --config is not set. It creates no directory. If the user config directory
// does not exist, the server has no config file there either.
func healthcheckConfigPath() string {
	dir := findConfigDirectory(func(dir string) bool {
		info, err := os.Stat(dir)
		return err == nil && info.IsDir()
	})
	return filepath.Join(dir, configFileName)
}
