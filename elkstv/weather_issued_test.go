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

func TestWeatherDoesNotApplyFutureMessage(t *testing.T) {
	base := time.Date(2026, 12, 24, 8, 30, 0, 0, time.UTC)
	now := base
	alert := func(id, kind, event, status string, sent, expiry time.Time, refs ...string) map[string]any {
		p := map[string]any{"id": id, "status": status, "messageType": kind, "event": event, "severity": "Severe", "sent": sent, "expires": expiry, "geocode": map[string]any{"UGC": []string{"MOC027"}}}
		if len(refs) > 0 {
			r := []map[string]string{}
			for _, v := range refs {
				r = append(r, map[string]string{"identifier": v})
			}
			p["references"] = r
		}
		return map[string]any{"properties": p}
	}
	old := alert("old", "Alert", "Synthetic earlier advisory", "Actual", base.Add(-time.Minute), base.Add(10*time.Minute))
	independent := alert("ind", "Alert", "Synthetic independent advisory", "Actual", base.Add(-2*time.Minute), base.Add(10*time.Minute))
	validCancel := alert("cancel", "Cancel", "Synthetic cancellation", "Actual", base, base.Add(time.Minute), "old")
	validUpdate := alert("update", "Update", "Synthetic updated advisory", "Actual", base, base.Add(time.Minute), "old")
	futureCancel := func(s int) map[string]any {
		return alert("fcan", "Cancel", "Synthetic future cancellation", "Actual", base.Add(time.Duration(s)*time.Second), base.Add(10*time.Minute), "old")
	}
	futureUpdate := alert("fup", "Update", "Synthetic future update", "Actual", base.Add(30*time.Second), base.Add(10*time.Minute), "old")
	futureTest := alert("ftest", "Cancel", "Synthetic ignored test", "Test", base.Add(30*time.Second), base.Add(10*time.Minute), "old")
	expired := alert("expired", "Alert", "Synthetic expired", "Actual", base.Add(-time.Minute), base)
	many := []map[string]any{old}
	for i := 0; i < 9; i++ {
		id := fmt.Sprintf("extra-%d", i)
		many = append(many, alert(id, "Alert", id, "Actual", base.Add(-time.Minute), base.Add(time.Hour)))
	}
	cases := []struct {
		name, state string
		items       []map[string]any
		events      []string
		rows        int
	}{
		{"current", "OK", []map[string]any{old}, []string{"Synthetic earlier advisory"}, 1},
		{"cancel+1", "UNAVAILABLE", []map[string]any{old, futureCancel(1)}, nil, 0},
		{"cancel+59", "UNAVAILABLE", []map[string]any{futureCancel(59), old}, nil, 0},
		{"cancel+60", "UNAVAILABLE", []map[string]any{futureCancel(60), old}, nil, 0},
		{"cancel+61", "UNAVAILABLE", []map[string]any{futureCancel(61), old}, nil, 0},
		{"cancel-other", "UNAVAILABLE", []map[string]any{independent, old, futureCancel(30)}, nil, 0},
		{"update-future", "UNAVAILABLE", []map[string]any{old, futureUpdate}, nil, 0},
		{"cancel-now", "OK", []map[string]any{validCancel, old}, nil, 0},
		{"cancel-one", "OK", []map[string]any{validCancel, old, independent}, []string{"Synthetic independent advisory"}, 1},
		{"update-now", "OK", []map[string]any{old, independent, validUpdate}, []string{"Synthetic updated advisory", "Synthetic independent advisory"}, 2},
		{"nonactual", "OK", []map[string]any{futureTest, old}, []string{"Synthetic earlier advisory"}, 1},
		{"expired", "OK", []map[string]any{expired}, nil, 0},
		{"partial", "PARTIAL", many, nil, 8},
		{"partial-future-cancel", "UNAVAILABLE", append(append([]map[string]any{}, many...), futureCancel(30)), nil, 0},
	}
	// Every request uses an in-process transport, no network; test-labelled wire packets are exact apart from source label.
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			now = base
			polls := 0
			raw, err := json.Marshal(map[string]any{"type": "FeatureCollection", "updated": base, "features": tc.items})
			if err != nil {
				t.Fatal(err)
			}
			relay := &wxRelay{clock: func() time.Time { return now }, client: &http.Client{Transport: wxNoNetworkTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodGet || r.URL.String() != wxURL {
					return nil, fmt.Errorf("unexpected request")
				}
				polls++
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
			})}}
			h := makeHandler(nil, nil, netip.MustParseAddr("127.0.0.1"), netip.Addr{}, 8086, relay)
			check := func(name, state string, events []string, rows, wantPolls int) {
				req := httptest.NewRequest("GET", wxPath, nil)
				req.RemoteAddr, req.Host = "127.0.0.1:5522", "127.0.0.1"
				out := httptest.NewRecorder()
				h.ServeHTTP(out, req)
				body := out.Body.String()
				if out.Code != 200 || polls != wantPolls || out.Header().Get("Content-Length") != fmt.Sprint(len(body)) || !strings.HasPrefix(body, "WX1 LIVE "+state+" ") || strings.Count(body, "\nA ") != rows {
					t.Errorf("want %s/%d/%d, got poll %d: %s", state, rows, wantPolls, polls, body)
					return
				}
				for _, event := range events {
					if !strings.Contains(body, "|"+event+"\n") {
						t.Errorf("missing %q in %s", event, body)
					}
				}
				if dir := os.Getenv("WX_ISSUED_REPLAY_OUT"); dir != "" {
					if err := os.WriteFile(filepath.Join(dir, name), []byte(strings.Replace(body, "WX1 LIVE ", "WX1 TEST ", 1)), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			check(tc.name, tc.state, tc.events, tc.rows, 1)
			if tc.name == "cancel+59" {
				now = base.Add(time.Minute)
				raw, err = json.Marshal(map[string]any{"type": "FeatureCollection", "updated": now, "features": []map[string]any{old, futureCancel(59), independent}})
				if err != nil {
					t.Fatal(err)
				}
				check("recovered", "OK", []string{"Synthetic independent advisory"}, 1, 2)
			}
		})
	}
}
