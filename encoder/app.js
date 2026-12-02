/* Local-only Reel16 UI and media preparation. No media is sent anywhere. */
(function () {
  "use strict";
  const $ = id => document.getElementById(id);
  const form = $("encoder-form"), fileInput = $("file"), video = $("video");
  const fpsSelect = $("fps"), dither = $("dither"), audioMode = $("audio-mode");
  const audioInput = $("audio-file"), audioNote = $("audio-note");
  const sourceDetail = $("source-detail"), drop = $("drop-zone"), sample = $("sample");
  const cancel = $("cancel"), encode = $("encode"), save = $("save"), status = $("status");
  const localImport = $("local-import"), localTip = $("local-tip");
  const importButton = $("import-video"), urlInput = $("youtube-url");
  const progress = $("progress"), progressWrap = $("progress-wrap");
  const visible = $("preview"), empty = $("empty-preview");
  const work = document.createElement("canvas");
  const W = 160, H = 100, MAX_DURATION_MS = 600000, AUDIO_RATE = 8000;
  const AUDIO_LIMIT = 192 * 1024 * 1024;
  work.width = W;
  work.height = H;
  const screen = visible.getContext("2d"), context = work.getContext("2d", {alpha:false, willReadFrequently:true});
  let source = null, sourceURL = null, downloadURL = null, durationMs = 0;
  let load = null, active = null, firstFrame = null, loadingSample = null, localToken = null;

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
    save.hidden = true;
    save.removeAttribute("href");
    if (downloadURL) { URL.revokeObjectURL(downloadURL); downloadURL = null; }
    encode.hidden = false;
  }

  function setBusy(isBusy) {
    cancel.hidden = !isBusy;
    for (const item of [fileInput, fpsSelect, dither, audioMode, audioInput, sample, importButton, urlInput]) {
      item.disabled = isBusy;
    }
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
      const job = Reel16.create({fps, durationMs, dither:dither.value});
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
      downloadURL = URL.createObjectURL(blob);
      save.href = downloadURL;
      save.download = stripName(source.name);
      save.hidden = false;
      encode.hidden = true;
      setProgress(100);
      setStatus(save.download + " is ready. " + byteSize(blob.size) + " · " +
        (pcm ? "8 kHz mono audio." : "silent."));
    } catch (error) {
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
      if (capabilities.youtube === true && typeof capabilities.token === "string" && capabilities.token) {
        localToken = capabilities.token;
        localImport.hidden = false;
        localTip.hidden = true;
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
    if (!localToken || active || loadingSample) return;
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
  [fpsSelect, dither, audioMode, audioInput].forEach(item => item.addEventListener("change", settingsChanged));
  cancel.addEventListener("click", () => { if (active) active.abort(); });
  form.addEventListener("submit", runEncoder);
  window.addEventListener("beforeunload", () => {
    if (sourceURL) URL.revokeObjectURL(sourceURL);
    if (downloadURL) URL.revokeObjectURL(downloadURL);
  });
  audioHint();
  if (!context || !screen) setStatus("This browser does not support the canvas encoder.", true);
})();
