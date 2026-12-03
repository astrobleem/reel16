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

### Use elksTV on Windows or Mac

Run elksTV on a modern computer on the same trusted LAN. The Windows
and Mac apps use the same code and options, with no runtime or
interpreter needed to run a built binary. [Build from source](#build-elkstv-from-source).

Windows PowerShell:

```powershell
.\elksTV.exe -bind 192.168.1.50 ".\The Little Crossing.R16" ".\Other Movie.R16"
```

Mac Terminal:

```sh
./elksTV -bind 192.168.1.50 "./The Little Crossing.R16" "./Other Movie.R16"
```

Replace the address with your modern computer's LAN IPv4. You can omit
`-bind` when there is only one private IPv4. Use `-client` followed by
your ELKS machine's LAN IPv4 to restrict access to that one computer.
If Windows prompts, allow private-network access only. Do not forward
elksTV's port to the internet.

elksTV serves only the movie files named on the command line. It prints a
separate ELKS download command for each one. A single movie is called
`MOVIE.R16` on the wire; several become `MOVIE1.R16`, `MOVIE2.R16`,
and so on. Run the printed command on ELKS with networking up:

```sh
urlget http://192.168.1.50:8086/MOVIE1.R16 > movie1.r16
ls -l movie1.r16
```

Compare the file size with the number elksTV printed. The Little Crossing
demo is 2,059,520 bytes. Stop elksTV with **Ctrl+C** when you're done.

### Optional HTTPS bridge for WebNX

File sharing does not turn on the bridge. Choose one of these modes:

- `-https`: Enable starter bookmarks for Example Domain, IANA, and the
  HTTP/1.0 specification.
- `-https-host example.org`: Allow only the exact host you name. Repeat
  `-https-host` for more hosts or combine it with `-https`.
- `-https-any`: Allow any public HTTPS hostname. The start page adds a
  box for pasting an HTTPS URL. On a shared LAN, use `-client` to limit
  access to your ELKS machine.

For example, on the modern computer:

```sh
./elksTV -https -bind 192.168.1.50
```

Use `.\elksTV.exe` instead on Windows. Open the printed start page,
`http://192.168.1.50:8086/https/`, in WebNX. You can also enter a direct
bridge URL such as `http://192.168.1.50:8086/https/example.org/`. The
modern computer verifies the site's TLS certificate. The connection
from ELKS to elksTV is plain HTTP, so don't use it for passwords or
sign-ins. Private destinations, IP literals and nonstandard HTTPS ports
are rejected even in `-https-any` mode. This is for basic pages, links
and images, not JavaScript-heavy sites.

### Offline

Copy the file to a DOS/FAT volume the ELKS machine can mount, then copy
it from there. If you boot a disk image from a PicoMEM SD card, files
dropped beside the image aren't visible inside ELKS. Use a separate FAT
data image or volume the guest can see.

For networking setup and FTP, see the
[ELKS file transfer guide](https://github.com/ghaerr/elks/wiki/Networking:-File-Transfers).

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

With a build that includes picker support, run `./reel16` without a
filename (or `./reel16 -m` for silent playback). Click **Open...** or press
**Ctrl+O** to pick a local movie. Install the optional Nano-X helper
`nxselect` in `/bin` or `/usr/bin`. Use the version that supports
`--ext r16` and draws no client-side border; older builds can hide the
dialog under NanoWM. Closing its dialog returns to Reel16;
passing a filename still works without the helper.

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

## Build elksTV from source

Use Go 1.26 or newer on the modern computer:

```sh
cd elkstv
go test ./...
go build -trimpath -o elksTV .
```

On Windows use `-o elksTV.exe` instead. Neither Go nor elksTV runs on the
ELKS machine.
