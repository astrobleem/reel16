// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"errors"
	"flag"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const defaultPort = 8086
const maxMovies = 16
const maxHeaders = 4096

type bookmark struct{ title, host, path string }

// Only -https opts into this starter list. -https-host by itself remains
// an exact custom allowlist, and file-only mode never enables the bridge.
var starterSites = []bookmark{
	{"Example Domain", "example.org", "/"},
	{"IANA reserved domains", "www.iana.org", "/domains/reserved"},
	{"HTTP/1.0 specification (text)", "www.rfc-editor.org", "/rfc/rfc1945.txt"},
}

func bridgeSetup(starters, anyPublic bool, custom []string) (http.Handler, []bookmark, error) {
	if !starters && !anyPublic && len(custom) == 0 {
		return nil, nil, nil
	}
	var bookmarks []bookmark
	if starters || anyPublic {
		bookmarks = append(bookmarks, starterSites...)
	}
	hosts := make([]string, 0, len(bookmarks)+len(custom))
	for _, b := range bookmarks {
		hosts = append(hosts, b.host)
	}
	for _, name := range custom {
		host := strings.ToLower(name)
		if !slices.Contains(hosts, host) {
			bookmarks = append(bookmarks, bookmark{host, host, "/"})
			hosts = append(hosts, host)
		}
	}
	bridge, err := newPublicBridge(hosts, anyPublic)
	if err != nil {
		return nil, nil, err
	}
	var page strings.Builder
	page.WriteString("<html><head><title>elksTV HTTPS</title></head><body><h1>elksTV HTTPS</h1>")
	page.WriteString("<p>Choose a public site. elksTV checks its HTTPS connection; this LAN connection is plain HTTP. Do not use it for passwords or sign-ins.</p>")
	if anyPublic {
		page.WriteString("<form method=\"get\" action=\"/https/\"><label>Public HTTPS URL <input name=\"url\" type=\"text\" size=\"40\"></label><input type=\"submit\" value=\"Open\"></form><p>Or add the host and path to this start-page address.</p>")
	}
	page.WriteString("<ul>")
	for _, b := range bookmarks {
		fmt.Fprintf(&page, "<li><a href=\"/https/%s%s\">%s</a></li>", html.EscapeString(b.host), html.EscapeString(b.path), html.EscapeString(b.title))
	}
	page.WriteString("</ul></body></html>")
	body := page.String()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/https/" {
			bridge.ServeHTTP(w, r)
			return
		}
		if r.URL.RawQuery != "" {
			if !anyPublic || len(r.URL.RawQuery) > 3*bridgeMaxURL {
				http.Error(w, "URL entry requires public HTTPS mode", http.StatusBadRequest)
				return
			}
			target, ok := bridge.submittedURL(r.URL.Query().Get("url"))
			if !ok {
				http.Error(w, "enter a public https:// URL without credentials or port", http.StatusBadRequest)
				return
			}
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("Location", target)
			w.WriteHeader(http.StatusSeeOther)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, body)
		}
	}), bookmarks, nil
}

type movie struct {
	file  *os.File
	label string
	size  int64
}

type list []string

func (l *list) Set(x string) error { *l = append(*l, x); return nil }
func (l *list) String() string     { return strings.Join(*l, ", ") }

func selectedPaths(paths []string) (map[string]movie, error) {
	if len(paths) > maxMovies {
		return nil, fmt.Errorf("select no more than %d movies", maxMovies)
	}
	movies := make(map[string]movie, len(paths))
	ok := false
	defer func() {
		if !ok {
			closeMovies(movies)
		}
	}()
	for i, name := range paths {
		if !strings.EqualFold(filepath.Ext(name), ".r16") {
			return nil, fmt.Errorf("%q is not an .R16 file", name)
		}
		st, err := os.Stat(name)
		if err != nil {
			return nil, err
		}
		if !st.Mode().IsRegular() {
			return nil, fmt.Errorf("%q is not a regular file", name)
		}
		fd, err := os.Open(name)
		if err != nil {
			return nil, err
		}
		stat, err := fd.Stat()
		var header [24]byte
		if err != nil || !stat.Mode().IsRegular() || stat.Size() < int64(len(header)) {
			fd.Close()
			return nil, fmt.Errorf("%q has no Reel16 header", name)
		}
		if _, err := fd.ReadAt(header[:], 0); err != nil || string(header[:4]) != "R161" {
			fd.Close()
			return nil, fmt.Errorf("%q has no Reel16 R161 header", name)
		}
		key := "MOVIE.R16"
		if len(paths) > 1 {
			key = fmt.Sprintf("MOVIE%d.R16", i+1)
		}
		movies[key] = movie{fd, filepath.Base(name), stat.Size()}
	}
	ok = true
	return movies, nil
}

