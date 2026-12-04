package cfprobe

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

func TestSplitProbeTarget(t *testing.T) {
	tests := []struct {
		name     string
		target   string
		wantHost string
		wantPort int
	}{
		{name: "host default", target: "example.com", wantHost: "example.com", wantPort: defaultMetricsTCPPort},
		{name: "host port", target: "example.com:8443", wantHost: "example.com", wantPort: 8443},
		{name: "ipv6 bracket", target: "[2001:db8::1]:443", wantHost: "2001:db8::1", wantPort: 443},
		{name: "ipv6 default", target: "2001:db8::1", wantHost: "2001:db8::1", wantPort: defaultMetricsTCPPort},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			host, port, err := splitProbeTarget(tt.target, defaultMetricsTCPPort)
			if err != nil {
				t.Fatalf("splitProbeTarget returned error: %v", err)
			}
			if host != tt.wantHost || port != tt.wantPort {
				t.Fatalf("got %s:%d, want %s:%d", host, port, tt.wantHost, tt.wantPort)
			}
		})
	}
}

func resetDNSCacheForTest(t *testing.T) {
	t.Helper()
	oldLookup := lookupIP
	dnsCacheMu.Lock()
	dnsCache = map[string]dnsCacheEntry{}
	dnsCacheMu.Unlock()
	t.Cleanup(func() {
		lookupIP = oldLookup
		dnsCacheMu.Lock()
		dnsCache = map[string]dnsCacheEntry{}
		dnsCacheMu.Unlock()
	})
}

func TestResolveFirstIPCachesDNSForThirtyMinutes(t *testing.T) {
	resetDNSCacheForTest(t)
	calls := 0
	lookupIP = func(context.Context, string) ([]net.IPAddr, error) {
		calls++
		return []net.IPAddr{{IP: net.ParseIP("192.0.2.1")}}, nil
	}

	first, err := resolveFirstIP(context.Background(), "Example.COM", "")
	if err != nil {
		t.Fatalf("resolveFirstIP returned error: %v", err)
	}
	second, err := resolveFirstIP(context.Background(), "example.com", "")
	if err != nil {
		t.Fatalf("resolveFirstIP returned error: %v", err)
	}
	if first != "192.0.2.1" || second != "192.0.2.1" {
		t.Fatalf("got %q and %q, want cached 192.0.2.1", first, second)
	}
	if calls != 1 {
		t.Fatalf("lookup calls = %d, want 1", calls)
	}
	dnsCacheMu.RLock()
	entry := dnsCache["example.com"]
	dnsCacheMu.RUnlock()
	if !entry.expiresAt.After(time.Now().Add(29 * time.Minute)) {
		t.Fatalf("cache expires too soon: %s", entry.expiresAt)
	}
}

func TestResolveFirstIPRefreshesExpiredCache(t *testing.T) {
	resetDNSCacheForTest(t)
	dnsCacheMu.Lock()
	dnsCache["example.com"] = dnsCacheEntry{ip: "192.0.2.1", expiresAt: time.Now().Add(-time.Minute)}
	dnsCacheMu.Unlock()
	calls := 0
	lookupIP = func(context.Context, string) ([]net.IPAddr, error) {
		calls++
		return []net.IPAddr{{IP: net.ParseIP("192.0.2.2")}}, nil
	}

	got, err := resolveFirstIP(context.Background(), "example.com", "")
	if err != nil {
		t.Fatalf("resolveFirstIP returned error: %v", err)
	}
	if got != "192.0.2.2" {
		t.Fatalf("got %q, want refreshed 192.0.2.2", got)
	}
	if calls != 1 {
		t.Fatalf("lookup calls = %d, want 1", calls)
	}
}

func TestResolveFirstIPSkipsDNSForIPLiteral(t *testing.T) {
	resetDNSCacheForTest(t)
	calls := 0
	lookupIP = func(context.Context, string) ([]net.IPAddr, error) {
		calls++
		return nil, errors.New("unexpected dns lookup")
	}

	got, err := resolveFirstIP(context.Background(), "192.0.2.10", "")
	if err != nil {
		t.Fatalf("resolveFirstIP returned error: %v", err)
	}
	if got != "192.0.2.10" {
		t.Fatalf("got %q, want literal IP", got)
	}
	if calls != 0 {
		t.Fatalf("lookup calls = %d, want 0", calls)
	}
}

