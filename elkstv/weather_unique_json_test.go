package main

import (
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

// These are deliberately synthetic malformed provider responses. No real
// weather data or network is used; replay packets are always marked TEST.
func TestWeatherUniqueJSONFields(t *testing.T) {
	base := time.Date(2026, 12, 24, 8, 30, 0, 0, time.UTC)
	stamp := func(x time.Time) string { return x.Format(time.RFC3339) }
	alert := func(id, event string) string {
		return fmt.Sprintf("{\"id\":%q,\"status\":\"Actual\",\"messageType\":\"Alert\",\"sent\":%q,\"expires\":%q,\"event\":%q,\"severity\":\"Severe\",\"geocode\":{\"UGC\":[\"MOC027\"]}}", id, stamp(base.Add(-time.Minute)), stamp(base.Add(time.Hour)), event)
	}
	wrap := func(p string) string { return "{\"properties\":" + p + "}" }
	snap := func(updated time.Time, fields string) string {
		return fmt.Sprintf("{\"type\":\"FeatureCollection\",\"updated\":%q,%s}", stamp(updated), fields)
	}
	features := func(items ...string) string {
		return "\"features\":[" + strings.Join(items, ",") + "]"
	}
	a := alert("synthetic-a", "Synthetic Alpha advisory")
	b := alert("synthetic-b", "Synthetic Beta advisory")
	one := features(wrap(a))
	empty := features()
	change := func(s, old, added string) string {
		t.Helper()
		if strings.Count(s, old) != 1 {
			t.Fatal("ambiguous fixture anchor", old)
		}
		return strings.Replace(s, old, added, 1)
	}
	status := "\"status\":\"Actual\""
	refs := fmt.Sprintf("{\"id\":\"synthetic-update\",\"status\":\"Actual\",\"messageType\":\"Update\",\"sent\":%q,\"expires\":%q,\"event\":\"Synthetic update\",\"severity\":\"Severe\",\"geocode\":{\"UGC\":[\"MOC027\"]},\"references\":[{\"identifier\":\"synthetic-a\",\"Identifier\":\"synthetic-b\"}]}", stamp(base), stamp(base.Add(time.Hour)))
	eight := []string{}
	for i := 0; i < wxMax; i++ {
		eight = append(eight, wrap(alert(fmt.Sprintf("synthetic-%d", i), fmt.Sprintf("Synthetic capacity %d", i))))
	}
	type tc struct {
		name, raw, state string
		count            int
		event            string
	}
	cases := []tc{
		{"uni-ok", snap(base, one), "OK", 1, "Synthetic Alpha advisory"},
		{"uni-dup-top", snap(base, one+","+empty), "UNAVAILABLE", 0, ""},
		{"uni-dup-rev", snap(base, empty+","+one), "UNAVAILABLE", 0, ""},
		{"uni-case-top", snap(base, one+",\"Features\":[]"), "UNAVAILABLE", 0, ""},
		{"uni-esc-top", snap(base, one+",\"f\\u0065atures\":[]"), "UNAVAILABLE", 0, ""},
		{"uni-status", snap(base, features(wrap(change(a, status, status+",\"status\":\"Test\"")))), "UNAVAILABLE", 0, ""},
		{"uni-stcase", snap(base, features(wrap(change(a, status, status+",\"Status\":\"Test\"")))), "UNAVAILABLE", 0, ""},
		{"uni-stfold", snap(base, features(wrap(change(a, status, status+",\"\\u017ftatus\":\"Test\"")))), "UNAVAILABLE", 0, ""},
		{"uni-props", snap(base, features("{\"properties\":"+a+",\"Properties\":{\"status\":\"Test\"}}")), "UNAVAILABLE", 0, ""},
		{"uni-geocode", snap(base, features(wrap(change(a, "\"UGC\":[\"MOC027\"]", "\"UGC\":[\"MOC027\"],\"ugc\":[\"MOC027\"]")))), "UNAVAILABLE", 0, ""},
		{"uni-ref", snap(base, features(wrap(a), wrap(b), wrap(refs))), "UNAVAILABLE", 0, ""},
		{"uni-time", snap(base, one+fmt.Sprintf(",\"Updated\":%q", stamp(base))), "UNAVAILABLE", 0, ""},
		{"uni-unknown", snap(base, one+",\"extra\":{\"a\":1,\"A\":2}"), "OK", 1, "Synthetic Alpha advisory"},
		{"uni-dup-unk", snap(base, one+",\"extra\":{\"a\":1,\"a\":2}"), "UNAVAILABLE", 0, ""},
		{"uni-page", snap(base, empty+",\"pagination\":{\"next\":\"https://example.invalid/next\",\"Next\":\"\"}"), "UNAVAILABLE", 0, ""},
		{"uni-case-ok", snap(base, strings.Replace(one, "\"features\"", "\"Features\"", 1)), "OK", 1, "Synthetic Alpha advisory"},
		{"uni-depth", snap(base, one+",\"extra\":"+strings.Repeat("[", 65)+"0"+strings.Repeat("]", 65)), "UNAVAILABLE", 0, ""},
		{"uni-siblings", snap(base, features(wrap(a), wrap(b))+",\"extra\":{\"a\":1},\"other\":{\"a\":1}"), "OK", 2, "Synthetic Alpha advisory"},
		{"uni-empty", snap(base, empty+",\"extra\":[{},{}]") + " \n\t", "OK", 0, ""},
		{"uni-deep-ok", snap(base, one+",\"extra\":"+strings.Repeat("[", 60)+"0"+strings.Repeat("]", 60)), "OK", 1, "Synthetic Alpha advisory"},
		{"uni-capacity", snap(base, features(eight...)), "OK", wxMax, "Synthetic capacity 7"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			now, raw := base, c.raw
			polls := 0
			relay := &wxRelay{clock: func() time.Time { return now }, client: &http.Client{Transport: wxNoNetworkTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodGet || r.URL.String() != wxURL {
					return nil, fmt.Errorf("unexpected offline request")
				}
				polls++
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(raw))}, nil
			})}}
			h := makeHandler(nil, nil, netip.MustParseAddr("127.0.0.1"), netip.Addr{}, 8086, relay)
			check := func(name, state, event string, count, wantPolls int) {
				r := httptest.NewRequest("GET", wxPath, nil)
				r.RemoteAddr, r.Host = "127.0.0.1:5522", "127.0.0.1"
				out := httptest.NewRecorder()
				h.ServeHTTP(out, r)
				body := out.Body.String()
				if out.Code != 200 || polls != wantPolls || out.Header().Get("Content-Length") != fmt.Sprint(len(body)) || !strings.HasPrefix(body, "WX1 LIVE "+state+" ") || strings.Count(body, "\nA ") != count || !strings.HasSuffix(body, "\nEND\n") || (event != "" && !strings.Contains(body, "|"+event+"\n")) {
					t.Fatalf("wanted %s/%d rows, %d poll(s), %q; got %d polls: %s", state, count, wantPolls, event, polls, body)
				}
				if count > wxMax || len(body) > 8*132+132 {
					t.Fatal("ELKS wire storage bound exceeded")
				}
				if dir := os.Getenv("WX_UNIQUE_REPLAY_OUT"); dir != "" {
					replay := strings.Replace(body, "WX1 LIVE ", "WX1 TEST ", 1)
					if err := os.WriteFile(filepath.Join(dir, name), []byte(replay), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			check(c.name, c.state, c.event, c.count, 1)
			if c.name == "uni-dup-top" {
				// No false-current display from the ambiguous cached result;
				// a later complete snapshot recovers through the real relay.
				now = base.Add(20 * time.Second)
				check("uni-cached", "UNAVAILABLE", "", 0, 1)
				now = base.Add(time.Minute)
				raw = snap(now, features(wrap(b)))
				check("uni-recover", "OK", "Synthetic Beta advisory", 1, 2)
			}
		})
	}
}
