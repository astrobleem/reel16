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

func TestWeatherWallClockRecovery(t *testing.T) {
	base := time.Date(2026, 12, 23, 4, 0, 0, 0, time.UTC)
	now := base
	snapshot := func(updated time.Time, event string) string {
		features := []map[string]any{}
		if event != "" {
			features = append(features, map[string]any{"properties": map[string]any{
				"id": event, "status": "Actual", "messageType": "Alert",
				"sent": base.Add(-3 * time.Minute), "expires": base.Add(time.Hour),
				"event": event, "severity": "Moderate", "geocode": map[string]any{"UGC": []string{"MOC027"}},
			}})
		}
		raw, err := json.Marshal(map[string]any{"type": "FeatureCollection", "updated": updated, "features": features})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	first := snapshot(base, "Before clock correction")
	older := snapshot(base.Add(-time.Minute), "Older provider advisory")
	recovered := snapshot(base.Add(time.Second), "After clock correction")
	current := snapshot(base.Add(11*time.Minute), "")
	raw := first
	fetches := 0
	relay := &wxRelay{
		clock: func() time.Time { return now },
		client: &http.Client{Transport: wxNoNetworkTransport(func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodGet || r.URL.String() != wxURL {
				return nil, fmt.Errorf("unexpected request")
			}
			fetches++
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(raw)), Header: http.Header{}}, nil
		})},
	}
	h := makeHandler(nil, nil, netip.MustParseAddr("127.0.0.1"), netip.Addr{}, 8086, relay)
	for _, tc := range []struct {
		name         string
		delta        time.Duration
		input        string
		state, event string
		fetches      int
	}{
		{"wc1", 0, first, "OK", "Before clock correction", 1},
		{"wc2", 20 * time.Second, first, "OK", "Before clock correction", 1},
		{"wc3", -2 * time.Minute, first, "UNAVAILABLE", "", 2},
		{"wc4", -90 * time.Second, first, "UNAVAILABLE", "", 2},
		{"wc5", -time.Minute, older, "STALE", "", 3},
		{"wc6", time.Second, recovered, "OK", "After clock correction", 4},
		{"wc7", 10 * time.Minute, recovered, "STALE", "", 5},
		{"wc8", 10*time.Minute + 20*time.Second, recovered, "STALE", "", 5},
		{"wc9", 11 * time.Minute, current, "OK", "", 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now, raw = base.Add(tc.delta), tc.input
			req := httptest.NewRequest("GET", wxPath, nil)
			req.RemoteAddr, req.Host = "127.0.0.1:5522", "127.0.0.1"
			out := httptest.NewRecorder()
			h.ServeHTTP(out, req)
			frame := out.Body.String()
			rows := 0
			if tc.event != "" {
				rows = 1
			}
			if out.Code != 200 || out.Header().Get("Content-Length") != fmt.Sprint(len(frame)) ||
				fetches != tc.fetches || !strings.HasPrefix(frame, "WX1 LIVE "+tc.state+" ") ||
				strings.Count(frame, "\nA ") != rows ||
				(tc.event != "" && !strings.Contains(frame, "|"+tc.event+"\n")) {
				t.Fatalf("want %s/%d %q and %d calls; got %d calls: %s", tc.state, rows, tc.event, tc.fetches, fetches, frame)
			}
			if dir := os.Getenv("WX_WALL_REPLAY_OUT"); dir != "" {
				replay := strings.Replace(frame, "WX1 LIVE ", "WX1 TEST ", 1)
				if err := os.WriteFile(filepath.Join(dir, tc.name), []byte(replay), 0600); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestWeatherCachedProviderFutureAfterClockStep(t *testing.T) {
	base := time.Date(2026, 12, 23, 4, 0, 0, 0, time.UTC)
	f := wxFrame{
		Checked: base, Provider: base.Add(50 * time.Second), State: "OK",
		Rows: []wxRow{{Event: "Provider time ahead", Severity: "Moderate", Sent: base.Add(-time.Minute), Expiry: base.Add(time.Hour)}},
	}
	// It originally passed parseWX's bounded one-minute clock skew. After
	// a small backward wall-clock correction, checked is still within that
	// bound but the provider timestamp is not. Do not publish it as fresh.
	raw := f.body(base.Add(-30 * time.Second))
	if !strings.HasPrefix(raw, "WX1 LIVE STALE ") || strings.Contains(raw, "\nA ") {
		t.Fatal(raw)
	}
}

func TestWeatherPollRetainsMonotonicSample(t *testing.T) {
	// Polling must retain the exact raw sample; UTC conversion is for
	// provider validation and serialized wall-clock timestamps only.
	now := time.Now()
	snapshot, err := json.Marshal(map[string]any{"type": "FeatureCollection", "updated": now.UTC(), "features": []any{}})
	if err != nil {
		t.Fatal(err)
	}
	relay := &wxRelay{
		clock: func() time.Time { return now },
		client: &http.Client{Transport: wxNoNetworkTransport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(snapshot))), Header: http.Header{}}, nil
		})},
	}
	req := httptest.NewRequest("GET", wxPath, nil)
	out := httptest.NewRecorder()
	relay.ServeHTTP(out, req)
	if relay.last != now || !strings.HasPrefix(out.Body.String(), "WX1 LIVE OK ") {
		t.Fatalf("poll sample changed: %v != %v; %s", relay.last, now, out.Body.String())
	}
}
