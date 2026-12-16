Reel16 Encoder
==============

To convert a video file, open index.html in a current Chrome or Edge.
No server, installation or network connection is needed for file conversion.
Choose a compatible video (MP4 H.264/AAC or WebM is a good start), encode
and save the .R16. The browser may not accept older AVI codecs.

Playback target defaults to Standard (R161) for the existing players.
For the experimental ELKS Tandy WZPLAY only, select Tandy (R16Z).
The encoder locks to 2 fps. Save BOTH TANDY.R16 and TANDY.PIX from
the same encode. Put the pair and WZPLAY.SH beside the WZPLAY binary, then
at the ELKS console:
    sh WZPLAY.SH TANDY.R16 TANDY.PIX
Press Esc or Space to stop. Use the launcher rather than running WZPLAY
directly: it keeps progress messages off the console during graphics,
prints the result after returning to text, and preserves the exit status.
Direct console output can freeze longer clips.
WZPLAY displays video only. The movie still stores 8 kHz mono PCM.
A partial last frame is held to its 500 ms boundary with silence added
at the end. If a scene change exceeds the 8,000-byte delta buffer,
the encoder stops rather than crop or change the picture. Choose
Standard for a compatible R161 player instead. The standard Nano-X
and VGA players cannot read R16Z.

For Internet Archive:
Open Import from Archive.org and paste a public Details or MP4/WebM link.
If the Archive CDN blocks direct browser import, choose Download instead
and open the saved file in Reel16. For direct import, start the local
companion (requires Node.js but not yt-dlp for Archive.org).
Only publicly downloadable video files up to 100 MB are supported.

For YouTube link import on Windows:
1. Use Node.js 22 or newer. You may put the official standalone node.exe
   in this folder instead of installing it. https://nodejs.org/en/download
2. Put the latest official yt-dlp.exe beside the launcher:
   https://github.com/yt-dlp/yt-dlp/releases/latest
3. Double-click Start Reel16 Encoder.cmd. A browser tab opens on your PC.
   Paste a YouTube watch, Shorts or youtu.be URL. Then encode as usual.

Only import videos you have permission to download. The helper requests
one public, non-live, browser-compatible MP4 (10 minutes / 100 MB max).
It uses no sign-in, cookies or cloud conversion. Some videos do not
offer a compatible combined audio/video download. Close the launcher
when done. The source media stays on your computer.

To play on ELKS with Nano-X and Sound Blaster audio:
    reel16 MOVIE.R16
Without a supported sound device:
    reel16 -m MOVIE.R16
