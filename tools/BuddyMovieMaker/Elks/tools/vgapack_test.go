package main

import (
	"bytes"
	"math/rand"
	"testing"
)

func fixture(pcm bool) []byte {
	data := make([]byte, 2*sector)
	copy(data, "WZR1")
	le.PutUint16(data[4:], 160)
	le.PutUint16(data[6:], 100)
	le.PutUint16(data[8:], 2)
	le.PutUint16(data[10:], sector)
	le.PutUint32(data[12:], 1)
	le.PutUint32(data[16:], 500)
	le.PutUint32(data[20:], maxPacket)
	le.PutUint32(data[24:], sector)
	le.PutUint32(data[28:], 2*sector)
	le.PutUint16(data[sector:], 3)
	le.PutUint16(data[sector+2:], 0x8000|cells)
	data[sector+4] = 0x3a
	if pcm {
		copy(data, "R161")
		data = append(data, bytes.Repeat([]byte{31, 173}, 2000)...)
	}
	return data
}

func TestMixedRuns(t *testing.T) {
	rng := rand.New(rand.NewSource(688))
	raw := make([]byte, cells)
	for pos := 0; pos < len(raw); {
		value := byte(rng.Intn(256))
		count := min(rng.Intn(40)+1, len(raw)-pos)
		for range count {
			raw[pos] = value
			pos++
		}
	}
	got := make([]byte, cells)
	for _, cutoff := range []int{5, 9, 17, 8000, 8001} {
		if err := unpack(got, pack(make([]byte, 2), raw, cutoff)); err != nil || !bytes.Equal(raw, got) {
			t.Fatalf("cutoff %d round trip failed: %v", cutoff, err)
		}
	}
}

func TestPreservesAudioAndTiming(t *testing.T) {
	input := fixture(true)
	out, err := repack(input, cells+1) // Force whole-frame literal.
	if err != nil {
		t.Fatal(err)
	}
	end := int(le.Uint32(out[28:]))
	if !bytes.Equal(out[:24], input[:24]) || !bytes.Equal(out[end:], input[2*sector:]) {
		t.Fatal("header or embedded audio changed")
	}
	frame := make([]byte, cells)
	if err := unpack(frame, out[sector:end]); err != nil || !bytes.Equal(frame, bytes.Repeat([]byte{0x3a}, cells)) {
		t.Fatal("decoded frame changed", err)
	}
}

func TestRejectsInvalidContents(t *testing.T) {
	for name, damage := range map[string]func([]byte) []byte{
		"audio truncated": func(b []byte) []byte { return b[:len(b)-1] },
		"unaligned index": func(b []byte) []byte { b[28]++; return b },
		"zero fill":       func(b []byte) []byte { le.PutUint16(b[sector+2:], 0x8000); return b },
		"fill too long":   func(b []byte) []byte { le.PutUint16(b[sector+2:], 0x8000|8001); return b },
		"short packet":    func(b []byte) []byte { le.PutUint16(b[sector:], 2); return b },
		"wrong duration":  func(b []byte) []byte { le.PutUint32(b[16:], 600); return b },
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := repack(damage(fixture(true)), 9); err == nil {
				t.Fatal("accepted invalid movie")
			}
		})
	}
}
