package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestWeatherFrames(t *testing.T) {
	now := time.Date(2026, 12, 22, 23, 45, 0, 0, time.UTC)
	mk := func(id, kind, code string, expiry int) map[string]any {
		return map[string]any{"properties": map[string]any{"id": id, "status": "Actual", "messageType": kind, "sent": now.Add(-time.Minute), "expires": now.Add(time.Duration(expiry) * time.Minute), "event": "Winter Weather Advisory", "severity": "Moderate", "geocode": map[string]any{"UGC": []string{code}, "SAME": []string{"029027"}}}}
	}
	b := func(updated time.Time, fs ...map[string]any) string {
		if fs == nil {
			fs = []map[string]any{}
		}
		v, _ := json.Marshal(map[string]any{"type": "FeatureCollection", "updated": updated, "features": fs})
		return string(v)
	}
	parse := func(s string) wxFrame { return parseWX(strings.NewReader(s), now) }
	if f := parse(b(now)); f.State != "OK" || len(f.Rows) != 0 {
		t.Fatal(f)
	}
	a := mk("a", "Alert", "MOC027", 60)
	z := mk("z", "Alert", "MOZ050", 90)
	if f := parse(b(now, a, z)); f.State != "OK" || len(f.Rows) != 2 {
		t.Fatal(f)
	}
	u := mk("u", "Update", "MOZ050", 90)
	u["properties"].(map[string]any)["references"] = []map[string]string{{"identifier": "z"}}
	if f := parse(b(now, a, z, u)); f.State != "OK" || len(f.Rows) != 2 {
		t.Fatal(f)
	}
	c := mk("c", "Cancel", "MOC027", 90)
	c["properties"].(map[string]any)["references"] = []map[string]string{{"identifier": "a"}, {"identifier": "z"}}
	if f := parse(b(now, a, z, c)); f.State != "OK" || len(f.Rows) != 0 {
		t.Fatal(f)
	}
	if f := parse(b(now.Add(-6*time.Minute), a)); f.State != "STALE" || len(f.Rows) != 0 {
		t.Fatal(f)
	}
	if f := parse(b(now, mk("expired", "Alert", "MOC027", -0))); f.State != "OK" || len(f.Rows) != 0 {
		t.Fatal(f)
	}
	if f := parse("bad"); f.State != "UNAVAILABLE" {
		t.Fatal(f)
	}
	if f := parse(b(now, a, a)); f.State != "UNAVAILABLE" {
		t.Fatal(f)
	}
	f := parse(b(now, a))
	if s := f.body(now.Add(6 * time.Minute)); !strings.Contains(s, "LIVE STALE") || strings.Contains(s, "Advisory") {
		t.Fatal(s)
	}
	all := []map[string]any{}
	for i := 0; i < 9; i++ {
		all = append(all, mk(fmt.Sprint(i), "Alert", "MOZ050", 90))
	}
	if f := parse(b(now, all...)); f.State != "PARTIAL" || len(f.Rows) != 9 ||
		strings.Count(f.body(now), "\nA ") != wxMax {
		t.Fatal(f)
	}
	ip := netip.MustParseAddr("127.0.0.1")
	req := httptest.NewRequest("GET", wxPath, nil)
	req.RemoteAddr = "127.0.0.1:5522"
	req.Host = "127.0.0.1"
	r := httptest.NewRecorder()
	makeHandler(nil, nil, ip, netip.Addr{}, 8086).ServeHTTP(r, req)
	if r.Code != 404 {
		t.Fatal(r.Code)
	}
	r = httptest.NewRecorder()
	makeHandler(nil, nil, ip, netip.Addr{}, 8086, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "TEST") })).ServeHTTP(r, req)
	if r.Code != 200 || r.Body.String() != "TEST" {
		t.Fatal(r.Code, r.Body.String())
	}
}
