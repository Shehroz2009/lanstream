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

	"lanstream/internal/media"
	"lanstream/internal/player"
	"lanstream/internal/server"
	"lanstream/internal/sysaudio"
	"lanstream/internal/term"
	"lanstream/web"
)

const version = "1.2.0"

func main() {
	var (
		systemAudio       bool
		listDevices       bool
		audioDevice       string
		audioFormat       string
		bitrate           string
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
		requireTokenLocal bool
		noTUI             bool
		showVersion       bool
	)

	flag.BoolVar(&systemAudio, "system-audio", false, "Стримить все звуки системы в реальном времени (требуется FFmpeg)")
	flag.BoolVar(&systemAudio, "s", false, "Сокращение для --system-audio")
	flag.BoolVar(&listDevices, "list-devices", false, "Показать доступные аудио-устройства захвата и выйти")
	flag.StringVar(&audioDevice, "audio-device", "", "Явно указать устройство захвата для --system-audio")
	flag.StringVar(&audioFormat, "audio-format", "", "Явно указать формат захвата FFmpeg (pulse, alsa, avfoundation, dshow)")
	flag.StringVar(&bitrate, "bitrate", "192k", "Битрейт MP3-потока в режиме --system-audio")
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
	flag.BoolVar(&requireTokenLocal, "require-token-local", false, "Требовать токен даже при входе с localhost")
	flag.BoolVar(&noTUI, "no-tui", false, "Отключить интерактивные горячие клавиши в терминале")
	flag.BoolVar(&showVersion, "version", false, "Показать версию и выйти")

	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, `LANStream v%s — кроссплатформенный сервер живой трансляции в локальной сети

Использование:
  lanstream [флаги] <файл | папка | плейлист.m3u/.pls/.json> [...]
  lanstream --system-audio [флаги]

Примеры:
  lanstream ./music
  lanstream movie.mp4
  lanstream playlist.m3u ./extra_tracks --shuffle
  lanstream --system-audio --port 8080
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
	)

	if systemAudio {
		spec, err := sysaudio.DetectDefault(audioDevice, audioFormat)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Ошибка определения системного аудио: %v\n", err)
			os.Exit(1)
		}
		if spec.Format == "" || spec.Input == "" {
			fmt.Fprintln(os.Stderr, "Не удалось определить источник системного звука на этой платформе.")
			if spec.SetupHint != "" {
				fmt.Fprintln(os.Stderr, "Подсказка:", spec.SetupHint)
			}
			os.Exit(1)
		}
		if spec.SetupHint != "" {
			fmt.Println("Подсказка:", spec.SetupHint)
		}

		engine = player.NewEngine(player.Config{
			Mode:              player.ModeSystemAudio,
			StreamTitle:       title,
			SystemAudioDevice: spec.DisplayName,
			AutoPlay:          !startPaused,
			Repeat:            repeatMode,
			Volume:            volume,
			Quality:           qualityPreset,
		})
		defer engine.Close()

		broadcaster, err = sysaudio.NewBroadcaster(spec, bitrate, func(ready bool) {
			engine.SetHLSReady(ready)
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "Ошибка запуска захвата аудио: %v\n", err)
			os.Exit(1)
		}
		broadcaster.SetPaused(startPaused)
		if err := broadcaster.Start(ctx); err != nil {
			broadcaster.Close()
			fmt.Fprintf(os.Stderr, "Ошибка FFmpeg: %v\n", err)
			os.Exit(1)
		}
		defer broadcaster.Close()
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

		engine = player.NewEngine(player.Config{
			Mode:             player.ModeMedia,
			StreamTitle:      title,
			Tracks:           tracks,
			Shuffle:          shuffle,
			Repeat:           repeatMode,
			AutoPlay:         !startPaused,
			TranscodeEnabled: forceTranscode,
			Volume:           volume,
			Quality:          qualityPreset,
		})
		defer engine.Close()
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

	printStartupBanner(engine.Snapshot(), actualPort, token, requireTokenLocal)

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
		fmt.Println("Устройства захвата не найдены (убедитесь, что установлен FFmpeg).")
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

func printStartupBanner(snap player.Snapshot, port int, token string, requireTokenLocal bool) {
	lanURLs := server.FormatLANURLs(port)
	fmt.Println("══════════════════════════════════════════════════════════════")
	fmt.Printf("  LANStream v%s (%s/%s) — Прямой эфир запущен\n", version, runtime.GOOS, runtime.GOARCH)
	fmt.Println("══════════════════════════════════════════════════════════════")
	if snap.Mode == player.ModeSystemAudio {
		fmt.Printf("  Режим:         Системный звук (%s)\n", snap.SystemAudioDevice)
	} else {
		fmt.Printf("  Режим:         Медиа-плейлист (%d треков) | shuffle=%v repeat=%s\n",
			len(snap.Queue), snap.Shuffle, snap.Repeat)
	}
	fmt.Println()
	fmt.Println("  Для зрителей в сети (откройте в любом браузере):")
	fmt.Printf("    • http://localhost:%d\n", port)
	for _, u := range lanURLs {
		fmt.Printf("    • %s\n", u)
	}
	fmt.Println()
	fmt.Println("  Пульт управления хоста (только для вас):")
	if requireTokenLocal {
		fmt.Printf("    • http://localhost:%d/control?token=%s\n", port, token)
	} else {
		fmt.Printf("    • http://localhost:%d/control\n", port)
	}
	if len(lanURLs) > 0 {
		fmt.Printf("    • %s/control?token=%s  (управление с телефона в LAN)\n", lanURLs[0], token)
	}
	fmt.Printf("  Токен хоста:   %s\n", token)
	fmt.Println("══════════════════════════════════════════════════════════════")
}
