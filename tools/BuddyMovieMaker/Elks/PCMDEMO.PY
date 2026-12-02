"""Write an original chime track for an existing deterministic WZR1 sample."""
from pathlib import Path
from math import sin, tau
import argparse
import struct

RATE = 8000
NOTES = (523, 659, 784, 1047)


def demo_pcm(duration_ms):
    # The accents are exactly one second apart, making timing easy to check.
    # Shape the notes at both ends so the waveform never clicks.
    for sample in range(duration_ms * (RATE // 1000)):
        beat, n = divmod(sample, RATE)
        envelope = max(0., min(1., n / 64, (RATE * 3 // 4 - n) / 320))
        yield round(128 + 80 * envelope * sin(tau * NOTES[beat % len(NOTES)] * n / RATE))


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('wzr', type=Path)
    parser.add_argument('pcm', type=Path)
    args = parser.parse_args()
    with args.wzr.open('rb') as movie:
        header = movie.read(24)
    if len(header) != 24 or header[:4] != b'WZR1':
        parser.error('the demo requires a WZR1 movie')
    duration_ms, = struct.unpack_from('<I', header, 16)
    if not 0 < duration_ms <= 10000:
        parser.error('run this generator on a short (up to 10-second) demo')
    with args.pcm.open('xb') as soundtrack:
        soundtrack.write(bytes(demo_pcm(duration_ms)))
