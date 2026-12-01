package scraper

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// TestIsGuardedIP exercises the direct-fetch address guard (ADR-033 section
// 4.4) directly, across every range it claims to cover plus their edges,
// IPv6 and IPv4-mapped-in-IPv6 forms, and public addresses that must be
// let through (so the guard can't pass by refusing everything).
func TestIsGuardedIP(t *testing.T) {
	tests := []struct {
		name string
		ip   string
		want bool
	}{
		{"IPv4 loopback", "127.0.0.1", true},
		{"IPv6 loopback", "::1", true},

		{"10.0.0.0/8 start", "10.0.0.0", true},
		{"10.0.0.0/8 middle", "10.1.2.3", true},
		{"10.0.0.0/8 end", "10.255.255.255", true},
		{"just below 10.0.0.0/8", "9.255.255.255", false},
		{"just above 10.0.0.0/8", "11.0.0.0", false},

		{"192.168.0.0/16 start", "192.168.0.0", true},
		{"192.168.0.0/16 end", "192.168.255.255", true},
		{"just below 192.168.0.0/16", "192.167.255.255", false},
		{"just above 192.168.0.0/16", "192.169.0.0", false},

		{"172.16.0.0/12 start", "172.16.0.0", true},
		{"172.16.0.0/12 end", "172.31.255.255", true},
		{"just below 172.16.0.0/12", "172.15.255.255", false},
		{"just above 172.16.0.0/12", "172.32.0.0", false},

		{"169.254.0.0/16 (link-local unicast) start", "169.254.0.0", true},
		{"169.254.0.0/16 (link-local unicast) end", "169.254.255.255", true},
		{"just below 169.254.0.0/16", "169.253.255.255", false},
		{"just above 169.254.0.0/16", "169.255.0.0", false},
		{"IPv6 link-local unicast", "fe80::1", true},

		{"IPv4 unspecified", "0.0.0.0", true},
		{"IPv6 unspecified", "::", true},

		{"0.0.0.0/8 (this network) middle", "0.0.0.1", true},
		{"0.0.0.0/8 (this network) end", "0.255.255.255", true},
		{"just above 0.0.0.0/8", "1.0.0.0", false},

		{"IPv4 link-local multicast", "224.0.0.1", true},
		{"just outside the IPv4 link-local multicast block", "224.0.1.0", false},
		{"IPv6 link-local multicast", "ff02::1", true},

		{"100.64.0.0/10 (CGNAT) start", "100.64.0.0", true},
		{"100.64.0.0/10 (CGNAT) end", "100.127.255.255", true},
		{"just below 100.64.0.0/10", "100.63.255.255", false},
		{"just above 100.64.0.0/10", "100.128.0.0", false},

		{"IPv6 unique local address (fc00::/7)", "fc00::1", true},

		{"IPv4-mapped IPv6 private address", "::ffff:10.0.0.1", true},
		{"IPv4-mapped IPv6 CGNAT address", "::ffff:100.64.0.1", true},

		{"public IPv4 (Google DNS)", "8.8.8.8", false},
		{"public IPv6 (Cloudflare)", "2606:4700::1", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ip := net.ParseIP(tt.ip)
			if ip == nil {
				t.Fatalf("net.ParseIP(%q) returned nil", tt.ip)
			}
			if got := isGuardedIP(ip); got != tt.want {
				t.Errorf("isGuardedIP(%s) = %v, want %v", tt.ip, got, tt.want)
			}
		})
	}
}

