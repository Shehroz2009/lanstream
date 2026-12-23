# LANStream

**English** | [Русский](README.ru.md)

Cross-platform local network live streaming server for audio, video, and real-time system audio (Windows, macOS, Linux, Android, iOS).

Anyone on your LAN opens the link in a browser (desktop, Android, iPhone/iPad) and joins a **synchronized live broadcast**, just like a YouTube livestream: seeing what is currently playing, the upcoming queue, and the live viewer count. Playback is controlled from the server side — directly in the **terminal** (instant single-keypress hotkeys on Windows, macOS, Linux, and Termux) or through the **`/control` web studio**.

## Features (v1.3.1)

- **Two broadcast modes:**
  - **Local Media Broadcast:** pass a file, directory (recursive), or playlist (`.m3u`, `.m3u8` with `#EXTINF` titles and nested directories, `.pls`, `.json`, `.txt`). Supports audio (`.mp3`, `.flac`, `.wav`, `.ogg`, `.opus`, `.m4a`, `.aac`, `.wma`, `.aiff`, `.weba`) and video (`.mp4`, `.m4v`, `.webm`, `.mov`, `.mkv`, `.avi`, `.ts`, `.flv`, `.wmv`, `.3gp`, `.mpg`, `.mpeg`, `.mts`, `.m2ts`).
  - **Optional HLS Mode (`--hls`) for local media:** live `/hls/live.m3u8` stream via FFmpeg — ideal for VLC, mpv, Safari, and Apple TV.
  - **System Audio (`--system-audio`) with zero-FFmpeg native capture by default:**
    - Streams live WAV directly on `/stream/live.wav` (and `/audio` alias) with no FFmpeg required.
    - Supports direct PCM/WAV FIFO pipe input (`--audio-device pipe:/tmp/audio.pcm`, stereo `s16le` 48 kHz; leading WAV headers are stripped automatically).
    - With `--stream-format mp3` (or `--use-ffmpeg` / automatic fallback), encodes `/stream/live.mp3` + HLS `/stream/hls/live.m3u8`.
- **Dynamic anti-cache streaming & quality control:**
  - Bitrate-aware HTTP 206 Range chunks sized to `--chunk-seconds` (default `5.0s`) with `Cache-Control: no-store`.
  - Server-side master volume (`0–100%` + mute) and live quality downgrading (`original`, `720p`, `480p`, `360p`, `audio`) globally or per viewer device.
  - Built-in CORS headers (`*`) and `OPTIONS` preflight support for external players and widgets.
- **Viewer permissions, tokenless mode & automatic `/control` redirects:**
  - The host can grant or revoke playback control for individual connected viewers in real time.
  - One-click **Tokenless for granted devices** toggle (in `/control`, or hotkey `w` / `tokenless` in the terminal) lets granted devices open `/control` without entering a token.
  - Connected viewers who are granted access while tokenless mode is enabled are **automatically** redirected to `/control`.
  - Revoking a viewer's permission (or re-enabling the token requirement) **automatically** redirects them back to `/` with a notification (while the host stays authenticated).
  - The **Live** ("Эфир") button links to `/?view=1` so authorized users can watch without redirect loops.
- **Zero external Go dependencies:** compiles into a single self-contained binary with an embedded web UI (`CGO_ENABLED=0`).

## Quick Start

### Run from source (requires Go 1.24+)

```bash
# Stream a folder of music or videos
go run ./cmd/lanstream ./music

# Stream a movie with live HLS (/hls/live.m3u8)
go run ./cmd/lanstream movie.mp4 --hls

# Stream a playlist with shuffle and repeat
go run ./cmd/lanstream playlist.m3u --shuffle --repeat all

# Stream all system audio (native zero-FFmpeg capture by default)
go run ./cmd/lanstream --system-audio

# Fallback direct FFmpeg system audio capture
go run ./cmd/lanstream --system-audio --use-ffmpeg

# List available audio capture devices
go run ./cmd/lanstream --list-devices
```

### Key Flags

| Flag | Default | Description |
|---|---|---|
| `--system-audio`, `-s` | `false` | Capture and broadcast live system audio |
| `--audio-backend` | `auto` | `auto` (native + FFmpeg fallback), `native`, or `ffmpeg` |
| `--use-ffmpeg` | `false` | Explicitly use legacy direct FFmpeg capture |
| `--stream-format` | `auto` | Live system audio format: `auto`, `wav`, `mp3` |
| `--audio-device` | — | Device from `--list-devices` or a FIFO pipe (`pipe:<path>`) |
| `--audio-format` | — | Explicit FFmpeg input format (`pulse`, `alsa`, `avfoundation`, `dshow`) |
| `--hls` | `false` | Enable live HLS (`/hls/live.m3u8`) for local media (requires FFmpeg) |
| `--tokenless-granted` | `false` | Allow granted viewers into `/control` without a token on startup |
| `--require-token-local` | `false` | Require the host token even from the server machine itself |
| `--chunk-seconds` | `5.0` | HTTP Range chunk duration in seconds |
| `--volume` / `--quality` | `100` / `original` | Initial broadcast master volume and quality preset |

