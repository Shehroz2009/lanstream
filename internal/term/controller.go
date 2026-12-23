package term

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"lanstream/internal/player"
	"lanstream/internal/sysaudio"
)

// Controller handles interactive server-side playback control from the terminal.
type Controller struct {
	engine      *player.Engine
	broadcaster *sysaudio.Broadcaster
	onQuit      func()
	jumping     bool
	jumpBuf     string
}

// NewController creates a terminal playback controller.
func NewController(engine *player.Engine, broadcaster *sysaudio.Broadcaster, onQuit func()) *Controller {
	return &Controller{
		engine:      engine,
		broadcaster: broadcaster,
		onQuit:      onQuit,
	}
}

// Run starts reading hotkeys or line commands until ctx is canceled or user presses q.
func (c *Controller) Run(ctx context.Context) {
	if !isTerminal(os.Stdin) {
		return
	}

	keyCh, restore, raw := startRawKeyReader(ctx)
	defer restore()

	if raw {
		fmt.Println("Клавиши: [Space/p] пауза  [n] вперёд  [b] назад  [r/f] ±10с  [R/F] ±30с  [v/V] громкость  [m] mute  [k] качество  [s] смешать  [l] повтор  [0] сначала  [t] список  [g] трек#  [u] зрители  [1-9] доступ  [w] без токена  [x] забрать у всех  [q] выход")
		c.runRawLoop(ctx, keyCh)
	} else {
		fmt.Println("Команды (Enter): p, n, b, +10/-10/+30/-30, vol <0-100>, m, k <preset>, s, l, 0, list, go <N>, users, grant <id>, revoke <id|all>, tokenless [on|off], status, q")
		c.runLineLoop(ctx)
	}
}

func (c *Controller) runRawLoop(ctx context.Context, keyCh <-chan []byte) {
	for {
		select {
		case <-ctx.Done():
			return
		case seq, ok := <-keyCh:
			if !ok {
				return
			}
			if c.handleKeySeq(seq) {
				return
			}
		}
	}
}

func (c *Controller) runLineLoop(ctx context.Context) {
	lineCh := make(chan string, 8)
	go func() {
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			lineCh <- strings.TrimSpace(sc.Text())
		}
		close(lineCh)
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case line, ok := <-lineCh:
			if !ok {
				return
			}
			if c.handleLineCommand(line) {
				return
			}
		}
	}
}

func (c *Controller) handleJumpKey(b byte) {
	switch b {
	case 27, 3: // Esc or Ctrl+C
		c.jumping = false
		c.jumpBuf = ""
		fmt.Println("\nОтмена перехода.")
	case '\r', '\n':
		raw := strings.TrimSpace(c.jumpBuf)
		c.jumping = false
		c.jumpBuf = ""
		fmt.Println()
		if raw == "" {
			return
		}
		n, err := strconv.Atoi(raw)
		if err != nil {
			fmt.Printf("Неверный номер трека: %q\n", raw)
			return
		}
		c.jumpToTrack(n)
	case 8, 127: // Backspace
		if len(c.jumpBuf) > 0 {
			c.jumpBuf = c.jumpBuf[:len(c.jumpBuf)-1]
			fmt.Print("\b \b")
		}
	default:
		if b >= '0' && b <= '9' && len(c.jumpBuf) < 6 {
			c.jumpBuf += string(b)
			fmt.Print(string(b))
		}
	}
}

