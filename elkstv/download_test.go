// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestDownloadCreatesADifferentDirectory(t *testing.T) {
	for _, suffix := range []string{"", "1", "16"} {
		name := "MOVIE" + suffix + ".R16"
		file := strings.ToLower(name)
		dir := "dmovie" + suffix
		var out bytes.Buffer
		printDownload(&out, "http://10.0.2.2:8086", name, movie{label: "Test movie", size: 123})
		want := fmt.Sprintf("mkdir %s && urlget http://10.0.2.2:8086/%s > %s/%s\n  wc -c %s/%s", dir, name, dir, file, dir, file)
		if !strings.Contains(out.String(), want) || !strings.Contains(out.String(), "123 bytes") {
			t.Fatalf("missing guarded command or size: %s", out.String())
		}
		if len(dir) > 8 || strings.Contains(out.String(), "> "+file) {
			t.Fatalf("unsafe destination: %s", out.String())
		}
	}
}
