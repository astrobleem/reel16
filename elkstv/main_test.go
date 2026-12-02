// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testMovie(t *testing.T, name string, fill byte) (string, []byte) {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	data := bytes.Repeat([]byte{fill}, 512)
	copy(data, "R161")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path, data
}

func TestSelectedMovies(t *testing.T) {
	one, original := testMovie(t, "The Little Crossing.R16", 4)
	two, another := testMovie(t, "other.r16", 8)
	m, err := selectedPaths([]string{one, two})
	if err != nil {
		t.Fatal(err)
	}
	defer closeMovies(m)
	h := makeHandler(m, nil, netip.MustParseAddr("192.168.1.5"), netip.Addr{}, defaultPort)
	type request struct {
		method, uri, peer, ranges string
		code                      int
		body                      []byte
		cr                        string
	}
	for _, row := range []request{
		{"GET", "/MOVIE1.R16", "192.168.1.10:1", "", 200, original, ""},
		{"GET", "/MOVIE2.R16", "192.168.1.10:1", "bytes=4-10", 206, another[4:11], "bytes 4-10/512"},
		{"HEAD", "/MOVIE1.R16", "192.168.1.10:1", "", 200, []byte{}, ""},
		{"GET", "/MOVIE1.R16", "192.168.1.10:1", "bytes=512-", 416, nil, "bytes */512"},
		{"GET", "/MOVIE1.R16", "192.168.1.10:1", "bytes=0-2,4-6", 416, nil, "bytes */512"},
		{"POST", "/MOVIE1.R16", "192.168.1.10:1", "", 405, nil, ""},
		{"GET", "/MOVIE1.R16", "8.8.8.8:1", "", 403, nil, ""},
		{"GET", "/MOVIE1.R16", "127.0.0.1:1234", "", 403, nil, ""},
		{"GET", "/", "192.168.1.10:1", "", 404, nil, ""},
		{"GET", "/MOVIE.R16", "192.168.1.10:1", "", 404, nil, ""},
		{"GET", "/MOVIE1.R16?other=1", "192.168.1.10:1", "", 404, nil, ""},
		{"GET", "/https/example.org/", "192.168.1.10:1", "", 404, nil, ""},
		{"GET", "/../The%20Little%20Crossing.R16", "192.168.1.10:1", "", 404, nil, ""},
	} {
		t.Run(fmt.Sprintf("%s%s-%d", row.method, row.uri, row.code), func(t *testing.T) {
			req := httptest.NewRequest(row.method, row.uri, nil)
			req.Host = "192.168.1.5"
			req.RemoteAddr = row.peer
			if row.ranges != "" {
				req.Header.Set("Range", row.ranges)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != row.code {
				t.Fatalf("got status %d, want %d: %s", w.Code, row.code, w.Body.String())
			}
			if row.body != nil && !bytes.Equal(w.Body.Bytes(), row.body) {
				t.Fatal("unexpected body")
			}
			if got := w.Header().Get("Content-Range"); got != row.cr {
				t.Fatalf("Content-Range %q, want %q", got, row.cr)
			}
			if row.method == "HEAD" && w.Header().Get("Content-Length") != "512" {
				t.Fatal("HEAD size missing")
			}
		})
	}
}

func TestPeerAndBridgeOptIn(t *testing.T) {
	local := netip.MustParseAddr("192.168.1.5")
	peer := netip.MustParseAddr("192.168.1.42")
	count := 0
	bridge := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { count++; fmt.Fprint(w, "public webpage") })
	handler := makeHandler(nil, bridge, local, peer, defaultPort)
	for _, tt := range []struct {
		peer, method string
		code         int
	}{
		{"192.168.1.42:1234", "GET", 200},
		{"192.168.1.41:1234", "GET", 403},
		{"192.168.1.42:1234", "CONNECT", 405},
	} {
		var path = "/https/example.org/"
		if tt.method == "CONNECT" {
			path = "example.org:443"
		}
		req := httptest.NewRequest(tt.method, path, nil)
		req.Host = "192.168.1.5:8086"
		req.RemoteAddr = tt.peer
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != tt.code {
			t.Fatalf("got %d, want %d", w.Code, tt.code)
		}
	}
	if count != 1 {
		t.Fatalf("bridge handled %d, want 1", count)
	}
	if !peerOkay("127.0.0.1:1234", netip.MustParseAddr("127.0.0.1"), netip.Addr{}) {
		t.Fatal("explicit loopback failed")
	}
	for _, bind := range []string{"0.0.0.0", "8.8.8.8", "::", "localhost"} {
		if _, err := resolveBind(bind); err == nil {
			t.Fatalf("accepted unsafe bind %s", bind)
		}
	}
}

