package cfprobe

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDownloadToFileRejectsIncompleteAndOversizedBodies(t *testing.T) {
	for _, tt := range []struct {
		name      string
		body      string
		chunked   bool
		truncated bool
		wantError bool
	}{
		{name: "exact limit", body: "data"},
		{name: "known oversized body", body: "too large", wantError: true},
		{name: "streamed oversized body", body: "too large", chunked: true, wantError: true},
		{name: "empty body", wantError: true},
		{name: "truncated body", body: "da", truncated: true, wantError: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tt.truncated {
					w.Header().Set("Content-Length", "3")
				} else if !tt.chunked {
					w.Header().Set("Content-Length", strconv.Itoa(len(tt.body)))
				}
				if tt.chunked {
					w.(http.Flusher).Flush()
				}
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()
			dest := filepath.Join(t.TempDir(), "update.bin")
			if err := os.WriteFile(dest, []byte("previous binary"), 0o600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			err := downloadToFileWithLimit(ctx, server.Client(), server.URL, dest, 4)
			if (err != nil) != tt.wantError {
				t.Fatalf("error=%v, want error=%v", err, tt.wantError)
			}
			want := tt.body
			if tt.wantError {
				want = "previous binary"
			}
			data, err := os.ReadFile(dest)
			if err != nil || string(data) != want {
				t.Fatalf("binary=%q error=%v, want %q", data, err, want)
			}
			if _, err := os.Stat(dest + ".download"); !os.IsNotExist(err) {
				t.Fatalf("temporary download left behind: %v", err)
			}
		})
	}
}

func TestNormalizeUpdateDNSServer(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"223.5.5.5", "223.5.5.5:53"},
		{"223.5.5.5:5353", "223.5.5.5:5353"},
		{"2606:4700:4700::1111", "[2606:4700:4700::1111]:53"},
		{"[2606:4700:4700::1111]:53", "[2606:4700:4700::1111]:53"},
		{"dns.example.com", "dns.example.com:53"},
		{" 1.1.1.1 ", "1.1.1.1:53"},
	}
	for _, tt := range tests {
		if got := normalizeUpdateDNSServer(tt.in); got != tt.want {
			t.Fatalf("normalizeUpdateDNSServer(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestUpdateResolverServersEnvOverride(t *testing.T) {
	t.Setenv(updateDNSServerEnv, "192.0.2.1")
	servers := updateResolverServers()
	if servers[0] != "192.0.2.1:53" {
		t.Fatalf("servers[0] = %q, want %q", servers[0], "192.0.2.1:53")
	}
	if len(servers) != len(updateDNSServers)+1 {
		t.Fatalf("servers len = %d, want %d", len(servers), len(updateDNSServers)+1)
	}
	t.Setenv(updateDNSServerEnv, "")
	if got := updateResolverServers(); len(got) != len(updateDNSServers) {
		t.Fatalf("servers len = %d, want %d", len(got), len(updateDNSServers))
	}
}

func TestUsePublicDNSResolver(t *testing.T) {
	t.Setenv(updateDNSServerEnv, "")
	if usePublicDNSResolver(Config{}) {
		t.Fatal("usePublicDNSResolver() = true, want false without ghproxy")
	}
	if !usePublicDNSResolver(Config{UpdateProxy: "https://gh-proxy.example.com"}) {
		t.Fatal("usePublicDNSResolver() = false, want true with ghproxy")
	}
	t.Setenv(updateDNSServerEnv, "223.5.5.5")
	if !usePublicDNSResolver(Config{}) {
		t.Fatal("usePublicDNSResolver() = false, want true with env override")
	}
}

func TestDownloadToFile(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("echo ok"))
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	dest := filepath.Join(t.TempDir(), "cf-probe-update.bin")
	if err := downloadToFile(ctx, server.Client(), server.URL+"/asset", dest); err != nil {
		t.Fatalf("downloadToFile() error = %v", err)
	}
	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if string(data) != "echo ok" {
		t.Fatalf("content = %q, want %q", data, "echo ok")
	}
	info, err := os.Stat(dest)
	if err != nil {
		t.Fatalf("Stat() error = %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o755 {
		t.Fatalf("mode = %o, want 755", info.Mode().Perm())
	}
}

func TestDownloadToFileHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	dest := filepath.Join(t.TempDir(), "cf-probe-update.bin")
	if err := downloadToFile(ctx, server.Client(), server.URL, dest); err == nil {
		t.Fatal("downloadToFile() expected error for http 404")
	}
}

// silentReportConn models a connection whose writes disappear without a TCP error.
type silentReportConn struct {
	net.Conn
	silent *atomic.Bool
}

func (c *silentReportConn) Write(p []byte) (int, error) {
	if c.silent.Load() {
		return len(p), nil
	}
	return c.Conn.Write(p)
}

func TestSharedReportHTTPClientRecoversFromSilentHTTP2Connection(t *testing.T) {
	for _, publicDNS := range []bool{false, true} {
		t.Run(strconv.FormatBool(publicDNS), func(t *testing.T) {
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				_, _ = io.WriteString(w, "ok")
			}))
			server.EnableHTTP2 = true
			server.StartTLS()
			defer server.Close()

			const timeout = 417 * time.Millisecond
			client := sharedReportHTTPClient(timeout, publicDNS)
			tr := client.Transport.(*http.Transport)
			defer func() {
				client.CloseIdleConnections()
				sharedClientsMu.Lock()
				delete(sharedClients, sharedClientKey{timeout: timeout, usePublicDNS: publicDNS})
				sharedClientsMu.Unlock()
			}()
			tr.Proxy = nil
			tr.TLSClientConfig = &tls.Config{RootCAs: server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs}
			// Scale enabled health checks down for a local test, but leave disabled checks
			// disabled so this exercises the missing-recovery regression.
			if tr.HTTP2 != nil && tr.HTTP2.SendPingTimeout > 0 && tr.HTTP2.PingTimeout > 0 {
				config := *tr.HTTP2
				config.SendPingTimeout = 150 * time.Millisecond
				config.PingTimeout = 100 * time.Millisecond
				tr.HTTP2 = &config
			}

			var silent atomic.Bool
			var dials atomic.Int32
			tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
				conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
				if err != nil {
					return nil, err
				}
				if dials.Add(1) == 1 {
					return &silentReportConn{Conn: conn, silent: &silent}, nil
				}
				return conn, nil
			}
			post := func() (string, error) {
				response, err := client.Post(server.URL, "application/json", strings.NewReader(`{}`))
				if err != nil {
					return "", err
				}
				defer response.Body.Close()
				_, err = io.Copy(io.Discard, response.Body)
				return response.Proto, err
			}
			if proto, err := post(); err != nil || proto != "HTTP/2.0" {
				t.Fatalf("initial report: protocol=%q error=%v", proto, err)
			}
			silent.Store(true)
			if _, err := post(); err == nil {
				t.Fatal("report on the silent connection unexpectedly succeeded")
			}
			deadline := time.Now().Add(3 * time.Second)
			for {
				proto, err := post()
				if err == nil {
					if proto != "HTTP/2.0" || dials.Load() < 2 {
						t.Fatalf("recovery: protocol=%q dials=%d", proto, dials.Load())
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("reports did not recover: dials=%d last error=%v", dials.Load(), err)
				}
				time.Sleep(20 * time.Millisecond)
			}
			before := dials.Load()
			if _, err := post(); err != nil {
				t.Fatalf("report after recovery: %v", err)
			}
			if dials.Load() != before {
				t.Fatal("healthy recovered connection was not reused")
			}
		})
	}
}