### Build Binaries for All Platforms

```bash
chmod +x build.sh
./build.sh
```

Prebuilt binaries are generated in `dist/` (and published on [GitHub Releases](https://github.com/Shehroz2009/lanstream/releases)):
- `lanstream-windows-amd64.exe`, `lanstream-windows-arm64.exe`
- `lanstream-macos-apple-silicon`, `lanstream-macos-intel`
- `lanstream-linux-amd64`, `lanstream-linux-arm64`
- `lanstream-android-arm64` (native `GOOS=android` for Termux)
- `lanstream-ios-ish-linux-386` (for iOS / iSH)

## System Audio (`--system-audio`) by OS

| OS | Default Native Capture (No FFmpeg) | Privileges | Notes & Fallback |
|---|---|---|---|
| **Windows** | Pure-Go COM **WASAPI Loopback** (no Stereo Mix, no VB-Cable) | Standard user | Fallback: FFmpeg `dshow` |
| **Linux** | **`parec`** (PulseAudio/PipeWire `.monitor`) → **`pw-record`** → **`arecord`** | No root | Fallback: FFmpeg `pulse` / `alsa` |
| **macOS 14.2+** | Native **Core Audio Process Tap** (via built-in `swift`, no BlackHole) | System Audio Recording permission | Fallback: FFmpeg `avfoundation` (BlackHole) |
| **Android (Termux)** | **`parec`** (`pkg install pulseaudio && pulseaudio --start`) → root **`tinycap` / `alsa_arecord` / `arecord`** | No root (`parec`) or root | Without root, Android restricts capturing other apps' output (typically mic/Termux audio only). For system output, use root or `--audio-device pipe:<fifo>` |
| **iOS (stock)** | Blocked by iOS sandbox (local files, folders, and playlists work fully) | — | — |
| **iOS (jailbroken / root)** | **`parec` / `rec`** (Procursus) via root/`sudo`/`su`, or **`pipe:<fifo>`** | root | Fallback: FFmpeg `avfoundation :0`. To capture other apps' output, pipe PCM from a `mediaserverd` tweak into a FIFO (`--audio-device pipe:/tmp/lanstream.pcm`) |

## Server-Side Control

### Instant Terminal Hotkeys (Windows, macOS, Linux, Termux)

| Key / Command | Action |
|---|---|
| `Space` / `p` | Play / Pause |
| `n` / `↑` | Next track |
| `b` / `↓` | Previous track |
| `f` / `→` / `+` | Seek forward +10s (`F` for +30s) |
| `r` / `←` / `-` | Seek backward −10s (`R` for −30s) |
| `v` / `,` and `V` / `.` | Master volume −10% / +10% |
| `m` | Mute / unmute broadcast |
| `k` | Cycle quality (`original` → `720p` → `480p` → `360p` → `audio`) |
| `s` | Toggle shuffle |
| `l` | Cycle repeat: `off` → `all` → `one` |
| `0` | Restart current track from 00:00 |
| `t` (`list`) | Print the full numbered playlist with durations |
| `g` (`go <N>`) | Jump to track `#N` (in instant mode, accepts digits only so typing `go 25` is safe) |
| `/` (`find <query>`) | Search the playlist (full UTF-8 support including Cyrillic on Windows; jumps immediately on a single match) |
| `:` | Command prompt inside instant mode (`:go 25`, `:vol 60`, `:seek 120`, `:find rock`) |
| `u` (`users`) | List connected viewers |
| `1`–`9` (`grant <id>` / `revoke <id>`) | Grant or revoke playback control for a viewer |
| `w` (`tokenless [on\|off]`) | Toggle tokenless `/control` access for granted viewers |
| `x` (`revoke all`) | Revoke control from all viewers |
| `q` | Stop the server |

### Web Control Studio (`/control`)

- Opening `http://localhost:8080` or `http://<LAN-IP>:8080` from the server machine automatically redirects to `/control`.
- Under **Viewers & Permissions**, toggle **Tokenless for granted devices** so granted viewers are automatically redirected into `/control` without entering a token — and automatically returned to `/` if access is revoked or the toggle is turned off.
- Viewer management remains strictly host-only.
- Clicking the **Live** link opens `/?view=1` to watch as a viewer without redirecting back.

## Support

If you find LANStream useful, you can support its development:

<a href="https://www.buymeacoffee.com/shehroz2009"><img src="https://img.buymeacoffee.com/button-api/?text=Buy me a coffee&emoji=&slug=shehroz2009&button_colour=FFDD00&font_colour=000000&font_family=Cookie&outline_colour=000000&coffee_colour=ffffff" /></a>
