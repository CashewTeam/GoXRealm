package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

var fakeIPv4 = netip.MustParsePrefix("198.18.0.0/15")

// Only send public DNS names to DoH, never IP literals or local discovery names.
func fakeServerDNS(ctx context.Context, host string) bool {
	if !publicServerDomain.MatchString(host) || len(host) > 253 {
		return false
	}
	for _, suffix := range []string{".local", ".localhost", ".lan", ".internal", ".home", ".arpa", ".test", ".invalid", ".onion"} {
		if strings.HasSuffix(host, suffix) {
			return false
		}
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
	if err != nil || len(ips) == 0 {
		return false
	}
	for _, ip := range ips {
		if !fakeIPv4.Contains(ip.Unmap()) {
			return false
		}
	}
	return true
}

type serverRoute struct {
	ip      netip.Addr
	expires time.Time
}

// Key by original authority so different ports on one domain remain independent.
var serverRoutes sync.Map
var pendingLookups singleflight.Group

func cachedRoute(authority string) *serverRoute {
	value, ok := serverRoutes.Load(authority)
	if !ok {
		return nil
	}
	route := value.(*serverRoute)
	if time.Now().Before(route.expires) {
		return route
	}
	serverRoutes.CompareAndDelete(authority, route)
	return nil
}

var dohClient = &http.Client{
	Timeout:       2 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func usableIPv4(ip netip.Addr) bool {
	if !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() || fakeIPv4.Contains(ip) {
		return false
	}
	octets := ip.As4()
	shared := octets[0] == 100 && octets[1] >= 64 && octets[1] <= 127
	return !shared && octets[0] != 0 && octets[0] < 240
}

func queryPublicIPv4(ctx context.Context, endpoint, host string) *serverRoute {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?type=A&name="+url.QueryEscape(host), nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "application/dns-json")
	resp, err := dohClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var result struct {
		Status int
		Answer []struct {
			Type int
			TTL  uint32
			Data string
		}
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&result) != nil || result.Status != 0 {
		return nil
	}
	for _, answer := range result.Answer {
		if answer.Type != 1 {
			continue
		}
		ip, err := netip.ParseAddr(answer.Data)
		if err != nil || !usableIPv4(ip) {
			continue
		}
		ttl := min(time.Duration(answer.TTL)*time.Second, 5*time.Minute)
		return &serverRoute{ip: ip, expires: time.Now().Add(ttl)}
	}
	return nil
}

func resolveFakeServer(ctx context.Context, host string) *serverRoute {
	if !fakeServerDNS(ctx, host) {
		return nil
	}
	// Concurrent cover downloads share a bounded query, but each caller may cancel.
	result := pendingLookups.DoChan(host, func() (any, error) {
		for _, endpoint := range []string{"https://dns.google/resolve", "https://cloudflare-dns.com/dns-query"} {
			if route := queryPublicIPv4(context.Background(), endpoint, host); route != nil {
				return route, nil
			}
		}
		return nil, nil
	})
	select {
	case <-ctx.Done():
		return nil
	case answer := <-result:
		route, _ := answer.Val.(*serverRoute)
		return route
	}
}

type serverTransport struct {
	normal  *http.Transport
	resolve func(context.Context, string) *serverRoute
}

func retryableServerFailure(resp *http.Response, err error) bool {
	if err != nil {
		var netErr net.Error
		return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &netErr)
	}
	switch resp.StatusCode {
	case 501, 502, 503, 504:
		return true
	}
	return false
}

// The tunnel can accept TCP and close the first connection before sending
// any headers. Retry only that case, never replay a body or a partial download.
func (t *serverTransport) readDirect(req *http.Request, route *serverRoute) (*http.Response, error) {
	resp, err := t.direct(req, route)
	if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return resp, err
	}
	select {
	case <-req.Context().Done():
		return nil, req.Context().Err()
	case <-time.After(100 * time.Millisecond):
		return t.direct(req, route)
	}
}

// Keep the original URL, Host, SNI and certificate validation. Only the TCP
// destination changes. Never share an idle connection across DNS generations.
func (t *serverTransport) direct(req *http.Request, route *serverRoute) (*http.Response, error) {
	tr := t.normal.Clone()
	tr.Proxy = nil
	tr.DisableKeepAlives = true
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		_, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		return t.normal.DialContext(ctx, network, net.JoinHostPort(route.ip.String(), port))
	}
	return tr.RoundTrip(req)
}

func (t *serverTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	authority := strings.ToLower(req.URL.Host)
	safe := (req.Method == http.MethodGet || req.Method == http.MethodHead) && (req.Body == nil || req.Body == http.NoBody)
	if route := cachedRoute(authority); route != nil {
		resp, err := t.direct(req, route)
		if !retryableServerFailure(resp, err) || req.Context().Err() != nil {
			return resp, err
		}
		serverRoutes.CompareAndDelete(authority, route)
		if !safe {
			return resp, err
		}
		if resp != nil {
			resp.Body.Close()
		}
	}
	resp, err := t.normal.RoundTrip(req)
	if !safe || req.Context().Err() != nil || !retryableServerFailure(resp, err) {
		return resp, err
	}
	route := t.resolve(req.Context(), strings.ToLower(req.URL.Hostname()))
	if route == nil {
		return resp, err
	}
	if resp != nil {
		resp.Body.Close()
	}
	resp, err = t.readDirect(req, route)
	if err != nil {
		return nil, err
	}
	if (resp.StatusCode == http.StatusSwitchingProtocols || resp.StatusCode/100 == 2) && time.Now().Before(route.expires) {
		serverRoutes.Store(authority, route)
		time.AfterFunc(time.Until(route.expires), func() { serverRoutes.CompareAndDelete(authority, route) })
	}
	return resp, err
}

func withServerRoutes(tr *http.Transport) http.RoundTripper {
	return &serverTransport{normal: tr, resolve: resolveFakeServer}
}

var serverHTTPTransport = withServerRoutes(http.DefaultTransport.(*http.Transport).Clone())

// NewServerHTTPClient shares the same route as the WebSocket and asset clients.
func NewServerHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: serverHTTPTransport}
}