func closeMovies(movies map[string]movie) {
	for _, m := range movies {
		_ = m.file.Close()
	}
}

func lanAddresses() ([]netip.Addr, error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	var out []netip.Addr
	for _, a := range addrs {
		p, err := netip.ParsePrefix(a.String())
		if err != nil {
			continue
		}
		ip := p.Addr()
		if ip.Is4() && ip.IsPrivate() && !slices.Contains(out, ip) {
			out = append(out, ip)
		}
	}
	slices.SortFunc(out, netip.Addr.Compare)
	return out, nil
}

func resolveBind(s string) (netip.Addr, error) {
	if s != "" {
		ip, err := netip.ParseAddr(s)
		if err != nil || !ip.Is4() || !(ip.IsPrivate() || ip.IsLoopback()) {
			return netip.Addr{}, errors.New("-bind must be a private LAN IPv4 or an explicit loopback IPv4")
		}
		return ip, nil
	}
	ips, err := lanAddresses()
	if err != nil {
		return netip.Addr{}, fmt.Errorf("find LAN addresses: %w", err)
	}
	if len(ips) == 1 {
		return ips[0], nil
	}
	if len(ips) == 0 {
		return netip.Addr{}, errors.New("no private LAN IPv4 found; choose one with -bind")
	}
	return netip.Addr{}, fmt.Errorf("multiple LAN IPv4 addresses %v; select one with -bind", ips)
}

func peerOkay(remote string, local, client netip.Addr) bool {
	a, err := netip.ParseAddrPort(remote)
	if err != nil {
		return false
	}
	ip := a.Addr().Unmap()
	if local.IsLoopback() && !ip.IsLoopback() {
		return false
	}
	if !ip.Is4() || !(ip.IsPrivate() || (local.IsLoopback() && ip.IsLoopback())) {
		return false
	}
	return !client.IsValid() || client == ip
}

// Do not let arbitrary DNS names address this private HTTP origin. ELKS
// urlget supplies the IP but omits the destination's non-default port.
func hostOkay(r *http.Request, local netip.Addr, port int) bool {
	host := r.Host
	if host == "" {
		return r.ProtoMajor == 1 && r.ProtoMinor == 0
	}
	if p, err := netip.ParseAddrPort(host); err == nil {
		if int(p.Port()) != port {
			return false
		}
		host = p.Addr().String()
	}
	if host == local.String() {
		return true
	}
	// Explicit loopback mode also serves the standard QEMU user-network
	// alias for the host. Never accept a hostname from this exception.
	return local.IsLoopback() && host == "10.0.2.2"
}

