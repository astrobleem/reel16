// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const satPath = "/GOES20.SAT"
const satSize = 9 + 160*160/2
const satFirst = 1735689600 // same range as native wxsat
const satLast = 2147483647
const satFresh = 20 * 60 // seconds, same cutoff as satpack/wxsat

// Only the operator-selected local .SAT file is shared. The parent directory
// is pinned while the relay runs, so a request cannot select any other path.
// The local producer must prepare a whole product and replace the file; no
// provider lookup or authentication is performed here.
type satelliteRelay struct {
	root    *os.Root
	dir     string
	dirInfo os.FileInfo
	name    string
	clock   func() time.Time

	mu                sync.Mutex
	clockHigh, newest int64
	last              []byte
	conflict          bool
}

func newSatelliteRelay(path string) (*satelliteRelay, error) {
	if path == "" || !strings.EqualFold(filepath.Ext(path), ".sat") {
		return nil, fmt.Errorf("-satellite-file requires a local .SAT file")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	dir, name := filepath.Dir(absolute), filepath.Base(absolute)
	if strings.ContainsAny(name, ":/\\") {
		return nil, fmt.Errorf("-satellite-file requires a regular .SAT filename")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	info, err := root.Stat(".")
	if err != nil || !info.IsDir() {
		root.Close()
		return nil, fmt.Errorf("-satellite-file parent is not an available directory")
	}
	// A producer may create the selected file after startup, but an existing
	// symlink, directory or special object is not an admitted source.
	if st, err := root.Lstat(name); err == nil {
		if !st.Mode().IsRegular() {
			root.Close()
			return nil, fmt.Errorf("-satellite-file must be a regular file, not a link or special object")
		}
	} else if !os.IsNotExist(err) {
		root.Close()
		return nil, err
	}
	return &satelliteRelay{root: root, dir: dir, dirInfo: info, name: name, clock: time.Now}, nil
}

func (s *satelliteRelay) Close() error { return s.root.Close() }

func (s *satelliteRelay) sameDirectory() bool {
	info, err := os.Stat(s.dir)
	return err == nil && info.IsDir() && os.SameFile(s.dirInfo, info)
}

func satSame(a, b os.FileInfo) bool {
	return a != nil && b != nil && a.Mode().IsRegular() && b.Mode().IsRegular() &&
		a.Size() == satSize && b.Size() == satSize && os.SameFile(a, b) && a.ModTime().Equal(b.ModTime())
}

// Fully admit the selected product before writing a single response byte.
// Two bounded reads of the same regular file plus identity/size/mtime checks
// catch ordinary interrupted writes and replacements. This is not an
// authenticity checksum or a guarantee about hostile local writers.
func (s *satelliteRelay) readPrepared() []byte {
	if !s.sameDirectory() {
		return nil
	}
	pre, err := s.root.Lstat(s.name)
	if err != nil || !pre.Mode().IsRegular() || pre.Size() != satSize {
		return nil
	}
	flags := os.O_RDONLY
	if runtime.GOOS != "windows" {
		// A local type replacement must not leave a Unix request stuck
		// opening a named pipe. Regular-file reads are unchanged.
		flags |= syscall.O_NONBLOCK
	}
	f, err := s.root.OpenFile(s.name, flags, 0)
	if err != nil {
		return nil
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !satSame(pre, opened) {
		return nil
	}
	first, second := make([]byte, satSize), make([]byte, satSize)
	if n, err := f.ReadAt(first, 0); n != len(first) || err != nil {
		return nil
	}
	if n, err := f.ReadAt(second, 0); n != len(second) || err != nil || !bytes.Equal(first, second) {
		return nil
	}
	var suffix [1]byte
	if n, err := f.ReadAt(suffix[:], satSize); n != 0 || err != io.EOF {
		return nil
	}
	after, err := f.Stat()
	if err != nil || !satSame(opened, after) {
		return nil
	}
	leaf, err := s.root.Lstat(s.name)
	if err != nil || !satSame(after, leaf) || !s.sameDirectory() {
		return nil
	}
	if string(first[:4]) != "WXS1" || first[4] != 'L' {
		return nil
	}
	return first
}

// Refuse a rolled back or contradictory generation, even when its timestamp
// is still recent. A missing file never serves the last cached product as new.
func (s *satelliteRelay) snapshot() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	body := s.readPrepared()
	now := s.clock().Unix()
	trusted := now >= satFirst && now <= satLast && now >= s.clockHigh
	if trusted {
		s.clockHigh = now
	}
	unavailable := []byte("WXS1U\x00\x00\x00\x00")
	if body == nil {
		return unavailable
	}
	stamp := int64(binary.BigEndian.Uint32(body[5:9]))
	if stamp < satFirst || stamp > satLast {
		return unavailable
	}
	if stamp == s.newest && !bytes.Equal(body, s.last) {
		s.conflict = true
	}
	if !trusted || stamp > now || now-stamp >= satFresh || stamp < s.newest ||
		(stamp == s.newest && s.conflict) {
		return unavailable
	}
	if stamp > s.newest {
		s.newest = stamp
		s.last = body
		s.conflict = false
	}
	return body
}

func (s *satelliteRelay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.EscapedPath() != satPath || r.URL.RawQuery != "" || r.URL.ForceQuery {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "GET or HEAD only", http.StatusMethodNotAllowed)
		return
	}
	if len(r.Header.Values("Range")) != 0 {
		// A client must receive one whole admitted product, not resume or
		// combine pieces from different observations.
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	body := s.snapshot()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Accept-Ranges", "none")
	if r.Method == http.MethodGet {
		_, _ = w.Write(body)
	}
}