func (c *Controller) handleKeySeq(seq []byte) bool {
	if len(seq) == 0 {
		return false
	}

	if c.jumping {
		for _, b := range seq {
			c.handleJumpKey(b)
			if !c.jumping {
				break
			}
		}
		return false
	}

	// Handle ANSI arrow keys: ESC [ C (right), ESC [ D (left), ESC [ A (up), ESC [ B (down)
	if len(seq) >= 3 && seq[0] == 27 && seq[1] == '[' {
		switch seq[2] {
		case 'C': // Right arrow -> +10s
			c.apply(c.engine.SeekBy(10), "Перемотка +10с")
			return false
		case 'D': // Left arrow -> -10s
			c.apply(c.engine.SeekBy(-10), "Перемотка -10с")
			return false
		case 'A': // Up arrow -> next
			c.apply(c.engine.Next(), "Следующий трек")
			return false
		case 'B': // Down arrow -> prev
			c.apply(c.engine.Prev(), "Предыдущий трек")
			return false
		}
		return false
	}

	b := seq[0]
	if b >= '1' && b <= '9' {
		id := int(b - '0')
		c.toggleViewerByShortID(id)
		return false
	}

	switch b {
	case ' ', 'p', 'P':
		c.apply(c.engine.TogglePlay(), "Пауза / Старт")
	case 'n', 'N':
		c.apply(c.engine.Next(), "Следующий трек")
	case 'b', 'B':
		c.apply(c.engine.Prev(), "Предыдущий трек")
	case 'f', '+', ']':
		c.apply(c.engine.SeekBy(10), "Перемотка +10с")
	case 'F':
		c.apply(c.engine.SeekBy(30), "Перемотка +30с")
	case 'r', '-', '[':
		c.apply(c.engine.SeekBy(-10), "Перемотка -10с")
	case 'R':
		c.apply(c.engine.SeekBy(-30), "Перемотка -30с")
	case 's', 'S':
		c.apply(c.engine.ToggleShuffle(), "Перемешать")
	case 'l', 'L':
		c.apply(c.engine.CycleRepeat(), "Повтор")
	case '0':
		c.apply(c.engine.Restart(), "С начала")
	case ',', 'v':
		c.apply(c.engine.AdjustVolume(-10), "Громкость -10%")
	case '.', 'V':
		c.apply(c.engine.AdjustVolume(10), "Громкость +10%")
	case 'm', 'M':
		c.apply(c.engine.ToggleMute(), "Звук эфира вкл/выкл")
	case 'k', 'K':
		c.apply(c.engine.CycleQuality(), "Качество")
	case 't', 'T':
		c.printPlaylist()
	case 'g', 'G':
		snap := c.engine.Snapshot()
		if snap.Mode != player.ModeMedia || len(snap.Queue) == 0 {
			fmt.Println("\rПереход по номеру доступен только в режиме плейлиста.")
		} else {
			c.jumping = true
			c.jumpBuf = ""
			fmt.Printf("\rПерейти к треку (1–%d, Enter, Esc=отмена): ", len(snap.Queue))
		}
	case 'w', 'W':
		snap := c.engine.ToggleTokenlessGranted()
		c.printTokenlessStatus(snap.TokenlessGranted)
	case 'u', 'U':
		c.printViewers()
	case 'x', 'X':
		n := c.engine.RevokeAllViewers()
		fmt.Printf("\rУправление отозвано у всех зрителей (%d)\n", n)
	case 'h', '?':
		fmt.Println("\n[Space/p] пауза  [n/b] трек  [r/f] ±10с  [R/F] ±30с  [v/V или ,/.] громкость ±10%  [m] mute  [k] качество  [s] смешать  [l] повтор  [0] сначала  [t] список  [g] трек#  [u] зрители  [1-9] доступ  [w] без токена для допущенных  [x] забрать у всех  [q] выход")
	case 'q', 'Q', 3: // q or Ctrl+C
		if c.onQuit != nil {
			c.onQuit()
		}
		return true
	}
	return false
}

