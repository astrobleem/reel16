# Reel16

Make **160×100, 16-color movies** on a modern computer and play them in
**Nano-X on ELKS**. One `.R16` file holds both video and 8 kHz mono
audio. The browser encoder processes local files on your computer without
uploading them.

**[Open the browser encoder](https://astrobleem.github.io/reel16/)**
· **[Download The Little Crossing](https://github.com/astrobleem/reel16/releases/download/demo-little-crossing/MOVIE.R16)**

![The Reel16 browser encoder partway through encoding The Little Crossing, with the 16-color preview and progress bar visible](docs/encoder-in-progress.jpg)

*The Little Crossing*, a one-minute original Blender short with its own
score, captured while it was encoding in Chromium.

![The Little Crossing playing in the Reel16 window on an emulated ELKS Nano-X desktop](docs/nanox-playback.png)

The same film playing in Nano-X on emulated ELKS, cropped around the
player window. The demo download is the 4 fps cut with the score already
embedded (about 2 MB). It lives on the release page rather than in the
source tree.

## 1. Encode on a modern computer

1. Open the [web encoder](https://astrobleem.github.io/reel16/) in a
   recent Chrome or Edge, or open the repo's `encoder/index.html`
   locally.
2. Drop in a compatible MP4 or WebM. H.264 with AAC is a good starting
   point. Choose **4 fps** and **Ordered dither** first; try **2 fps**
   if disk reads can't keep up. Use the video's audio, a separate audio
   file, or silence.
3. Select **Encode .R16**, then **Save .R16**. No companion or server
   is needed to encode a file that's already on your computer.

The Archive.org picker accepts public item and video links. If the browser
can't import the selected file, use **Download instead** and then open
the downloaded file. The optional [local companion](encoder/README.txt)
on Windows can import supported YouTube links via `yt-dlp` and public
Archive.org files directly. Use media you have permission to download.

## 2. Get the file onto ELKS

**On a trusted LAN:** Run the one-file helper on the modern computer.
Replace `192.168.1.50` with that computer's LAN IPv4 address. Leave this
window open while ELKS downloads the file.

**Windows ([PowerShell helper](transfer/Serve-Reel16.ps1)):**

```powershell
powershell.exe -NoProfile -File .\transfer\Serve-Reel16.ps1 -Movie ".\MOVIE.R16" -Bind 192.168.1.50
```

**Mac ([system Perl helper](transfer/serve-reel16.pl), if Perl is present):**

```sh
/usr/bin/perl transfer/serve-reel16.pl "./MOVIE.R16" 192.168.1.50
```

If your Mac doesn't have Perl but has Python 3, put only the movie in an
empty folder, name it `MOVIE.R16`, enter that folder, and run
`python3 -m http.server 8086 --bind 192.168.1.50`. The Python server
shares the whole folder, unlike the one-file helper.

**On ELKS**, with networking up and space on a writable disk:

```sh
urlget http://192.168.1.50:8086/MOVIE.R16 > MOVIE.R16
ls -l MOVIE.R16
```

Compare the size with the source before playing. The demo is 2,059,520
bytes. Stop the host with **Ctrl+C** when done. The helpers serve only
the selected file; don't forward the port to the internet. See the
[ELKS file transfer guide](https://github.com/ghaerr/elks/wiki/Networking:-File-Transfers)
for setting up networking or using FTP instead. If Windows prompts,
allow it only on your private network.

**Offline:** Copy the file to a DOS/FAT volume that your ELKS machine
can mount and copy it from there. If you boot a disk image from a
PicoMEM SD card, files dropped beside the image aren't automatically
visible inside ELKS. Use a separate FAT data image or volume that the
guest can see.

## 3. Play it in Nano-X

[Download the ELKS player](https://github.com/astrobleem/reel16/releases/download/demo-little-crossing/reel16)
or build it below. Copy it to ELKS using FAT or FTP for the initial setup.
With Nano-X running and the player and movie in the current directory:

```sh
chmod +x reel16
./reel16 MOVIE.R16
```

If your FAT volume shows `movie.r16` in lowercase, use that name.
Press **Esc** to close the player. For sound, ELKS needs a Sound Blaster
driver and `/dev/dsp`. If you don't have that, run
`./reel16 -m MOVIE.R16` for silent playback. The movie plays from a
local file; direct network playback is not part of this version.

## Build the player

Use the ELKS IA16 compiler on your PATH and a matching ELKS build of
Microwindows with `src/lib/libnano-X.a`:

```sh
cd tools/BuddyMovieMaker/Elks
make nx MW=/path/to/microwindows/src
```

Copy `build/reel16` to ELKS. There is no Python or Node dependency on
the ELKS machine.

## Format and older files

Version 1 uses the `R161` marker, a 24-byte little-endian header, and a
sector-aligned index of independent 4-bit run-length video frames. The
last index entry marks the boundary to exactly eight PCM bytes per
millisecond. The player reads picture and audio with separate file
positions.

The `buddynx` command remains a compatibility alias, and the player
still accepts video-only `.WZD` files (`WZR1`) and the explicit
`-a TRACK.PCM` argument. To combine legacy video and 8 kHz
unsigned 8-bit mono PCM on a modern computer without re-encoding:

```sh
python3 MUXPCM.PY MOVIE.WZD TRACK.PCM MOVIE.R16
```

The host command-line exporter also accepts `--embed-pcm TRACK.PCM`.
