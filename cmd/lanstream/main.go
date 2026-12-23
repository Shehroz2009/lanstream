package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"lanstream/internal/hls"
	"lanstream/internal/media"
	"lanstream/internal/player"
	"lanstream/internal/server"
	"lanstream/internal/sysaudio"
	"lanstream/internal/term"
	"lanstream/web"
)

const version = "1.3.1"

func main() {
	var (
		systemAudio       bool
		listDevices       bool
		useFFmpeg         bool
		audioBackend      string
		streamFormat      string
		audioDevice       string
		audioFormat       string
		bitrate           string
		enableHLS         bool
		host              string
		port              int
		title             string
		shuffle           bool
		repeat            string
		volume            int
		quality           string
		startPaused       bool
		recursive         bool
		forceTranscode    bool
		chunkSeconds      float64
		token             string
		tokenlessGranted  bool
		requireTokenLocal bool
		noTUI             bool
		showVersion       bool
	)

	flag.BoolVar(&systemAudio, "system-audio", false, "Стримить все звуки системы в реальном времени (штатный захват без FFmpeg по умолчанию)")
	flag.BoolVar(&systemAudio, "s", false, "Сокращение для --system-audio")
	flag.BoolVar(&listDevices, "list-devices", false, "Показать доступные аудио-устройства захвата и выйти")
	flag.BoolVar(&useFFmpeg, "use-ffmpeg", false, "Использовать запасной прямой захват системного звука через FFmpeg")
	flag.StringVar(&audioBackend, "audio-backend", "auto", "Способ захвата системного звука: auto, native, ffmpeg")
	flag.StringVar(&streamFormat, "stream-format", "auto", "Формат живого аудио-потока --system-audio: auto, wav, mp3")
	flag.StringVar(&audioDevice, "audio-device", "", "Явно указать устройство захвата для --system-audio")
	flag.StringVar(&audioFormat, "audio-format", "", "Явно указать формат захвата FFmpeg (pulse, alsa, avfoundation, dshow)")
	flag.StringVar(&bitrate, "bitrate", "192k", "Битрейт MP3-потока при --stream-format mp3 или FFmpeg-захвате")
	flag.BoolVar(&enableHLS, "hls", false, "Включить HLS-трансляцию (/hls/live.m3u8) в режиме локальных файлов (требуется FFmpeg)")
	flag.StringVar(&host, "host", "0.0.0.0", "IP-адрес для прослушивания")
	flag.IntVar(&port, "port", 8080, "HTTP-порт сервера")
	flag.IntVar(&port, "p", 8080, "Сокращение для --port")
	flag.StringVar(&title, "title", "", "Название трансляции")
	flag.BoolVar(&shuffle, "shuffle", false, "Включить перемешивание плейлиста при запуске")
	flag.StringVar(&repeat, "repeat", "all", "Режим повтора: off, all, one")
	flag.IntVar(&volume, "volume", 100, "Начальная громкость эфира (0–100)")
	flag.StringVar(&quality, "quality", "original", "Качество по умолчанию: original, 720p, 480p, 360p, audio (требуется FFmpeg для снижения)")
	flag.BoolVar(&startPaused, "paused", false, "Запустить эфир на паузе")
	flag.BoolVar(&recursive, "recursive", true, "Рекурсивно сканировать вложенные папки")
	flag.BoolVar(&forceTranscode, "transcode", false, "Принудительно перекодировать все файлы через FFmpeg")
	flag.Float64Var(&chunkSeconds, "chunk-seconds", 5.0, "Длина чанка буферизации в секундах (по умолчанию 5с под битрейт файла)")
	flag.StringVar(&token, "token", "", "Токен доступа к пульту управления /control (по умолчанию генерируется случайно)")
	flag.BoolVar(&tokenlessGranted, "tokenless-granted", false, "Сразу пускать допущенных зрителей в /control без ввода токена")
	flag.BoolVar(&requireTokenLocal, "require-token-local", false, "Требовать токен даже при входе с этого компьютера")
	flag.BoolVar(&noTUI, "no-tui", false, "Отключить интерактивные горячие клавиши в терминале")
	flag.BoolVar(&showVersion, "version", false, "Показать версию и выйти")

	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, `LANStream v%s — кроссплатформенный сервер живой трансляции в локальной сети

Использование:
  lanstream [флаги] <файл | папка | плейлист.m3u/.pls/.json> [...]
  lanstream --system-audio [флаги]

Примеры:
  lanstream ./music
  lanstream movie.mp4 --hls
  lanstream playlist.m3u ./extra_tracks --shuffle
  lanstream --system-audio --port 8080
  lanstream --system-audio --use-ffmpeg
  lanstream --list-devices

Флаги:
`, version)
		flag.PrintDefaults()
	}

	flag.Parse()

	if showVersion {
		fmt.Printf("lanstream v%s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)
		return
	}

	if listDevices {
		printAudioDevices()
		return
	}

	inputs := flag.Args()
	if !systemAudio && len(inputs) == 0 {
		fmt.Fprintln(os.Stderr, "Ошибка: укажите --system-audio или передайте файл, папку или плейлист.")
		fmt.Fprintln(os.Stderr, "Подсказка: lanstream --help")
		os.Exit(1)
	}

	backendMode := sysaudio.BackendMode(strings.ToLower(strings.TrimSpace(audioBackend)))
	switch backendMode {
	case sysaudio.BackendAuto, sysaudio.BackendNative, sysaudio.BackendFFmpeg:
	default:
		fmt.Fprintf(os.Stderr, "Ошибка: неверное значение --audio-backend %q (допустимо: auto, native, ffmpeg)\n", audioBackend)
		os.Exit(1)
	}
	if useFFmpeg {
		backendMode = sysaudio.BackendFFmpeg
	}

	outFormat := sysaudio.StreamFormat(strings.ToLower(strings.TrimSpace(streamFormat)))
	switch outFormat {
	case sysaudio.FormatAuto, sysaudio.FormatWAV, sysaudio.FormatMP3:
	default:
		fmt.Fprintf(os.Stderr, "Ошибка: неверное значение --stream-format %q (допустимо: auto, wav, mp3)\n", streamFormat)
		os.Exit(1)
	}

	repeatMode := player.RepeatMode(strings.ToLower(strings.TrimSpace(repeat)))
	switch repeatMode {
	case player.RepeatOff, player.RepeatAll, player.RepeatOne:
	default:
		fmt.Fprintf(os.Stderr, "Ошибка: неверное значение --repeat %q (допустимо: off, all, one)\n", repeat)
		os.Exit(1)
	}

	qualityPreset, ok := player.ParseQuality(strings.ToLower(strings.TrimSpace(quality)))
	if !ok {
		fmt.Fprintf(os.Stderr, "Ошибка: неверное значение --quality %q (допустимо: original, 720p, 480p, 360p, audio)\n", quality)
		os.Exit(1)
	}
	if qualityPreset != player.QualityOriginal && !sysaudio.HasFFmpeg() {
		fmt.Fprintln(os.Stderr, "Предупреждение: ffmpeg не найден — снижение качества будет недоступно, используется original.")
		qualityPreset = player.QualityOriginal
	}

	if token == "" {
		token = server.GenerateToken(12)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	var (
		engine      *player.Engine
		broadcaster *sysaudio.Broadcaster
		mediaHLS    *hls.MediaBroadcaster
	)

	if systemAudio {
		engine = player.NewEngine(player.Config{
			Mode:             player.ModeSystemAudio,
			StreamTitle:      title,
			AutoPlay:         !startPaused,
			Repeat:           repeatMode,
			Volume:           volume,
			Quality:          qualityPreset,
			TokenlessGranted: tokenlessGranted,
		})
		defer engine.Close()

		broadcaster = sysaudio.NewBroadcaster(sysaudio.Options{
			Backend:      backendMode,
			StreamFormat: outFormat,
			Device:       audioDevice,
			FFmpegFormat: audioFormat,
			Bitrate:      bitrate,
			OnHLSReady: func(ready bool) {
				engine.SetHLSReady(ready)
			},
		})
		broadcaster.SetPaused(startPaused)
		if err := broadcaster.Start(ctx); err != nil {
			broadcaster.Close()
			fmt.Fprintf(os.Stderr, "Ошибка запуска захвата системного звука: %v\n", err)
			os.Exit(1)
		}
		defer broadcaster.Close()

		engine.SetSystemAudioInfo(broadcaster.DisplayName(), string(broadcaster.StreamFormat()), broadcaster.StreamPath())
		if hint := broadcaster.SetupHint(); hint != "" {
			fmt.Println("Подсказка:", hint)
		}
	} else {
		tracks, err := media.LoadInputs(inputs, media.ScanOptions{
			Recursive:  recursive,
			UseFFprobe: media.HasFFprobe(),
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "Ошибка загрузки медиа: %v\n", err)
			os.Exit(1)
		}
		if len(tracks) == 0 {
			fmt.Fprintln(os.Stderr, "Ошибка: не найдено ни одного поддерживаемого аудио/видео файла.")
			os.Exit(1)
		}

		activeMediaHLS := enableHLS && sysaudio.HasFFmpeg()
		if enableHLS && !sysaudio.HasFFmpeg() {
			fmt.Fprintln(os.Stderr, "Предупреждение: ffmpeg не найден — флаг --hls отключён, используется прямая трансляция.")
		}

		engine = player.NewEngine(player.Config{
			Mode:             player.ModeMedia,
			StreamTitle:      title,
			Tracks:           tracks,
			Shuffle:          shuffle,
			Repeat:           repeatMode,
			AutoPlay:         !startPaused,
			TranscodeEnabled: forceTranscode,
			MediaHLSEnabled:  activeMediaHLS,
			TokenlessGranted: tokenlessGranted,
			Volume:           volume,
			Quality:          qualityPreset,
		})
		defer engine.Close()

		if activeMediaHLS {
			var err error
			mediaHLS, err = hls.NewMediaBroadcaster(engine)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Предупреждение: не удалось запустить HLS-поток: %v\n", err)
			} else {
				mediaHLS.Start(ctx)
				defer mediaHLS.Close()
			}
		}
	}

	listenAddr := fmt.Sprintf("%s:%d", host, port)
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Не удалось открыть порт %s: %v\n", listenAddr, err)
		os.Exit(1)
	}
	actualPort := ln.Addr().(*net.TCPAddr).Port

	srv := server.New(server.Config{
		Engine:                engine,
		Broadcaster:           broadcaster,
		MediaHLS:              mediaHLS,
		StaticFS:              web.StaticFS(),
		HostToken:             token,
		AllowLocalhostControl: !requireTokenLocal,
		ForceTranscode:        forceTranscode,
		ChunkSeconds:          chunkSeconds,
		Port:                  actualPort,
	})

	httpServer := &http.Server{
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
	}

	printStartupBanner(engine.Snapshot(), broadcaster, actualPort, token, requireTokenLocal)

	serverErrCh := make(chan error, 1)
	go func() {
		if err := httpServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErrCh <- err
		}
		close(serverErrCh)
	}()

	if !noTUI {
		tui := term.NewController(engine, broadcaster, cancel)
		go tui.Run(ctx)
	}

	select {
	case <-ctx.Done():
		fmt.Println("\nОстановка сервера...")
	case err := <-serverErrCh:
		if err != nil {
			fmt.Fprintf(os.Stderr, "Ошибка HTTP-сервера: %v\n", err)
		}
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer shutdownCancel()
	_ = httpServer.Shutdown(shutdownCtx)
}

