# SPDX-License-Identifier: GPL-3.0-or-later
"""Exercise the legacy and Reel16 encoder routes with local generated fixtures."""
from pathlib import Path
import struct
import subprocess
import sys
import tempfile
import unittest

ELKS = Path(__file__).resolve().parent
PACK = ELKS.parent / 'Cga' / 'PACKCGA.PY'
MUX = ELKS / 'MUXPCM.PY'


class Reel16Tests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.raw = self.root / 'source.wzv'
        self.wav = self.root / 'sound.pcm'
        self.audio = bytes(range(32)) * 250
        self.wav.write_bytes(self.audio)
        frames = b''.join(bytes([i * 17]) * 8000 for i in range(4))
        self.raw.write_bytes(struct.pack('<4s4H3I', b'WZV2', 160, 100, 4, 24, 4, 1000, 8000) + frames)

    def run_tool(self, tool, *args, good=True):
        process = subprocess.run([sys.executable, '-B', str(tool), *map(str, args)],
                                 capture_output=True, text=True)
        if good:
            self.assertEqual(process.returncode, 0, process.stderr)
        else:
            self.assertNotEqual(process.returncode, 0, process.stdout)

    def test_single_output_matches_legacy_runs_and_existing_movie_mux(self):
        legacy = self.root / 'legacy'
        new = self.root / 'new'
        self.run_tool(PACK, self.raw, legacy, '--runs')
        self.run_tool(PACK, self.raw, new, '--embed-pcm', self.wav)
        self.assertEqual([x.name for x in new.iterdir()], ['MOVIE.R16'])
        old = (legacy / 'MOVIE.WZD').read_bytes()
        self.assertEqual(old[:4], b'WZR1')
        result = (new / 'MOVIE.R16').read_bytes()
        self.assertEqual(result, b'R161' + old[4:] + self.audio)
        self.assertEqual(struct.unpack_from('<I', result, 24 + 4 * 4)[0], len(old))
        muxed = self.root / 'existing.r16'
        self.run_tool(MUX, legacy / 'MOVIE.WZD', self.wav, muxed)
        self.assertEqual(muxed.read_bytes(), result)
        self.run_tool(MUX, legacy / 'MOVIE.WZD', self.wav, muxed, good=False)
        self.assertEqual(muxed.read_bytes(), result)

    def test_video_only_keeps_original_export(self):
        legacy = self.root / 'legacy'
        self.run_tool(PACK, self.raw, legacy)
        self.assertEqual(sorted(x.name for x in legacy.iterdir()),
                         ['MOVIE.CUE', 'MOVIE.WZD', 'MOVIE.WZV'])
        self.assertEqual((legacy / 'MOVIE.WZD').read_bytes()[:4], b'WZF1')

    def test_wrong_pcm_lengths_do_not_leave_an_export(self):
        dest = self.root / 'bad'
        for track in (self.audio[:-1], self.audio + b'\xff', b''):
            self.wav.write_bytes(track)
            self.run_tool(PACK, self.raw, dest, '--embed-pcm', self.wav, good=False)
            self.assertFalse(dest.exists())

    def test_existing_video_requires_exact_bounds(self):
        legacy = self.root / 'legacy'
        self.run_tool(PACK, self.raw, legacy, '--runs')
        file = legacy / 'MOVIE.WZD'
        old = file.read_bytes()
        muxed = self.root / 'failed.r16'
        for broken in (old[:22], old[:-1], old + b'\xff', b'R161' + old[4:]):
            file.write_bytes(broken)
            self.run_tool(MUX, file, self.wav, muxed, good=False)
            self.assertFalse(muxed.exists())


if __name__ == '__main__':
    unittest.main()
