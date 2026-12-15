/* Reel16 Encoder companion regression checks. SPDX-License-Identifier: GPL-3.0-or-later */
"use strict";
const {test}=require("node:test");
const {equal}=require("node:assert/strict");
const {canonical,archiveURL,youtubeFailure}=require("./companion.cjs");

test("recognizes known yt-dlp failures without treating warnings as the final error",()=>{
  const cases=[
    ["ERROR: [youtube] video: Requested format is not available. Use --list-formats", "format"],
    ["WARNING: Failed to download m3u8 information: HTTP Error 403: Forbidden\nERROR: Requested format is not available", "format"],
    ["ERROR: unable to download video data: HTTP Error 403: Forbidden", "blocked"],
    ["ERROR: [youtube] Sign in to confirm you're not a bot.", "blocked"],
    ["ERROR: Unable to download API page: [SSL: CERTIFICATE_VERIFY_FAILED] certificate verify failed", "network"],
    ["ERROR: The read operation timed out", "deadline"],
    ["WARNING: HTTP Error 403: Forbidden", "generic"],
    ["ERROR: Other failure with an arbitrary URL or local path", "generic"],
    ["", "generic"]
  ];
  for(const [stderr,kind] of cases)equal(youtubeFailure(stderr),kind,stderr);
});

test("import sources still require the existing host and URL shapes",()=>{
  equal(canonical("https://youtu.be/abcdefghijk?t=1"),"https://www.youtube.com/watch?v=abcdefghijk");
  equal(canonical("https://youtube.com.evil.test/watch?v=abcdefghijk"),null);
  equal(canonical("https://user@www.youtube.com/watch?v=abcdefghijk"),null);
  equal(archiveURL("https://archive.org/download/movie/movie.webm"),"https://archive.org/download/movie/movie.webm");
  equal(archiveURL("https://archive.org/download/movie/a%2Fvideo.webm"),null);
});
