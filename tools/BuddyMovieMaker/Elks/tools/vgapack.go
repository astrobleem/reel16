// vgapack is an offline, lossless Reel16 profile experiment. It emits the
// existing WZR1/R161 wire format and does not change the audio.
package main

import (
	"encoding/binary"
	"flag"
	"fmt"
	"io"
	"os"
)

const (
	cells      = 8000
	sector     = 512
	maxPacket  = 16384
	maxFrames  = 9600
	maxFile    = maxFrames*maxPacket + 5_000_000
	maxRuntime = 600000
)

var le = binary.LittleEndian

func aligned(n int) int { return (n + sector - 1) &^ (sector - 1) }

func unpack(dst, packet []byte) error {
	if len(packet) < 2 {
		return fmt.Errorf("missing packet length")
	}
	n := int(le.Uint16(packet))
	if n == 0 || n > len(packet)-2 {
		return fmt.Errorf("invalid packet length")
	}
	left := packet[2 : 2+n]
	position := 0
	for len(left) > 0 {
		if len(left) < 2 {
			return fmt.Errorf("truncated command")
		}
		code := le.Uint16(left)
		left = left[2:]
		length := int(code & 0x7fff)
		if length == 0 || length > cells-position {
			return fmt.Errorf("invalid command span")
		}
		if code&0x8000 != 0 {
			if len(left) == 0 {
				return fmt.Errorf("missing fill color")
			}
			for j := 0; j < length; j++ {
				dst[position+j] = left[0]
			}
			left = left[1:]
		} else {
			if length > len(left) {
				return fmt.Errorf("truncated literal")
			}
			copy(dst[position:position+length], left[:length])
			left = left[length:]
		}
		position += length
	}
	if position != cells {
		return fmt.Errorf("incomplete frame")
	}
	return nil
}

func pack(dst, raw []byte, minFill int) []byte {
	dst = dst[:2]
	first := 0
	for start := 0; start < len(raw); {
		end := start + 1
		for end < len(raw) && raw[end] == raw[start] {
			end++
		}
		if end-start >= minFill {
			if start > first {
				dst = le.AppendUint16(dst, uint16(start-first))
				dst = append(dst, raw[first:start]...)
			}
			dst = le.AppendUint16(dst, 0x8000|uint16(end-start))
			dst = append(dst, raw[start])
			first = end
		}
		start = end
	}
	if first < len(raw) {
		dst = le.AppendUint16(dst, uint16(len(raw)-first))
		dst = append(dst, raw[first:]...)
	}
	le.PutUint16(dst, uint16(len(dst)-2))
	return dst
}

func repack(data []byte, minFill int) ([]byte, error) {
	if len(data) < 24 || (string(data[:4]) != "WZR1" && string(data[:4]) != "R161") ||
		le.Uint16(data[4:]) != 160 || le.Uint16(data[6:]) != 100 || le.Uint32(data[20:]) != maxPacket {
		return nil, fmt.Errorf("not a 160x100 WZR1/R161 movie")
	}
	fps, frames, duration := int(le.Uint16(data[8:])), le.Uint32(data[12:]), le.Uint32(data[16:])
	if (fps != 2 && fps != 4 && fps != 8 && fps != 16) ||
		frames == 0 || frames > maxFrames || duration == 0 || duration > maxRuntime ||
		duration > frames*1000/uint32(fps) || duration <= (frames-1)*1000/uint32(fps) {
		return nil, fmt.Errorf("invalid movie timing")
	}
	index := func(frame uint32) int { return 24 + 4*int(frame) }
	start := aligned(index(frames + 1))
	end := len(data)
	if string(data[:4]) == "R161" {
		end -= int(duration) * 8
	}
	if end <= start || end%sector != 0 || int(le.Uint16(data[10:])) != start ||
		int(le.Uint32(data[index(0):])) != start || int(le.Uint32(data[index(frames):])) != end {
		return nil, fmt.Errorf("invalid movie index or audio size")
	}
	out := append([]byte(nil), data[:start]...)
	var raw [cells]byte
	var pad [sector]byte
	packet := make([]byte, 2, cells+4)
	offset := start
	for frame := uint32(0); frame < frames; frame++ {
		next := int(le.Uint32(data[index(frame+1):]))
		if next <= offset || next > end || next%sector != 0 || next-offset > maxPacket {
			return nil, fmt.Errorf("frame %d: invalid index span", frame)
		}
		if err := unpack(raw[:], data[offset:next]); err != nil {
			return nil, fmt.Errorf("frame %d: %w", frame, err)
		}
		packet = pack(packet, raw[:], minFill)
		le.PutUint32(out[index(frame):], uint32(len(out)))
		out = append(out, packet...)
		out = append(out, pad[:aligned(len(out))-len(out)]...)
		offset = next
	}
	le.PutUint32(out[index(frames):], uint32(len(out)))
	return append(out, data[end:]...), nil
}

func run(input, output string, minFill int) error {
	f, err := os.Open(input)
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return err
	}
	if len(raw) > maxFile {
		return fmt.Errorf("movie too large")
	}
	packed, err := repack(raw, minFill)
	if err != nil {
		return err
	}
	dest, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	_, err = dest.Write(packed)
	if err == nil {
		err = dest.Close()
	} else {
		_ = dest.Close()
	}
	if err != nil {
		_ = os.Remove(output)
	}
	return err
}

func main() {
	minFill := flag.Int("min-fill", 9, "minimum repeated pixel pairs for a fill command")
	flag.Parse()
	if flag.NArg() != 2 || *minFill < 5 || *minFill > cells+1 {
		fmt.Fprintln(os.Stderr, "usage: vgapack [-min-fill 5..8001] input output")
		os.Exit(2)
	}
	if err := run(flag.Arg(0), flag.Arg(1), *minFill); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
