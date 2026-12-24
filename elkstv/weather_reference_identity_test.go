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

// Synthetic CAP reference identities; the transport cannot access any network.
func TestWeatherReferenceIdentityIntegrity(t *testing.T) {
	base := time.Date(2026, 12, 24, 8, 30, 0, 0, time.UTC)
	sent := base.Add(-time.Minute)
	const prefix = "https://api.weather.gov/alerts/"
	const sender = "synthetic@invalid.example"
	const alpha = "urn:oid:synthetic.alpha"
	const beta = "urn:oid:synthetic.beta"
	type rec = map[string]any
	alert := func(id, kind, event string, when time.Time, refs ...rec) rec {
		p := rec{
			"id": id, "sender": sender, "status": "Actual", "messageType": kind,
			"sent": when, "expires": base.Add(time.Hour), "event": event,
			"severity": "Severe", "geocode": rec{"UGC": []string{"MOC027"}},
		}
		if len(refs) != 0 {
			p["references"] = refs
		}
		return rec{"properties": p}
	}
	a := alert(alpha, "Alert", "Synthetic Alpha advisory", sent)
	b := alert(beta, "Alert", "Synthetic Beta advisory", sent)
	c := func(refs ...rec) rec { return alert("synthetic.cancel", "Cancel", "Synthetic cancel", base, refs...) }
	u := func(refs ...rec) rec { return alert("synthetic.update", "Update", "Synthetic update", base, refs...) }
	ra := func() rec { return rec{"identifier": alpha, "@id": prefix + alpha, "sender": sender, "sent": sent} }
	rb := func() rec { return rec{"identifier": beta, "@id": prefix + beta, "sender": sender, "sent": sent} }
	change := func(r rec, k string, v any) rec { r[k] = v; return r }
	cases := []struct {
		name, state string
		items       []rec
		events      []string
	}{
		{"official", "OK", []rec{a, b, c(ra())}, []string{"Synthetic Beta advisory"}},
		{"legacy-id", "OK", []rec{a, b, c(rec{"id": prefix + alpha})}, []string{"Synthetic Beta advisory"}},
		{"official-link", "OK", []rec{a, b, c(rec{"@id": prefix + alpha, "sender": sender, "sent": sent})}, []string{"Synthetic Beta advisory"}},
		{"legacy-conflict", "UNAVAILABLE", []rec{a, b, c(rec{"identifier": alpha, "id": prefix + beta})}, nil},
		{"official-conflict", "UNAVAILABLE", []rec{a, b, c(change(ra(), "@id", prefix+beta))}, nil},
		{"mixed-conflict", "UNAVAILABLE", []rec{a, b, c(change(ra(), "id", beta))}, nil},
		{"sent-mismatch", "UNAVAILABLE", []rec{a, b, c(change(ra(), "sent", sent.Add(-time.Second)))}, nil},
		{"sender-mismatch", "UNAVAILABLE", []rec{a, b, c(change(ra(), "sender", "other@invalid.example"))}, nil},
		{"future-absent-ref", "UNAVAILABLE", []rec{b, u(rec{"identifier": "missing", "sender": sender, "sent": base.Add(time.Second)})}, nil},
		{"equivalent-timezone", "OK", []rec{a, b, c(change(ra(), "sent", sent.In(time.FixedZone("CDT", -5*3600))))}, []string{"Synthetic Beta advisory"}},
		{"wrong-link-host", "UNAVAILABLE", []rec{a, b, c(change(ra(), "@id", "https://example.invalid/alerts/"+alpha))}, nil},
		{"encoded-identifier", "OK", []rec{a, b, c(change(ra(), "@id", prefix+"urn%3Aoid%3Asynthetic.alpha"))}, []string{"Synthetic Beta advisory"}},
		{"multiple-references", "OK", []rec{a, b, c(ra(), rb())}, nil},
		{"past-absent-ref", "OK", []rec{b, u(rec{"identifier": "missing", "sender": sender, "sent": base.Add(-2 * time.Minute)})}, []string{"Synthetic update", "Synthetic Beta advisory"}},
		{"malformed-url", "UNAVAILABLE", []rec{a, b, c(change(ra(), "@id", prefix+"urn%ZZoid"))}, nil},
		{"same-aliases", "OK", []rec{a, b, c(change(ra(), "id", prefix+alpha))}, []string{"Synthetic Beta advisory"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(rec{"type": "FeatureCollection", "updated": base, "features": tc.items})
			if err != nil {
				t.Fatal(err)
			}
			polls := 0
			relay := &wxRelay{
				clock: func() time.Time { return base },
				client: &http.Client{Transport: wxNoNetworkTransport(func(r *http.Request) (*http.Response, error) {
					if r.Method != http.MethodGet || r.URL.String() != wxURL {
						return nil, fmt.Errorf("unexpected request")
					}
					polls++
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
				})},
			}
			h := makeHandler(nil, nil, netip.MustParseAddr("127.0.0.1"), netip.Addr{}, 8086, relay)
			req := httptest.NewRequest("GET", wxPath, nil)
			req.RemoteAddr, req.Host = "127.0.0.1:5522", "127.0.0.1"
			out := httptest.NewRecorder()
			h.ServeHTTP(out, req)
			body := out.Body.String()
			if out.Code != 200 || polls != 1 ||
				out.Header().Get("Content-Length") != fmt.Sprint(len(body)) ||
				!strings.HasPrefix(body, "WX1 LIVE "+tc.state+" ") ||
				strings.Count(body, "\nA ") != len(tc.events) {
				t.Fatalf("want %s/%d rows, got %d polls: %s", tc.state, len(tc.events), polls, body)
			}
			previous := -1
			for _, event := range tc.events {
				pos := strings.Index(body, "|"+event+"\n")
				if pos <= previous {
					t.Fatalf("missing/wrong ordering of %q: %s", event, body)
				}
				previous = pos
			}
			if dir := os.Getenv("WX_REFERENCE_IDENTITY_REPLAY_OUT"); dir != "" {
				if err := os.WriteFile(filepath.Join(dir, tc.name),
					[]byte(strings.Replace(body, "WX1 LIVE ", "WX1 TEST ", 1)), 0600); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
