package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

func publicIP(a netip.Addr) bool {
	a = a.Unmap()
	if a.Is6() && !netip.MustParsePrefix("2000::/3").Contains(a) {
		return false
	}
	if !a.IsValid() || !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() {
		return false
	}
	for _, p := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "2001::/32", "2001:db8::/32", "2002::/16", "64:ff9b::/96", "64:ff9b:1::/48", "::/96"} {
		if netip.MustParsePrefix(p).Contains(a) {
			return false
		}
	}
	return true
}
func permittedURL(raw string, hosts []string) (*url.URL, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery || (u.Port() != "" && u.Port() != "443") || len(raw) > 2048 {
		return nil, errors.New("only HTTPS GET without credentials/query/fragment on port 443")
	}
	host := strings.ToLower(u.Hostname())
	if net.ParseIP(host) != nil || strings.HasSuffix(host, ".") {
		return nil, errors.New("literal IP or trailing dot denied")
	}
	for _, h := range hosts {
		if strings.EqualFold(host, h) {
			return u, nil
		}
	}
	return nil, errors.New("host not allowlisted")
}
func sandboxGET(ctx context.Context, u *url.URL) (string, error) {
	host := u.Hostname()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	ips, e := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if e != nil {
		return "", e
	}
	if len(ips) == 0 {
		return "", errors.New("empty DNS answer")
	}
	for _, ip := range ips {
		if !publicIP(ip) {
			return "", errors.New("non-public DNS result denied")
		}
	}
	tr := &http.Transport{Proxy: nil, DisableKeepAlives: true, DisableCompression: true, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		h, p, e := net.SplitHostPort(addr)
		if e != nil || !strings.EqualFold(h, host) || p != "443" {
			return nil, errors.New("unexpected destination")
		}
		var d net.Dialer
		return d.DialContext(ctx, "tcp", net.JoinHostPort(ips[0].String(), "443"))
	}}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, e := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if e != nil {
		return "", e
	}
	res, e := client.Do(req)
	if e != nil {
		return "", e
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d (redirects disabled)", res.StatusCode)
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, 65537))
	if e != nil {
		return "", e
	}
	if len(b) > 65536 {
		return "", errors.New("response exceeds 64 KiB")
	}
	return string(b), nil
}