// Optional feeds are weather first, then satellite; a nil slot stays disabled.
func makeHandler(movies map[string]movie, bridge http.Handler, local, client netip.Addr, port int, feeds ...http.Handler) http.Handler {
	slots := make(chan struct{}, 8)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		if !peerOkay(r.RemoteAddr, local, client) {
			http.Error(w, "private LAN clients only", http.StatusForbidden)
			return
		}
		if !hostOkay(r, local, port) {
			http.Error(w, "use the elksTV IP address", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "GET or HEAD only", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.IsAbs() || r.URL.Host != "" {
			http.Error(w, "use a local elksTV URL", http.StatusBadRequest)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "too many transfers", http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path == wxPath && len(feeds) > 0 && feeds[0] != nil {
			feeds[0].ServeHTTP(w, r)
			return
		}
		if r.URL.Path == satPath && len(feeds) > 1 && feeds[1] != nil {
			feeds[1].ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/https/") && bridge != nil {
			bridge.ServeHTTP(w, r)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		m, ok := movies[name]
		if !ok || r.URL.RawQuery != "" {
			http.Error(w, "movie not shared", http.StatusNotFound)
			return
		}
		if len(r.Header.Values("Range")) > 1 || strings.Contains(r.Header.Get("Range"), ",") {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", m.size))
			http.Error(w, "one byte range per request", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, name, time.Time{}, io.NewSectionReader(m.file, 0, m.size))
	})
}

// Create a fresh DOS-compatible directory before giving urlget a path.
// Neither urlget's exit status nor ELKS mv's replacement behavior can
// protect a working copy. The printed command never replaces that copy.
func printDownload(out io.Writer, base, name string, m movie) {
	file := strings.ToLower(name)
	dir := "d" + strings.TrimSuffix(file, ".r16")
	staged := dir + "/" + file
	fmt.Fprintf(out, "\n%q (%d bytes):\n  mkdir %s && urlget %s/%s > %s\n  wc -c %s\n", m.label, m.size, dir, base, name, staged, staged)
	fmt.Fprintln(out, "  Use the new file only if the byte count matches. If the directory exists, choose a new name in both lines.")
}

func run(args []string, out, errs io.Writer) error {
	f := flag.NewFlagSet("elksTV", flag.ContinueOnError)
	f.SetOutput(errs)
	bind := f.String("bind", "", "host LAN IPv4; inferred if only one is available")
	port := f.Int("port", defaultPort, "listening TCP port")
	clientFlag := f.String("client", "", "optional ELKS client IPv4 to allow")
	starters := f.Bool("https", false, "enable the public HTTPS bridge with starter bookmarks")
	anyPublic := f.Bool("https-any", false, "allow any public HTTPS hostname on this trusted LAN")
	weatherFlag := f.Bool("weather-callaway", false, "enable supplemental NWS Callaway County alerts")
	satFlag := f.String("satellite-file", "", "share one locally prepared .SAT snapshot (no provider lookup)")
	var hosts list
	f.Var(&hosts, "https-host", "allow this exact public HTTPS host (repeat as needed)")
	f.Usage = func() {
		fmt.Fprintln(errs, "Usage: elksTV [options] [MOVIE.R16 ...]")
		f.PrintDefaults()
	}
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if f.NArg() == 0 && len(hosts) == 0 && !*starters && !*anyPublic && !*weatherFlag && *satFlag == "" {
		f.Usage()
		return errors.New("select a movie or opt into a specific relay source")
	}
	if *port < 1024 || *port > 65535 {
		return errors.New("-port must be 1024 through 65535")
	}
	ip, err := resolveBind(*bind)
	if err != nil {
		return err
	}
	var client netip.Addr
	if *clientFlag != "" {
		client, err = netip.ParseAddr(*clientFlag)
		if err != nil || !client.Is4() || !peerOkay(netip.AddrPortFrom(client, 1).String(), ip, netip.Addr{}) {
			return errors.New("-client must be an appropriate private IPv4 for this listener")
		}
	}
	movies, err := selectedPaths(f.Args())
	if err != nil {
		return err
	}
	defer closeMovies(movies)
	bridge, bookmarks, err := bridgeSetup(*starters, *anyPublic, hosts)
	if err != nil {
		return err
	}
	var weather http.Handler
	if *weatherFlag {
		weather, err = newWeatherRelay()
		if err != nil {
			return err
		}
	}
	var satellite http.Handler
	if *satFlag != "" {
		sat, err := newSatelliteRelay(*satFlag)
		if err != nil {
			return err
		}
		defer sat.Close()
		satellite = sat
	}
	listener, err := net.Listen("tcp4", net.JoinHostPort(ip.String(), strconv.Itoa(*port)))
	if err != nil {
		return err
	}
	defer listener.Close()
	base := "http://" + listener.Addr().String()

	fmt.Fprintf(out, "elksTV listening on %s. Trusted LAN only; Ctrl+C to stop.\n", base)
	keys := make([]string, 0, len(movies))
	for name := range movies {
		keys = append(keys, name)
	}
	slices.Sort(keys)
	for _, name := range keys {
		m := movies[name]
		printDownload(out, base, name, m)
	}
	if bridge != nil {
		if *anyPublic {
			fmt.Fprintln(out, "\nAny public HTTPS hostname enabled. Only use on a trusted LAN; -client can restrict it to one ELKS machine.")
		}
		fmt.Fprintf(out, "\nPublic HTTPS start page (no logins): %s/https/\n", base)
		for _, b := range bookmarks {
			fmt.Fprintf(out, "  %s: %s/https/%s%s\n", b.title, base, b.host, b.path)
		}
	}
	if weather != nil {
		fmt.Fprintf(out, "\nSupplemental NWS Callaway snapshot: %s%s\n", base, wxPath)
	}
	if satellite != nil {
		fmt.Fprintf(out, "\nPrepared local satellite snapshot (no provider lookup): %s%s\n", base, satPath)
		fmt.Fprintf(out, "  mkdir sat && urlget %s%s > sat/goes20.sat\n", base, satPath)
		fmt.Fprintln(out, "  wc -c sat/goes20.sat")
		fmt.Fprintln(out, "  12809 bytes = image, 9 = unavailable; the separate wxsat viewer checks header and age. Use a new directory if sat already exists.")
	}
	srv := &http.Server{
		Handler:           makeHandler(movies, bridge, ip, client, *port, weather, satellite),
		ReadHeaderTimeout: 8 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 8 * time.Minute, IdleTimeout: 15 * time.Second,
		MaxHeaderBytes: maxHeaders,
	}
	return srv.Serve(listener)
}

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "elksTV:", err)
		os.Exit(1)
	}
}
