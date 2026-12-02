// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"crypto/tls"
	"errors"
	"html"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	bridgeMount    = "/https/"
	bridgeMaxURL   = 4096
	bridgeMaxHTML  = 512 << 10
	bridgeMaxAsset = 2 << 20
)

type httpsBridge struct {
	allowPublic bool
	hosts       map[string]struct{}
	client      *http.Client
	slots       chan struct{}
	lookup      func(context.Context, string) ([]net.IPAddr, error)
	dialIP      func(context.Context, string, string) (net.Conn, error)
	localAddrs  func() ([]net.Addr, error)
}

func newBridge(hosts []string) (http.Handler, error) {
	return newPublicBridge(hosts, false)
}

func newPublicBridge(hosts []string, anyPublic bool) (*httpsBridge, error) {
	b := &httpsBridge{
		allowPublic: anyPublic,
		hosts:       make(map[string]struct{}, len(hosts)),
		slots:       make(chan struct{}, 12),
		lookup:      net.DefaultResolver.LookupIPAddr,
		localAddrs:  net.InterfaceAddrs,
		dialIP:      (&net.Dialer{Timeout: 4 * time.Second}).DialContext,
	}
	for _, host := range hosts {
		name, ok := bridgeHost(host)
		if !ok {
			return nil, errors.New("-https-host expects an exact DNS name without a scheme, path, wildcard, IP, or port")
		}
		b.hosts[name] = struct{}{}
	}
	b.client = &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: &http.Transport{
			// Deliberately do not inherit an environment HTTP proxy. All
			// network destinations must pass our pinned public-IP dialer.
			DialContext:            b.dial,
			TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout:    5 * time.Second,
			ResponseHeaderTimeout:  8 * time.Second,
			MaxResponseHeaderBytes: 32 << 10,
			IdleConnTimeout:        30 * time.Second,
			MaxConnsPerHost:        4,
			MaxIdleConnsPerHost:    2,
			MaxIdleConns:           12,
		},
	}
	return b, nil
}

func bridgeHost(s string) (string, bool) {
	if len(s) < 3 || len(s) > 253 || net.ParseIP(s) != nil {
		return "", false
	}
	labels := strings.Split(s, ".")
	if len(labels) < 2 {
		return "", false
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", false
		}
		for _, c := range []byte(label) {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return "", false
			}
		}
	}
	// Neither IPv4 alternative spellings nor local DNS suffixes are useful.
	top := strings.ToLower(labels[len(labels)-1])
	if !(top[0] >= 'a' && top[0] <= 'z') {
		return "", false
	}
	switch top {
	case "arpa", "example", "internal", "invalid", "lan", "local", "localhost", "localdomain", "onion", "test":
		return "", false
	}
	return strings.ToLower(s), true
}

func bridgePrefixes(list string) []netip.Prefix {
	var out []netip.Prefix
	for _, value := range strings.Fields(list) {
		out = append(out, netip.MustParsePrefix(value))
	}
	return out
}

var bridgeV6Global = netip.MustParsePrefix("2000::/3")
var bridgeSpecial = bridgePrefixes(
	"0.0.0.0/8 10.0.0.0/8 100.64.0.0/10 127.0.0.0/8 168.63.129.16/32 169.254.0.0/16 172.16.0.0/12 " +
		"192.0.0.0/24 192.0.2.0/24 192.88.99.0/24 192.168.0.0/16 198.18.0.0/15 198.51.100.0/24 " +
		"203.0.113.0/24 224.0.0.0/4 240.0.0.0/4 2001::/23 2001:db8::/32 2002::/16 3fff::/20",
)

func bridgePublicIP(ip net.IPAddr) (netip.Addr, bool) {
	addr, ok := netip.AddrFromSlice(ip.IP)
	if !ok || ip.Zone != "" {
		return netip.Addr{}, false
	}
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() ||
		(addr.Is6() && !bridgeV6Global.Contains(addr)) {
		return netip.Addr{}, false
	}
	for _, prefix := range bridgeSpecial {
		if prefix.Contains(addr) {
			return netip.Addr{}, false
		}
	}
	return addr, true
}

func (b *httpsBridge) permits(s string) (string, bool) {
	host, ok := bridgeHost(s)
	if !ok {
		return "", false
	}
	_, ok = b.hosts[host]
	return host, ok || b.allowPublic
}

