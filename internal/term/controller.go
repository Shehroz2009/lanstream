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

	restore, raw := enableRawMode()
	defer restore()

	if raw {
		fmt.Println("Клавиши: [Space/p] пауза  [n] вперёд  [b] назад  [r/f] ±10с  [R/F] ±30с  [s] смешать  [l] повтор  [0] сначала  [u] зрители  [1-9] доступ  [x] забрать у всех  [q] выход")
		c.runRawLoop(ctx)
	} else {
		fmt.Println("Команды (Enter): p, n, b, +10/-10/+30/-30, s, l, 0, users, grant <id>, revoke <id|all>, status, q")
		c.runLineLoop(ctx)
	}
}

func (c *Controller) runRawLoop(ctx context.Context) {
	keyCh := make(chan []byte, 16)
	go func() {
		buf := make([]byte, 8)
		for {
			n, err := os.Stdin.Read(buf)
			if n > 0 {
				cp := make([]byte, n)
				copy(cp, buf[:n])
				keyCh <- cp
			}
			if err != nil {
				close(keyCh)
				return
			}
		}
	}()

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

func (c *Controller) handleKeySeq(seq []byte) bool {
	// Handle ANSI arrow keys: ESC [ C (right), ESC [ D (left)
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
	case 'u', 'U':
		c.printViewers()
	case 'x', 'X':
		n := c.engine.RevokeAllViewers()
		fmt.Printf("\rУправление отозвано у всех зрителей (%d)\n", n)
	case 'h', '?':
		fmt.Println("\n[Space/p] пауза  [n/b] трек  [r/f] ±10с  [R/F] ±30с  [v/V или ,/.] громкость ±10%  [m] mute  [k] качество  [s] смешать  [l] повтор  [0] сначала  [u] зрители  [1-9] доступ  [x] забрать у всех  [q] выход")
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
		fmt.Printf("Неизвестная команда %q. Доступно: p, n, b, +10, -10, vol <0-100>, mute, quality <original|720p|480p|360p|audio>, s, l, 0, users, grant <id>, revoke <id|all>, status, q\n", line)
	}
	return false
}

func (c *Controller) printViewers() {
	list := c.engine.ListViewers()
	if len(list) == 0 {
		fmt.Println("\rСейчас нет подключённых зрителей.")
		return
	}
	fmt.Println("\rПодключённые зрители:")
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
	if snap.Mode == player.ModeSystemAudio {
		fmt.Fprintf(w, "\r[%s] %s | Системный звук (%s) | vol:%s | Зрителей: %d\n",
			stateStr, action, snap.SystemAudioDevice, volStr, snap.Viewers)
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
	fmt.Fprintf(w, "\r[%s] %s | #%d/%d %s (%s/%s) | vol:%s q:%s shuffle:%s repeat:%s | зрителей:%d\n",
		stateStr, action, snap.Cursor+1, len(snap.Queue), title,
		formatSec(snap.Position), formatSec(dur), volStr, snap.Quality, shuf, snap.Repeat, snap.Viewers)
}

func formatSec(sec float64) string {
	if sec <= 0 {
		return "00:00"
	}
	s := int(sec)
	return fmt.Sprintf("%02d:%02d", s/60, s%60)
}