func TestResolveFirstIPFiltersBySourceFamily(t *testing.T) {
	resetDNSCacheForTest(t)
	lookupIP = func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{
			{IP: net.ParseIP("2001:db8::1")},
			{IP: net.ParseIP("192.0.2.1")},
		}, nil
	}

	got, err := resolveFirstIP(context.Background(), "example.com", "192.0.2.10")
	if err != nil {
		t.Fatalf("resolveFirstIP with IPv4 source returned error: %v", err)
	}
	if got != "192.0.2.1" {
		t.Fatalf("IPv4 source got %q, want 192.0.2.1", got)
	}
	got, err = resolveFirstIP(context.Background(), "example.com", "2001:db8::2")
	if err != nil {
		t.Fatalf("resolveFirstIP with IPv6 source returned error: %v", err)
	}
	if got != "2001:db8::1" {
		t.Fatalf("IPv6 source got %q, want 2001:db8::1", got)
	}
	// 未指定源 IP 时保持原行为：取 DNS 返回的第一个地址。
	got, err = resolveFirstIP(context.Background(), "example.com", "")
	if err != nil {
		t.Fatalf("resolveFirstIP without source returned error: %v", err)
	}
	if got != "2001:db8::1" {
		t.Fatalf("no source got %q, want first answer 2001:db8::1", got)
	}
}

func TestResolveFirstIPNoAddressForSourceFamily(t *testing.T) {
	resetDNSCacheForTest(t)
	lookupIP = func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("2001:db8::1")}}, nil
	}
	if _, err := resolveFirstIP(context.Background(), "example.com", "192.0.2.10"); err == nil {
		t.Fatal("expected no address for mismatched source family")
	}
}

func TestResolveFirstIPCacheIsolatedBySourceFamily(t *testing.T) {
	resetDNSCacheForTest(t)
	lookupIP = func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("192.0.2.1")}}, nil
	}
	got, err := resolveFirstIP(context.Background(), "example.com", "192.0.2.10")
	if err != nil {
		t.Fatalf("resolveFirstIP with IPv4 source returned error: %v", err)
	}
	if got != "192.0.2.1" {
		t.Fatalf("got %q, want 192.0.2.1", got)
	}

	// IPv6 查询不能命中刚缓存的 IPv4 结果，必须重新解析并拿到 IPv6 地址。
	calls := 0
	lookupIP = func(context.Context, string) ([]net.IPAddr, error) {
		calls++
		return []net.IPAddr{{IP: net.ParseIP("2001:db8::1")}}, nil
	}
	got, err = resolveFirstIP(context.Background(), "example.com", "2001:db8::2")
	if err != nil {
		t.Fatalf("resolveFirstIP with IPv6 source returned error: %v", err)
	}
	if got != "2001:db8::1" {
		t.Fatalf("got %q, want 2001:db8::1", got)
	}
	if calls != 1 {
		t.Fatalf("lookup calls = %d, want 1 (IPv6 cache must not reuse IPv4 entry)", calls)
	}
}

func TestTCPPingBindsSourceAddress(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("loopback listener unavailable: %v", err)
	}
	defer listener.Close()
	accepted := make(chan net.Addr, 1)
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		accepted <- conn.LocalAddr()
	}()

	ms, err := tcpPing(listener.Addr().String(), defaultMetricsTCPPort, time.Second, "127.0.0.1")
	if err != nil {
		t.Fatalf("tcpPing with source returned error: %v", err)
	}
	if ms < 1 {
		t.Fatalf("tcpPing returned %d ms, want >= 1", ms)
	}
	select {
	case addr := <-accepted:
		if got := addr.(*net.TCPAddr).IP.String(); got != "127.0.0.1" {
			t.Fatalf("accepted local IP = %q, want 127.0.0.1", got)
		}
	case <-time.After(time.Second):
		t.Fatal("listener did not accept the ping connection")
	}
}

