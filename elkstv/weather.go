// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

const wxPath = "/WXCALLAW.TXT"
const wxURL = "https://api.weather.gov/alerts/active?zone=MOC027"
const wxLimit = 4 << 20
const wxMax = 8
const wxFresh = 5 * time.Minute
const wxInterval = time.Minute

type wxReference struct {
	Identifier string
	ID         string `json:"id"`
	Link       string `json:"@id"`
	Sender     string
	Sent       *time.Time
}

type wxAlert struct {
	ID, Event, Severity, Status, MessageType, Sender string
	Sent, Expires                                    time.Time
	Ends                                             *time.Time
	Geocode                                          struct{ SAME, UGC []string }
	References                                       []wxReference
}

type wxIndex struct {
	Type       string
	Updated    time.Time
	Features   []struct{ Properties wxAlert }
	Pagination *struct{ Next string }
}
type wxRow struct {
	Event, Severity string
	Sent, Expiry    time.Time
	ID, Sender      string // internal CAP identity; never added to the wire format
}
type wxFrame struct {
	Checked, Provider time.Time
	State             string
	Rows              []wxRow
}

func relevant(a wxAlert) bool {
	for _, v := range a.Geocode.UGC {
		if v == "MOC027" || v == "MOZ050" {
			return true
		}
	}
	for _, v := range a.Geocode.SAME {
		if len(v) == 6 && (v[1:] == "29027" || v == "029000" || v == "000000") {
			return true
		}
	}
	return false
}
func cleanWX(s string, n int) string {
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= n {
			break
		}
		if r < 32 || r > 126 || r == '|' {
			r = ' '
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}
func wxReferenceTarget(ref wxReference) (string, bool) {
	const prefix = "https://api.weather.gov/alerts/"
	target := ref.Identifier
	for i, raw := range [2]string{ref.ID, ref.Link} {
		if raw == "" {
			continue
		}
		if strings.HasPrefix(raw, prefix) {
			decoded, err := url.PathUnescape(strings.TrimPrefix(raw, prefix))
			if err != nil {
				return "", false
			}
			raw = decoded
		} else if i == 1 {
			return "", false
		} // @id is an API link.
		if raw == "" || (target != "" && raw != target) {
			return "", false
		}
		target = raw
	}
	if target == "" {
		return "", false
	}
	for _, r := range target {
		if r <= 32 || r >= 127 || r == '/' || r == '?' || r == '#' {
			return "", false
		}
	}
	return target, true
}

// Match encoding/json's case-insensitive field matching, including the
// Unicode simple-fold equivalence classes. Escaped keys are decoded by
// Decoder.Token before this check.
func foldWXKey(key string) string {
	var b strings.Builder
	for _, r := range key {
		for {
			next := unicode.SimpleFold(r)
			if next <= r {
				b.WriteRune(next)
				break
			}
			r = next
		}
	}
	return b.String()
}

type wxJSONScope uint8

const (
	wxJSONOther wxJSONScope = iota
	wxJSONIndex
	wxJSONFeatures
	wxJSONFeature
	wxJSONAlert
	wxJSONGeocode
	wxJSONReferences
	wxJSONReference
	wxJSONPagination
)

// Only bind case aliases at objects/fields actually decoded by wxIndex.
// Unknown extension/parameter objects retain literal JSON key semantics.
func wxJSONField(scope wxJSONScope, key string) (bool, wxJSONScope) {
	switch scope {
	case wxJSONIndex:
		switch key {
		case "TYPE", "UPDATED":
			return true, wxJSONOther
		case "FEATURES":
			return true, wxJSONFeatures
		case "PAGINATION":
			return true, wxJSONPagination
		}
	case wxJSONFeature:
		if key == "PROPERTIES" {
			return true, wxJSONAlert
		}
	case wxJSONAlert:
		switch key {
		case "ID", "EVENT", "SEVERITY", "STATUS", "MESSAGETYPE", "SENDER", "SENT", "EXPIRES", "ENDS":
			return true, wxJSONOther
		case "GEOCODE":
			return true, wxJSONGeocode
		case "REFERENCES":
			return true, wxJSONReferences
		}
	case wxJSONGeocode:
		if key == "SAME" || key == "UGC" {
			return true, wxJSONOther
		}
	case wxJSONReference:
		switch key {
		case "IDENTIFIER", "ID", "@ID", "SENDER", "SENT":
			return true, wxJSONOther
		}
	case wxJSONPagination:
		if key == "NEXT" {
			return true, wxJSONOther
		}
	}
	return false, wxJSONOther
}

// A later duplicate key can silently replace an entire earlier alert array
// or change a typed Actual message into Test. Refuse exact duplicate keys
// in all objects and field aliases only in schema-bound objects. Bound
// nesting well above GeoJSON geometry/alert/reference shapes; raw bytes
// already have the 4 MiB bound. This is relay-side only.
func uniqueWXValue(d *json.Decoder, depth int, scope wxJSONScope) bool {
	if depth > 64 {
		return false
	}
	tok, err := d.Token()
	if err != nil {
		return false
	}
	switch tok {
	case json.Delim('{'):
		// The typed flag keeps unknown literal keys distinct from field
		// aliases, even if both canonical strings happen to coincide.
		type keyID struct {
			typed bool
			name  string
		}
		seen := make(map[keyID]bool)
		for d.More() {
			key, err := d.Token()
			str, ok := key.(string)
			if err != nil || !ok {
				return false
			}
			id := keyID{name: str}
			child := wxJSONOther
			if scope != wxJSONOther {
				folded := foldWXKey(str)
				if bound, next := wxJSONField(scope, folded); bound {
					id, child = keyID{true, folded}, next
				}
			}
			if seen[id] {
				return false
			}
			seen[id] = true
			if !uniqueWXValue(d, depth+1, child) {
				return false
			}
		}
		end, err := d.Token()
		return err == nil && end == json.Delim('}')
	case json.Delim('['):
		element := wxJSONOther
		if scope == wxJSONFeatures {
			element = wxJSONFeature
		}
		if scope == wxJSONReferences {
			element = wxJSONReference
		}
		for d.More() {
			if !uniqueWXValue(d, depth+1, element) {
				return false
			}
		}
		end, err := d.Token()
		return err == nil && end == json.Delim(']')
	case json.Delim('}'), json.Delim(']'):
		return false
	default:
		return true
	}
}

func uniqueWXJSON(data []byte) bool {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if !uniqueWXValue(d, 0, wxJSONIndex) {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}

func parseWX(r io.Reader, now time.Time) wxFrame {
	bad := wxFrame{Checked: now, State: "UNAVAILABLE"}
	data, err := io.ReadAll(io.LimitReader(r, wxLimit+1))
	if err != nil || len(data) > wxLimit || !uniqueWXJSON(data) {
		return bad
	}
	var idx wxIndex
	if json.Unmarshal(data, &idx) != nil || idx.Type != "FeatureCollection" || idx.Features == nil ||
		idx.Updated.IsZero() || idx.Updated.After(now.Add(time.Minute)) ||
		(idx.Pagination != nil && idx.Pagination.Next != "") {
		return bad
	}
	frame := wxFrame{Checked: now, Provider: idx.Updated, State: "OK"}
	if now.Sub(idx.Updated) > wxFresh {
		frame.State = "STALE"
		return frame
	}
	// An active county endpoint returns zone alerts intersecting that county.
	// Match SAME and known local UGC independently. If any Actual record's
	// geography isn't locally attributable, refuse a misleading clear display.
	removed := map[string]bool{}
	seen := map[string]time.Time{}
	senders := map[string]string{}
	// First collect the actual records, so validation is independent of
	// the order in which the provider serializes alerts and references.
	for _, f := range idx.Features {
		a := f.Properties
		switch a.Status {
		case "Actual":
		case "Test", "Exercise", "System", "Draft":
			continue
		default:
			return bad
		}
		if !relevant(a) || a.ID == "" || !seen[a.ID].IsZero() || a.Sent.IsZero() || a.Sent.After(now) {
			return bad
		}
		seen[a.ID] = a.Sent
		senders[a.ID] = a.Sender
		switch a.MessageType {
		case "Cancel", "Update":
			if len(a.References) == 0 {
				return bad
			}
		case "Alert":
		default:
			return bad
		}
	}

	// A cancellation/update may refer to history no longer in the active
	// list. But a present target cannot have been issued after the message
	// that supersedes it, and equal-time references must not form a cycle.
	edges := map[string][]string{}
	incoming := map[string]int{}
	for _, f := range idx.Features {
		a := f.Properties
		if a.Status != "Actual" || (a.MessageType != "Update" && a.MessageType != "Cancel") {
			continue
		}
		for _, ref := range a.References {
			target, ok := wxReferenceTarget(ref)
			if !ok || (ref.Sent != nil && (ref.Sent.IsZero() || ref.Sent.After(a.Sent))) {
				return bad
			}
			if sent, exists := seen[target]; exists {
				if target == a.ID || sent.After(a.Sent) ||
					(ref.Sent != nil && !ref.Sent.Equal(sent)) ||
					(ref.Sender != "" && ref.Sender != senders[target]) {
					return bad
				}
				edges[a.ID] = append(edges[a.ID], target)
				incoming[target]++
			}
			removed[target] = true
		}
	}
	// Walk the acyclic part without recursion. Any remaining nodes are
	// involved in or blocked by a loop, so no clear status is trustworthy.
	queue := make([]string, 0, len(seen))
	for id := range seen {
		if incoming[id] == 0 {
			queue = append(queue, id)
		}
	}
	for i := 0; i < len(queue); i++ {
		for _, target := range edges[queue[i]] {
			incoming[target]--
			if incoming[target] == 0 {
				queue = append(queue, target)
			}
		}
	}
	if len(queue) != len(seen) {
		return bad
	}
	for _, f := range idx.Features {
		a := f.Properties
		if a.Status != "Actual" || a.MessageType == "Cancel" || removed[a.ID] {
			continue
		}
		expiry := a.Expires
		if expiry.IsZero() || !expiry.After(a.Sent) {
			return bad
		}
		if a.Ends != nil && a.Ends.Before(expiry) {
			expiry = *a.Ends
		}
		if !expiry.After(now) {
			continue
		}
		event := cleanWX(a.Event, 56)
		severity := cleanWX(a.Severity, 12)
		if event == "" || severity == "" {
			return bad
		}
		frame.Rows = append(frame.Rows, wxRow{Event: event, Severity: severity, Sent: a.Sent, Expiry: expiry, ID: a.ID, Sender: a.Sender})
	}
	sort.Slice(frame.Rows, func(i, j int) bool {
		rank := func(s string) int {
			switch s {
			case "Extreme":
				return 4
			case "Severe":
				return 3
			case "Moderate":
				return 2
			case "Minor":
				return 1
			}
			return 0
		}
		a, b := frame.Rows[i], frame.Rows[j]
		if rank(a.Severity) != rank(b.Severity) {
			return rank(a.Severity) > rank(b.Severity)
		}
		if !a.Sent.Equal(b.Sent) {
			return a.Sent.After(b.Sent)
		}
		if a.Event != b.Event {
			return a.Event < b.Event
		}
		if !a.Expiry.Equal(b.Expiry) {
			return a.Expiry.Before(b.Expiry)
		}
		return a.ID < b.ID
	})
	if len(frame.Rows) > wxMax {
		// The HTTP response limit bounds the complete, validated set.
		// Keep every row in the relay so later expiry can promote a
		// previously omitted advisory without another provider request.
		frame.State = "PARTIAL"
	}
	return frame
}
func (f wxFrame) body(now time.Time) string {
	if (f.State == "OK" || f.State == "PARTIAL") &&
		(now.Sub(f.Checked) > wxFresh || now.Sub(f.Provider) > wxFresh ||
			f.Checked.After(now.Add(time.Minute)) || f.Provider.After(now.Add(time.Minute))) {
		f.State = "STALE"
		f.Rows = nil
	}
	rows := make([]wxRow, 0, wxMax)
	if f.State == "OK" || f.State == "PARTIAL" {
		active := 0
		for _, a := range f.Rows {
			if a.Expiry.After(now) {
				active++
				if len(rows) < wxMax {
					rows = append(rows, a)
				}
			}
		}
		// All provider rows were retained. PARTIAL now describes only
		// the current wire limit, not a previously omitted expired list.
		f.State = "OK"
		if active > wxMax {
			f.State = "PARTIAL"
		}
	}
	provider := int64(0)
	if !f.Provider.IsZero() {
		provider = f.Provider.Unix()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "WX1 LIVE %s %d %d %d\n", f.State, f.Checked.Unix(), provider, len(rows))
	for _, a := range rows {
		fmt.Fprintf(&b, "A %d %d %s|%s\n", a.Sent.Unix(), a.Expiry.Unix(), a.Severity, a.Event)
	}
	b.WriteString("END\n")
	return b.String()
}

// Compare all effective rows at a common wall-clock sample, not the
// truncated eight-row wire packet or raw JSON order. Active-zone snapshots
// can legitimately drop already expired records without a new provider
// timestamp. A differing still-active CAP identity/timing/display row at
// the same generation is ambiguous and cannot justify a fresh all-clear.
func equalWXRowsAt(previous, candidate []wxRow, now time.Time) bool {
	active := make(map[string]wxRow, len(previous))
	for _, a := range previous {
		if a.Expiry.After(now) {
			active[a.ID] = a
		}
	}
	count := 0
	for _, a := range candidate {
		if !a.Expiry.After(now) {
			continue
		}
		b, ok := active[a.ID]
		if !ok || a.Sender != b.Sender || a.Event != b.Event ||
			a.Severity != b.Severity || !a.Sent.Equal(b.Sent) || !a.Expiry.Equal(b.Expiry) {
			return false
		}
		count++
	}
	return count == len(active)
}

type wxRelay struct {
	mu             sync.Mutex
	client         *http.Client
	last           time.Time
	newestProvider time.Time
	newestRows     []wxRow
	newestConflict bool
	frame          wxFrame
	clock          func() time.Time
}

func newWeatherRelay() (http.Handler, error) {
	h, err := newPublicBridge([]string{"api.weather.gov"}, false)
	if err != nil {
		return nil, err
	}
	return &wxRelay{client: h.client, clock: time.Now}, nil
}
func (w *wxRelay) ServeHTTP(out http.ResponseWriter, req *http.Request) {
	if req.URL.Path != wxPath || req.URL.RawQuery != "" {
		http.NotFound(out, req)
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	// Keep the monotonic component of time.Now for the poll schedule.
	// UTC conversion strips it and a wall-clock correction can otherwise
	// stall polling until the old time returns. Clocks without monotonic
	// readings (e.g. restored/mock clocks) re-poll and rebase on reversal.
	pollNow := w.clock()
	now := pollNow.UTC()
	elapsed := pollNow.Sub(w.last)
	if w.last.IsZero() || elapsed < 0 || elapsed >= wxInterval {
		w.last = pollNow
		f := wxFrame{Checked: now, State: "UNAVAILABLE"}
		r, err := http.NewRequest(http.MethodGet, wxURL, nil)
		if err == nil {
			r.Header.Set("Accept", "application/geo+json")
			r.Header.Set("User-Agent", "WeatherScope/elksTV supplemental weather display")
			resp, e := w.client.Do(r)
			if e == nil {
				if resp.StatusCode == http.StatusOK {
					f = parseWX(resp.Body, now)
					if f.State == "UNAVAILABLE" {
						log.Print("WeatherScope: incomplete or unrecognized NWS snapshot")
					}
				} else {
					log.Printf("WeatherScope: NWS response HTTP %d", resp.StatusCode)
				}
				resp.Body.Close()
			} else {
				log.Printf("WeatherScope: NWS fetch failed: %v", e)
			}
		}
		// A stale replica can still return a snapshot inside the freshness
		// window. Do not resurrect a canceled advisory or clear a new warning
		// by accepting a rollback, even after a temporary fetch failure.
		if f.State == "OK" || f.State == "PARTIAL" {
			if f.Provider.Before(w.newestProvider) {
				f.State, f.Rows = "STALE", nil
				log.Print("WeatherScope: NWS snapshot timestamp regressed")
			} else if f.Provider.Equal(w.newestProvider) {
				// Contradictory valid responses for a generation make
				// that generation untrustworthy. Keep its conflict
				// across transport errors and alternating replicas;
				// only a newer complete generation clears it.
				if !w.newestConflict && !equalWXRowsAt(w.newestRows, f.Rows, now) {
					w.newestConflict = true
					log.Print("WeatherScope: conflicting NWS snapshot at the same provider timestamp")
				}
				if w.newestConflict {
					f.State, f.Rows = "STALE", nil
				} else {
					// Natural expiry can drop completed records.
					w.newestRows = f.Rows
				}
			} else {
				w.newestProvider = f.Provider
				w.newestRows = f.Rows
				w.newestConflict = false
			}
		}
		w.frame = f
	}
	body := w.frame.body(w.clock().UTC())
	out.Header().Set("Content-Type", "text/plain; charset=us-ascii")
	out.Header().Set("Content-Length", fmt.Sprint(len(body)))
	if req.Method == http.MethodGet {
		io.WriteString(out, body)
	}
}