func (c *Controller) handleLineCommand(line string) bool {
	if line == "" {
		return false
	}
	parts := strings.Fields(line)
	cmd := strings.ToLower(parts[0])

	switch cmd {
	case "p", "pause", "play", "toggle":
		c.apply(c.engine.TogglePlay(), "Пауза / Старт")
	case "n", "next":
		c.apply(c.engine.Next(), "Следующий трек")
	case "b", "prev", "back":
		c.apply(c.engine.Prev(), "Предыдущий трек")
	case "+10", "f":
		c.apply(c.engine.SeekBy(10), "Перемотка +10с")
	case "-10", "r":
		c.apply(c.engine.SeekBy(-10), "Перемотка -10с")
	case "+30":
		c.apply(c.engine.SeekBy(30), "Перемотка +30с")
	case "-30":
		c.apply(c.engine.SeekBy(-30), "Перемотка -30с")
	case "seek":
		if len(parts) >= 2 {
			if sec, err := strconv.ParseFloat(parts[1], 64); err == nil {
				c.apply(c.engine.Seek(sec), fmt.Sprintf("Перемотка на %.0fс", sec))
			}
		}
	case "vol", "volume":
		if len(parts) >= 2 {
			if v, err := strconv.Atoi(strings.TrimSuffix(parts[1], "%")); err == nil {
				c.apply(c.engine.SetVolume(v), fmt.Sprintf("Громкость %d%%", v))
			}
		} else {
			fmt.Println("Использование: vol <0-100> | vol+ | vol-")
		}
	case "vol+":
		c.apply(c.engine.AdjustVolume(10), "Громкость +10%")
	case "vol-":
		c.apply(c.engine.AdjustVolume(-10), "Громкость -10%")
	case "m", "mute":
		c.apply(c.engine.ToggleMute(), "Звук эфира вкл/выкл")
	case "k", "quality", "qlt":
		if len(parts) >= 2 {
			if q, ok := player.ParseQuality(strings.ToLower(parts[1])); ok {
				c.apply(c.engine.SetQuality(q), fmt.Sprintf("Качество: %s", q))
			} else {
				fmt.Println("Допустимые значения качества: original, 720p, 480p, 360p, audio")
			}
		} else {
			c.apply(c.engine.CycleQuality(), "Качество")
		}
	case "s", "shuffle":
		c.apply(c.engine.ToggleShuffle(), "Перемешать")
	case "l", "repeat":
		c.apply(c.engine.CycleRepeat(), "Повтор")
	case "0", "restart":
		c.apply(c.engine.Restart(), "С начала")
	case "t", "list", "ls", "queue", "tracks":
		c.printPlaylist()
	case "g", "go", "track", "jump":
		if len(parts) >= 2 {
			if n, err := strconv.Atoi(strings.TrimPrefix(parts[1], "#")); err == nil {
				c.jumpToTrack(n)
			} else {
				fmt.Println("Использование: go <номер трека>")
			}
		} else {
			fmt.Println("Использование: go <номер трека>")
		}
	case "w", "tokenless", "notoken", "token":
		var snap player.Snapshot
		if len(parts) >= 2 {
			arg := strings.ToLower(parts[1])
			switch arg {
			case "on", "1", "true", "yes", "вкл":
				snap = c.engine.SetTokenlessGranted(true)
			case "off", "0", "false", "no", "выкл":
				snap = c.engine.SetTokenlessGranted(false)
			default:
				fmt.Println("Использование: tokenless [on|off]")
				return false
			}
		} else {
			snap = c.engine.ToggleTokenlessGranted()
		}
		c.printTokenlessStatus(snap.TokenlessGranted)
	case "u", "users", "viewers":
		c.printViewers()
	case "grant":
		if len(parts) >= 2 {
			if id, err := strconv.Atoi(strings.TrimPrefix(parts[1], "#")); err == nil {
				if info, ok := c.engine.SetViewerControlByShortID(id, true); ok {
					fmt.Printf("Управление ВЫДАНО зрителю #%d (%s · %s)\n", info.ShortID, viewerLabel(info), info.IP)
				} else {
					fmt.Printf("Зритель #%d не найден. Введите users для списка.\n", id)
				}
			}
		} else {
			fmt.Println("Использование: grant <номер зрителя>")
		}
	case "revoke":
		if len(parts) >= 2 && strings.ToLower(parts[1]) == "all" {
			n := c.engine.RevokeAllViewers()
			fmt.Printf("Управление отозвано у всех зрителей (%d)\n", n)
		} else if len(parts) >= 2 {
			if id, err := strconv.Atoi(strings.TrimPrefix(parts[1], "#")); err == nil {
				if info, ok := c.engine.SetViewerControlByShortID(id, false); ok {
					fmt.Printf("Управление ОТОЗВАНО у зрителя #%d (%s · %s)\n", info.ShortID, viewerLabel(info), info.IP)
				} else {
					fmt.Printf("Зритель #%d не найден. Введите users для списка.\n", id)
				}
			}
		} else {
			fmt.Println("Использование: revoke <номер зрителя | all>")
		}
	case "status":
		printStatus(os.Stdout, c.engine.Snapshot(), "Статус")
	case "q", "quit", "exit":
		if c.onQuit != nil {
			c.onQuit()
		}
		return true
	default:
		fmt.Printf("Неизвестная команда %q. Доступно: p, n, b, +10, -10, vol <0-100>, mute, quality <original|720p|480p|360p|audio>, s, l, 0, list, go <N>, users, grant <id>, revoke <id|all>, tokenless [on|off], status, q\n", line)
	}
	return false
}

func (c *Controller) printPlaylist() {
	snap := c.engine.Snapshot()
	if snap.Mode != player.ModeMedia || len(snap.Queue) == 0 {
		fmt.Println("\rПлейлист пуст (или активен режим системного звука).")
		return
	}
	fmt.Printf("\rОчередь воспроизведения (%d треков):\n", len(snap.Queue))
	for i, t := range snap.Queue {
		marker := " "
		if i == snap.Cursor {
			marker = "▶"
		}
		dur := "--:--"
		if t.Duration > 0 {
			dur = formatSec(t.Duration)
		}
		fmt.Printf("  %s %2d. %s [%s]\n", marker, i+1, t.Title, dur)
	}
}

