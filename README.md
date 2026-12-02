# Reel16

Reel16 turns modern video into 160×100, 16-color RGBI movies for ELKS.
A single `MOVIE.R16` contains both the picture and the optional audible
track. Source video is never uploaded by the browser encoder.

## Encode a movie

Open [encoder/index.html](encoder/index.html) locally in a current Chrome
or Edge. Pick a compatible MP4 or WebM, choose a frame rate and dither,
and save the `.R16`. Ordered dither at 4 fps is a good first try on a
386; 2 fps reads less disk. A video with no sound uses digital silence.

For Internet Archive, paste a public item or MP4/WebM link in the
Archive.org picker. If the Archive CDN blocks browser import, use
Download instead, then open the saved file. The local companion supports
direct Archive imports without yt-dlp.

The optional [Windows companion](encoder/README.txt) uses Node.js and
`yt-dlp` to import supported YouTube URLs on your own PC. It needs a
video you have permission to download and does not use sign-in or cookies.
Browser-local file conversion works without either dependency.

## Run on ELKS

Build with the ELKS IA16 compiler on PATH and a matching Microwindows
source tree whose `src/lib/libnano-X.a` has been built for ELKS:

```sh
cd tools/BuddyMovieMaker/Elks
make nx MW=/path/to/microwindows/src
```

Copy `build/reel16` and your movie to ELKS. Start Nano-X and run
`./reel16 MOVIE.R16`. Sound uses the ELKS Sound Blaster driver and
`/dev/dsp`. Use `./reel16 -m MOVIE.R16` on machines without sound.
Esc closes the window. The `buddynx` invocation remains a compatibility
alias. Legacy `.WZD` video and explicit `-a TRACK.PCM` are still supported.

Two existing tracks can be combined on a modern machine, without
re-encoding. PCM must be 8-bit unsigned mono at 8 kHz:

```sh
python3 MUXPCM.PY MOVIE.WZD TRACK.PCM MOVIE.R16
```

The host CLI exporter also accepts `--embed-pcm TRACK.PCM`. Neither
Python nor Node is required on the ELKS machine.

## Container

Version 1 uses the `R161` marker, a 24-byte little-endian header, and a
sector-aligned index of independent 4-bit run-length video frames. The
last index entry marks the boundary to exactly eight PCM bytes per
millisecond of movie duration. The player streams both tracks with
independent file positions. The legacy `WZR1` marker remains video-only.
