#!/bin/sh
# Keep playback messages out of the ELKS console while graphics is active.
if [ "$#" -ne 2 ]; then
    echo "Usage: sh WZPLAY.SH MOVIE.R16 FINAL.PIX" >&2
    exit 2
fi
umask 077
scratch=/tmp/wzplay.$$
mkdir "$scratch"
if [ "$?" -ne 0 ]; then
    echo "WZPLAY: cannot create a private playback log" >&2
    exit 1
fi
log="$scratch/output"
./WZPLAY "$1" "$2" >"$log" 2>&1
result=$?
if [ -f "$log" ]; then
    cat "$log"
    rm -f "$log"
fi
rmdir "$scratch"
exit "$result"