func (c *Controller) jumpToTrack(oneBased int) {
	snap, ok := c.engine.SelectQueueIndex(oneBased - 1)
	if !ok {
		if snap.Mode != player.ModeMedia || len(snap.Queue) == 0 {
			fmt.Println("\rПереход по номеру недоступен.")
		} else {
			fmt.Printf("\rТрек #%d не найден (в очереди 1–%d).\n", oneBased, len(snap.Queue))
		}
		return
	}
	c.apply(snap, fmt.Sprintf("Переход к треку #%d", oneBased))
}

func (c *Controller) printTokenlessStatus(enabled bool) {
	if enabled {
		fmt.Println("\rВход в /control без токена для допущенных: ВКЛ")
	} else {
		fmt.Println("\rВход в /control без токена для допущенных: ВЫКЛ")
	}
}

func (c *Controller) printViewers() {
	tokenlessLabel := "ВЫКЛ"
	if c.engine.TokenlessGranted() {
		tokenlessLabel = "ВКЛ"
	}
	fmt.Printf("\rВход в /control без токена для допущенных: %s (нажмите w для переключения)\n", tokenlessLabel)
	list := c.engine.ListViewers()
	if len(list) == 0 {
		fmt.Println("Сейчас нет подключённых зрителей.")
		return
	}
	fmt.Println("Подключённые зрители:")
	for _, v := range list {
		role := "зритель"
		if v.CanControl {
			role = "УПРАВЛЯЕТ"
		}
		fmt.Printf("  #%d  %-24s  %-15s  [%s]\n", v.ShortID, viewerLabel(v), v.IP, role)
	}
}

func (c *Controller) toggleViewerByShortID(id int) {
	list := c.engine.ListViewers()
	for _, v := range list {
		if v.ShortID == id {
			next := !v.CanControl
			if info, ok := c.engine.SetViewerControlByShortID(id, next); ok {
				action := "ОТОЗВАНО"
				if next {
					action = "ВЫДАНО"
				}
				fmt.Printf("\rУправление %s: #%d (%s · %s)\n", action, info.ShortID, viewerLabel(info), info.IP)
			}
			return
		}
	}
	fmt.Printf("\rЗритель #%d не найден (нажмите u для списка).\n", id)
}

func viewerLabel(v player.ViewerInfo) string {
	if v.Name != "" {
		return v.Name + " (" + v.Device + ")"
	}
	return v.Device
}

func (c *Controller) apply(snap player.Snapshot, action string) {
	if c.broadcaster != nil {
		c.broadcaster.SetPaused(!snap.Playing || snap.Muted)
	}
	printStatus(os.Stdout, snap, action)
}

func printStatus(w io.Writer, snap player.Snapshot, action string) {
	stateStr := "PLAY"
	if !snap.Playing {
		stateStr = "PAUSE"
	}
	volStr := fmt.Sprintf("%d%%", snap.Volume)
	if snap.Muted {
		volStr = "MUTE"
	}
	tokenlessStr := "off"
	if snap.TokenlessGranted {
		tokenlessStr = "ON"
	}
	if snap.Mode == player.ModeSystemAudio {
		fmt.Fprintf(w, "\r[%s] %s | Системный звук (%s) | vol:%s | notoken:%s | Зрителей: %d\n",
			stateStr, action, snap.SystemAudioDevice, volStr, tokenlessStr, snap.Viewers)
		return
	}
	title := "—"
	dur := 0.0
	if snap.CurrentTrack != nil {
		title = snap.CurrentTrack.Title
		dur = snap.CurrentTrack.Duration
	}
	shuf := "off"
	if snap.Shuffle {
		shuf = "ON"
	}
	fmt.Fprintf(w, "\r[%s] %s | #%d/%d %s (%s/%s) | vol:%s q:%s shuffle:%s repeat:%s notoken:%s | зрителей:%d\n",
		stateStr, action, snap.Cursor+1, len(snap.Queue), title,
		formatSec(snap.Position), formatSec(dur), volStr, snap.Quality, shuf, snap.Repeat, tokenlessStr, snap.Viewers)
}

func formatSec(sec float64) string {
	if sec <= 0 {
		return "00:00"
	}
	s := int(sec)
	return fmt.Sprintf("%02d:%02d", s/60, s%60)
}
