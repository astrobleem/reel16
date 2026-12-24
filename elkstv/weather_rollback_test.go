package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type wxNoNetworkTransport func(*http.Request) (*http.Response, error)

func (f wxNoNetworkTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWeatherRejectsSnapshotRollback(t *testing.T) {
	start := time.Date(2026, 12, 23, 2, 0, 0, 0, time.UTC)
	now := start
	alert := func(id, kind, event string, sent time.Time, replaces ...string) map[string]any {
		p := map[string]any{
			"id": id, "status": "Actual", "messageType": kind, "sent": sent,
			"expires": start.Add(time.Hour), "event": event, "severity": "Severe",
			"geocode": map[string]any{"UGC": []string{"MOC027"}, "SAME": []string{"029027"}},
		}
		if len(replaces) > 0 {
			refs := make([]map[string]string, 0, len(replaces))
			for _, id := range replaces {
				refs = append(refs, map[string]string{"identifier": id})
			}
			p["references"] = refs
		}
		return map[string]any{"properties": p}
	}
	snapshot := func(updated time.Time, features ...map[string]any) string {
		if features == nil {
			features = []map[string]any{}
		}
		b, err := json.Marshal(map[string]any{"type": "FeatureCollection", "updated": updated, "features": features})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	a := alert("old", "Alert", "Previous advisory", start.Add(-time.Minute))
	cancel := alert("cancel", "Cancel", "Previous advisory", start.Add(time.Minute), "old")
	recover := alert("new", "Alert", "New independent advisory", start.Add(5*time.Minute))
	previous := snapshot(start, a)
	canceled := snapshot(start.Add(time.Minute), cancel, a)
	later := snapshot(start.Add(5*time.Minute), recover)

	body, status := "", 200
	fetches := 0
	relay := &wxRelay{
		clock: func() time.Time { return now },
		client: &http.Client{Transport: wxNoNetworkTransport(func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodGet || r.URL.String() != wxURL {
				return nil, fmt.Errorf("unexpected request: %s %s", r.Method, r.URL)
			}
			fetches++
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
		})},
	}
	h := makeHandler(nil, nil, netip.MustParseAddr("127.0.0.1"), netip.Addr{}, 8086, relay)
	for i, tc := range []struct {
		name, snapshot string
		httpStatus     int
		state, event   string
	}{
		{"wbefore", previous, 200, "OK", "Previous advisory"},
		{"wcanc", canceled, 200, "OK", ""},
		{"wroll", previous, 200, "STALE", ""},
		{"wfail", "", 503, "UNAVAILABLE", ""},
		{"wroll2", previous, 200, "STALE", ""},
		{"wnew", later, 200, "OK", "New independent advisory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now, body, status = start.Add(time.Duration(i)*time.Minute), tc.snapshot, tc.httpStatus
			req := httptest.NewRequest("GET", wxPath, nil)
			req.RemoteAddr, req.Host = "127.0.0.1:5522", "127.0.0.1"
			out := httptest.NewRecorder()
			h.ServeHTTP(out, req)
			raw := out.Body.String()
			if out.Code != 200 || out.Header().Get("Content-Length") != fmt.Sprint(len(raw)) {
				t.Fatalf("unexpected reply: %d %s %s", out.Code, out.Header(), raw)
			}
			rows := 0
			if tc.event != "" {
				rows = 1
			}
			if !strings.HasPrefix(raw, "WX1 LIVE "+tc.state+" ") ||
				strings.Count(raw, "\nA ") != rows ||
				(tc.event != "" && !strings.Contains(raw, "|"+tc.event+"\n")) {
				t.Fatalf("wanted %s, %d rows, event %q; got:\n%s", tc.state, rows, tc.event, raw)
			}
			if dir := os.Getenv("WX_REPLAY_OUT"); dir != "" {
				replay := strings.Replace(raw, "WX1 LIVE ", "WX1 TEST ", 1)
				if err := os.WriteFile(filepath.Join(dir, tc.name), []byte(replay), 0600); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
	if fetches != 6 {
		t.Fatalf("got %d offline requests, wanted 6", fetches)
	}
}
