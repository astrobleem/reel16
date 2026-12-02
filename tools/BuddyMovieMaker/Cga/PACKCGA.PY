"""Export CGA video from WZV2, optionally with PCM for ELKS.
Python 3 on a development host. GPL-3.0, matching the DOS runtime.
"""
from pathlib import Path
import argparse
import struct
from encode import spans,full_frame_if_larger,runs_if_smaller,write_run_movie


def frames(f,w,height,n,size):
 for k in range(n):
  src=f.read(size)
  if len(src)!=size:raise ValueError('Input became truncated')
  if (w,height)==(160,100):
   yield src
  else:
   frame=bytearray(8000)
   for y in range(100):
    sy=y*height//100
    for x in range(0,160,2):
     sx=x*w//160;b=src[sy*(w//2)+sx//2];hi=b&15 if sx&1 else b>>4
     sx=(x+1)*w//160;b=src[sy*(w//2)+sx//2];lo=b&15 if sx&1 else b>>4
     frame[y*80+x//2]=(hi<<4)|lo
   yield frame


def main():
 p=argparse.ArgumentParser(description=__doc__)
 p.add_argument('movie',type=Path)
 p.add_argument('out',type=Path)
 modes=p.add_mutually_exclusive_group()
 modes.add_argument('--runs',action='store_true',help='try independent run/fill frames, keeping the smaller fallback')
 modes.add_argument('--embed-pcm',type=Path,metavar='SOUND.PCM',
                    help='write only MOVIE.R16 for ELKS with matching 8 kHz unsigned mono PCM')
 a=p.parse_args()
 try:
  with a.movie.open('rb') as f:
   h=f.read(24)
   if len(h)!=24:raise ValueError('Short video header')
   magic,w,height,fps,hs,n,ms,size=struct.unpack('<4s4H3I',h)
   if magic!=b'WZV2' or hs!=24 or (w,height) not in [(160,100),(256,160)] or fps not in (2,4,8,16) or size!=w*height//2 or not 0<ms<=600000 or not 0<n<=9600 or not (n-1)*1000//fps<ms<=n*1000//fps or a.movie.stat().st_size!=24+n*size:
    raise ValueError('Unsupported or invalid WZV2 input')
   source=frames(f,w,height,n,size)
   a.out.mkdir()
   if a.embed_pcm is not None:
    movie=a.out/'MOVIE.R16'
    created=False
    try:
     with a.embed_pcm.open('rb') as pcm:
      with movie.open('xb') as result:
       created=True
       write_run_movie(result,source,fps,n,ms,pcm)
    except (OSError,ValueError):
     if created:movie.unlink()
     if not any(a.out.iterdir()):a.out.rmdir()
     raise
   else:
    previous=None
    with (a.out/'MOVIE.WZV').open('wb') as v,(a.out/'MOVIE.WZD').open('wb') as d:
     v.write(struct.pack('<4s4H3I',b'WZV2',160,100,fps,24,n,ms,8000));d.write(struct.pack('<4s4H3I',b'WZD1',160,100,fps,24,n,ms,32000))
     for frame in source:
      v.write(frame);packet=spans(frame,previous);d.write(struct.pack('<I',len(packet)));d.write(packet);previous=frame
    (a.out/'MOVIE.CUE').write_bytes(struct.pack('<4sIII',b'WZC1',ms,0,ms))
    full_frame_if_larger(a.out)
    if a.runs:runs_if_smaller(a.out)
 except (OSError,ValueError) as error:
  p.exit(1,f'{error}\n')
 print('Created '+('single-file ELKS movie:' if a.embed_pcm else 'video-only CGA export:'),a.out,'frames:',n,'fps:',fps)

if __name__=='__main__':
 main()