func TestTCPPingRejectsInvalidSource(t *testing.T) {
	if _, err := tcpPing("127.0.0.1:1", defaultMetricsTCPPort, 100*time.Millisecond, "bad-ip"); err == nil {
		t.Fatal("expected invalid source IP to be rejected")
	}
	// 192.0.2.1 是 TEST-NET-1 地址，正常不会分配给本机；绑定失败说明源 IP 确实被使用。
	if _, err := tcpPing("127.0.0.1:1", defaultMetricsTCPPort, 100*time.Millisecond, "192.0.2.1"); err == nil {
		t.Fatal("expected unassigned source IP to fail to bind")
	}
}

func TestBuildProbeResultCalculatesLossFromFailedSamples(t *testing.T) {
	got := buildProbeResult(4, []int{40, 10, 20})
	if !got.OK {
		t.Fatal("expected probe result to be OK")
	}
	if got.RTTMs != 20 {
		t.Fatalf("RTTMs = %d, want 20", got.RTTMs)
	}
	if got.Loss != 25 {
		t.Fatalf("Loss = %d, want 25", got.Loss)
	}
}

func TestBuildProbeResultAllSamplesLost(t *testing.T) {
	got := buildProbeResult(4, nil)
	if got.OK {
		t.Fatal("expected probe result to be failed")
	}
	if got.RTTMs != -1 {
		t.Fatalf("RTTMs = %d, want -1", got.RTTMs)
	}
	if got.Loss != 100 {
		t.Fatalf("Loss = %d, want 100", got.Loss)
	}
}

func TestRollingProbeHistoryAggregatesTwoMinuteWindow(t *testing.T) {
	now := time.Unix(1000, 0)
	history := rollingProbeHistory{}
	results := []ProbeResult{
		{RTTMs: 10, Loss: 0, OK: true},
		{RTTMs: 20, Loss: 0, OK: true},
		{RTTMs: -1, Loss: 100, OK: false},
		{RTTMs: 30, Loss: 0, OK: true},
		{RTTMs: 100, Loss: 0, OK: true},
		{RTTMs: -1, Loss: 100, OK: false},
	}
	for i, result := range results {
		history.add(now.Add(time.Duration(i)*metricsProbeInterval), "example.com", result)
	}

	got := history.snapshot(now.Add(5 * metricsProbeInterval))
	if !got.OK {
		t.Fatal("expected rolling probe result to be OK")
	}
	if got.RTTMs != 25 {
		t.Fatalf("RTTMs = %d, want 25", got.RTTMs)
	}
	if got.Loss != 33 {
		t.Fatalf("Loss = %d, want 33", got.Loss)
	}
}

func TestRollingProbeHistoryKeepsSixSamples(t *testing.T) {
	now := time.Unix(1000, 0)
	history := rollingProbeHistory{}
	history.add(now, "example.com", ProbeResult{RTTMs: -1, Loss: 100, OK: false})
	for i := 1; i <= 6; i++ {
		history.add(now.Add(time.Duration(i)*metricsProbeInterval), "example.com", ProbeResult{RTTMs: i * 10, OK: true})
	}

	got := history.snapshot(now.Add(6 * metricsProbeInterval))
	if got.Loss != 0 {
		t.Fatalf("Loss = %d, want 0", got.Loss)
	}
	if len(history.samples) != metricsProbeWindowSampleCount {
		t.Fatalf("samples = %d, want %d", len(history.samples), metricsProbeWindowSampleCount)
	}
}

func TestRollingProbeHistoryUsesAvailableSamplesBeforeWindowIsFull(t *testing.T) {
	now := time.Unix(1000, 0)
	history := rollingProbeHistory{}
	history.add(now, "example.com", ProbeResult{RTTMs: 40, OK: true})
	history.add(now.Add(metricsProbeInterval), "example.com", ProbeResult{RTTMs: -1, Loss: 100, OK: false})

	got := history.snapshot(now.Add(metricsProbeInterval))
	if !got.OK {
		t.Fatal("expected available successful sample to produce an OK result")
	}
	if got.RTTMs != 40 {
		t.Fatalf("RTTMs = %d, want 40", got.RTTMs)
	}
	if got.Loss != 50 {
		t.Fatalf("Loss = %d, want 50", got.Loss)
	}
}
