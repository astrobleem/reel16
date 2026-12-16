/* Local-only Reel16 UI and media preparation. No media is sent anywhere. */
(function () {
  "use strict";
  const $ = id => document.getElementById(id);
  const form = $("encoder-form"), fileInput = $("file"), video = $("video");
  const fpsSelect = $("fps"), dither = $("dither"), audioMode = $("audio-mode");
  const target = $("target"), reference = $("save-reference");
  let referenceURL = null;
  const isTandy = () => target.value === "R16Z";
  const audioInput = $("audio-file"), audioNote = $("audio-note");
  const sourceDetail = $("source-detail"), drop = $("drop-zone"), sample = $("sample");
  const cancel = $("cancel"), encode = $("encode"), save = $("save"), status = $("status");
  const localImport = $("local-import"), localTip = $("local-tip");
  const importButton = $("import-video"), urlInput = $("youtube-url");
  const archiveInput = $("archive-url"), archiveFind = $("archive-find"), archiveLoad = $("archive-load");
  const archivePicker = $("archive-file-picker"), archiveResults = $("archive-results");
  const archiveDownload = $("archive-download"), archiveStatus = $("archive-status");
  const progress = $("progress"), progressWrap = $("progress-wrap");
  const visible = $("preview"), empty = $("empty-preview");
  const work = document.createElement("canvas");
  const W = 160, H = 100, MAX_DURATION_MS = 600000, AUDIO_RATE = 8000;
  const AUDIO_LIMIT = 192 * 1024 * 1024;
  const ARCHIVE_VIDEO_LIMIT = 100000000, ARCHIVE_META_LIMIT = 4 * 1024 * 1024;
  work.width = W;
  work.height = H;
  const screen = visible.getContext("2d"), context = work.getContext("2d", {alpha:false, willReadFrequently:true});
  let source = null, sourceURL = null, downloadURL = null, durationMs = 0;
  let load = null, active = null, firstFrame = null, loadingSample = null, localToken = null;
  let localYouTube = false, localArchive = false, archiveCandidates = [];

  const abortError = () => new DOMException("Operation canceled", "AbortError");
  function checkLive(signal) { if (signal && signal.aborted) throw abortError(); }

  function setStatus(text, error = false) {
    status.textContent = text;
    status.classList.toggle("error", error);
  }

  function byteSize(n) {
    return n < 1024 ? n + " B" :
      n < 1048576 ? (n / 1024).toFixed(1) + " KiB" : (n / 1048576).toFixed(2) + " MiB";
  }

  function timeLabel(ms) {
    const seconds = ms / 1000;
    if (seconds < 60) return seconds.toFixed(1) + " s";
    const rounded = Math.round(seconds);
    return Math.floor(rounded / 60) + ":" + String(rounded % 60).padStart(2,"0");
  }

  function clearOutput() {
    reference.hidden = true;
    reference.removeAttribute("href");
    if (referenceURL) { URL.revokeObjectURL(referenceURL); referenceURL = null; }
    save.hidden = true;
    save.removeAttribute("href");
    if (downloadURL) { URL.revokeObjectURL(downloadURL); downloadURL = null; }
    encode.hidden = false;
  }

  function setBusy(isBusy) {
    cancel.hidden = !isBusy;
    for (const item of [fileInput, target, fpsSelect, dither, audioMode, audioInput, sample, importButton, urlInput,
      archiveInput, archiveFind, archivePicker, archiveLoad]) {
      item.disabled = isBusy;
    }
    fpsSelect.disabled = isBusy || isTandy();
    sample.disabled = isBusy || !!loadingSample;
    drop.classList.toggle("disabled", isBusy);
    encode.disabled = isBusy || !!loadingSample || !durationMs || (audioMode.value === "separate" && !audioInput.files.length);
  }

  function setProgress(pct) {
    progressWrap.hidden = false;
    progress.value = pct;
    $("progress-pct").textContent = Math.round(pct) + "%";
  }

  function waitFor(target, name, signal, go, message) {
    checkLive(signal);
    return new Promise((resolve, reject) => {
      let timeout;
      const finish = (error) => {
        clearTimeout(timeout);
        signal.removeEventListener("abort", stopped);
        target.removeEventListener(name, done);
        target.removeEventListener("error", failed);
        if (error) reject(error);
        else resolve();
      };
      const done = () => finish();
      const stopped = () => finish(abortError());
      const failed = () => finish(new Error(message));
      signal.addEventListener("abort", stopped, {once:true});
      target.addEventListener(name, done, {once:true});
      target.addEventListener("error", failed, {once:true});
      timeout = setTimeout(failed, 25000);
      try { if (go) go(); }
      catch (error) { finish(error); }
    });
  }

  function interruptible(promise, signal) {
    checkLive(signal);
    return new Promise((resolve, reject) => {
      const stopped = () => reject(abortError());
      signal.addEventListener("abort", stopped, {once:true});
      promise.then(
        value => { signal.removeEventListener("abort", stopped); resolve(value); },
        error => { signal.removeEventListener("abort", stopped); reject(error); }
      );
    });
  }

  function captureFrame() {
    if (video.readyState < 2 || !video.videoWidth || !video.videoHeight) {
      throw new Error("A video frame could not be decoded.");
    }
    const scale = Math.min(W / video.videoWidth, H / video.videoHeight);
    const w = Math.max(1, Math.round(video.videoWidth * scale));
    const h = Math.max(1, Math.round(video.videoHeight * scale));
    context.fillStyle = "#000";
    context.fillRect(0, 0, W, H);
    context.imageSmoothingQuality = "high";
    context.drawImage(video, Math.floor((W-w)/2), Math.floor((H-h)/2), w, h);
    return context.getImageData(0, 0, W, H).data;
  }

  function drawPreview(rgba) {
    const rgb16 = Reel16.paintPreview(rgba, dither.value);
    const frame = screen.createImageData(W, H);
    frame.data.set(rgb16);
    screen.putImageData(frame, 0, 0);
    empty.hidden = true;
    visible.hidden = false;
    $("preview-label").textContent = "16-color preview";
  }

  function stripName(name) {
    const base = name.replace(/\.[^.]+$/, "").replace(/[<>:"/\\|?*\u0000-\u001f]/g,"_").trim();
    return (base.slice(0, 160) || "movie") + ".R16";
  }

  async function loadVideo(file) {
    if (active || !file) return;
    if (load) load.abort();
    if (loadingSample) loadingSample.abort();
    const controller = new AbortController();
    load = controller;
    const signal = controller.signal;
    source = file;
    durationMs = 0;
    firstFrame = null;
    clearOutput();
    setBusy(false);
    const oldURL = sourceURL;
    sourceURL = URL.createObjectURL(file);
    if (oldURL) URL.revokeObjectURL(oldURL);
    visible.hidden = true;
    empty.hidden = false;
    progressWrap.hidden = true;
    $("preview-label").textContent = "Preview";
    $("file-title").textContent = file.name;
    $("file-title").title = file.name;
    $("file-sub").textContent = byteSize(file.size) + " · browse or drop to replace";
    sourceDetail.textContent = "Opening video…";
    setStatus("Reading video…");
    try {
      await waitFor(video, "loadeddata", signal, () => { video.src = sourceURL; video.load(); },
        "This video or its video codec could not be read. Try an H.264 MP4 or VP8/VP9 WebM.");
      checkLive(signal);
      if (!Number.isFinite(video.duration) || !video.videoWidth || !video.videoHeight) {
        throw new Error("Choose a video file with a known duration and at least one picture.");
      }
      const ms = Math.max(1, Math.round(video.duration * 1000));
      sourceDetail.textContent = video.videoWidth + "×" + video.videoHeight + " · " + timeLabel(ms);
      if (ms > MAX_DURATION_MS) throw new Error("This clip is longer than 10 minutes. Trim it first.");
      firstFrame = captureFrame();
      if (!window.Reel16) throw new Error("The encoder library did not load. Keep codec.js beside index.html.");
      drawPreview(firstFrame);
      durationMs = ms;
      setStatus(audioMode.value === "separate" && !audioInput.files.length
        ? "Choose a separate audio file, then encode." : "Ready to encode.");
    } catch (error) {
      if (signal.aborted) return;
      setStatus(error.message || "Could not open this file.", true);
      if (!firstFrame) sourceDetail.textContent = "Video not available";
    } finally {
      if (load === controller) { load = null; setBusy(false); }
    }
  }

  async function seekFrame(t, signal) {
    checkLive(signal);
    if (Math.abs(t - video.currentTime) > 1e-6 || video.seeking) {
      await waitFor(video, "seeked", signal, () => { video.currentTime = t; },
        "A frame could not be decoded at " + timeLabel(t*1000) + ". Try re-exporting the source video.");
    }
    checkLive(signal);
    return captureFrame();
  }

  async function getAudio(chosenFile, targetSize, signal, embedded) {
    if (chosenFile.size > AUDIO_LIMIT) {
      throw new Error(embedded
        ? "This file is too large to extract audio in your browser. Choose No audio or use a smaller separate audio file."
        : "This audio file is too large. Export a shorter audio file and try again.");
    }
    const Offline = window.OfflineAudioContext || window.webkitOfflineAudioContext;
    if (!Offline) throw new Error("This browser cannot decode audio here. Choose No audio.");
    const audioContext = new Offline(1, 1, AUDIO_RATE);
    const bytes = await interruptible(chosenFile.arrayBuffer(), signal);
    checkLive(signal);
    let buffer;
    try {
      buffer = await interruptible(audioContext.decodeAudioData(bytes), signal);
    } catch (error) {
      if (error.name === "AbortError") throw error;
      throw new Error(embedded
        ? "No audio track could be decoded from this video. Choose No audio, or provide its soundtrack as a separate audio file."
        : "That audio file could not be decoded. Try a WAV, MP3, or M4A the browser can play.");
    }
    checkLive(signal);
    const pcm = new Uint8Array(targetSize);
    pcm.fill(128);
    const channels = Array.from({length:buffer.numberOfChannels}, (_, i) => buffer.getChannelData(i));
    const step = buffer.sampleRate / AUDIO_RATE;
    const limit = Math.min(pcm.length, Math.ceil(buffer.length / step));
    for (let n=0; n<limit; ++n) {
      const at = n*step, i = Math.floor(at), f = at-i;
      const next = Math.min(i+1, buffer.length-1);
      let sum = 0;
      for (const track of channels) sum += track[i]+f*(track[next]-track[i]);
      pcm[n] = Math.max(0, Math.min(255, 128+Math.round(127*sum/channels.length)));
      if (n && !(n % 65536)) {
        await new Promise(resolve => setTimeout(resolve,0));
        checkLive(signal);
      }
    }
    return pcm;
  }

  function audioHint() {
    audioInput.parentElement.hidden = audioMode.value !== "separate";
    audioNote.textContent = {
      video:"Uses the video’s original track if your browser can decode it.",
      silent:"Creates a silent file. On systems without sound, play it with reel16 -m.",
      separate:"Use a soundtrack that starts at the same point as your video."
    }[audioMode.value];
    if (isTandy()) audioNote.textContent = audioMode.value === "silent"
      ? "Stores a silent track." : "Stores the PCM track for compatible players. WZPLAY is silent.";
  }

  // Preserve the user's standard frame rate when temporarily choosing Tandy.
  let standardFps = fpsSelect.value;
  function targetChanged() {
    if (active) return;
    if (isTandy()) {
      if (!fpsSelect.disabled) standardFps = fpsSelect.value;
      fpsSelect.value = "2";
    } else {
      fpsSelect.value = standardFps;
    }
    $("target-note").hidden = !isTandy();
    $("format-label").textContent = target.value + " · 16 colors";
    settingsChanged();
  }

  function settingsChanged() {
    if (active) return;
    clearOutput();
    audioHint();
    progressWrap.hidden = true;
    setBusy(false);
    if (!durationMs) return;
    if (firstFrame) drawPreview(firstFrame);
    setStatus(audioMode.value === "separate" && !audioInput.files.length
      ? "Choose a separate audio file, then encode." : "Ready to encode.");
  }

  async function runEncoder(event) {
    event.preventDefault();
    if (active || loadingSample || !source || !durationMs || !window.Reel16) return;
    const audioFile = audioMode.value === "separate" ? audioInput.files[0] : source;
    if (audioMode.value === "separate" && !audioFile) return;
    const controller = new AbortController();
    active = controller;
    const signal = controller.signal;
    const fps = Number(fpsSelect.value);
    let pcm = null;
    clearOutput();
    setBusy(true);
    setProgress(0);
    try {
      if (audioMode.value !== "silent") {
        setStatus("Reading the audio track…");
        pcm = await getAudio(audioFile, durationMs*(AUDIO_RATE/1000), signal, audioMode.value === "video");
        setProgress(6);
      }
      const job = Reel16.create({fps, durationMs, dither:dither.value, target:target.value});
      const count = job.frameCount;
      for (let index=0; index<count; ++index) {
        checkLive(signal);
        if (!index || index+1 === count || index%4 === 0) {
          setStatus("Encoding frame " + (index+1) + " of " + count + "…");
        }
        const t = Math.min((index+0.5)/fps, Math.max(0, video.duration-0.001));
        const frame = await seekFrame(t, signal);
        job.addFrame(frame);
        if (!index || index+1 === count || index%8 === 0) drawPreview(frame);
        setProgress(6 + 92*(index+1)/count);
      }
      setStatus("Finishing the .R16 file…");
      checkLive(signal);
      const blob = job.finish(pcm);
      const tandy = isTandy();
      if (tandy) {
        referenceURL = URL.createObjectURL(job.reference());
        reference.href = referenceURL;
        reference.download = "TANDY.PIX";
      }
      downloadURL = URL.createObjectURL(blob);
      save.href = downloadURL;
      save.download = tandy ? "TANDY.R16" : stripName(source.name);
      reference.hidden = !tandy;
      save.hidden = false;
      encode.hidden = true;
      setProgress(100);
      setStatus(save.download + " is ready. " + byteSize(blob.size) + " · " +
        (tandy ? "Put both files and the WZPLAY launcher beside WZPLAY. On ELKS: sh WZPLAY.SH TANDY.R16 TANDY.PIX"
          : pcm ? "8 kHz mono audio." : "silent."));
    } catch (error) {
      clearOutput();
      progressWrap.hidden = true;
      if (firstFrame) drawPreview(firstFrame);
      setStatus(signal.aborted ? "Encoding canceled. Your selected video is still here."
        : error.message || "Encoding failed.", !signal.aborted);
    } finally {
      active = null;
      setBusy(false);
    }
  }

  async function probeLocalImport() {
    if (!["localhost","127.0.0.1","[::1]"].includes(location.hostname) ||
        (location.protocol !== "http:" && location.protocol !== "https:")) return;
    try {
      const response = await fetch("/local/status", {cache:"no-store",redirect:"error"});
      if (!response.ok) return;
      const capabilities = await response.json();
      if (typeof capabilities.token === "string" && capabilities.token) {
        localToken = capabilities.token;
        localYouTube = capabilities.youtube === true;
        localArchive = capabilities.archive === true;
        if (localYouTube) {
          localImport.hidden = false;
          localTip.hidden = true;
        }
      }
    } catch (_) { /* A regular local static server has no companion. */ }
  }

  function importedName(contentDisposition) {
    const match = /(?:^|;)\s*filename="([^"]+)"(?:;|$)/i.exec(contentDisposition || "");
    if (!match) return "YouTube Video.mp4";
    const name = match[1].replace(/[<>:"/\\|?*\u0000-\u001f]/g,"_").slice(0,160);
    return name.toLowerCase().endsWith(".mp4") ? name : name + ".mp4";
  }

  async function importYouTube() {
    if (!localYouTube || !localToken || active || loadingSample) return;
    let chosen;
    try {
      chosen = new URL(urlInput.value.trim());
      if (chosen.protocol !== "https:" || !["www.youtube.com","youtube.com","m.youtube.com","youtu.be"].includes(chosen.hostname) ||
          chosen.username || chosen.password || chosen.port) throw new Error("Invalid video URL");
    } catch (_) {
      setStatus("Paste a valid HTTPS YouTube video URL.", true);
      urlInput.focus();
      return;
    }
    const controller = new AbortController(), signal = controller.signal;
    active = controller;
    setBusy(true);
    progressWrap.hidden = true;
    setStatus("Importing through the local companion…");
    try {
      const response = await fetch("/local/youtube", {
        method:"POST", signal, redirect:"error",
        headers:{"Content-Type":"application/json","X-Reel16-Token":localToken},
        body:JSON.stringify({url:chosen.href})
      });
      if (!response.ok) throw new Error((await response.text()).trim().slice(0,400) || "The video could not be imported.");
      const type = response.headers.get("Content-Type") || "";
      if (!type.toLowerCase().startsWith("video/mp4")) throw new Error("The companion did not return a playable MP4.");
      const name = importedName(response.headers.get("Content-Disposition"));
      const blob = await response.blob();
      checkLive(signal);
      active = null;
      setBusy(false);
      urlInput.value = "";
      await loadVideo(new File([blob],name,{type:"video/mp4"}));
    } catch (error) {
      setStatus(signal.aborted ? "Import canceled." : error.message || "The video could not be imported.", !signal.aborted);
    } finally {
      if (active === controller) {
        active = null;
        setBusy(false);
      }
    }
  }

  importButton.addEventListener("click", importYouTube);
  urlInput.addEventListener("keydown", event => {
    if (event.key === "Enter") {event.preventDefault(); void importYouTube();}
  });
  void probeLocalImport();

  function archiveLink(text) {
    let url;
    try { url = new URL(text.trim()); } catch (_) { return null; }
    if (url.protocol !== "https:" || url.hostname !== "archive.org" ||
        url.username || url.password || url.port) return null;
    let pieces;
    try { pieces = url.pathname.slice(1).replace(/\/$/, "").split("/").map(decodeURIComponent); }
    catch (_) { return null; }
    const [kind, id, ...names] = pieces;
    if (!["details","download"].includes(kind) ||
        !/^[A-Za-z0-9_-][A-Za-z0-9._-]{0,99}$/.test(id || "")) return null;
    if (kind === "details" && names.length) return null;
    const name = names.join("/");
    if (names.length && (!names.every(archiveSegment) || !/\.(?:mp4|webm)$/i.test(name))) return null;
    return {id, name};
  }

  function archiveSegment(s) {
    return typeof s === "string" && s.length > 0 && s.length <= 255 && s !== "." && s !== ".." &&
      !/[\/\\\u0000-\u001f\u007f]/.test(s);
  }

  function archiveFileUrl(id, name) {
    return "https://archive.org/download/" + encodeURIComponent(id) + "/" +
      name.split("/").map(encodeURIComponent).join("/");
  }

  function archiveFlag(value) {
    if (Array.isArray(value)) return value.some(archiveFlag);
    return value === true || value === 1 ||
      (typeof value === "string" && /^(?:1|true|yes)$/i.test(value.trim()));
  }

  function archiveAllowed(meta) {
    const items = meta && meta.metadata;
    return items && ![meta.is_dark, meta.private, items.private, items.is_dark,
      items["access-restricted-item"], items["is-lendable"], items.encrypted
    ].some(archiveFlag) && !String(items.collection || "").split(",").some(c => /^(?:inlibrary|lendinglibrary)$/i.test(c));
  }

  function archiveMessage(message, error = false) {
    archiveStatus.textContent = message;
    archiveStatus.classList.toggle("error", error);
  }

  function archiveClear() {
    archiveCandidates = [];
    archiveResults.hidden = true;
    archivePicker.replaceChildren();
    archiveDownload.removeAttribute("href");
    archiveMessage("");
  }

  function archiveChoice() {
    const picked = archiveCandidates[Number(archivePicker.value)];
    if (!picked) {
      archiveDownload.removeAttribute("href");
      return null;
    }
    archiveDownload.href = picked.url + "?download=1";
    return picked;
  }

  async function boundedBody(response, largest, signal, onProgress) {
    const listed = Number(response.headers.get("Content-Length") || 0);
    if (listed > largest) {
      if (response.body) await response.body.cancel();
      throw new Error("That file is over the import size limit.");
    }
    if (!response.body) throw new Error("The download response could not be read.");
    const reader = response.body.getReader();
    let total = 0;
    const chunks = [];
    try {
      for (;;) {
        checkLive(signal);
        const {value, done} = await reader.read();
        if (done) break;
        total += value.byteLength;
        if (total > largest) throw new Error("That file is over the import size limit.");
        chunks.push(value);
        if (onProgress) onProgress(total,listed);
      }
      checkLive(signal);
    } catch (error) {
      try { await reader.cancel(); } catch (_) { /* Aborted fetch already closed the stream. */ }
      throw error;
    } finally {
      reader.releaseLock();
    }
    return new Blob(chunks);
  }

  async function findArchive() {
    if (active || loadingSample) return;
    archiveClear();
    const requested = archiveLink(archiveInput.value);
    if (!requested) {
      archiveMessage("Paste an HTTPS archive.org/details item link or archive.org/download MP4 or WebM link.",true);
      archiveInput.focus();
      return;
    }
    const controller = new AbortController(), signal = controller.signal;
    active = controller;
    setBusy(true);
    progressWrap.hidden = true;
    archiveMessage("Looking up public videos…");
    setStatus("Reading public Archive.org metadata…");
    try {
      const response = await fetch("https://archive.org/metadata/" + encodeURIComponent(requested.id),
        {signal, credentials:"omit", referrerPolicy:"no-referrer"});
      if (!response.ok) throw new Error("Archive.org couldn’t load that item. Check the link and try again.");
      const blob = await boundedBody(response, ARCHIVE_META_LIMIT, signal);
      let record;
      try {record = JSON.parse(await blob.text());} catch (_) {throw new Error("Archive.org did not return an item record.");}
      checkLive(signal);
      if (!record || !record.metadata || !Array.isArray(record.files) ||
          (record.metadata.identifier && record.metadata.identifier !== requested.id))
        throw new Error("No matching public item was found.");
      if (!archiveAllowed(record)) throw new Error("That item is restricted. Only public, non-lending videos can be imported.");
      const publicVideo = f => f && typeof f.name === "string" && f.name.length <= 512 &&
          f.name.split("/").every(archiveSegment) && /\.(?:mp4|webm)$/i.test(f.name) &&
          ![f.private,f.protected,f.encrypted].some(archiveFlag) &&
          !/encrypted|lent|lending|restricted|private/i.test(String(f.format || "")) &&
          Number.isSafeInteger(Number(f.size)) && Number(f.size)>0 && Number(f.size)<=ARCHIVE_VIDEO_LIMIT &&
          (!requested.name || f.name === requested.name);
      archiveCandidates = record.files.filter(publicVideo).map(f => ({
        name:f.name, size:Number(f.size), url:archiveFileUrl(requested.id,f.name),
        preferred:/h\.264|mpeg4/i.test(String(f.format || "")) && /\.mp4$/i.test(f.name)
      })).sort((a,b) => Number(b.preferred)-Number(a.preferred) || a.size-b.size).slice(0,50);
      if (!archiveCandidates.length) throw new Error("No matching public MP4 or WebM under 100 MB was found.");
      archiveCandidates.forEach((f,i) => {
        const option = document.createElement("option");
        option.value = String(i);
        option.textContent = f.name + " · " + byteSize(f.size);
        archivePicker.append(option);
      });
      archivePicker.selectedIndex = 0;
      archiveResults.hidden = false;
      archiveChoice();
      archiveMessage(archiveCandidates.length === 1 ? "One eligible video found." :
        String(archiveCandidates.length) + " eligible videos shown. Select the file you want.");
      setStatus("Select an Archive.org video, then import it.");
    } catch (error) {
      const message = signal.aborted ? "Archive.org lookup canceled." :
        error instanceof TypeError ? "Archive.org metadata couldn’t be reached. Open the item on Archive.org and download its video first." :
        error.message || "No public video could be found.";
      archiveMessage(message, !signal.aborted);
      setStatus(message, !signal.aborted);
    } finally {
      if (active === controller) {active = null; setBusy(false);}
    }
  }

  async function loadArchive() {
    const chosen = archiveChoice();
    if (!chosen || active || loadingSample) return;
    const controller = new AbortController(), signal = controller.signal;
    active = controller;
    setBusy(true);
    setProgress(0);
    archiveMessage("Downloading the selected video…");
    setStatus("Downloading the selected Archive.org video…");
    try {
      const importingLocally = localArchive && localToken;
      const response = importingLocally ? await fetch("/local/archive", {
        method:"POST", signal, headers:{"Content-Type":"application/json","X-Reel16-Token":localToken},
        body:JSON.stringify({url:chosen.url}), redirect:"error"
      }) : await fetch(chosen.url,{signal, credentials:"omit", referrerPolicy:"no-referrer"});
      if (!response.ok) {
        const msg = importingLocally ? (await response.text()).trim().slice(0,280) : "";
        throw new Error(msg || "Archive.org did not return that file.");
      }
      if (!importingLocally) {
        const final = new URL(response.url || chosen.url);
        if (final.protocol !== "https:" ||
            (final.hostname !== "archive.org" && !final.hostname.endsWith(".archive.org")))
          throw new Error("Archive.org redirected to a different service.");
      }
      const reportedType = (response.headers.get("Content-Type") || "").toLowerCase();
      if (reportedType.startsWith("text/") || reportedType.includes("json") || reportedType.includes("html"))
        throw new Error("Archive.org did not return a video file.");
      const blob = await boundedBody(response, ARCHIVE_VIDEO_LIMIT, signal,
        (n,total) => setProgress(Math.min(99, n*100/(total||chosen.size))));
      if (!blob.size) throw new Error("The downloaded video is empty.");
      checkLive(signal);
      const name = chosen.name.split("/").pop();
      const mime = /\.webm$/i.test(name) ? "video/webm" : "video/mp4";
      active = null;
      setBusy(false);
      archiveMessage("Video imported. Choose your settings and encode.");
      await loadVideo(new File([blob], name, {type:mime}));
    } catch (error) {
      progressWrap.hidden = true;
      const message = signal.aborted ? "Archive.org download canceled." :
        error instanceof TypeError ? "This Archive.org file cannot be fetched from this page. Use Download instead, then choose the saved video." :
        (error.message || "Direct import failed.") + " Use Download instead, then choose the saved video if available.";
      archiveMessage(message,!signal.aborted);
      setStatus(message,!signal.aborted);
    } finally {
      if (active === controller) {active = null; setBusy(false);}
    }
  }

  archiveInput.addEventListener("input", archiveClear);
  archiveInput.addEventListener("keydown", event => {
    if (event.key === "Enter") {event.preventDefault(); void findArchive();}
  });
  archiveFind.addEventListener("click",findArchive);
  archivePicker.addEventListener("change",archiveChoice);
  archiveLoad.addEventListener("click",loadArchive);

  sample.hidden = location.protocol !== "http:" && location.protocol !== "https:";
  sample.addEventListener("click", async () => {
    if (active || loadingSample) return;
    const controller = new AbortController();
    loadingSample = controller;
    setBusy(false);
    setStatus("Opening the built-in sample…");
    try {
      const response = await fetch("./sample.mp4", {signal:controller.signal});
      if (!response.ok) throw new Error("Sample unavailable.");
      const blob = await response.blob();
      if (controller.signal.aborted) return;
      loadingSample = null;
      await loadVideo(new File([blob], "Reel16 Sample.mp4", {type:"video/mp4"}));
    } catch (error) {
      if (!controller.signal.aborted) setStatus("The sample couldn’t be loaded. You can still open a local video.", true);
    } finally {
      if (loadingSample === controller) loadingSample = null;
      setBusy(!!active);
    }
  });

  fileInput.addEventListener("change", () => {
    const item = fileInput.files[0];
    fileInput.value = "";
    if (item) void loadVideo(item);
  });
  drop.addEventListener("dragover", (event) => {
    event.preventDefault();
    event.dataTransfer.dropEffect = active ? "none" : "copy";
    if (!active) drop.classList.add("dragover");
  });
  drop.addEventListener("dragleave", () => drop.classList.remove("dragover"));
  drop.addEventListener("drop", (event) => {
    event.preventDefault();
    drop.classList.remove("dragover");
    if (active) return;
    const files = event.dataTransfer.files;
    if (files.length !== 1) {setStatus("Drop one video file at a time.", true); return;}
    void loadVideo(files[0]);
  });
  target.addEventListener("change", targetChanged);
  [fpsSelect, dither, audioMode, audioInput].forEach(item => item.addEventListener("change", settingsChanged));
  cancel.addEventListener("click", () => { if (active) active.abort(); });
  form.addEventListener("submit", runEncoder);
  window.addEventListener("beforeunload", () => {
    if (sourceURL) URL.revokeObjectURL(sourceURL);
    if (downloadURL) URL.revokeObjectURL(downloadURL);
    if (referenceURL) URL.revokeObjectURL(referenceURL);
  });
  targetChanged();
  if (!context || !screen) setStatus("This browser does not support the canvas encoder.", true);
})();