func TestNotAMovie(t *testing.T) {
	p := filepath.Join(t.TempDir(), "not-a-movie.R16")
	if err := os.WriteFile(p, bytes.Repeat([]byte{'X'}, 256), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := selectedPaths([]string{p}); err == nil {
		t.Fatal("accepted wrong header")
	}
	p, _ = testMovie(t, "good.bin", 0)
	if _, err := selectedPaths([]string{p}); err == nil {
		t.Fatal("accepted wrong extension")
	}
}

func TestHostGuard(t *testing.T) {
	req := httptest.NewRequest("GET", "/", nil)
	local := netip.MustParseAddr("192.168.1.5")
	req.Host = "192.168.1.5"
	if !hostOkay(req, local, 8086) {
		t.Fatal("stock urlget Host did not work")
	}
	for _, host := range []string{"untrusted.example", "192.168.1.5:8443", "192.168.1.6", "10.0.2.2"} {
		req.Host = host
		if hostOkay(req, local, 8086) {
			t.Fatalf("unexpected Host %q allowed", host)
		}
	}
	req.Host = "10.0.2.2"
	if !hostOkay(req, netip.MustParseAddr("127.0.0.1"), 8086) {
		t.Fatal("QEMU loopback alias rejected")
	}
}

func TestHTTPSStarters(t *testing.T) {
	if h, links, err := bridgeSetup(false, false, nil); err != nil || h != nil || len(links) != 0 {
		t.Fatal("HTTPS was enabled without opt-in")
	}
	h, links, err := bridgeSetup(true, false, []string{"EXAMPLE.ORG", "example.net"})
	if err != nil || len(links) != len(starterSites)+1 {
		t.Fatalf("starters plus custom: %v, %v", links, err)
	}
	r := httptest.NewRequest("GET", "/https/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, "/https/example.org/") ||
		!strings.Contains(body, "/https/example.net/") || !strings.Contains(body, "Do not use it for passwords") {
		t.Fatalf("invalid starter page: %d %s", w.Code, body)
	}
	h, links, err = bridgeSetup(false, false, []string{"example.net"})
	if err != nil || len(links) != 1 {
		t.Fatalf("custom only: %v, %v", links, err)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if strings.Contains(w.Body.String(), "example.org") {
		t.Fatal("default hosts enabled for custom-only bridge")
	}
	r = httptest.NewRequest("GET", "/https/example.org/", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("starter host unexpectedly permitted: %d", w.Code)
	}
	if _, _, err = bridgeSetup(true, false, []string{"https://bad.example"}); err == nil {
		t.Fatal("invalid custom host accepted")
	}
}

func TestHTTPSAnyStarterForm(t *testing.T) {
	h, links, err := bridgeSetup(false, true, nil)
	if err != nil || len(links) != len(starterSites) {
		t.Fatalf("defaults: %v", err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/https/", nil))
	if !strings.Contains(w.Body.String(), "<form") {
		t.Fatal("no URL box for public HTTPS")
	}
	for _, tc := range []struct {
		raw, want string
		code      int
	}{
		{"https%3A%2F%2Fexample.net%2Fdoc%3Fx%3D1", "/https/example.net/doc?x=1", 303},
		{"http%3A%2F%2Fexample.net%2F", "", 400},
		{"https%3A%2F%2F127.0.0.1%2F", "", 400},
		{"https%3A%2F%2Fexample.net%3A8443%2F", "", 400},
		{"https%3A%2F%2Fname%3Apass%40example.net%2F", "", 400},
	} {
		w = httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/https/?url="+tc.raw, nil))
		if w.Code != tc.code || w.Header().Get("Location") != tc.want {
			t.Fatalf("input %q: got %d %q", tc.raw, w.Code, w.Header().Get("Location"))
		}
	}
}
