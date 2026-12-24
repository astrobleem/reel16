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

func TestWeatherReferenceChronology(t *testing.T) {
	now := time.Date(2026, 12, 23, 3, 0, 0, 0, time.UTC)
	type spec struct {
		id, kind, event string
		minutesAgo      int
		references      []map[string]string
	}
	alert := func(a spec) map[string]any {
		p := map[string]any{
			"id": a.id, "status": "Actual", "messageType": a.kind,
			"sent": now.Add(-time.Duration(a.minutesAgo) * time.Minute), "expires": now.Add(time.Hour),
			"event": a.event, "severity": "Severe", "geocode": map[string]any{"UGC": []string{"MOC027"}},
		}
		if a.references != nil {
			p["references"] = a.references
		}
		return map[string]any{"properties": p}
	}
	refs := func(id string) []map[string]string {
		return []map[string]string{{"identifier": id, "id": "https://api.weather.gov/alerts/" + id}}
	}
	old := spec{"early", "Alert", "Earlier advisory", 5, nil}
	newer := spec{"newer", "Alert", "Later advisory", 1, nil}
	cancel := spec{"cancel", "Cancel", "Earlier cancellation", 2, refs("newer")}
	goodCancel := spec{"goodcancel", "Cancel", "Valid cancellation", 1, refs("early")}
	self := spec{"self", "Cancel", "Self reference", 1, refs("self")}
	cycleA := spec{"cycleA", "Update", "First cyclic advisory", 1, refs("cycleB")}
	cycleB := spec{"cycleB", "Update", "Second cyclic advisory", 1, refs("cycleA")}
	goodUpdate := spec{"update", "Update", "Updated advisory", 1, refs("early")}
	absent := spec{"absent", "Update", "New active advisory", 1, refs("not-in-snapshot")}
	equal := spec{"same-sent", "Update", "Same-minute update", 5, refs("early")}
	for _, tc := range []struct {
		name  string
		input []spec
		state string
		event string
	}{
		{"forward-cancel", []spec{cancel, newer}, "UNAVAILABLE", ""},
		{"forward-cancel-reversed", []spec{newer, cancel}, "UNAVAILABLE", ""},
		{"forward-update", []spec{{"update-early", "Update", "Earlier update", 2, refs("newer")}, newer}, "UNAVAILABLE", ""},
		{"self-cancel", []spec{self}, "UNAVAILABLE", ""},
		{"equal-time-cycle", []spec{cycleA, cycleB}, "UNAVAILABLE", ""},
		{"good-cancel", []spec{old, goodCancel}, "OK", ""},
		{"good-cancel-reversed", []spec{goodCancel, old}, "OK", ""},
		{"good-update", []spec{goodUpdate, old}, "OK", "Updated advisory"},
		{"missing-predecessor", []spec{absent}, "OK", "New active advisory"},
		{"same-timestamp-acyclic", []spec{equal, old}, "OK", "Same-minute update"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			features := make([]map[string]any, 0, len(tc.input))
			for _, a := range tc.input {
				features = append(features, alert(a))
			}
			encoded, err := json.Marshal(map[string]any{"type": "FeatureCollection", "updated": now, "features": features})
			if err != nil {
				t.Fatal(err)
			}
			fetches := 0
			relay := &wxRelay{
				clock: func() time.Time { return now },
				client: &http.Client{Transport: wxNoNetworkTransport(func(r *http.Request) (*http.Response, error) {
					if r.Method != http.MethodGet || r.URL.String() != wxURL {
						return nil, fmt.Errorf("unexpected request")
					}
					fetches++
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(encoded))), Header: http.Header{}}, nil
				})},
			}
			h := makeHandler(nil, nil, netip.MustParseAddr("127.0.0.1"), netip.Addr{}, 8086, relay)
			req := httptest.NewRequest("GET", wxPath, nil)
			req.RemoteAddr, req.Host = "127.0.0.1:5522", "127.0.0.1"
			out := httptest.NewRecorder()
			h.ServeHTTP(out, req)
			raw := out.Body.String()
			rows := 0
			if tc.event != "" {
				rows = 1
			}
			if fetches != 1 || out.Code != 200 || out.Header().Get("Content-Length") != fmt.Sprint(len(raw)) ||
				!strings.HasPrefix(raw, "WX1 LIVE "+tc.state+" ") ||
				strings.Count(raw, "\nA ") != rows ||
				(tc.event != "" && !strings.Contains(raw, "|"+tc.event+"\n")) {
				t.Fatalf("want %s/%d %q; got %d %s", tc.state, rows, tc.event, out.Code, raw)
			}
			if dir := os.Getenv("WX_REFERENCE_REPLAY_OUT"); dir != "" {
				// Only offline replay data, never a live advisory.
				replay := strings.Replace(raw, "WX1 LIVE ", "WX1 TEST ", 1)
				if err := os.WriteFile(filepath.Join(dir, tc.name), []byte(replay), 0600); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
