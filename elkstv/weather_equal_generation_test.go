// SPDX-License-Identifier: GPL-3.0-or-later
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

// All alert identities/events in these fixtures are synthetic. Use the
// actual private relay and request router with a no-network transport.
func equalGenerationAlert(id, sender, event, severity string, sent, expiry time.Time) map[string]any {
	return map[string]any{"properties": map[string]any{
		"id": id, "sender": sender, "event": event, "severity": severity,
		"status": "Actual", "messageType": "Alert", "sent": sent, "expires": expiry,
		"geocode": map[string]any{"UGC": []string{"MOC027"}},
	}}
}
func equalGenerationSnapshot(t *testing.T, updated time.Time, alerts ...map[string]any) string {
	t.Helper()
	if alerts == nil {
		alerts = []map[string]any{}
	}
	raw, err := json.Marshal(map[string]any{"type": "FeatureCollection", "updated": updated, "features": alerts})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

type equalGenerationStep struct {
	name    string
	offset  time.Duration
	body    string
	code    int
	state   string
	events  []string
	fetches int
}

func equalGenerationReplay(t *testing.T, start time.Time, steps []equalGenerationStep) {
	t.Helper()
	now := start
	body, code, fetched := "", http.StatusOK, 0
	relay := &wxRelay{
		clock: func() time.Time { return now },
		client: &http.Client{Transport: wxNoNetworkTransport(func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodGet || r.URL.String() != wxURL {
				t.Errorf("unexpected upstream request %s %s", r.Method, r.URL)
				return nil, fmt.Errorf("unexpected upstream")
			}
			fetched++
			return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
		})},
	}
	h := makeHandler(nil, nil, netip.MustParseAddr("127.0.0.1"), netip.Addr{}, 8086, relay)
	for _, tc := range steps {
		t.Run(tc.name, func(t *testing.T) {
			now, body, code = start.Add(tc.offset), tc.body, tc.code
			req := httptest.NewRequest(http.MethodGet, wxPath, nil)
			req.Host, req.RemoteAddr = "127.0.0.1", "127.0.0.1:5522"
			out := httptest.NewRecorder()
			h.ServeHTTP(out, req)
			raw := out.Body.String()
			if out.Code != http.StatusOK || fetched != tc.fetches ||
				out.Header().Get("Content-Length") != fmt.Sprint(len(raw)) ||
				!strings.HasPrefix(raw, "WX1 LIVE "+tc.state+" ") ||
				!strings.HasSuffix(raw, "END\n") ||
				strings.Count(raw, "\nA ") != len(tc.events) {
				t.Errorf("want %s, %d rows, %d calls; got %d calls, %d: %s", tc.state, len(tc.events), tc.fetches, fetched, out.Code, raw)
			}
			for _, event := range tc.events {
				if !strings.Contains(raw, "|"+event+"\n") {
					t.Errorf("missing %q from %s", event, raw)
				}
			}
			if dir := os.Getenv("WX_EQUAL_REPLAY_OUT"); dir != "" {
				replay := strings.Replace(raw, "WX1 LIVE ", "WX1 TEST ", 1)
				if err := os.WriteFile(filepath.Join(dir, tc.name), []byte(replay), 0600); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestWeatherEqualGenerationConflict(t *testing.T) {
	base := time.Date(2026, 12, 24, 20, 0, 0, 0, time.UTC)
	a := equalGenerationAlert("synthetic-A", "wx@invalid", "Synthetic warning A", "Severe", base.Add(-time.Minute), base.Add(time.Hour))
	b := equalGenerationAlert("synthetic-B", "wx@invalid", "Synthetic watch B", "Moderate", base.Add(-time.Minute), base.Add(time.Hour))
	c := equalGenerationAlert("synthetic-C", "wx@invalid", "Synthetic new advisory", "Minor", base.Add(5*time.Minute), base.Add(time.Hour))
	ignored := map[string]any{"properties": map[string]any{"status": "Test", "event": "Synthetic test only"}}
	first := equalGenerationSnapshot(t, base, a, b)
	reordered := equalGenerationSnapshot(t, base.In(time.FixedZone("same instant", -6*3600)), ignored, b, a)
	conflicting := equalGenerationSnapshot(t, base)
	newer := equalGenerationSnapshot(t, base.Add(5*time.Minute), c)
	equalGenerationReplay(t, base, []equalGenerationStep{
		{"eqfirst", 0, first, 200, "OK", []string{"Synthetic warning A", "Synthetic watch B"}, 1},
		{"eqorder", time.Minute, reordered, 200, "OK", []string{"Synthetic warning A", "Synthetic watch B"}, 2},
		{"eqclear", 2 * time.Minute, conflicting, 200, "STALE", nil, 3},
		{"eqcache", 2*time.Minute + 20*time.Second, first, 200, "STALE", nil, 3},
		{"eqfail", 3 * time.Minute, "", 503, "UNAVAILABLE", nil, 4},
		{"eqretry", 4 * time.Minute, reordered, 200, "STALE", nil, 5},
		{"eqnew", 5 * time.Minute, newer, 200, "OK", []string{"Synthetic new advisory"}, 6},
	})
}
func TestWeatherEqualGenerationNaturalExpiry(t *testing.T) {
	base := time.Date(2026, 12, 24, 20, 0, 0, 0, time.UTC)
	short := equalGenerationAlert("synthetic-short", "wx@invalid", "Synthetic short advisory", "Severe", base.Add(-time.Minute), base.Add(30*time.Second))
	long := equalGenerationAlert("synthetic-long", "wx@invalid", "Synthetic long advisory", "Moderate", base.Add(-time.Minute), base.Add(90*time.Second))
	first := equalGenerationSnapshot(t, base, short, long)
	expired := equalGenerationSnapshot(t, base)
	resurrect := equalGenerationAlert("synthetic-short", "wx@invalid", "Synthetic short advisory", "Severe", base.Add(-time.Minute), base.Add(time.Hour))
	equalGenerationReplay(t, base, []equalGenerationStep{
		{"exfirst", 0, first, 200, "OK", []string{"Synthetic short advisory", "Synthetic long advisory"}, 1},
		{"exshort", time.Minute, equalGenerationSnapshot(t, base, long), 200, "OK", []string{"Synthetic long advisory"}, 2},
		{"exboth", 2 * time.Minute, expired, 200, "OK", nil, 3},
		{"exraise", 3 * time.Minute, equalGenerationSnapshot(t, base, resurrect), 200, "STALE", nil, 4},
		{"exnew", 4 * time.Minute, equalGenerationSnapshot(t, base.Add(4*time.Minute)), 200, "OK", nil, 5},
	})
}
func TestWeatherEqualGenerationCancellation(t *testing.T) {
	base := time.Date(2026, 12, 24, 20, 0, 0, 0, time.UTC)
	a := equalGenerationAlert("synthetic-old", "wx@invalid", "Synthetic canceled advisory", "Severe", base.Add(-time.Minute), base.Add(time.Hour))
	cancel := equalGenerationAlert("synthetic-cancel", "wx@invalid", "Synthetic canceled advisory", "Severe", base.Add(time.Minute), base.Add(time.Hour))
	cancelProps := cancel["properties"].(map[string]any)
	cancelProps["messageType"] = "Cancel"
	cancelProps["references"] = []map[string]any{{"identifier": "synthetic-old", "sender": "wx@invalid", "sent": base.Add(-time.Minute)}}
	first := equalGenerationSnapshot(t, base, a)
	canceled := equalGenerationSnapshot(t, base.Add(time.Minute), a, cancel)
	staleReplica := equalGenerationSnapshot(t, base.Add(time.Minute), a)
	equalGenerationReplay(t, base, []equalGenerationStep{
		{"cafirst", 0, first, 200, "OK", []string{"Synthetic canceled advisory"}, 1},
		{"cacancel", time.Minute, canceled, 200, "OK", nil, 2},
		{"careturn", 2 * time.Minute, staleReplica, 200, "STALE", nil, 3},
		{"casame", 3 * time.Minute, canceled, 200, "STALE", nil, 4},
		{"canew", 4 * time.Minute, equalGenerationSnapshot(t, base.Add(4*time.Minute)), 200, "OK", nil, 5},
	})
}
func TestWeatherEqualGenerationHiddenIdentityConflict(t *testing.T) {
	base := time.Date(2026, 12, 24, 20, 0, 0, 0, time.UTC)
	features := make([]map[string]any, 0, 9)
	events := make([]string, 0, 8)
	for i := 0; i < 9; i++ {
		id, event, severity := fmt.Sprintf("synthetic-%02d", i), fmt.Sprintf("Synthetic advisory %02d", i), "Severe"
		if i == 8 {
			severity = "Minor"
		} else {
			events = append(events, event)
		}
		features = append(features, equalGenerationAlert(id, "wx@invalid", event, severity, base.Add(-time.Minute), base.Add(time.Hour)))
	}
	first := equalGenerationSnapshot(t, base, features...)
	// Identical on-wire fields, but different CAP identity beyond all eight
	// displayed rows; a comparison of the truncated wire packet misses it.
	features[8] = equalGenerationAlert("synthetic-altered-identity", "wx@invalid", "Synthetic advisory 08", "Minor", base.Add(-time.Minute), base.Add(time.Hour))
	conflicting := equalGenerationSnapshot(t, base, features...)
	equalGenerationReplay(t, base, []equalGenerationStep{
		{"hidfirst", 0, first, 200, "PARTIAL", events, 1},
		{"hidconf", time.Minute, conflicting, 200, "STALE", nil, 2},
		{"hidnew", 2 * time.Minute, equalGenerationSnapshot(t, base.Add(2*time.Minute), features...), 200, "PARTIAL", events, 3},
	})
}

func TestWeatherEqualGenerationMaterialFields(t *testing.T) {
	base := time.Date(2026, 12, 24, 20, 0, 0, 0, time.UTC)
	for _, change := range []struct {
		field string
		value any
	}{
		{"id", "synthetic-other-id"},
		{"sender", "other@invalid"},
		{"event", "Synthetic different advisory"},
		{"severity", "Minor"},
		{"sent", base.Add(-2 * time.Minute)},
		{"expires", base.Add(2 * time.Hour)},
	} {
		t.Run(change.field, func(t *testing.T) {
			a := equalGenerationAlert("synthetic-A", "wx@invalid", "Synthetic unchanged advisory", "Severe", base.Add(-time.Minute), base.Add(time.Hour))
			first := equalGenerationSnapshot(t, base, a)
			a["properties"].(map[string]any)[change.field] = change.value
			altered := equalGenerationSnapshot(t, base, a)
			equalGenerationReplay(t, base, []equalGenerationStep{
				{"field" + change.field + "0", 0, first, 200, "OK", []string{"Synthetic unchanged advisory"}, 1},
				{"field" + change.field + "1", time.Minute, altered, 200, "STALE", nil, 2},
			})
		})
	}
}
func TestWeatherEqualGenerationRetryWithoutConflict(t *testing.T) {
	base := time.Date(2026, 12, 24, 20, 0, 0, 0, time.UTC)
	a := equalGenerationAlert("synthetic-A", "wx@invalid", "Synthetic unchanged advisory", "Severe", base.Add(-time.Minute), base.Add(time.Hour))
	first := equalGenerationSnapshot(t, base, a)
	equalGenerationReplay(t, base, []equalGenerationStep{
		{"retryok0", 0, first, 200, "OK", []string{"Synthetic unchanged advisory"}, 1},
		{"retryok1", time.Minute, "", 503, "UNAVAILABLE", nil, 2},
		{"retryok2", 2 * time.Minute, first, 200, "OK", []string{"Synthetic unchanged advisory"}, 3},
	})
}
func TestWeatherEqualGenerationExactTies(t *testing.T) {
	base := time.Date(2026, 12, 24, 20, 0, 0, 0, time.UTC)
	var features []map[string]any
	for i := 8; i >= 0; i-- {
		features = append(features, equalGenerationAlert(fmt.Sprintf("synthetic-%02d", i), "wx@invalid", "Synthetic same visible label", "Severe", base.Add(-time.Minute), base.Add(time.Duration(i+10)*time.Minute)))
	}
	a := parseWX(strings.NewReader(equalGenerationSnapshot(t, base, features...)), base)
	for i, j := 0, len(features)-1; i < j; i, j = i+1, j-1 {
		features[i], features[j] = features[j], features[i]
	}
	b := parseWX(strings.NewReader(equalGenerationSnapshot(t, base, features...)), base)
	if a.State != "PARTIAL" || b.State != "PARTIAL" || a.body(base) != b.body(base) || !equalWXRowsAt(a.Rows, b.Rows, base) {
		t.Fatalf("provider-order-dependent tied rows: %s vs %s", a.body(base), b.body(base))
	}
	for i, r := range a.Rows {
		if r.ID != fmt.Sprintf("synthetic-%02d", i) || b.Rows[i].ID != r.ID {
			t.Fatalf("unstable order at %d: %s vs %s", i, r.ID, b.Rows[i].ID)
		}
	}
}