// TestDirect_RedirectToRefusedAddressIsRefused proves the address guard runs
// on redirect hops too (ADR-033 section 4.4: "a redirect to any of them →
// direct step refuses"), via the dialer's Control callback rather than a
// check on the original request's host alone.
//
// On Linux every address in 127.0.0.0/8 is loopback, so two local httptest
// servers can't be told apart by real private-ness; this test injects a
// guard (via the unexported newDirectClient) that refuses only server B's
// port, to prove the guard is consulted again for the redirect target.
func TestDirect_RedirectToRefusedAddressIsRefused(t *testing.T) {
	serverB, serverBCalls := newCountingServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, articleHTML)
	})
	bPort := serverB.URL[strings.LastIndex(serverB.URL, ":")+1:]

	serverA, serverACalls := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, serverB.URL+"/target", http.StatusFound)
	})

	refuseServerB := func(_ net.IP, port string) bool { return port == bPort }
	directClient := newDirectClient(refuseServerB)

	jina, _ := newCountingServer(t, statusHandler(http.StatusInternalServerError))
	wayback, _ := newCountingServer(t, bodyHandler(cdxNoSnapshotJSON))

	sc := New()
	sc.SetBaseURL(jina.URL + "/")
	sc.SetWaybackBaseURL(wayback.URL)
	sc.SetDirectClient(directClient)

	result, err := sc.Scrape(context.Background(), serverA.URL+"/start")
	if err == nil {
		t.Fatal("Scrape: expected an error, got nil")
	}
	if result == nil || result.OK {
		t.Fatalf("result = %+v, want non-nil with OK=false", result)
	}
	if !errors.Is(err, ErrScrapeFailed) {
		t.Errorf("errors.Is(err, ErrScrapeFailed) = false; err = %v", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "direct:") {
		t.Errorf("error does not contain %q: %q", "direct:", msg)
	}
	if !strings.Contains(msg, "refused private address") {
		t.Errorf("error does not contain %q: %q", "refused private address", msg)
	}
	if n := serverACalls.Load(); n != 1 {
		t.Errorf("server A handler hit %d times, want 1 (the refusal must happen on the redirect hop, not the first dial)", n)
	}
	if n := serverBCalls.Load(); n != 0 {
		t.Errorf("server B handler hit %d times, want 0 (its address must be refused before the request lands)", n)
	}
}

// TestDirect_RedirectCapStopsAfterMaxRedirects proves the redirect cap
// (maxDirectRedirects = 5) stops a redirect loop that a permissive guard
// would otherwise follow forever.
func TestDirect_RedirectCapStopsAfterMaxRedirects(t *testing.T) {
	var loopCalls atomic.Int32
	var loop *httptest.Server
	loop = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loopCalls.Add(1)
		http.Redirect(w, r, loop.URL+"/next", http.StatusFound)
	}))
	t.Cleanup(loop.Close)

	allowAll := func(net.IP, string) bool { return false }
	directClient := newDirectClient(allowAll)

	jina, _ := newCountingServer(t, statusHandler(http.StatusInternalServerError))
	wayback, _ := newCountingServer(t, bodyHandler(cdxNoSnapshotJSON))

	sc := New()
	sc.SetBaseURL(jina.URL + "/")
	sc.SetWaybackBaseURL(wayback.URL)
	sc.SetDirectClient(directClient)

	result, err := sc.Scrape(context.Background(), loop.URL+"/start")
	if err == nil {
		t.Fatal("Scrape: expected an error, got nil")
	}
	if result == nil || result.OK {
		t.Fatalf("result = %+v, want non-nil with OK=false", result)
	}
	if !errors.Is(err, ErrScrapeFailed) {
		t.Errorf("errors.Is(err, ErrScrapeFailed) = false; err = %v", err)
	}
	if !strings.Contains(err.Error(), "stopped after 5 redirects") {
		t.Errorf("error does not contain %q: %q", "stopped after 5 redirects", err.Error())
	}
	// net/http calls CheckRedirect before following each redirect, passing
	// the requests already sent as `via`. With `len(via) >= 5`, the 5th
	// response's redirect is refused before a 6th request is ever sent, so
	// exactly 5 requests reach the handler (confirmed empirically against
	// net/http's redirect loop, not assumed from reading the cap alone).
	const wantCalls = 5
	if n := loopCalls.Load(); n != wantCalls {
		t.Errorf("loop handler calls = %d, want %d", n, wantCalls)
	}
}