func printAudioDevices() {
	fmt.Printf("ОС: %s/%s | FFmpeg найден: %v\n\n", runtime.GOOS, runtime.GOARCH, sysaudio.HasFFmpeg())
	devices, err := sysaudio.ListDevices()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Ошибка получения списка устройств: %v\n", err)
		os.Exit(1)
	}
	if len(devices) == 0 {
		fmt.Println("Устройства захвата не найдены.")
		return
	}
	fmt.Println("Доступные аудио-устройства:")
	for _, d := range devices {
		tags := ""
		if d.Recommended {
			tags = " [РЕКОМЕНДУЕТСЯ / LOOPBACK]"
		} else if d.IsLoopback {
			tags = " [LOOPBACK]"
		}
		fmt.Printf("  - ID: %-36s  Имя: %s%s\n", d.ID, d.Name, tags)
	}
}

func printStartupBanner(snap player.Snapshot, b *sysaudio.Broadcaster, port int, token string, requireTokenLocal bool) {
	lanURLs := server.FormatLANURLs(port)
	fmt.Println("══════════════════════════════════════════════════════════════")
	fmt.Printf("  LANStream v%s (%s/%s) — Прямой эфир запущен\n", version, runtime.GOOS, runtime.GOARCH)
	fmt.Println("══════════════════════════════════════════════════════════════")
	if snap.Mode == player.ModeSystemAudio {
		backend := ""
		streamPath := "/stream/live.mp3"
		hasHLS := false
		if b != nil {
			backend = b.BackendName()
			streamPath = b.StreamPath()
			hasHLS = b.HLSDir() != ""
		}
		fmt.Printf("  Режим:         Системный звук [%s] (%s)\n", backend, snap.SystemAudioDevice)
		fmt.Printf("  Прямой поток:  %s  (также /audio)\n", streamPath)
		if hasHLS {
			fmt.Printf("  HLS-поток:     /stream/hls/live.m3u8  (также /hls/live.m3u8)\n")
		}
	} else {
		fmt.Printf("  Режим:         Медиа-плейлист (%d треков) | shuffle=%v repeat=%s\n",
			len(snap.Queue), snap.Shuffle, snap.Repeat)
		if snap.MediaHLSEnabled {
			fmt.Printf("  HLS-поток:     http://localhost:%d/hls/live.m3u8  (VLC / mpv / Safari)\n", port)
		}
	}
	fmt.Println()
	fmt.Println("  Для зрителей в сети (откройте в любом браузере):")
	fmt.Printf("    • http://localhost:%d  (с этого устройства автопереход в /control)\n", port)
	for _, u := range lanURLs {
		fmt.Printf("    • %s\n", u)
	}
	fmt.Println()
	fmt.Println("  Пульт управления хоста:")
	if requireTokenLocal {
		fmt.Printf("    • http://localhost:%d/control?token=%s\n", port, token)
	} else {
		fmt.Printf("    • http://localhost:%d/control\n", port)
	}
	if len(lanURLs) > 0 {
		fmt.Printf("    • %s/control?token=%s  (управление с телефона в LAN)\n", lanURLs[0], token)
	}
	tokenlessLabel := "ВЫКЛ"
	if snap.TokenlessGranted {
		tokenlessLabel = "ВКЛ"
	}
	fmt.Printf("  Токен хоста:   %s | Без токена для допущенных: %s\n", token, tokenlessLabel)
	fmt.Println("══════════════════════════════════════════════════════════════")
}
