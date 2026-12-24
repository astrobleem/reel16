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

// This deliberately exceeds the ELKS display limit while leaving the
// provider snapshot complete. All twelve advisory names/times are synthetic.
func TestWeatherCapacityRefillAtExpiry(t *testing.T) {
	base := time.Date(2026, 12, 24, 8, 30, 0, 0, time.UTC)
	now := base
	features := []map[string]any{}
	for i := 0; i < 12; i++ {
		severity, seconds := "Moderate", 45
		if i < 8 {
			severity, seconds = "Severe", 30
		}
		if i < 4 {
			severity, seconds = "Extreme", 10
		}
		if i < 2 {
			seconds = 5
		}
		features = append(features, map[string]any{"properties": map[string]any{
			"id":     fmt.Sprintf("synthetic-%02d", i),
			"status": "Actual", "messageType": "Alert",
			"sent":     base.Add(-time.Minute),
			"expires":  base.Add(time.Duration(seconds) * time.Second),
			"event":    fmt.Sprintf("Synthetic advisory %02d", i),
			"severity": severity,
			"geocode":  map[string]any{"UGC": []string{"MOC027"}},
		}})
	}
	// Reverse provider order: the relay must still enforce severity and
	// stable order before cutting the current transmission to eight rows.
	for i, j := 0, len(features)-1; i < j; i, j = i+1, j-1 {
		features[i], features[j] = features[j], features[i]
	}
	encoded, err := json.Marshal(map[string]any{"type": "FeatureCollection", "updated": base, "features": features})
	if err != nil {
		t.Fatal(err)
	}
	fetches := 0
	relay := &wxRelay{
		clock: func() time.Time { return now },
		client: &http.Client{Transport: wxNoNetworkTransport(func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodGet || r.URL.String() != wxURL {
				return nil, fmt.Errorf("unexpected lookup")
			}
			fetches++
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(encoded))), Header: http.Header{}}, nil
		})},
	}
	h := makeHandler(nil, nil, netip.MustParseAddr("127.0.0.1"), netip.Addr{}, 8086, relay)
	for _, tc := range []struct {
		name                  string
		offset                time.Duration
		state                 string
		first, limit, fetches int
	}{
		{"cap0", 0, "PARTIAL", 0, 8, 1},
		{"cap5", 5 * time.Second, "PARTIAL", 2, 10, 1},
		{"cap10", 10 * time.Second, "OK", 4, 12, 1},
		{"cap30", 30 * time.Second, "OK", 8, 12, 1},
		{"cap45", 45 * time.Second, "OK", 12, 12, 1},
		{"cap360", 6 * time.Minute, "STALE", 12, 12, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now = base.Add(tc.offset)
			req := httptest.NewRequest("GET", wxPath, nil)
			req.RemoteAddr, req.Host = "127.0.0.1:5522", "127.0.0.1"
			out := httptest.NewRecorder()
			h.ServeHTTP(out, req)
			raw := out.Body.String()
			if out.Code != 200 || fetches != tc.fetches ||
				out.Header().Get("Content-Length") != fmt.Sprint(len(raw)) ||
				!strings.HasPrefix(raw, "WX1 LIVE "+tc.state+" ") ||
				strings.Count(raw, "\nA ") != tc.limit-tc.first {
				t.Errorf("want %s, %d rows, %d provider polls; got %d polls: %s", tc.state, tc.limit-tc.first, tc.fetches, fetches, raw)
			}
			for i := 0; i < 12; i++ {
				has := strings.Contains(raw, fmt.Sprintf("|Synthetic advisory %02d\n", i))
				if has != (i >= tc.first && i < tc.limit) {
					t.Errorf("wrong advisory %02d: %s", i, raw)
				}
			}
			prev := -1
			for i := tc.first; i < tc.limit; i++ {
				pos := strings.Index(raw, fmt.Sprintf("|Synthetic advisory %02d\n", i))
				if pos <= prev {
					t.Errorf("wrong row order: %s", raw)
					break
				}
				prev = pos
			}
			if dir := os.Getenv("WX_CAPACITY_REPLAY_OUT"); dir != "" {
				replay := strings.Replace(raw, "WX1 LIVE ", "WX1 TEST ", 1)
				if err := os.WriteFile(filepath.Join(dir, tc.name), []byte(replay), 0600); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
