// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

const satTestNow = 1798135500

var satTestUnavailable = []byte("WXS1U\x00\x00\x00\x00")
var satTestLocal = netip.MustParseAddr("192.168.1.5")
var satTestClient = netip.MustParseAddr("192.168.1.42")

func satProduct(mode byte, stamp int64, fill byte) []byte {
	body := bytes.Repeat([]byte{fill}, satSize)
	copy(body, "WXS1")
	body[4] = mode
	binary.BigEndian.PutUint32(body[5:9], uint32(stamp))
	return body
}
func satPut(t *testing.T, path string, body []byte) {
	t.Helper()
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
}
func satReq(h http.Handler, method, target, host, peer string, rangeHeader string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	r.Host = host
	r.RemoteAddr = peer
	if rangeHeader != "" {
		r.Header.Set("Range", rangeHeader)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func satGet(h http.Handler) *httptest.ResponseRecorder {
	return satReq(h, "GET", satPath, "192.168.1.5", "192.168.1.42:1234", "")
}
func satExpect(t *testing.T, h http.Handler, want []byte) {
	t.Helper()
	w := satGet(h)
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), want) || w.Header().Get("Content-Length") != strconv.Itoa(len(want)) ||
		w.Header().Get("Content-Type") != "application/octet-stream" || w.Header().Get("Cache-Control") != "no-store" ||
		w.Header().Get("Accept-Ranges") != "none" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("unexpected product response %d size=%d headers=%v; want size=%d", w.Code, w.Body.Len(), w.Header(), len(want))
	}
}
func satSetup(t *testing.T, path string, now *int64) (*satelliteRelay, http.Handler) {
	t.Helper()
	s, err := newSatelliteRelay(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	s.clock = func() time.Time { return time.Unix(*now, 0) }
	return s, makeHandler(nil, nil, satTestLocal, satTestClient, defaultPort, nil, s)
}

func TestSatellitePreparedLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "GOES20.SAT")
	now := int64(satTestNow)
	t1, t2 := now-300, now-120
	a, b := satProduct('L', t1, 0x12), satProduct('L', t2, 0x34)
	_, h := satSetup(t, path, &now)
	type row struct {
		name          string
		product, want []byte
		remove        bool
	}
	for _, r := range []row{
		{"no file", nil, satTestUnavailable, true},
		{"complete recent", a, a, false},
		{"identical repeat", a, a, false},
		{"truncated", b[:len(b)-1], satTestUnavailable, false},
		{"appended", append(append([]byte{}, b...), 0), satTestUnavailable, false},
		{"wrong magic", append([]byte("BAD!"), b[4:]...), satTestUnavailable, false},
		{"historical", satProduct('R', t2, 0x44), satTestUnavailable, false},
		{"explicit unavailable", satTestUnavailable, satTestUnavailable, false},
		{"bad unavailable length", satProduct('U', 0, 0), satTestUnavailable, false},
		{"below native epoch", satProduct('L', satFirst-1, 0), satTestUnavailable, false},
		{"above native epoch", satProduct('L', satLast+1, 0), satTestUnavailable, false},
		{"future", satProduct('L', now+1, 0x44), satTestUnavailable, false},
		{"older but fresh", satProduct('L', t1-1, 0x11), satTestUnavailable, false},
		{"same after invalid/reordered", a, a, false},
		{"newer complete", b, b, false},
		{"same stamp conflicting pixels", satProduct('L', t2, 0x45), satTestUnavailable, false},
		{"source disappeared after conflict", nil, satTestUnavailable, true},
		{"old complete repeats after conflict", b, satTestUnavailable, false},
		{"future cannot clear conflict", satProduct('L', now+1, 0x55), satTestUnavailable, false},
	} {
		t.Run(r.name, func(t *testing.T) {
			if r.remove {
				if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
			} else {
				satPut(t, path, r.product)
			}
			satExpect(t, h, r.want)
		})
	}
	c := satProduct('L', now-60, 0x67)
	satPut(t, path, c)
	satExpect(t, h, c)
	now = now - 60 + satFresh - 1
	satExpect(t, h, c)
	now++
	satExpect(t, h, satTestUnavailable)
	now = int64(satTestNow)
	satExpect(t, h, satTestUnavailable)
	// Even if the clock has reversed, an observed conflicting equal generation
	// cannot be healed by alternating its contents.
	satPut(t, path, satProduct('L', int64(satTestNow)-60, 0x68))
	satExpect(t, h, satTestUnavailable)
	satPut(t, path, c)
	satExpect(t, h, satTestUnavailable)
	now = int64(satTestNow) - 60 + satFresh
	satExpect(t, h, satTestUnavailable)
	fresh := satProduct('L', now-1, 0x89)
	satPut(t, path, fresh)
	satExpect(t, h, fresh)
	now = -1
	satExpect(t, h, satTestUnavailable)
}
func TestSatelliteExactAgeBoundary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ONE.SAT")
	now := int64(satTestNow)
	f := satProduct('L', now-satFresh, 0x22)
	satPut(t, path, f)
	s, h := satSetup(t, path, &now)
	satExpect(t, h, satTestUnavailable)
	if s.newest != 0 {
		t.Fatal("stale initial product advanced generation")
	}
	f = satProduct('L', now-satFresh+1, 0x33)
	satPut(t, path, f)
	satExpect(t, h, f)
}
func TestSatelliteRouteOptInAndWholeProduct(t *testing.T) {
	path := filepath.Join(t.TempDir(), "LOCAL.SAT")
	now := int64(satTestNow)
	product := satProduct('L', now, 0xaa)
	satPut(t, path, product)
	s, h := satSetup(t, path, &now)
	disabled := makeHandler(nil, nil, satTestLocal, satTestClient, defaultPort)
	if got := satGet(disabled); got.Code != 404 {
		t.Fatalf("disabled route %d", got.Code)
	}
	for _, r := range []struct {
		method, target, host, peer, rg string
		code                           int
	}{
		{"GET", satPath + "?file=other.sat", "192.168.1.5", "192.168.1.42:1234", "", 404},
		{"GET", satPath + "?", "192.168.1.5", "192.168.1.42:1234", "", 404},
		{"GET", "/%47OES20.SAT", "192.168.1.5", "192.168.1.42:1234", "", 404},
		{"GET", "/OTHER.SAT", "192.168.1.5", "192.168.1.42:1234", "", 404},
		{"GET", satPath, "192.168.1.5", "192.168.1.42:1234", "bytes=0-8", 416},
		{"GET", satPath, "192.168.1.5", "192.168.1.42:1234", "bytes=0-1,5-7", 416},
		{"POST", satPath, "192.168.1.5", "192.168.1.42:1234", "", 405},
		{"GET", satPath, "192.168.1.5", "192.168.1.41:1234", "", 403},
		{"GET", satPath, "192.168.1.5", "8.8.8.8:1234", "", 403},
		{"GET", satPath, "wrong.example", "192.168.1.42:1234", "", 403},
		{"GET", "http://192.168.1.5:8086" + satPath, "192.168.1.5", "192.168.1.42:1234", "", 400},
	} {
		w := satReq(h, r.method, r.target, r.host, r.peer, r.rg)
		if w.Code != r.code || bytes.Equal(w.Body.Bytes(), product) || (r.code == 416 && w.Body.Len() != 0) {
			t.Fatalf("%+v -> status %d body size %d", r, w.Code, w.Body.Len())
		}
	}
	if s.newest != 0 {
		t.Fatal("refused requests admitted a product")
	}
	satExpect(t, h, product)
	head := satReq(h, "HEAD", satPath, "192.168.1.5", "192.168.1.42:1234", "")
	if head.Code != 200 || head.Body.Len() != 0 || head.Header().Get("Content-Length") != strconv.Itoa(satSize) {
		t.Fatal("HEAD current")
	}
	// Conditional headers cannot result in a stale 304 or partial body.
	r := httptest.NewRequest("GET", satPath, nil)
	r.Host = "192.168.1.5"
	r.RemoteAddr = "192.168.1.42:1234"
	r.Header.Set("If-None-Match", "*")
	r.Header.Set("If-Modified-Since", time.Now().Format(http.TimeFormat))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), product) {
		t.Fatal("conditional request changed whole product")
	}
	weatherCalls, bridgeCalls := 0, 0
	weather := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { weatherCalls++; fmt.Fprint(w, "weather") })
	bridge := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { bridgeCalls++; fmt.Fprint(w, "bridge") })
	h = makeHandler(nil, bridge, satTestLocal, satTestClient, defaultPort, weather, s)
	for target, want := range map[string]string{wxPath: "weather", "/https/example.net/": "bridge"} {
		got := satReq(h, "GET", target, "192.168.1.5", "192.168.1.42:1234", "")
		if got.Code != 200 || got.Body.String() != want {
			t.Fatal("existing route changed")
		}
	}
	satExpect(t, h, product)
	if weatherCalls != 1 || bridgeCalls != 1 {
		t.Fatal("satellite dispatched to unrelated relay")
	}
	satPut(t, path, satTestUnavailable)
	head = satReq(h, "HEAD", satPath, "192.168.1.5", "192.168.1.42:1234", "")
	if head.Code != 200 || head.Body.Len() != 0 || head.Header().Get("Content-Length") != "9" {
		t.Fatal("HEAD unavailable")
	}
}
func TestSatelliteLocalSourceBoundary(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "source")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "GOES20.SAT")
	outside := filepath.Join(base, "outside.SAT")
	now := int64(satTestNow)
	product := satProduct('L', now-120, 0x23)
	other := satProduct('L', now-60, 0x45)
	satPut(t, path, product)
	satPut(t, outside, other)
	if s, err := newSatelliteRelay(filepath.Join(dir, "invalid.bin")); err == nil {
		s.Close()
		t.Fatal("non .SAT source")
	}
	if err := os.Mkdir(filepath.Join(dir, "DIRECT.SAT"), 0700); err != nil {
		t.Fatal(err)
	}
	if s, err := newSatelliteRelay(filepath.Join(dir, "DIRECT.SAT")); err == nil {
		s.Close()
		t.Fatal("directory admitted")
	}
	_, h := satSetup(t, path, &now)
	satExpect(t, h, product)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path); err == nil {
		if s, err := newSatelliteRelay(path); err == nil {
			s.Close()
			t.Fatal("existing outside link admitted")
		}
		satExpect(t, h, satTestUnavailable)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	} else if runtime.GOOS != "windows" {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	satExpect(t, h, satTestUnavailable)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := exec.Command("mkfifo", path).Run(); err == nil {
			if s, err := newSatelliteRelay(path); err == nil {
				s.Close()
				t.Fatal("named pipe admitted")
			}
			satExpect(t, h, satTestUnavailable)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		} else {
			t.Log("mkfifo unavailable; ordinary nonregular source gate exercised")
		}
	}
	satPut(t, path, product)
	satExpect(t, h, product)
	moved := filepath.Join(base, "original")
	// Pin the explicitly selected directory; replacing its pathname may not
	// redirect reads or expose a product in a different directory.
	if err := os.Rename(dir, moved); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("platform prevents renaming open directory")
		}
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	satPut(t, path, other)
	satExpect(t, h, satTestUnavailable)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(moved, dir); err != nil {
		t.Fatal(err)
	}
	satExpect(t, h, product)
}
func TestSatelliteConcurrentWholeReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "GOES20.SAT")
	now := int64(satTestNow)
	first := satProduct('L', now-600, 1)
	satPut(t, path, first)
	_, h := satSetup(t, path, &now)
	satExpect(t, h, first)
	products := map[int64][]byte{now - 600: first}
	for k := 1; k <= 64; k++ {
		stamp := now - 600 + int64(k)
		products[stamp] = satProduct('L', stamp, byte(k+1))
	}
	stop := make(chan struct{})
	readDone := make(chan string, 1)
	sample := make(chan struct{}, 1)
	seen, unavailable := 0, 0
	go func() {
		last := now - 600
		for {
			select {
			case <-stop:
				readDone <- ""
				return
			default:
			}
			r := satGet(h)
			b := r.Body.Bytes()
			if r.Code != 200 || r.Header().Get("Content-Length") != strconv.Itoa(len(b)) {
				readDone <- "wrong response length"
				return
			}
			if bytes.Equal(b, satTestUnavailable) {
				unavailable++
			} else {
				if len(b) != satSize {
					readDone <- "partial body"
					return
				}
				stamp := int64(binary.BigEndian.Uint32(b[5:9]))
				if stamp < last || !bytes.Equal(b, products[stamp]) {
					readDone <- "reordered or mixed body"
					return
				}
				seen++
				last = stamp
			}
			select {
			case sample <- struct{}{}:
			default:
			}
		}
	}()
	waitSample := func() {
		select {
		case <-sample:
		case msg := <-readDone:
			t.Fatalf("reader stopped: %s", msg)
		}
	}
	waitSample()
	for k := 1; k <= 64; k++ {
		temp := filepath.Join(dir, "tmp.SAT")
		satPut(t, temp, products[now-600+int64(k)])
		if err := os.Rename(temp, path); err != nil {
			close(stop)
			<-readDone
			t.Fatal(err)
		}
		waitSample()
	}
	close(stop)
	if msg := <-readDone; msg != "" {
		t.Fatal(msg)
	}
	if seen < 1 || seen+unavailable < 65 {
		t.Fatalf("insufficient samples %d/%d", seen, unavailable)
	}
	satExpect(t, h, products[now-600+64])
	t.Logf("%d whole admitted products, %d explicit unavailable responses across 64 replacements", seen, unavailable)
}
func TestSatelliteActualConverterFixture(t *testing.T) {
	bin := os.Getenv("SATPACK_BIN")
	archive := os.Getenv("SATPACK_ARCHIVE")
	if bin == "" || archive == "" {
		t.Skip("optional already-built offline converter and archived product not provided")
	}
	dir := t.TempDir()
	stamp := time.Now().UTC().Truncate(time.Minute).Add(-2 * time.Minute)
	name := fmt.Sprintf("%04d%03d%02d%02d_GOES19-ABI-umv-GEOCOLOR-300x300.jpg", stamp.Year(), stamp.YearDay(), stamp.Hour(), stamp.Minute())
	input := filepath.Join(dir, name)
	output := filepath.Join(dir, "GOES20.SAT")
	img := image.NewRGBA(image.Rect(0, 0, 300, 300))
	for y := 0; y < 300; y++ {
		for x := 0; x < 300; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(x), uint8(y), uint8(x + y), 255})
		}
	}
	f, err := os.Create(input)
	if err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(f, img, nil); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-live-snapshot", input, output)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("actual converter: %v %s", err, b)
	}
	body, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if len(body) != satSize || body[4] != 'L' || int64(binary.BigEndian.Uint32(body[5:9])) != stamp.Unix() {
		t.Fatal("actual converter product mismatch")
	}
	now := time.Now().Unix()
	_, h := satSetup(t, output, &now)
	satExpect(t, h, body)
	archived, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	if len(archived) != satSize || archived[4] != 'R' || string(archived[:4]) != "WXS1" {
		t.Fatal("unexpected archived historical product")
	}
	// Its own observation time would be fresh, but R is never served as L.
	replayPath := filepath.Join(dir, "REPLAY.SAT")
	satPut(t, replayPath, archived)
	now = int64(binary.BigEndian.Uint32(archived[5:9])) + 60
	_, replay := satSetup(t, replayPath, &now)
	satExpect(t, replay, satTestUnavailable)
}
func TestSatelliteCLISetupAndHelp(t *testing.T) {
	var out, errs bytes.Buffer
	if err := run([]string{"--help"}, &out, &errs); err != nil || !strings.Contains(errs.String(), "-satellite-file") {
		t.Fatal("CLI help", err)
	}
	out.Reset()
	errs.Reset()
	// Invalid local selection fails before the listener is created.
	if err := run([]string{"-bind", "127.0.0.1", "-satellite-file", filepath.Join(t.TempDir(), "bad.bin")}, &out, &errs); err == nil || !strings.Contains(err.Error(), "local .SAT") {
		t.Fatalf("bad satellite CLI selection: %v", err)
	}
}
