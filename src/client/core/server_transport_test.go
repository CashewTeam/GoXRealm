package core

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestServerRouteFallbackPreservesHostAndDoesNotReplayWrites(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Original-Host", r.Host)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	authority := net.JoinHostPort("public.example.org", port)
	defer serverRoutes.Delete(authority)
	var dialer net.Dialer
	var directAttempts atomic.Int32
	tr := &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		if address == authority {
			return nil, io.EOF
		}
		if directAttempts.Add(1) == 1 {
			return nil, io.EOF
		}
		return dialer.DialContext(ctx, network, address)
	}}
	calls := 0
	client := &http.Client{Transport: &serverTransport{normal: tr, resolve: func(ctx context.Context, host string) *serverRoute {
		calls++
		return &serverRoute{ip: netip.MustParseAddr("127.0.0.1"), expires: time.Now().Add(time.Minute)}
	}}}
	url := "http://" + authority + "/api/v1/worlds"
	if _, err := client.Post(url, "text/plain", strings.NewReader("upload")); err == nil || calls != 0 {
		t.Fatal("a failed upload must not be replayed")
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		req, _ := http.NewRequest(method, url, nil)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.Header.Get("X-Original-Host") != authority || calls != 1 {
			t.Fatal("host changed or cached address was not reused")
		}
	}
	if directAttempts.Load() != 3 {
		t.Fatal("expected one retry on EOF and a cached HEAD request")
	}
	serverRoutes.Store(authority, &serverRoute{expires: time.Now().Add(-time.Minute)})
	if cachedRoute(authority) != nil {
		t.Fatal("expired route was retained")
	}
}

func TestPublicResolverFiltersAddressesAndTTL(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "10.1.2.3", "192.168.1.1", "100.64.0.1", "198.19.0.1", "169.254.1.2", "::1", "0.0.0.0"} {
		if usableIPv4(netip.MustParseAddr(ip)) {
			t.Errorf("accepted %s", ip)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"Status":0,"Answer":[{"type":1,"TTL":60,"data":"198.18.0.1"},{"type":1,"TTL":3600,"data":"1.1.1.1"}]}`)
	}))
	defer server.Close()
	route := queryPublicIPv4(context.Background(), server.URL, "public.example.org")
	if route == nil || route.ip.String() != "1.1.1.1" || time.Until(route.expires) > 5*time.Minute {
		t.Fatal("invalid DNS fallback or TTL")
	}
}
