package scraper

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// directUserAgent is a browser-like User-Agent for the direct-fetch step,
// which stands in for a real browser visiting the page (ADR-033 section
// 4.1). The exact Chrome version is not load-bearing.
const directUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

const maxDirectRedirects = 5

// isGuardedIP reports whether ip must be refused by the direct-fetch step's
// address guard (ADR-033 section 4.4): loopback, private (RFC 1918),
// link-local (unicast or multicast), unspecified, "this network"
// (0.0.0.0/8), or CGNAT (100.64.0.0/10). An inbox item can be written by an
// MCP client (ADR-016), so an URL like http://169.254.169.254/ or
// http://couchdb:5984/ must never be fetched.
func isGuardedIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		if ip4[0] == 0 {
			return true // 0.0.0.0/8, "this network" — no public host lives here
		}
		if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
			return true // 100.64.0.0/10, CGNAT
		}
	}
	return false
}

// newDirectClient builds the direct-fetch step's client, refusing a dial
// address whenever refuse returns true for its resolved IP and port. The
// guard runs in the dialer's Control callback, which fires after DNS
// resolution but before the connection is made, so it also covers redirects
// and a public hostname that resolves to a private IP. Redirects are capped
// at maxDirectRedirects.
//
// refuse takes the port as well as the IP so tests can tell apart two
// httptest servers that both listen on 127.0.0.1 (every address in
// 127.0.0.0/8 is loopback on Linux, so IP alone can't distinguish them);
// defaultDirectClient ignores the port and defers to the production guard,
// isGuardedIP.
func newDirectClient(refuse func(ip net.IP, port string) bool) *http.Client {
	dialer := &net.Dialer{
		Timeout: 10 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return fmt.Errorf("parsing dial address %q: %w", address, err)
			}
			ip := net.ParseIP(host)
			if ip == nil {
				return fmt.Errorf("resolved non-IP dial address %q", host)
			}
			if refuse(ip, port) {
				return fmt.Errorf("refused private address %s", ip)
			}
			return nil
		},
	}

	return &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			DialContext:           dialer.DialContext,
			ResponseHeaderTimeout: 10 * time.Second,
			IdleConnTimeout:       90 * time.Second,
		},
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= maxDirectRedirects {
				return fmt.Errorf("stopped after %d redirects", maxDirectRedirects)
			}
			return nil
		},
	}
}

// defaultDirectClient builds the production direct-fetch client, guarded by
// isGuardedIP (ADR-033 section 4.4).
func defaultDirectClient() *http.Client {
	return newDirectClient(func(ip net.IP, _ string) bool { return isGuardedIP(ip) })
}

// fetchDirect GETs targetURL directly and extracts its main content with
// go-trafilatura (ADR-033 section 4). Non-HTML responses (PDFs, images,
// JSON) are left for Jina or Wayback to have already handled or for Wayback
// to try next.
func (s *Scraper) fetchDirect(ctx context.Context, targetURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", fmt.Errorf("creating direct request: %w", err)
	}
	req.Header.Set("User-Agent", directUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")

	resp, err := s.directClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return "", fmt.Errorf("reading direct response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	contentType := resp.Header.Get("Content-Type")
	if !strings.Contains(strings.ToLower(contentType), "html") {
		return "", fmt.Errorf("not HTML (%s)", contentType)
	}

	pageURL, _ := url.Parse(targetURL)
	return extractArticle(body, pageURL)
}
