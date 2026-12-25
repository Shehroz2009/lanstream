(() => {
  "use strict";

  const $ = (id) => document.getElementById(id);

  const el = {
    layout: $("app-layout"),
    roleBadge: $("role-badge"),
    navModeLink: $("nav-mode-link"),
    viewerCount: $("viewer-count"),
    btnCopyLink: $("btn-copy-link"),

    stage: $("stage"),
    video: $("video-player"),
    audio: $("audio-player"),
    audioStage: $("audio-stage"),
    visualizer: $("visualizer"),
    discMonogram: $("disc-monogram"),
    stageSubtitle: $("stage-subtitle"),

    livePill: $("live-pill"),
    livePillText: $("live-pill-text"),
    connectionPill: $("connection-pill"),
    joinOverlay: $("join-overlay"),
    btnJoinLive: $("btn-join-live"),
    pausedBanner: $("paused-banner"),

    btnLocalMute: $("btn-local-mute"),
    playerTransport: $("player-transport"),
    playerPrev: $("player-prev"),
    playerPlay: $("player-play"),
    playerPause: $("player-pause"),
    playerNext: $("player-next"),
    iconVolOn: $("icon-vol-on"),
    iconVolOff: $("icon-vol-off"),
    localVolume: $("local-volume"),
    localQuality: $("local-quality"),
    timeDisplay: $("time-display"),
    btnResync: $("btn-resync"),
    btnTheater: $("btn-theater"),
    btnFullscreen: $("btn-fullscreen"),

    trackTitle: $("track-title"),
    trackArtist: $("track-artist"),
    trackKindTag: $("track-kind-tag"),
    serverQualityTag: $("server-quality-tag"),
    serverVolTag: $("server-vol-tag"),
    streamUptime: $("stream-uptime"),
    btnViewerName: $("btn-viewer-name"),
    viewerNameForm: $("viewer-name-form"),
    viewerNameInput: $("viewer-name-input"),
    btnViewerNameCancel: $("btn-viewer-name-cancel"),

    hostAuthCard: $("host-auth-card"),
    hostAuthForm: $("host-auth-form"),
    hostTokenInput: $("host-token-input"),
    hostAuthError: $("host-auth-error"),

    hostControls: $("host-controls"),
    hostControlsHint: $("host-controls-hint"),
    hostToolbar: $("host-toolbar"),
    qualitySelect: $("quality-select"),
    rateSelect: $("rate-select"),
    scrubRow: $("scrub-row"),
    hostSeek: $("host-seek"),
    scrubCurrent: $("scrub-current"),
    scrubTotal: $("scrub-total"),
    ctrlServerMute: $("ctrl-server-mute"),
    srvIconVolOn: $("srv-icon-vol-on"),
    srvIconVolOff: $("srv-icon-vol-off"),
    hostVolume: $("host-volume"),
    hostVolumeVal: $("host-volume-val"),

    hostViewersCard: $("host-viewers-card"),
    btnRevokeAll: $("btn-revoke-all"),
    toggleTokenless: $("toggle-tokenless"),
    viewersList: $("viewers-list"),

    ctrlShuffle: $("ctrl-shuffle"),
    ctrlRepeat: $("ctrl-repeat"),
    ctrlRepeatLabel: $("ctrl-repeat-label"),
    ctrlPrev: $("ctrl-prev"),
    ctrlBack30: $("ctrl-back-30"),
    ctrlBack10: $("ctrl-back-10"),
    ctrlPlayPause: $("ctrl-play-pause"),
    ctrlIconPlay: $("ctrl-icon-play"),
    ctrlIconPause: $("ctrl-icon-pause"),
    ctrlFwd10: $("ctrl-fwd-10"),
    ctrlFwd30: $("ctrl-fwd-30"),
    ctrlNext: $("ctrl-next"),
    ctrlRestart: $("ctrl-restart"),

    queueHeading: $("queue-heading"),
    queueSummary: $("queue-summary"),
    queueBadges: $("queue-badges"),
    queueSearchWrap: $("queue-search-wrap"),
    queueSearch: $("queue-search"),
    mediaHlsBar: $("media-hls-bar"),
    queueList: $("queue-list"),
    sysaudioInfo: $("sysaudio-info"),
    sysDeviceName: $("sys-device-name"),
    sysStreamKey: $("sys-stream-key"),
    sysStreamCode: $("sys-stream-code"),
    sysHlsRow: $("sys-hls-row"),
    brandLink: document.querySelector(".brand"),

    toast: $("live-status"),
  };

  const isControlRoute = window.location.pathname.startsWith("/control");
  const urlParams = new URLSearchParams(window.location.search);
  const queryToken = urlParams.get("token") || "";
  const isExplicitViewMode = urlParams.get("view") === "1";

  function readCookie(name) {
    const parts = (document.cookie || "").split(";");
    for (const part of parts) {
      const [k, ...rest] = part.trim().split("=");
      if (k === name) return decodeURIComponent(rest.join("="));
    }
    return "";
  }

  function writeClientIDCookie(id) {
    try {
      document.cookie = `lanstream_client_id=${encodeURIComponent(id)}; Path=/; Max-Age=2592000; SameSite=Lax`;
    } catch (_e) {}
  }

  function getOrCreateClientId() {
    const key = "lanstream_client_id";
    let id = "";
    try {
      const existing = localStorage.getItem(key);
      if (existing && existing.length >= 8) id = existing;
    } catch (_e) {}
    if (!id) {
      const fromCookie = readCookie(key);
      if (fromCookie && fromCookie.length >= 8) id = fromCookie;
    }
    if (!id) {
      const bytes = new Uint8Array(12);
      if (window.crypto && window.crypto.getRandomValues) {
        window.crypto.getRandomValues(bytes);
      } else {
        for (let i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256);
      }
      id = Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
    }
    try { localStorage.setItem(key, id); } catch (_e) {}
    writeClientIDCookie(id);
    return id;
  }

  function loadViewerName() {
    try { return (localStorage.getItem("lanstream_viewer_name") || "").trim(); } catch (_e) { return ""; }
  }

  function loadLocalQuality() {
    try { return localStorage.getItem("lanstream_local_quality") || "auto"; } catch (_e) { return "auto"; }
  }

  const clientId = getOrCreateClientId();
  let viewerName = loadViewerName();
  let localQuality = loadLocalQuality();
  let isHost = false;
  let canControl = false;
  let tokenlessGranted = false;
  let wasUnlockedOnControl = false;
  let permissionsInitialized = false;
  let activeEventSource = null;
  let viewersCache = [];
  let hasFFmpeg = false;
  let mediaHlsEnabled = false;
  let lanUrls = [];
  let state = null;
  let lastStateVersion = 0;
  let lastServerSignalMs = 0;
  let lastEndFetchMs = 0;
  let activeLoadToken = 0;
  let serverOffsetMs = 0;
  let currentTrackID = null;
  let currentMode = null;
  let currentQuality = "original";
  let userUnlocked = false;
  let isScrubbing = false;
  let isDraggingHostVolume = false;
  let hostVolThrottleTimer = null;
  let queueFilter = "";
  let toastTimer = null;
  let mediaSessionBoundKey = "";

  function canOpenControlStudio() {
    return isHost || (canControl && tokenlessGranted);
  }

  function hasActiveControls() {
    return isControlRoute ? canOpenControlStudio() : (!isHost && canControl);
  }

  function maybeAutoRedirectToControl() {
    if (!isControlRoute && !isExplicitViewMode && canOpenControlStudio()) {
      window.location.replace("/control");
      return true;
    }
    return false;
  }

  function maybeRedirectOutOfControl() {
    if (isControlRoute && !isHost && wasUnlockedOnControl && !(canControl && tokenlessGranted)) {
      const msg = !canControl
        ? "Хост отозвал доступ к управлению"
        : "Хост включил требование токена для /control";
      try { sessionStorage.setItem("lanstream_notice", msg); } catch (_e) {}
      window.location.replace("/");
      return true;
    }
    return false;
  }

  function setMediaAction(action, handler) {
    if (!("mediaSession" in navigator)) return;
    try {
      navigator.mediaSession.setActionHandler(action, handler);
    } catch (_e) {}
  }

  function bindMediaSessionHandlers() {
    if (!("mediaSession" in navigator)) return;
    const controls = hasActiveControls();
    const isSys = Boolean(state && state.mode === "system-audio");
    const key = `${controls ? 1 : 0}:${isSys ? 1 : 0}`;
    if (mediaSessionBoundKey === key) return;
    mediaSessionBoundKey = key;

    if (controls) {
      setMediaAction("play", () => {
        userUnlocked = true;
        el.joinOverlay.hidden = true;
        sendControl("play");
      });
      setMediaAction("pause", () => {
        sendControl("pause");
      });
      setMediaAction("previoustrack", isSys ? null : () => sendControl("prev"));
      setMediaAction("nexttrack", isSys ? null : () => sendControl("next"));
      setMediaAction("seekbackward", isSys ? null : (details) => {
        const offset = (details && details.seekOffset) ? details.seekOffset : 10;
        sendControl("seek_by", { delta: -offset });
      });
      setMediaAction("seekforward", isSys ? null : (details) => {
        const offset = (details && details.seekOffset) ? details.seekOffset : 10;
        sendControl("seek_by", { delta: offset });
      });
      setMediaAction("seekto", isSys ? null : (details) => {
        if (details && typeof details.seekTime === "number") {
          sendControl("seek", { position: details.seekTime });
        }
      });
    } else {
      setMediaAction("play", () => {
        userUnlocked = true;
        el.joinOverlay.hidden = true;
        tryPlay(activeMediaEl());
      });
      setMediaAction("pause", () => {
        activeMediaEl().pause();
      });
      setMediaAction("previoustrack", null);
      setMediaAction("nexttrack", null);
      setMediaAction("seekbackward", null);
      setMediaAction("seekforward", null);
      setMediaAction("seekto", null);
    }
  }

  function updateMediaSessionMetadata() {
    if (!("mediaSession" in navigator) || !state) return;
    try {
      const isSys = state.mode === "system-audio";
      const track = state.currentTrack;
      const title = isSys
        ? (state.streamTitle || "Системный звук")
        : (track ? track.title : "LANStream");
      const artist = isSys
        ? (state.systemAudioDevice || "Прямой эфир")
        : (track ? ([track.artist, track.album].filter(Boolean).join(" • ") || `Трек ${state.cursor + 1} из ${(state.queue || []).length}`) : "Прямой эфир");
      if (typeof MediaMetadata !== "undefined") {
        navigator.mediaSession.metadata = new MediaMetadata({
          title,
          artist,
          album: "LANStream",
        });
      }
      navigator.mediaSession.playbackState = state.playing ? "playing" : "paused";
    } catch (_e) {}
    updateMediaSessionPosition();
  }

  function updateMediaSessionPosition() {
    if (!("mediaSession" in navigator) || typeof navigator.mediaSession.setPositionState !== "function" || !state) return;
    if (state.mode !== "media" || !state.currentTrack) return;
    const active = activeMediaEl();
    const dur = state.currentTrack.duration > 0
      ? state.currentTrack.duration
      : (Number.isFinite(active.duration) && active.duration > 0 ? active.duration : 0);
    if (dur <= 0) return;
    try {
      const pos = Math.min(dur, Math.max(0, expectedPosition()));
      navigator.mediaSession.setPositionState({
        duration: dur,
        playbackRate: state.rate || 1,
        position: pos,
      });
    } catch (_e) {}
  }

  // Audio visualizer state
  let audioCtx = null;
  let analyser = null;
  let analyserData = null;
  let wiredMediaElements = new WeakSet();
  let visPhase = 0;

  function syncSliderCSS(slider) {
    slider.style.setProperty("--attr-min", slider.min || "0");
    slider.style.setProperty("--attr-max", slider.max || "100");
    slider.style.setProperty("--control-value", slider.value);
  }

  function showToast(msg) {
    el.toast.textContent = msg;
    el.toast.classList.add("visible");
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => el.toast.classList.remove("visible"), 2600);
  }

  function formatTime(sec) {
    if (!Number.isFinite(sec) || sec < 0) sec = 0;
    const total = Math.floor(sec);
    const h = Math.floor(total / 3600);
    const m = Math.floor((total % 3600) / 60);
    const s = total % 60;
    const mm = String(m).padStart(2, "0");
    const ss = String(s).padStart(2, "0");
    return h > 0 ? `${h}:${mm}:${ss}` : `${mm}:${ss}`;
  }

  function effectiveQuality() {
    if (!hasFFmpeg) return "original";
    if (localQuality && localQuality !== "auto") return localQuality;
    return (state && state.quality) ? state.quality : "original";
  }

  function activeMediaEl() {
    if (state && state.mode === "media" && state.currentTrack && state.currentTrack.kind === "video" && effectiveQuality() !== "audio") {
      return el.video;
    }
    return el.audio;
  }

  function expectedPosition() {
    if (!state) return 0;
    if (state.mode !== "media") return 0;
    let pos = state.position || 0;
    if (state.playing) {
      const nowServerMs = Date.now() + serverOffsetMs;
      const elapsedSec = Math.max(0, (nowServerMs - state.serverTimeMs) / 1000);
      pos += elapsedSec * (state.rate || 1);
    }
    if (state.currentTrack && state.currentTrack.duration > 0) {
      pos = Math.min(pos, state.currentTrack.duration);
    }
    return Math.max(0, pos);
  }

  function applyLocalVolume() {
    const localVol = Number(el.localVolume.value) / 100;
    const localMuted = el.btnLocalMute.getAttribute("aria-pressed") === "true";
    const serverVol = (state && typeof state.volume === "number") ? (state.volume / 100) : 1;
    const serverMuted = Boolean(state && state.muted);
    const effectiveMuted = localMuted || serverMuted || localVol === 0 || serverVol === 0;
    const effectiveVol = effectiveMuted ? 0 : Math.max(0, Math.min(1, localVol * serverVol));

    el.audio.volume = effectiveVol;
    el.video.volume = effectiveVol;
    el.audio.muted = effectiveMuted;
    el.video.muted = effectiveMuted;
    el.iconVolOn.hidden = localMuted || localVol === 0;
    el.iconVolOff.hidden = !(localMuted || localVol === 0);
    el.localVolume.setAttribute("aria-valuetext", localMuted ? "Без звука" : `${el.localVolume.value}%`);
    syncSliderCSS(el.localVolume);
  }

  function ensureAudioContext(mediaEl) {
    try {
      const AC = window.AudioContext || window.webkitAudioContext;
      if (!AC) return;
      if (!audioCtx) {
        audioCtx = new AC();
        analyser = audioCtx.createAnalyser();
        analyser.fftSize = 128;
        analyser.smoothingTimeConstant = 0.82;
        analyserData = new Uint8Array(analyser.frequencyBinCount);
      }
      if (audioCtx.state === "suspended") {
        audioCtx.resume().catch(() => {});
      }
      if (!wiredMediaElements.has(mediaEl)) {
        const src = audioCtx.createMediaElementSource(mediaEl);
        src.connect(analyser);
        analyser.connect(audioCtx.destination);
        wiredMediaElements.add(mediaEl);
      }
    } catch (_e) {
      // Fallback visualizer runs cleanly if Web Audio is restricted (e.g. HLS on iOS Safari)
    }
  }

  async function tryPlay(mediaEl) {
    try {
      await mediaEl.play();
      userUnlocked = true;
      el.joinOverlay.hidden = true;
    } catch (_e) {
      el.joinOverlay.hidden = false;
    }
  }

  function makeMonogram(title) {
    const words = (title || "LS").replace(/[^a-zA-Z0-9\u0400-\u04FF\s]/g, "").trim().split(/\s+/).filter(Boolean);
    if (words.length >= 2) return (words[0][0] + words[1][0]).toUpperCase();
    return (words[0] || "LS").slice(0, 2).toUpperCase();
  }

  function setupSystemAudioStream() {
    el.video.pause();
    el.video.removeAttribute("src");
    el.video.hidden = true;
    el.audioStage.hidden = false;
    el.stage.dataset.kind = "audio";

    // iOS Safari natively prefers HLS for live audio streams when available
    const isIOS = /iPad|iPhone|iPod/.test(navigator.userAgent) ||
      (navigator.platform === "MacIntel" && navigator.maxTouchPoints > 1);
    const canNativeHLS = el.audio.canPlayType("application/vnd.apple.mpegurl") !== "";
    const fallbackURL = state.systemAudioUrl || (state.systemAudioFormat === "wav" ? "/stream/live.wav" : "/stream/live.mp3");
    const targetURL = (isIOS && canNativeHLS && state.hlsReady)
      ? "/stream/hls/live.m3u8"
      : fallbackURL;

    if (!el.audio.dataset.streamUrl || el.audio.dataset.streamUrl !== targetURL) {
      el.audio.dataset.streamUrl = targetURL;
      el.audio.src = targetURL + "?t=" + Date.now();
      el.audio.load();
    }

    if (state.playing) {
      tryPlay(el.audio);
    } else {
      el.audio.pause();
    }
  }

  function resetMediaElement(m) {
    m.pause();
    if (m.getAttribute("src")) {
      m.removeAttribute("src");
      m.load(); // Immediately aborts in-flight download and drops buffered chunks
    }
  }

  function syncMediaPlayback(forceResync = false) {
    if (!state) return;

    if (state.mode === "system-audio") {
      setupSystemAudioStream();
      return;
    }

    const track = state.currentTrack;
    if (!track) {
      resetMediaElement(el.audio);
      resetMediaElement(el.video);
      currentTrackID = null;
      return;
    }

    const effQuality = effectiveQuality();
    const isVideo = track.kind === "video" && effQuality !== "audio";
    const active = isVideo ? el.video : el.audio;
    const inactive = isVideo ? el.audio : el.video;

    resetMediaElement(inactive);

    el.video.hidden = !isVideo;
    el.audioStage.hidden = isVideo;
    el.stage.dataset.kind = isVideo ? "video" : "audio";

    const targetPos = expectedPosition();
    const needsTranscode = (track.needsTranscode || state.transcodeEnabled || effQuality !== "original") && hasFFmpeg;
    const trackChanged = currentTrackID !== track.id || currentMode !== state.mode;
    const qualityChanged = currentQuality !== effQuality;

    // Detect host seek/jump while playing a transcoded stream
    let transcodedSeekNeeded = false;
    if (!trackChanged && !qualityChanged && needsTranscode && active.dataset.transcoded === "1") {
      const offset = Number(active.dataset.transcodeOffset || "0");
      const actualPos = offset + (active.currentTime || 0);
      if (active.readyState >= 1 && Math.abs(actualPos - targetPos) > 2.6) {
        transcodedSeekNeeded = true;
      }
    }

    if (trackChanged || qualityChanged || (needsTranscode && (forceResync || transcodedSeekNeeded))) {
      currentTrackID = track.id;
      currentMode = state.mode;
      currentQuality = effQuality;
      const myToken = ++activeLoadToken;

      // Hard-reset element first so old cached/buffered track is dropped immediately
      resetMediaElement(active);

      const cacheBust = `v=${state.version}&t=${Date.now()}`;
      const srcUrl = needsTranscode
        ? `/api/media/${track.id}?transcode=1&quality=${encodeURIComponent(effQuality)}&start=${targetPos.toFixed(1)}&${cacheBust}`
        : `/api/media/${track.id}?quality=original&${cacheBust}`;
      active.dataset.transcoded = needsTranscode ? "1" : "0";
      active.dataset.transcodeOffset = needsTranscode ? String(targetPos) : "0";
      active.src = srcUrl;
      active.load();

      if (!needsTranscode) {
        const seekOnceReady = () => {
          if (myToken !== activeLoadToken || !state || !state.currentTrack || state.currentTrack.id !== track.id) {
            return;
          }
          if (Number.isFinite(active.duration) && active.duration > 0) {
            reportDuration(track.id, active.duration);
          }
          const target = expectedPosition();
          const dur = Number.isFinite(active.duration) && active.duration > 0 ? active.duration : (track.duration || 0);
          if (target > 0.4 && (dur <= 0 || target < dur - 0.6)) {
            try { active.currentTime = target; } catch (_e) {}
          }
        };
        active.addEventListener("loadedmetadata", seekOnceReady, { once: true });
      }
    } else if (!needsTranscode) {
      const dur = track.duration > 0
        ? track.duration
        : (Number.isFinite(active.duration) && active.duration > 0 ? active.duration : 0);
      const atEnd = active.ended || (dur > 0 && targetPos >= dur - 0.5);

      if (atEnd) {
        // Never seek to EOF or restart a finished cached track; fetch fresh state from server instead
        if (state.playing && Date.now() - lastEndFetchMs > 1200) {
          lastEndFetchMs = Date.now();
          fetchState();
        }
        return;
      }

      const drift = Math.abs((active.currentTime || 0) - targetPos);
      if (forceResync || drift > 1.35) {
        if (active.readyState >= 1) {
          const safeTarget = dur > 1 ? Math.min(targetPos, dur - 0.6) : targetPos;
          try { active.currentTime = Math.max(0, safeTarget); } catch (_e) {}
        }
      }
    }

    const targetRate = state.rate || 1;
    if (Math.abs(active.playbackRate - targetRate) > 0.01) {
      active.playbackRate = targetRate;
    }

    if (state.playing) {
      if (active.ended) {
        if (Date.now() - lastEndFetchMs > 1200) {
          lastEndFetchMs = Date.now();
          fetchState();
        }
        return;
      }
      if (active.paused) {
        tryPlay(active);
      }
    } else {
      if (!active.paused) {
        active.pause();
      }
      el.joinOverlay.hidden = true;
    }
  }

  function reportDuration(trackId, duration) {
    if (!Number.isFinite(duration) || duration <= 0) return;
    fetch("/api/client/metadata", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ trackId, duration }),
    }).catch(() => {});
  }

  function reportEnded(trackId) {
    fetch("/api/client/metadata", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ trackId, ended: true }),
    }).catch(() => {});
  }

  function renderUI() {
    if (!state) return;

    el.viewerCount.textContent = String(state.viewers || 0);
    el.stage.dataset.playing = state.playing ? "true" : "false";
    el.pausedBanner.hidden = state.playing;

    if (state.mode === "system-audio") {
      el.trackTitle.textContent = state.streamTitle || "Системный звук";
      el.trackArtist.textContent = state.systemAudioDevice || "Захват системного аудио";
      el.trackKindTag.textContent = "SYSTEM AUDIO";
      el.discMonogram.textContent = "LIVE";
      el.stageSubtitle.textContent = state.systemAudioDevice || "Прямая трансляция звука с хоста";
      el.scrubRow.hidden = true;
      el.queueHeading.textContent = "Прямой поток";
      el.queueSummary.textContent = "Режим системного звука";
      el.queueSearchWrap.hidden = true;
      el.mediaHlsBar.hidden = true;
      el.queueList.hidden = true;
      el.sysaudioInfo.hidden = false;
      el.sysDeviceName.textContent = state.systemAudioDevice || "По умолчанию";
      const isWav = state.systemAudioFormat === "wav";
      el.sysStreamKey.textContent = isWav ? "WAV-поток без FFmpeg (VLC / ПК / браузер)" : "MP3-поток (VLC / ПК / Android)";
      el.sysStreamCode.textContent = state.systemAudioUrl || (isWav ? "/stream/live.wav" : "/stream/live.mp3");
      el.sysHlsRow.hidden = !state.hlsReady;
      setMediaControlAvailability(false);
    } else {
      const track = state.currentTrack;
      el.scrubRow.hidden = false;
      el.queueHeading.textContent = "Очередь эфира";
      el.queueSearchWrap.hidden = false;
      el.mediaHlsBar.hidden = !(state.mediaHlsEnabled || mediaHlsEnabled);
      el.queueList.hidden = false;
      el.sysaudioInfo.hidden = true;
      setMediaControlAvailability(true);

      if (track) {
        el.trackTitle.textContent = track.title;
        el.trackArtist.textContent = [track.artist, track.album].filter(Boolean).join(" • ");
        el.trackKindTag.textContent = track.kind === "video" ? "VIDEO" : "AUDIO";
        el.discMonogram.textContent = makeMonogram(track.title);
        el.stageSubtitle.textContent = track.artist || track.fileName;
      } else {
        el.trackTitle.textContent = "Плейлист пуст";
        el.trackArtist.textContent = "";
        el.trackKindTag.textContent = "EMPTY";
      }
      renderQueue();
    }

    // Host control state
    el.ctrlIconPlay.hidden = state.playing;
    el.ctrlIconPause.hidden = !state.playing;
    el.playerPlay.classList.toggle("is-active", !state.playing);
    el.playerPause.classList.toggle("is-active", state.playing);
    el.ctrlShuffle.setAttribute("aria-pressed", state.shuffle ? "true" : "false");
    bindMediaSessionHandlers();
    updateMediaSessionMetadata();

    const repeatLabels = { off: "Повтор: выкл", all: "Повтор: все", one: "Повтор: 1" };
    el.ctrlRepeatLabel.textContent = repeatLabels[state.repeat] || "Повтор";
    el.ctrlRepeat.setAttribute("aria-pressed", state.repeat !== "off" ? "true" : "false");
    el.rateSelect.value = String(state.rate || 1);

    // Quality controls
    const srvQuality = state.quality || "original";
    el.qualitySelect.value = srvQuality;
    el.qualitySelect.disabled = !hasFFmpeg || state.mode === "system-audio";
    el.qualitySelect.title = hasFFmpeg
      ? "Качество трансляции по умолчанию для всех зрителей"
      : "Установите ffmpeg на сервере для снижения качества";
    el.localQuality.hidden = !hasFFmpeg || state.mode === "system-audio";
    el.localQuality.value = localQuality;

    const effQ = effectiveQuality();
    const qualityNames = { "720p": "720p", "480p": "480p", "360p": "360p", audio: "ТОЛЬКО ЗВУК" };
    if (effQ !== "original" && state.mode === "media") {
      el.serverQualityTag.textContent = qualityNames[effQ] || effQ;
      el.serverQualityTag.hidden = false;
    } else {
      el.serverQualityTag.hidden = true;
    }

    // Server master volume & mute
    const srvVol = typeof state.volume === "number" ? state.volume : 100;
    const srvMuted = Boolean(state.muted);
    el.ctrlServerMute.setAttribute("aria-pressed", srvMuted ? "true" : "false");
    el.srvIconVolOn.hidden = srvMuted || srvVol === 0;
    el.srvIconVolOff.hidden = !(srvMuted || srvVol === 0);
    if (!isDraggingHostVolume) {
      el.hostVolume.value = String(srvVol);
      el.hostVolume.setAttribute("aria-valuetext", srvMuted ? "Без звука" : `${srvVol}%`);
      syncSliderCSS(el.hostVolume);
      el.hostVolumeVal.textContent = srvMuted ? "0%" : `${srvVol}%`;
    }
    if (srvMuted) {
      el.serverVolTag.textContent = "Звук выкл. хостом";
      el.serverVolTag.hidden = false;
    } else if (srvVol < 100) {
      el.serverVolTag.textContent = `Эфир: ${srvVol}%`;
      el.serverVolTag.hidden = false;
    } else {
      el.serverVolTag.hidden = true;
    }
    applyLocalVolume();

    // Queue badges
    el.queueBadges.innerHTML = "";
    if (state.shuffle) {
      const b = document.createElement("span");
      b.className = "q-badge";
      b.textContent = "SHUFFLE";
      el.queueBadges.append(b);
    }
    if (state.repeat === "one") {
      const b = document.createElement("span");
      b.className = "q-badge";
      b.textContent = "REPEAT 1";
      el.queueBadges.append(b);
    } else if (state.repeat === "all") {
      const b = document.createElement("span");
      b.className = "q-badge";
      b.textContent = "REPEAT ALL";
      el.queueBadges.append(b);
    }

    updateClockDisplays();
  }

  function setMediaControlAvailability(enabled) {
    const ids = [
      el.ctrlShuffle, el.ctrlRepeat, el.ctrlPrev, el.ctrlBack30,
      el.ctrlBack10, el.ctrlFwd10, el.ctrlFwd30, el.ctrlNext, el.ctrlRestart,
    ];
    for (const btn of ids) {
      btn.setAttribute("aria-disabled", enabled ? "false" : "true");
      btn.style.opacity = enabled ? "1" : "0.4";
    }
    el.playerPrev.disabled = !enabled;
    el.playerNext.disabled = !enabled;
    el.rateSelect.disabled = !enabled;
  }

  function renderQueue() {
    if (!state || !Array.isArray(state.queue)) return;
    const total = state.queue.length;
    const posNum = total > 0 ? state.cursor + 1 : 0;
    el.queueSummary.textContent = `Трек ${posNum} из ${total}`;

    const q = queueFilter.trim().toLowerCase();
    const frag = document.createDocumentFragment();

    state.queue.forEach((item, idx) => {
      if (q) {
        const hay = `${item.title} ${item.artist || ""} ${item.fileName}`.toLowerCase();
        if (!hay.includes(q)) return;
      }

      const isActive = state.currentTrack && item.id === state.currentTrack.id;
      const canClick = hasActiveControls();
      const node = document.createElement(canClick ? "button" : "div");
      if (canClick) node.type = "button";
      node.className = `queue-item${isActive ? " active" : ""}${canClick ? " clickable" : ""}`;
      node.setAttribute("role", "listitem");

      const idxSpan = document.createElement("span");
      idxSpan.className = "queue-idx tabular";
      idxSpan.textContent = isActive ? "▶" : String(idx + 1);

      const textWrap = document.createElement("span");
      textWrap.className = "queue-text";

      const titleSpan = document.createElement("span");
      titleSpan.className = "queue-item-title";
      titleSpan.textContent = item.title;

      const subSpan = document.createElement("span");
      subSpan.className = "queue-item-sub";
      subSpan.textContent = item.artist || (item.kind === "video" ? "Видео" : "Аудио");

      textWrap.append(titleSpan, subSpan);

      const durSpan = document.createElement("span");
      durSpan.className = "queue-dur tabular";
      durSpan.textContent = item.duration > 0 ? formatTime(item.duration) : "--:--";

      node.append(idxSpan, textWrap, durSpan);

      if (canClick) {
        node.addEventListener("click", () => sendControl("select", { trackId: item.id }));
      }
      frag.append(node);
    });

    el.queueList.innerHTML = "";
    el.queueList.append(frag);
  }

  function updateClockDisplays() {
    if (!state) return;

    const uptimeSec = Math.max(0, (Date.now() + serverOffsetMs - state.startedAtMs) / 1000);
    el.streamUptime.textContent = `В эфире ${formatTime(uptimeSec)}`;

    if (state.mode === "system-audio") {
      el.timeDisplay.textContent = state.playing ? "LIVE" : "ПАУЗА";
      el.livePill.dataset.state = state.playing ? "live" : "paused";
      el.livePillText.textContent = state.playing ? "В ЭФИРЕ" : "ПАУЗА";
      return;
    }

    const pos = expectedPosition();
    const active = activeMediaEl();
    const dur = (state.currentTrack && state.currentTrack.duration > 0)
      ? state.currentTrack.duration
      : (Number.isFinite(active.duration) && active.duration > 0 ? active.duration : 0);

    el.timeDisplay.textContent = dur > 0
      ? `${formatTime(pos)} / ${formatTime(dur)}`
      : formatTime(pos);

    if (!isScrubbing) {
      el.hostSeek.max = String(dur > 0 ? dur : Math.max(100, pos));
      el.hostSeek.value = String(pos);
      syncSliderCSS(el.hostSeek);
      el.scrubCurrent.textContent = formatTime(pos);
      el.scrubTotal.textContent = dur > 0 ? formatTime(dur) : "--:--";
    }

    if (!state.playing) {
      el.livePill.dataset.state = "paused";
      el.livePillText.textContent = "ПАУЗА";
    } else {
      const drift = active.dataset.transcoded === "1" ? 0 : Math.abs((active.currentTime || 0) - pos);
      if (drift > 2.5 && !active.paused) {
        el.livePill.dataset.state = "behind";
        el.livePillText.textContent = "ВЕРНУТЬСЯ В ЭФИР";
      } else {
        el.livePill.dataset.state = "live";
        el.livePillText.textContent = "В ЭФИРЕ";
      }
    }
  }

  function authHeaders() {
    const headers = {
      "Content-Type": "application/json",
      "X-Client-Id": clientId,
    };
    if (queryToken) headers["X-Control-Token"] = queryToken;
    return headers;
  }

  async function sendControl(action, extra = {}) {
    try {
      const res = await fetch("/api/control/action", {
        method: "POST",
        headers: authHeaders(),
        body: JSON.stringify({ action, ...extra }),
      });
      if (!res.ok) {
        const err = await res.json().catch(() => ({}));
        showToast(err.error || "Нет доступа к управлению");
        return;
      }
      const next = await res.json();
      applySnapshot(next);
    } catch (_e) {
      showToast("Ошибка связи с сервером");
    }
  }

  async function setViewerPermission(targetClientId, allow) {
    try {
      const res = await fetch("/api/host/viewers/permission", {
        method: "POST",
        headers: authHeaders(),
        body: JSON.stringify({ clientId: targetClientId, allow }),
      });
      if (!res.ok) {
        showToast("Не удалось обновить права зрителя");
        return;
      }
      const data = await res.json();
      renderViewers(data.viewers || []);
      showToast(allow ? "Управление выдано зрителю" : "Управление отозвано");
    } catch (_e) {
      showToast("Ошибка связи с сервером");
    }
  }

  async function revokeAllViewers() {
    try {
      const res = await fetch("/api/host/viewers/revoke-all", {
        method: "POST",
        headers: authHeaders(),
      });
      if (!res.ok) {
        showToast("Не удалось отозвать права");
        return;
      }
      const data = await res.json();
      renderViewers(data.viewers || []);
      showToast("Управление отозвано у всех зрителей");
    } catch (_e) {
      showToast("Ошибка связи с сервером");
    }
  }

  async function fetchHostViewers() {
    if (!isHost || !isControlRoute) return;
    try {
      const url = queryToken ? `/api/host/viewers?token=${encodeURIComponent(queryToken)}` : "/api/host/viewers";
      const res = await fetch(url, { cache: "no-store" });
      if (res.ok) {
        const data = await res.json();
        renderViewers(data.viewers || []);
      }
    } catch (_e) {}
  }

  function renderViewers(list) {
    viewersCache = Array.isArray(list) ? list : [];
    const grantedCount = viewersCache.filter((v) => v.canControl).length;
    el.btnRevokeAll.hidden = grantedCount === 0;

    el.viewersList.innerHTML = "";
    if (viewersCache.length === 0) {
      const p = document.createElement("p");
      p.className = "viewers-empty";
      p.textContent = "Пока никто из сети не подключился. Отправьте ссылку зрителям, чтобы выдать им доступ.";
      el.viewersList.append(p);
      return;
    }

    const frag = document.createDocumentFragment();
    viewersCache.forEach((v) => {
      const row = document.createElement("div");
      row.className = `viewer-row${v.canControl ? " granted" : ""}`;
      row.setAttribute("role", "listitem");

      const info = document.createElement("div");
      info.className = "viewer-row-info";

      const title = document.createElement("div");
      title.className = "viewer-row-title";

      const num = document.createElement("span");
      num.className = "viewer-num tabular";
      num.textContent = `#${v.shortId}`;

      const label = document.createElement("span");
      label.textContent = v.name || v.device || "Зритель";

      title.append(num, label);
      if (v.canControl) {
        const tag = document.createElement("span");
        tag.className = "viewer-status-tag";
        tag.textContent = "УПРАВЛЯЕТ";
        title.append(tag);
      }

      const sub = document.createElement("span");
      sub.className = "viewer-row-sub tabular";
      sub.textContent = v.name
        ? `${v.device || "Устройство"} · ${v.ip}`
        : v.ip;

      info.append(title, sub);

      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "grant-btn";
      btn.setAttribute("aria-pressed", v.canControl ? "true" : "false");
      btn.textContent = v.canControl ? "Забрать" : "Выдать";
      btn.addEventListener("click", () => setViewerPermission(v.clientId, !v.canControl));

      row.append(info, btn);
      frag.append(row);
    });

    el.viewersList.append(frag);
  }

  function applySnapshot(snap) {
    if (state && state.startedAtMs === snap.startedAtMs && snap.version < lastStateVersion) {
      return;
    }
    const prevTokenless = tokenlessGranted;
    if (typeof snap.tokenlessGranted === "boolean") {
      tokenlessGranted = snap.tokenlessGranted;
    }
    if (typeof snap.mediaHlsEnabled === "boolean") {
      mediaHlsEnabled = snap.mediaHlsEnabled;
    }
    lastStateVersion = snap.version || 0;
    lastServerSignalMs = Date.now();
    serverOffsetMs = snap.serverTimeMs - Date.now();
    state = snap;
    if (el.toggleTokenless) {
      el.toggleTokenless.checked = tokenlessGranted;
    }
    if (prevTokenless !== tokenlessGranted) {
      updateHostVisibility();
      if (maybeRedirectOutOfControl()) return;
      if (maybeAutoRedirectToControl()) return;
    }
    renderUI();
    syncMediaPlayback(false);
  }

  function handlePermissionUpdate(data) {
    const nextCanControl = Boolean(data && data.canControl);
    if (data && typeof data.tokenlessGranted === "boolean") {
      tokenlessGranted = data.tokenlessGranted;
    }
    if (permissionsInitialized && !isHost && nextCanControl !== canControl) {
      showToast(nextCanControl
        ? "Хост выдал вам управление эфиром"
        : "Хост отозвал доступ к управлению");
    }
    canControl = nextCanControl;
    permissionsInitialized = true;
    updateHostVisibility();
    bindMediaSessionHandlers();
    updateMediaSessionMetadata();
    if (maybeRedirectOutOfControl()) return;
    if (maybeAutoRedirectToControl()) return;
    renderQueue();
  }

  let sseConnected = false;

  async function fetchState() {
    try {
      const res = await fetch(`/api/state?t=${Date.now()}`, { cache: "no-store" });
      if (res.ok) {
        const snap = await res.json();
        applySnapshot(snap);
      }
    } catch (_e) {}
  }

  function connectSSE() {
    if (activeEventSource) {
      activeEventSource.close();
      activeEventSource = null;
    }

    const params = new URLSearchParams();
    params.set("clientId", clientId);
    if (isControlRoute && isHost) {
      params.set("role", "host");
      if (queryToken) params.set("token", queryToken);
    } else if (viewerName) {
      params.set("name", viewerName);
    }

    const es = new EventSource(`/api/events?${params.toString()}`);
    activeEventSource = es;

    es.addEventListener("open", () => {
      sseConnected = true;
      lastServerSignalMs = Date.now();
      el.connectionPill.hidden = true;
    });

    es.addEventListener("ping", (ev) => {
      sseConnected = true;
      lastServerSignalMs = Date.now();
      el.connectionPill.hidden = true;
      try {
        const data = JSON.parse(ev.data);
        if (data && data.serverTimeMs) {
          serverOffsetMs = data.serverTimeMs - Date.now();
        }
      } catch (_e) {}
    });

    es.addEventListener("state", (ev) => {
      sseConnected = true;
      lastServerSignalMs = Date.now();
      el.connectionPill.hidden = true;
      try {
        const snap = JSON.parse(ev.data);
        applySnapshot(snap);
      } catch (_e) {}
    });

    es.addEventListener("permissions", (ev) => {
      lastServerSignalMs = Date.now();
      try {
        handlePermissionUpdate(JSON.parse(ev.data));
      } catch (_e) {}
    });

    es.addEventListener("viewers", (ev) => {
      lastServerSignalMs = Date.now();
      try {
        renderViewers(JSON.parse(ev.data));
      } catch (_e) {}
    });

    es.addEventListener("error", () => {
      sseConnected = false;
      el.connectionPill.hidden = false;
    });
  }

  function setupToolbarFallback() {
    const bar = el.hostToolbar;
    if (!bar || "focusGroup" in HTMLElement.prototype) return;
    const items = Array.from(bar.querySelectorAll("button"));
    if (!items.length) return;

    items.forEach((b, i) => { b.tabIndex = i === 0 ? 0 : -1; });
    bar.addEventListener("focusin", ({ target }) => {
      if (items.includes(target)) {
        items.forEach((b) => { b.tabIndex = b === target ? 0 : -1; });
      }
    });
    bar.addEventListener("keydown", (e) => {
      const idx = items.indexOf(document.activeElement);
      if (idx === -1) return;
      const rtl = getComputedStyle(bar).direction === "rtl";
      const step = e.key === "ArrowRight" ? (rtl ? -1 : 1)
        : e.key === "ArrowLeft" ? (rtl ? 1 : -1)
        : 0;
      if (step !== 0) {
        e.preventDefault();
        const next = (idx + step + items.length) % items.length;
        items[next].focus();
      } else if (e.key === "Home") {
        e.preventDefault();
        items[0].focus();
      } else if (e.key === "End") {
        e.preventDefault();
        items[items.length - 1].focus();
      }
    });
  }

  function drawVisualizer() {
    const canvas = el.visualizer;
    const ctx = canvas.getContext("2d");
    if (!ctx) return;

    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    const w = canvas.clientWidth;
    const h = canvas.clientHeight;
    if (w > 0 && h > 0) {
      if (canvas.width !== Math.floor(w * dpr) || canvas.height !== Math.floor(h * dpr)) {
        canvas.width = Math.floor(w * dpr);
        canvas.height = Math.floor(h * dpr);
      }
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      ctx.clearRect(0, 0, w, h);

      const isPlaying = Boolean(state && state.playing);
      const bars = 48;
      const gap = 4;
      const barW = Math.max(2, (w - gap * (bars + 1)) / bars);
      const baseY = h * 0.86;
      const maxBarH = h * 0.42;

      let hasLiveFreq = false;
      if (analyser && analyserData && isPlaying) {
        analyser.getByteFrequencyData(analyserData);
        for (let i = 0; i < analyserData.length; i++) {
          if (analyserData[i] > 2) {
            hasLiveFreq = true;
            break;
          }
        }
      }

      if (isPlaying) visPhase += 0.06;

      for (let i = 0; i < bars; i++) {
        let energy = 0.05;
        if (hasLiveFreq) {
          const bin = Math.min(analyserData.length - 1, Math.floor((i / bars) * (analyserData.length * 0.85)));
          energy = analyserData[bin] / 255;
        } else if (isPlaying) {
          const wave = Math.sin(visPhase + i * 0.34) * 0.35 + Math.cos(visPhase * 0.7 - i * 0.19) * 0.25 + 0.45;
          const centerWeight = 1 - Math.abs((i / (bars - 1)) * 2 - 1) * 0.55;
          energy = Math.max(0.08, wave * centerWeight * 0.72);
        }

        const bh = Math.max(4, energy * maxBarH);
        const x = gap + i * (barW + gap);
        const y = baseY - bh;

        ctx.fillStyle = isPlaying
          ? `rgba(255, 59, 48, ${(0.18 + energy * 0.52).toFixed(2)})`
          : "rgba(155, 163, 176, 0.14)";
        ctx.beginPath();
        if (typeof ctx.roundRect === "function") {
          ctx.roundRect(x, y, barW, bh, 3);
        } else {
          ctx.rect(x, y, barW, bh);
        }
        ctx.fill();
      }
    }
    requestAnimationFrame(drawVisualizer);
  }

  function wireEvents() {
    el.btnJoinLive.addEventListener("click", () => {
      const active = activeMediaEl();
      if (state && state.mode !== "system-audio") {
        ensureAudioContext(active);
      }
      userUnlocked = true;
      el.joinOverlay.hidden = true;
      syncMediaPlayback(true);
      tryPlay(active);
    });

    el.btnLocalMute.addEventListener("click", () => {
      const next = el.btnLocalMute.getAttribute("aria-pressed") !== "true";
      el.btnLocalMute.setAttribute("aria-pressed", next ? "true" : "false");
      applyLocalVolume();
    });

    el.localVolume.addEventListener("input", () => {
      if (Number(el.localVolume.value) > 0 && el.btnLocalMute.getAttribute("aria-pressed") === "true") {
        el.btnLocalMute.setAttribute("aria-pressed", "false");
      }
      applyLocalVolume();
    });

    el.btnResync.addEventListener("click", async () => {
      await fetchState();
      syncMediaPlayback(true);
      showToast("Синхронизировано с эфиром");
    });

    el.livePill.addEventListener("click", async () => {
      await fetchState();
      syncMediaPlayback(true);
      showToast("Переход в прямой эфир");
    });

    el.btnTheater.addEventListener("click", () => {
      const active = el.layout.classList.toggle("theater");
      el.btnTheater.setAttribute("aria-pressed", active ? "true" : "false");
    });

    el.btnFullscreen.addEventListener("click", () => {
      if (document.fullscreenElement) {
        document.exitFullscreen().catch(() => {});
      } else if (el.stage.requestFullscreen) {
        el.stage.requestFullscreen().catch(() => {});
      } else if (el.video.webkitEnterFullscreen && !el.video.hidden) {
        el.video.webkitEnterFullscreen();
      }
    });

    el.btnCopyLink.addEventListener("click", async () => {
      const shareUrl = (lanUrls.length > 0 && (location.hostname === "localhost" || location.hostname === "127.0.0.1"))
        ? lanUrls[0]
        : window.location.origin + "/";
      try {
        await navigator.clipboard.writeText(shareUrl);
        showToast(`Ссылка скопирована: ${shareUrl}`);
      } catch (_e) {
        showToast(`Адрес эфира: ${shareUrl}`);
      }
    });

    // Media element listeners
    [el.audio, el.video].forEach((m) => {
      m.addEventListener("play", () => {
        if (state && state.mode !== "system-audio") {
          ensureAudioContext(m);
        }
      });
      m.addEventListener("ended", () => {
        if (state && state.mode === "media" && state.currentTrack) {
          reportEnded(state.currentTrack.id);
          setTimeout(() => fetchState(), 180);
        }
      });
    });

    // Player bar transport controls (visible when user has control rights)
    el.playerPrev.addEventListener("click", () => {
      if (el.playerPrev.disabled) return;
      sendControl("prev");
    });
    el.playerPlay.addEventListener("click", () => {
      userUnlocked = true;
      el.joinOverlay.hidden = true;
      sendControl("play");
    });
    el.playerPause.addEventListener("click", () => sendControl("pause"));
    el.playerNext.addEventListener("click", () => {
      if (el.playerNext.disabled) return;
      sendControl("next");
    });

    // Host controls
    el.ctrlPlayPause.addEventListener("click", () => sendControl("toggle"));
    el.ctrlNext.addEventListener("click", () => {
      if (el.ctrlNext.getAttribute("aria-disabled") === "true") return;
      sendControl("next");
    });
    el.ctrlPrev.addEventListener("click", () => {
      if (el.ctrlPrev.getAttribute("aria-disabled") === "true") return;
      sendControl("prev");
    });
    el.ctrlBack10.addEventListener("click", () => {
      if (el.ctrlBack10.getAttribute("aria-disabled") === "true") return;
      sendControl("seek_by", { delta: -10 });
    });
    el.ctrlBack30.addEventListener("click", () => {
      if (el.ctrlBack30.getAttribute("aria-disabled") === "true") return;
      sendControl("seek_by", { delta: -30 });
    });
    el.ctrlFwd10.addEventListener("click", () => {
      if (el.ctrlFwd10.getAttribute("aria-disabled") === "true") return;
      sendControl("seek_by", { delta: 10 });
    });
    el.ctrlFwd30.addEventListener("click", () => {
      if (el.ctrlFwd30.getAttribute("aria-disabled") === "true") return;
      sendControl("seek_by", { delta: 30 });
    });
    el.ctrlShuffle.addEventListener("click", () => {
      if (el.ctrlShuffle.getAttribute("aria-disabled") === "true") return;
      sendControl("shuffle");
    });
    el.ctrlRepeat.addEventListener("click", () => {
      if (el.ctrlRepeat.getAttribute("aria-disabled") === "true") return;
      sendControl("repeat");
    });
    el.ctrlRestart.addEventListener("click", () => {
      if (el.ctrlRestart.getAttribute("aria-disabled") === "true") return;
      sendControl("restart");
    });
    el.rateSelect.addEventListener("change", () => {
      sendControl("rate", { rate: Number(el.rateSelect.value) });
    });

    el.qualitySelect.addEventListener("change", () => {
      sendControl("quality", { quality: el.qualitySelect.value });
    });

    el.localQuality.addEventListener("change", () => {
      localQuality = el.localQuality.value || "auto";
      try { localStorage.setItem("lanstream_local_quality", localQuality); } catch (_e) {}
      renderUI();
      syncMediaPlayback(true);
      const selectedOpt = el.localQuality.options[el.localQuality.selectedIndex];
      const label = (selectedOpt && selectedOpt.textContent) ? selectedOpt.textContent : localQuality;
      showToast(`Качество на этом устройстве: ${label}`);
    });

    el.ctrlServerMute.addEventListener("click", () => {
      sendControl("mute");
    });

    el.hostVolume.addEventListener("input", () => {
      isDraggingHostVolume = true;
      const val = Number(el.hostVolume.value);
      syncSliderCSS(el.hostVolume);
      el.hostVolumeVal.textContent = `${val}%`;
      el.hostVolume.setAttribute("aria-valuetext", `${val}%`);
      if (!hostVolThrottleTimer) {
        hostVolThrottleTimer = setTimeout(() => {
          hostVolThrottleTimer = null;
          sendControl("volume", { volume: Number(el.hostVolume.value) });
        }, 120);
      }
    });
    el.hostVolume.addEventListener("change", () => {
      isDraggingHostVolume = false;
      clearTimeout(hostVolThrottleTimer);
      hostVolThrottleTimer = null;
      sendControl("volume", { volume: Number(el.hostVolume.value) });
    });

    el.hostSeek.addEventListener("input", () => {
      isScrubbing = true;
      syncSliderCSS(el.hostSeek);
      el.scrubCurrent.textContent = formatTime(Number(el.hostSeek.value));
    });
    el.hostSeek.addEventListener("change", () => {
      const target = Number(el.hostSeek.value);
      isScrubbing = false;
      sendControl("seek", { position: target });
    });

    el.queueSearch.addEventListener("input", () => {
      queueFilter = el.queueSearch.value;
      renderQueue();
    });

    el.btnRevokeAll.addEventListener("click", () => revokeAllViewers());

    if (el.toggleTokenless) {
      el.toggleTokenless.addEventListener("change", async () => {
        const desired = el.toggleTokenless.checked;
        try {
          const res = await fetch("/api/host/tokenless", {
            method: "POST",
            headers: authHeaders(),
            body: JSON.stringify({ enabled: desired }),
          });
          if (!res.ok) {
            el.toggleTokenless.checked = tokenlessGranted;
            showToast("Не удалось изменить режим без токена");
            return;
          }
          const data = await res.json();
          tokenlessGranted = Boolean(data.tokenlessGranted);
          el.toggleTokenless.checked = tokenlessGranted;
          showToast(tokenlessGranted
            ? "Допущенные зрители могут входить в /control без токена"
            : "Для входа в /control снова требуется токен");
        } catch (_e) {
          el.toggleTokenless.checked = tokenlessGranted;
          showToast("Ошибка связи с сервером");
        }
      });
    }

    el.btnViewerName.addEventListener("click", () => {
      el.viewerNameInput.value = viewerName;
      el.viewerNameForm.hidden = false;
      el.viewerNameInput.focus();
    });

    el.btnViewerNameCancel.addEventListener("click", () => {
      el.viewerNameForm.hidden = true;
    });

    el.viewerNameForm.addEventListener("submit", async (e) => {
      e.preventDefault();
      const nextName = el.viewerNameInput.value.trim().slice(0, 32);
      viewerName = nextName;
      try { localStorage.setItem("lanstream_viewer_name", viewerName); } catch (_e) {}
      el.viewerNameForm.hidden = true;
      updateViewerNameButton();
      try {
        await fetch("/api/client/name", {
          method: "POST",
          headers: { "Content-Type": "application/json", "X-Client-Id": clientId },
          body: JSON.stringify({ clientId, name: viewerName }),
        });
        showToast(viewerName ? `Имя сохранено: ${viewerName}` : "Имя очищено");
      } catch (_e) {}
    });

    el.hostAuthForm.addEventListener("submit", async (e) => {
      e.preventDefault();
      el.hostAuthError.hidden = true;
      const token = el.hostTokenInput.value.trim();
      if (!token) return;
      try {
        const res = await fetch("/api/control/auth", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ token }),
        });
        if (!res.ok) {
          const data = await res.json().catch(() => ({}));
          el.hostAuthError.textContent = data.error || "Неверный токен";
          el.hostAuthError.hidden = false;
          return;
        }
        isHost = true;
        canControl = true;
        updateHostVisibility();
        renderUI();
        connectSSE();
        fetchHostViewers();
        showToast("Пульт управления разблокирован");
      } catch (_e) {
        el.hostAuthError.textContent = "Ошибка сети";
        el.hostAuthError.hidden = false;
      }
    });

    // Keyboard shortcuts for Host on /control or granted viewers on /
    document.addEventListener("keydown", (e) => {
      if (!hasActiveControls()) return;
      if (e.target && ["INPUT", "TEXTAREA", "SELECT"].includes(e.target.tagName)) return;
      if (e.metaKey || e.ctrlKey || e.altKey) return;

      switch (e.key) {
        case " ":
        case "k":
        case "K":
          e.preventDefault();
          sendControl("toggle");
          break;
        case "ArrowRight":
          if (!el.hostToolbar.contains(document.activeElement)) {
            e.preventDefault();
            sendControl("seek_by", { delta: 10 });
          }
          break;
        case "ArrowLeft":
          if (!el.hostToolbar.contains(document.activeElement)) {
            e.preventDefault();
            sendControl("seek_by", { delta: -10 });
          }
          break;
        case "n":
        case "N":
          e.preventDefault();
          sendControl("next");
          break;
        case "b":
        case "B":
          e.preventDefault();
          sendControl("prev");
          break;
        case "s":
        case "S":
          e.preventDefault();
          sendControl("shuffle");
          break;
        case "l":
        case "L":
          e.preventDefault();
          sendControl("repeat");
          break;
        case "0":
          e.preventDefault();
          sendControl("restart");
          break;
        case "m":
        case "M":
          e.preventDefault();
          sendControl("mute");
          break;
        case ",":
          e.preventDefault();
          sendControl("volume_by", { delta: -10 });
          break;
        case ".":
          e.preventDefault();
          sendControl("volume_by", { delta: 10 });
          break;
      }
    });
  }

  function updateViewerNameButton() {
    el.btnViewerName.textContent = viewerName ? `Вы: ${viewerName}` : "Представиться";
  }

  function updateHostVisibility() {
    if (el.toggleTokenless) {
      el.toggleTokenless.checked = tokenlessGranted;
    }
    if (isControlRoute) {
      const tokenlessViewer = !isHost && canControl && tokenlessGranted;
      if (tokenlessViewer) {
        wasUnlockedOnControl = true;
      }
      const unlocked = isHost || tokenlessViewer;
      el.roleBadge.textContent = tokenlessViewer ? "Управление без токена" : "Пульт хоста";
      el.roleBadge.hidden = false;
      el.navModeLink.hidden = false;
      el.navModeLink.href = "/?view=1";
      el.navModeLink.textContent = "Эфир";
      if (el.brandLink) el.brandLink.href = "/?view=1";
      el.hostControls.hidden = !unlocked;
      el.hostViewersCard.hidden = !isHost;
      el.hostAuthCard.hidden = unlocked;
      el.btnViewerName.hidden = isHost;
      if (isHost) {
        el.viewerNameForm.hidden = true;
      } else {
        updateViewerNameButton();
      }
      el.hostControlsHint.textContent = tokenlessViewer
        ? "Доступ без токена открыт хостом — изменения синхронизируются у всех"
        : "Изменения синхронизируются у всех зрителей";
      document.title = tokenlessViewer ? "LANStream — Пульт управления" : "LANStream — Пульт хоста";
    } else {
      el.hostAuthCard.hidden = true;
      el.hostViewersCard.hidden = true;
      if (el.brandLink) el.brandLink.href = isExplicitViewMode ? "/?view=1" : "/";
      if (canOpenControlStudio()) {
        el.navModeLink.hidden = false;
        el.navModeLink.href = "/control";
        el.navModeLink.textContent = "Пульт";
      } else {
        el.navModeLink.hidden = true;
      }
      if (isHost) {
        el.roleBadge.hidden = true;
        el.hostControls.hidden = true;
        el.btnViewerName.hidden = true;
      } else {
        el.btnViewerName.hidden = false;
        updateViewerNameButton();
        el.hostControls.hidden = !canControl;
        el.roleBadge.textContent = "Доступ выдан";
        el.roleBadge.hidden = !canControl;
        el.hostControlsHint.textContent = "Хост выдал вам доступ к управлению эфиром";
      }
      document.title = "LANStream — Прямой эфир";
    }
    el.playerTransport.hidden = !hasActiveControls();
    bindMediaSessionHandlers();
  }

  function setupSwitchFallback() {
    if (!el.toggleTokenless) return;
    if (!("switch" in HTMLInputElement.prototype)) {
      el.toggleTokenless.classList.add("switch-fallback");
      el.toggleTokenless.setAttribute("role", "switch");
    }
  }

  async function init() {
    applyLocalVolume();
    syncSliderCSS(el.hostSeek);
    syncSliderCSS(el.hostVolume);
    setupToolbarFallback();
    setupSwitchFallback();
    wireEvents();

    try {
      const notice = sessionStorage.getItem("lanstream_notice");
      if (notice) {
        sessionStorage.removeItem("lanstream_notice");
        showToast(notice);
      }
    } catch (_e) {}

    try {
      const whoParams = new URLSearchParams();
      whoParams.set("clientId", clientId);
      if (queryToken) whoParams.set("token", queryToken);
      const res = await fetch(`/api/whoami?${whoParams.toString()}`, {
        headers: { "X-Client-Id": clientId },
      });
      if (res.ok) {
        const info = await res.json();
        isHost = Boolean(info.isHost);
        canControl = Boolean(info.canControl);
        tokenlessGranted = Boolean(info.tokenlessGranted);
        permissionsInitialized = true;
        hasFFmpeg = Boolean(info.hasFFmpeg);
        mediaHlsEnabled = Boolean(info.mediaHlsEnabled);
        lanUrls = Array.isArray(info.lanUrls) ? info.lanUrls : [];
      }
    } catch (_e) {}

    if (maybeAutoRedirectToControl()) return;

    updateHostVisibility();
    await fetchState();
    if (isHost && isControlRoute) {
      fetchHostViewers();
    }
    connectSSE();

    setInterval(updateClockDisplays, 500);
    setInterval(() => {
      const staleMs = Date.now() - lastServerSignalMs;
      if (!sseConnected || staleMs > 10000) {
        fetchState();
        if (isHost && isControlRoute) fetchHostViewers();
        if (staleMs > 12500) {
          connectSSE();
        }
      }
      if (state && state.playing && state.mode === "media" && userUnlocked) {
        syncMediaPlayback(false);
      }
    }, 2500);

    const recoverConnection = () => {
      fetchState();
      if (isHost && isControlRoute) fetchHostViewers();
      if (!sseConnected || Date.now() - lastServerSignalMs > 8000) {
        connectSSE();
      }
    };
    document.addEventListener("visibilitychange", () => {
      if (!document.hidden) recoverConnection();
    });
    window.addEventListener("focus", recoverConnection);
    window.addEventListener("online", recoverConnection);

    requestAnimationFrame(drawVisualizer);
  }

  init();
})();
