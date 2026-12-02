// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"compress/gzip"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func bridgeFixture(t *testing.T, origin http.HandlerFunc, hosts ...string) *httpsBridge {
	t.Helper()
	s := httptest.NewTLSServer(origin)
	t.Cleanup(s.Close)
	h, err := newBridge(hosts)
	if err != nil {
		t.Fatal(err)
	}
	b := h.(*httpsBridge)
	b.localAddrs = func() ([]net.Addr, error) { return nil, nil }
	b.lookup = func(_ context.Context, name string) ([]net.IPAddr, error) {
		if !strings.HasSuffix(name, ".") {
			return nil, errors.New("DNS name was not absolute")
		}
		return []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}}, nil
	}
	b.dialIP = func(ctx context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" || address != "8.8.8.8:443" {
			return nil, errors.New("unvalidated destination reached the socket layer")
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", s.Listener.Addr().String())
	}
	tr := b.client.Transport.(*http.Transport)
	tr.TLSClientConfig.RootCAs = s.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	t.Cleanup(tr.CloseIdleConnections)
	return b
}

func requestBridge(b http.Handler, method, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	b.ServeHTTP(w, httptest.NewRequest(method, path, nil))
	return w
}

func TestBridgeStaticHTMLAndHeaderIsolation(t *testing.T) {
	b := bridgeFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "example.com" || r.TLS.ServerName != "example.com" || r.URL.RequestURI() != "/sub/a%2Fb?one=x%20y" {
			t.Errorf("bad origin request: %q %q %q", r.Host, r.TLS.ServerName, r.URL.RequestURI())
		}
		for _, k := range []string{"Cookie", "Authorization", "Referer", "Range", "X-Custom", "X-Forwarded-For", "Proxy-Authorization"} {
			if r.Header.Get(k) != "" {
				t.Errorf("forwarded forbidden %s", k)
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Set-Cookie", "private=ignored")
		w.Header().Set("Refresh", "0; url=/movie")
		w.Header().Set("Link", "</movie>; rel=prefetch")
		_, _ = io.WriteString(w, `<!doctype html><html><head><title>News</title>
		<base href="http://plain.example.com/"><meta http-equiv=refresh content="0; /movie"></head>
		<body onload="stop()"><h1>Vintage &amp; safe</h1><script>fetch('/movie')</script>
		<!-- <img src="/tracker"> --><style>body {background:url(/movie)}</style>
		<a href='https://EXAMPLE.com/absolute?q=x&amp;k=2'>absolute</a>
		<a href='../../overshoot'>relative</a>
		<a href='https://static.example.com/allowed'>CDN</a>
		<a href='https://no.example.com/blocked'>other host</a>
		<a href='http://example.com/downgrade'>downgrade</a>
		<a href='java&#x73;cript:alert(1)'>active</a><a href='https://example.com:443/explicit'>port</a>
		<a href='https://user@example.com/secret'>userinfo</a>
		<img src="/img/a.png" srcset="https://other.example.com/a 2x" width="169" alt="a &lt; b" onerror="x()">
		<img src="/%2E%2e/%2e%2E/unmounted"><svg><a href="/svg-link">svg</a></svg><iframe src="/frame"></iframe>
		<form action="/post"><input type=submit></form></body></html>`)
	}, "EXAMPLE.com", "static.example.com")
	r := httptest.NewRequest("GET", "/https/EXAMPLE.com/sub/a%2Fb?one=x%20y", nil)
	r.Host = "different-local-host"
	for _, k := range []string{"Cookie", "Authorization", "Referer", "Range", "X-Custom", "X-Forwarded-For", "Proxy-Authorization"} {
		r.Header.Set(k, "never forward")
	}
	w := httptest.NewRecorder()
	b.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, want := range []string{
		`<h1>Vintage &amp; safe</h1>`,
		`href="/https/example.com/absolute?q=x&amp;k=2"`,
		`href="/https/example.com/overshoot"`,
		`href="/https/static.example.com/allowed"`,
		`<img src="/https/example.com/img/a.png" width="169" alt="a &lt; b">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %q", want, body)
		}
	}
	for _, bad := range []string{"<script", "fetch(", "<style", "<base", "refresh", "tracker", "srcset=", "onload=", "onerror=", "/blocked", "/downgrade", "/explicit", "/secret", "/svg-link", "/unmounted", "<iframe", "<form", "<input"} {
		if strings.Contains(body, bad) {
			t.Errorf("unsafe or extra markup left: %s", bad)
		}
	}
	for _, k := range []string{"Set-Cookie", "Refresh", "Link"} {
		if w.Header().Get(k) != "" {
			t.Errorf("forwarded response header %s", k)
		}
	}
	if w.Header().Get("Content-Length") != strconv.Itoa(len(body)) ||
		!strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") ||
		w.Header().Get("Referrer-Policy") != "no-referrer" ||
		w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(w.Header())
	}
}

func TestBridgeRedirectAndHead(t *testing.T) {
	locations := map[string]string{
		"/unmount": "https://example.com/%2e%2e/%2e%2e/unmounted",
		"/same":    "../next?x=1#part",
		"/cdn":     "//static.example.com/asset",
		"/escape":  "https://other.example.com/asset",
		"/down":    "http://example.com/clear",
		"/port":    "https://example.com:443/explicit",
		"/creds":   "https://user@example.com/private",
	}
	var hits atomic.Int32
	b := bridgeFixture(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if location, ok := locations[r.URL.Path]; ok {
			w.Header().Set("Location", location)
			w.WriteHeader(307)
			return
		}
		w.Header().Set("Content-Type", "image/gif")
		w.Header().Set("Content-Length", "6")
		if r.Method != "HEAD" {
			_, _ = io.WriteString(w, "GIF89a")
		}
	}, "example.com", "static.example.com")
	cases := []struct {
		path string
		code int
		loc  string
	}{
		{"/same", 307, "/https/example.com/next?x=1#part"},
		{"/cdn", 307, "/https/static.example.com/asset"},
		{"/escape", 502, ""},
		{"/down", 502, ""},
		{"/port", 502, ""},
		{"/creds", 502, ""},
		{"/unmount", 502, ""},
	}
	for _, c := range cases {
		w := requestBridge(b, "GET", "/https/example.com"+c.path)
		if w.Code != c.code || w.Header().Get("Location") != c.loc {
			t.Errorf("%s: got %d %q, want %d %q", c.path, w.Code, w.Header().Get("Location"), c.code, c.loc)
		}
	}
	if hits.Load() != int32(len(cases)) {
		t.Fatalf("followed a remote redirect: %d requests", hits.Load())
	}
	head := requestBridge(b, "HEAD", "/https/static.example.com/img")
	img := requestBridge(b, "GET", "/https/static.example.com/img")
	if head.Code != 200 || head.Body.Len() != 0 || head.Header().Get("Content-Type") != "image/gif" ||
		img.Code != 200 || img.Body.String() != "GIF89a" {
		t.Errorf("HEAD or image response mismatch: HEAD %d %q GET %d %q", head.Code, head.Body.String(), img.Code, img.Body.String())
	}
}

func TestBridgeRejectsUnapprovedOriginsAndMethods(t *testing.T) {
	for _, bad := range []string{"http://example.com", "*.example.com", "localhost", "a.local", "127.0.0.1", "127.0.0.01", "2130706433", "0x7f000001", "[::1]", "example.com:443", "user@example.com", "example.com/path", "example.com.", "example..com", "example.com\t"} {
		if _, err := newBridge([]string{bad}); err == nil {
			t.Errorf("accepted bad allowlist label %q", bad)
		}
	}
	h, err := newBridge([]string{"example.com"})
	if err != nil {
		t.Fatal(err)
	}
	b := h.(*httpsBridge)
	b.localAddrs = func() ([]net.Addr, error) { return nil, nil }
	b.lookup = func(context.Context, string) ([]net.IPAddr, error) {
		t.Error("disallowed request reached DNS")
		return nil, nil
	}
	for _, path := range []string{"/outside", "/https/", "/https/notexample.com/", "/https/x.example.com/", "/https/example.com:443/", "/https/user@example.com/", "/https/127.0.0.1/", "/https/example.com%2Fbad/", "/https/example.com/%0a", "/https/example.com/%5cpath", "/https/example.com/%2e%2e/private", "/https/example.com/" + strings.Repeat("a", 5000)} {
		if w := requestBridge(b, "GET", path); w.Code != 403 {
			t.Errorf("%s: expected 403, got %d", path, w.Code)
		}
	}
	for _, method := range []string{"CONNECT", "POST", "PUT", "PATCH", "OPTIONS"} {
		if w := requestBridge(b, method, "/https/example.com/"); w.Code != 405 || w.Header().Get("Allow") != "GET, HEAD" {
			t.Errorf("%s: got %d, expected method refusal", method, w.Code)
		}
	}
}

func TestBridgeDNSPinningAndPrivateRefusal(t *testing.T) {
	h, err := newBridge([]string{"example.com"})
	if err != nil {
		t.Fatal(err)
	}
	b := h.(*httpsBridge)
	b.localAddrs = func() ([]net.Addr, error) {
		return []net.Addr{&net.IPNet{IP: net.ParseIP("9.9.9.9"), Mask: net.CIDRMask(24, 32)}}, nil
	}
	var addrs []net.IPAddr
	b.lookup = func(_ context.Context, host string) ([]net.IPAddr, error) {
		if host != "example.com." {
			t.Errorf("lookup wasn't pinned to exact FQDN: %q", host)
		}
		return addrs, nil
	}
	dials := 0
	b.dialIP = func(_ context.Context, netw, addr string) (net.Conn, error) {
		dials++
		if netw != "tcp" || addr != "8.8.8.8:443" {
			t.Errorf("nonpublic or nonnumeric socket destination %s %s", netw, addr)
		}
		return nil, errors.New("fixture did not dial an external network")
	}
	private := []string{"0.0.0.0", "10.1.2.3", "100.100.100.200", "127.0.0.1", "168.63.129.16", "169.254.169.254",
		"172.21.0.1", "192.168.3.4", "192.0.2.1", "9.9.9.9", "198.18.0.1", "224.1.1.2", "240.0.0.1",
		"::", "::1", "::ffff:10.0.0.1", "::ffff:127.0.0.1", "fc00::1", "fe80::1", "ff03::1",
		"64:ff9b::a00:1", "2001:db8::1", "2002:a00:1::1", "3fff::1"}
	for _, addr := range private {
		addrs = []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}, {IP: net.ParseIP(addr)}}
		if w := requestBridge(b, "GET", "/https/example.com/"); w.Code != 502 {
			t.Errorf("%s: wanted definitive upstream rejection; got %d", addr, w.Code)
		}
	}
	if dials != 0 {
		t.Errorf("mixed DNS answers reached a numeric dial %d times", dials)
	}
	addrs = []net.IPAddr{{IP: net.ParseIP("::ffff:8.8.8.8")}}
	_ = requestBridge(b, "GET", "/https/example.com/")
	if dials != 1 {
		t.Errorf("validated public address was not passed through exactly once: %d calls", dials)
	}
}

func TestBridgeVerifiesTLS(t *testing.T) {
	b := bridgeFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "valid TLS")
	}, "example.com", "mismatch.example.net")

	tr := b.client.Transport.(*http.Transport)
	good := requestBridge(b, "GET", "/https/example.com/")
	if good.Code != 200 || good.Body.String() != "valid TLS" {
		t.Fatalf("trusted TLS request failed: %d %s", good.Code, good.Body.String())
	}
	badName := requestBridge(b, "GET", "/https/mismatch.example.net/")
	if badName.Code != 502 {
		t.Errorf("mismatched certificate was not blocked: %d", badName.Code)
	}
	tr.CloseIdleConnections()
	cfg := tr.TLSClientConfig.Clone()
	cfg.RootCAs = nil
	tr2 := tr.Clone()
	tr2.TLSClientConfig = cfg
	b.client.Transport = tr2
	t.Cleanup(tr2.CloseIdleConnections)
	if untrusted := requestBridge(b, "GET", "/https/example.com/"); untrusted.Code != 502 {
		t.Errorf("untrusted CA was not blocked: %d", untrusted.Code)
	}
	if tr.TLSClientConfig.InsecureSkipVerify || tr.TLSClientConfig.MinVersion < tls.VersionTLS12 {
		t.Error("TLS verification was disabled or protocol downgraded")
	}
}

func TestBridgeResponseBoundsAndTypes(t *testing.T) {
	b := bridgeFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oversize":
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Content-Length", strconv.Itoa(bridgeMaxAsset+1))
			w.WriteHeader(200)
		case "/compressed":
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Content-Encoding", "gzip")
			z := gzip.NewWriter(w)
			_, _ = io.WriteString(z, strings.Repeat("x", bridgeMaxHTML+1))
			_ = z.Close()
		case "/svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = io.WriteString(w, "<svg></svg>")
		case "/unexpected":
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("Content-Encoding", "bogus")
			_, _ = io.WriteString(w, "incorrect encoding")
		case "/stall":
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		default:
			w.Header().Set("Content-Type", "text/plain; charset=iso-8859-1")
			_, _ = w.Write([]byte{0xe9})
		}
	}, "example.com")
	want := map[string]int{"/oversize": 502, "/compressed": 502, "/svg": 415, "/unexpected": 415}
	for path, code := range want {
		if w := requestBridge(b, "GET", "/https/example.com"+path); w.Code != code {
			t.Errorf("%s returned %d, want %d", path, w.Code, code)
		}
	}
	w := requestBridge(b, "GET", "/https/example.com/plain")
	if w.Code != 200 || w.Body.String() != string([]byte{0xe9}) || w.Header().Get("Content-Type") != "text/plain; charset=iso-8859-1" {
		t.Errorf("allowed text changed: %d %q %v", w.Code, w.Body.Bytes(), w.Header())
	}
	b.client.Timeout = 100 * time.Millisecond
	if w := requestBridge(b, "GET", "/https/example.com/stall"); w.Code != 502 {
		t.Errorf("stall resulted in %d, want 502", w.Code)
	}
}

func TestPublicModeStillDeniesPrivateDNS(t *testing.T) {
	b, err := newPublicBridge(nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := b.permits("example.net"); !ok {
		t.Fatal("public DNS name needs no explicit allowlist in this mode")
	}
	b.lookup = func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("192.168.88.42")}}, nil
	}
	b.dialIP = func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("proxy tried to dial private DNS result")
		return nil, nil
	}
	if _, err := b.dial(context.Background(), "tcp", "example.net:443"); err == nil {
		t.Fatal("private origin allowed")
	}
}
