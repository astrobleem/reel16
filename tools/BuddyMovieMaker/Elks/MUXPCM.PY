# SPDX-License-Identifier: GPL-3.0-or-later
"""Bundle an existing WZR1 movie and unsigned 8-bit mono 8 kHz PCM."""
from pathlib import Path
import argparse
import struct
import sys

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / 'Cga'))
from encode import copy_exact, pcm_length


def video_length(video):
    header = video.read(24)
    if len(header) != 24:
        raise ValueError('Short WZR1 header')
    magic, width, height, fps, head, frames, ms, limit = struct.unpack('<4s4H3I', header)
    if (magic != b'WZR1' or (width, height) != (160, 100) or limit != 16384
            or fps not in (2, 4, 8, 16) or not 0 < frames <= 9600
            or not 0 < ms <= 600000 or not (frames - 1) * 1000 // fps < ms <= frames * 1000 // fps
            or head != ((24 + (frames + 1) * 4 + 511) & ~511)):
        raise ValueError('Invalid WZR1 header')
    count = (frames + 1) * 4
    index = video.read(count)
    if len(index) != count:
        raise ValueError('Short WZR1 index')
    offsets = struct.unpack(f'<{frames + 1}I', index)
    size = video.seek(0, 2)
    if (offsets[0] != head or offsets[-1] != size or size + ms * 8 > 0x7fffffff
            or any(o & 511 for o in offsets)
            or any(not 0 < b - a <= 16384 for a, b in zip(offsets, offsets[1:]))):
        raise ValueError('Invalid WZR1 frame index')
    video.seek(4)
    return size - 4, ms


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('wzr', type=Path)
    parser.add_argument('pcm', type=Path)
    parser.add_argument('movie', type=Path)
    a = parser.parse_args()
    created = False
    try:
        with a.wzr.open('rb') as video, a.pcm.open('rb') as pcm:
            length, ms = video_length(video)
            audio_length = pcm_length(pcm, ms)
            with a.movie.open('xb') as dst:
                created = True
                dst.write(b'R161')
                copy_exact(video, dst, length)
                copy_exact(pcm, dst, audio_length)
    except (OSError, ValueError) as error:
        if created:
            a.movie.unlink(missing_ok=True)
        parser.exit(1, f'{error}\n')


if __name__ == '__main__':
    main()
