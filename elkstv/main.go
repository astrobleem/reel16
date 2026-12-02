// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"errors"
	"flag"
	"fmt"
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

func makeHandler(movies map[string]movie, bridge http.Handler, local, client netip.Addr, port int) http.Handler {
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

func run(args []string, out, errs io.Writer) error {
	f := flag.NewFlagSet("elksTV", flag.ContinueOnError)
	f.SetOutput(errs)
	bind := f.String("bind", "", "host LAN IPv4; inferred if only one is available")
	port := f.Int("port", defaultPort, "listening TCP port")
	clientFlag := f.String("client", "", "optional ELKS client IPv4 to allow")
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
	if f.NArg() == 0 && len(hosts) == 0 {
		f.Usage()
		return errors.New("select a movie or enable a specific HTTPS host")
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
	var bridge http.Handler
	if len(hosts) != 0 {
		bridge, err = newBridge(hosts)
		if err != nil {
			return err
		}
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
		fmt.Fprintf(out, "\n%q (%d bytes):\n  urlget %s/%s > %s\n", m.label, m.size, base, name, strings.ToLower(name))
	}
	if len(hosts) != 0 {
		fmt.Fprintln(out, "\nPublic HTTPS bridge (no logins):")
		for _, host := range hosts {
			fmt.Fprintf(out, "  %s/https/%s/\n", base, strings.ToLower(host))
		}
	}
	srv := &http.Server{
		Handler:           makeHandler(movies, bridge, ip, client, *port),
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