func (b *httpsBridge) dial(ctx context.Context, network, address string) (net.Conn, error) {
	hostport, port, err := net.SplitHostPort(address)
	host, ok := b.permits(hostport)
	if err != nil || !ok || port != "443" || network != "tcp" {
		return nil, errors.New("HTTPS destination not allowed")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// Resolve an absolute DNS name without search-domain suffixes. Reject
	// mixed public/private answers rather than relying on DNS answer order.
	addrs, err := b.lookup(ctx, host+".")
	if err != nil || len(addrs) == 0 || len(addrs) > 64 {
		return nil, errors.New("HTTPS DNS lookup failed")
	}
	localIfaces, err := b.localAddrs()
	if err != nil {
		return nil, errors.New("could not verify local interface addresses")
	}
	localIPs := make(map[netip.Addr]struct{}, len(localIfaces))
	for _, a := range localIfaces {
		address, _, _ := strings.Cut(a.String(), "/")
		if ip, err := netip.ParseAddr(address); err == nil {
			localIPs[ip.WithZone("").Unmap()] = struct{}{}
		}
	}
	ips := make([]netip.Addr, 0, len(addrs))
	for _, address := range addrs {
		ip, ok := bridgePublicIP(address)
		if !ok {
			return nil, errors.New("HTTPS DNS did not resolve exclusively to public addresses")
		}
		if _, isLocal := localIPs[ip]; isLocal {
			return nil, errors.New("HTTPS DNS resolved to a local interface")
		}
		ips = append(ips, ip)
	}
	// Passing only an already validated numeric address closes the gap
	// between the security check and the connection's DNS resolution.
	for _, ip := range ips {
		conn, err := b.dialIP(ctx, network, net.JoinHostPort(ip.String(), "443"))
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	return nil, errors.New("could not connect to HTTPS host")
}

// Clients may normalize encoded dot segments when following a mounted
// link. Never emit those, and do not reinterpret a direct request for one.
func bridgeSafePath(path string) bool {
	if strings.ContainsAny(path, "\x00\r\n\t\\") {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}

func (b *httpsBridge) requestURL(r *http.Request) (*url.URL, bool) {
	path := r.URL.EscapedPath()
	if !strings.HasPrefix(path, bridgeMount) ||
		len(path)+len(r.URL.RawQuery) > bridgeMaxURL || r.URL.IsAbs() {
		return nil, false
	}
	raw, rest, slash := strings.Cut(strings.TrimPrefix(path, bridgeMount), "/")
	host, ok := b.permits(raw)
	if !ok {
		return nil, false
	}
	if !slash {
		rest = ""
	}
	rawPath := "/" + rest
	decoded, err := url.PathUnescape(rawPath)
	if err != nil || !bridgeSafePath(decoded) {
		return nil, false
	}
	return &url.URL{
		Scheme: "https", Host: host, Path: decoded, RawPath: rawPath,
		RawQuery: r.URL.RawQuery, ForceQuery: r.URL.ForceQuery,
	}, true
}

// A submitted address becomes a same-origin redirect, never an open
// external redirect or a transfer of browser credentials.
func (b *httpsBridge) submittedURL(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if len(s) > bridgeMaxURL {
		return "", false
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Opaque != "" {
		return "", false
	}
	return b.rewrite(u, s)
}

// Resolve relative links at the upstream URL before mounting them locally.
// This also keeps ../ links, protocol-relative URLs and redirects from
// escaping the HTTPS mount or pointing to a different local elksTV route.
func (b *httpsBridge) rewrite(base *url.URL, value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > bridgeMaxURL || strings.ContainsAny(value, "\x00\t\r\n\\") {
		return "", false
	}
	ref, err := url.Parse(value)
	if err != nil || ref.Opaque != "" || ref.User != nil {
		return "", false
	}
	target := base.ResolveReference(ref)
	host, ok := b.permits(target.Host)
	if target.Scheme != "https" || target.User != nil || !ok {
		return "", false
	}
	if !bridgeSafePath(target.Path) {
		return "", false
	}
	path := target.EscapedPath()
	if path == "" {
		path = "/"
	}
	out := bridgeMount + host + path
	if target.RawQuery != "" || target.ForceQuery {
		out += "?" + target.RawQuery
	}
	if target.Fragment != "" {
		out += "#" + target.EscapedFragment()
	}
	return out, len(out) <= bridgeMaxURL
}

func bridgeResponseType(s string) (header string, markup bool, limit int64) {
	media, params, err := mime.ParseMediaType(s)
	if err != nil {
		return "", false, 0
	}
	switch media {
	case "text/html", "text/plain":
		charset := strings.ToLower(params["charset"])
		if charset == "" {
			charset = "utf-8"
		}
		// The HTML subset parser needs an ASCII-compatible encoding.
		switch charset {
		case "utf-8", "us-ascii", "iso-8859-1", "windows-1252":
			return media + "; charset=" + charset, media == "text/html", bridgeMaxHTML
		default:
			return "", false, 0
		}
	case "image/png", "image/jpeg", "image/gif", "image/bmp", "image/x-ms-bmp":
		return media, false, bridgeMaxAsset
	default:
		return "", false, 0
	}
}

func (b *httpsBridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	out := w.Header()
	out.Set("X-Content-Type-Options", "nosniff")
	out.Set("Referrer-Policy", "no-referrer")
	out.Set("Cache-Control", "no-store")
	out.Set("X-Frame-Options", "DENY")
	out.Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self'; script-src 'none'; object-src 'none'; frame-src 'none'; connect-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		out.Set("Allow", "GET, HEAD")
		http.Error(w, "HTTPS bridge accepts only GET and HEAD", http.StatusMethodNotAllowed)
		return
	}
	target, ok := b.requestURL(r)
	if !ok {
		http.Error(w, "HTTPS host not allowed or invalid bridge URL", http.StatusForbidden)
		return
	}
	select {
	case b.slots <- struct{}{}:
		defer func() { <-b.slots }()
	default:
		http.Error(w, "HTTPS bridge is busy", http.StatusServiceUnavailable)
		return
	}

	upstream, err := http.NewRequestWithContext(r.Context(), r.Method, target.String(), nil)
	if err != nil {
		http.Error(w, "Invalid HTTPS origin URL", http.StatusBadRequest)
		return
	}
	upstream.Header.Set("User-Agent", "elksTV HTTPS bridge")
	upstream.Header.Set("Accept", "text/html,text/plain,image/png,image/jpeg,image/gif,image/bmp")
	resp, err := b.client.Do(upstream)
	if err != nil {
		http.Error(w, "Cannot reach HTTPS origin", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 301, 302, 303, 307, 308:
		location, ok := b.rewrite(target, resp.Header.Get("Location"))
		if !ok {
			http.Error(w, "HTTPS redirect destination not allowed", http.StatusBadGateway)
			return
		}
		out.Set("Location", location)
		w.WriteHeader(resp.StatusCode)
		return
	case http.StatusNoContent:
		w.WriteHeader(resp.StatusCode)
		return
	}
	if resp.StatusCode != http.StatusOK && (resp.StatusCode < 400 || resp.StatusCode > 599) {
		http.Error(w, "Unsupported HTTPS origin response", http.StatusBadGateway)
		return
	}

	mimeType, markup, limit := bridgeResponseType(resp.Header.Get("Content-Type"))
	encoding := resp.Header.Get("Content-Encoding")
	if limit == 0 || (encoding != "" && !strings.EqualFold(encoding, "identity")) {
		http.Error(w, "Unsupported HTTPS content type or encoding", http.StatusUnsupportedMediaType)
		return
	}
	if resp.ContentLength > limit {
		http.Error(w, "HTTPS response exceeds bridge limit", http.StatusBadGateway)
		return
	}
	if r.Method == http.MethodHead {
		out.Set("Content-Type", mimeType)
		w.WriteHeader(resp.StatusCode)
		return
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(body)) > limit {
		http.Error(w, "HTTPS response failed or exceeds bridge limit", http.StatusBadGateway)
		return
	}
	if markup {
		filtered, ok := b.basicHTML(target, string(body))
		if !ok {
			http.Error(w, "HTTPS page exceeds bridge HTML limit", http.StatusBadGateway)
			return
		}
		body = []byte(filtered)
	}
	out.Set("Content-Type", mimeType)
	out.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(body)
}

func bridgeSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f'
}
func bridgeName(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
		c == '-' || c == ':' || c == '_'
}
func bridgeTagType(tag string) (keep, void, raw bool) {
	switch tag {
	case "html", "head", "body", "title", "a", "p", "h1", "h2", "h3", "h4", "h5", "h6",
		"div", "span", "section", "article", "header", "footer", "nav", "main",
		"ul", "ol", "li", "dl", "dt", "dd", "strong", "b", "em", "i", "u", "s", "small",
		"table", "thead", "tbody", "tfoot", "tr", "td", "th", "caption", "pre", "code",
		"blockquote", "kbd", "samp", "sub", "sup", "center", "figure", "figcaption":
		return true, false, false
	case "img", "br", "hr":
		return true, true, false
	case "script", "style", "textarea", "xmp", "iframe", "object", "noscript",
		"noembed", "noframes", "svg", "math", "template", "plaintext":
		return false, false, true
	default:
		return false, false, false
	}
}

func bridgeTagEnd(s string, offset int) int {
	var quote byte
	for i := offset; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
		} else if c == '\'' || c == '"' {
			quote = c
		} else if c == '>' {
			return i
		}
	}
	return -1
}

func bridgeRawEnd(s string, tag string, start int) int {
	if tag == "plaintext" {
		return len(s)
	}
	for i := start; ; {
		n := strings.Index(s[i:], "</")
		if n < 0 {
			return len(s)
		}
		i += n + 2
		j := i + len(tag)
		if j < len(s) && strings.EqualFold(s[i:j], tag) && (bridgeSpace(s[j]) || s[j] == '>') {
			if end := bridgeTagEnd(s, j); end >= 0 {
				return end + 1
			}
			return len(s)
		}
	}
}

// Emit a deliberately small static HTML subset. Only anchor href and image
// src can contain URLs. Active markup, event attributes, styles, forms, base
// URLs and refresh metadata cannot enter the local origin.
func (b *httpsBridge) basicHTML(base *url.URL, s string) (string, bool) {
	var out strings.Builder
	out.Grow(len(s))
	for i := 0; i < len(s); {
		n := strings.IndexByte(s[i:], '<')
		if n < 0 {
			out.WriteString(s[i:])
			break
		}
		out.WriteString(s[i : i+n])
		i += n
		if strings.HasPrefix(s[i:], "<!--") {
			end := strings.Index(s[i+4:], "-->")
			if end < 0 {
				break
			}
			i += 7 + end
			continue
		}
		j := i + 1
		closing := j < len(s) && s[j] == '/'
		if closing {
			j++
		}
		k := j
		for k < len(s) && bridgeName(s[k]) {
			k++
		}
		if k == j {
			if j < len(s) && (s[j] == '!' || s[j] == '?') {
				end := bridgeTagEnd(s, j)
				if end < 0 {
					break
				}
				i = end + 1
			} else {
				out.WriteString("&lt;")
				i++
			}
			continue
		}
		end := bridgeTagEnd(s, k)
		if end < 0 {
			break
		}
		tag := strings.ToLower(s[j:k])
		i = end + 1
		keep, void, raw := bridgeTagType(tag)
		if raw && !closing {
			i = bridgeRawEnd(s, tag, i)
		}
		if !keep || closing && void {
			continue
		}
		out.WriteByte('<')
		if closing {
			out.WriteByte('/')
		}
		out.WriteString(tag)
		if !closing {
			b.bridgeAttributes(&out, base, tag, s[k:end])
		}
		out.WriteByte('>')
		// Most tags shrink in size, but many rewritten links may expand.
		// Output stays bounded even for repetitive malicious origin HTML.
		if out.Len() > bridgeMaxAsset {
			return "", false
		}
	}
	if out.Len() > bridgeMaxAsset {
		return "", false
	}
	return out.String(), true
}

func (b *httpsBridge) bridgeAttributes(out *strings.Builder, base *url.URL, tag, attrs string) {
	seen := make(map[string]bool)
	for i := 0; i < len(attrs); {
		j := i
		for j < len(attrs) && bridgeName(attrs[j]) {
			j++
		}
		if j == i {
			i++
			continue
		}
		name := strings.ToLower(attrs[i:j])
		i = j
		for i < len(attrs) && bridgeSpace(attrs[i]) {
			i++
		}
		if i == len(attrs) || attrs[i] != '=' {
			continue
		}
		i++
		for i < len(attrs) && bridgeSpace(attrs[i]) {
			i++
		}
		if i == len(attrs) {
			return
		}
		var value string
		if attrs[i] == '"' || attrs[i] == '\'' {
			end := strings.IndexByte(attrs[i+1:], attrs[i])
			if end < 0 {
				return
			}
			value = attrs[i+1 : i+1+end]
			i += end + 2
		} else {
			j = i
			for i < len(attrs) && !bridgeSpace(attrs[i]) {
				i++
			}
			value = attrs[j:i]
		}

		// Copy only this small non-interactive set of attributes.
		if seen[name] {
			continue
		}
		if name == "href" && tag == "a" || name == "src" && tag == "img" {
			rewritten, ok := b.rewrite(base, html.UnescapeString(value))
			if !ok {
				continue
			}
			value = rewritten
		} else if name == "title" || name == "alt" && tag == "img" {
			value = html.UnescapeString(value)
			if len(value) > 1024 {
				continue
			}
		} else if (tag == "img" && (name == "width" || name == "height")) ||
			((tag == "td" || tag == "th") && (name == "colspan" || name == "rowspan")) {
			n, err := strconv.ParseUint(value, 10, 16)
			if err != nil || n == 0 || n > 4096 {
				continue
			}
			value = strconv.FormatUint(n, 10)
		} else {
			continue
		}
		seen[name] = true
		out.WriteByte(' ')
		out.WriteString(name)
		out.WriteString("=\"")
		out.WriteString(html.EscapeString(value))
		out.WriteByte('"')
	}
}
