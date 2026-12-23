package player

import (
	"math"
	"math/rand"
	"sync"
	"time"

	"lanstream/internal/media"
)

// Mode represents whether the server is broadcasting media files or live system audio.
type Mode string

const (
	ModeMedia       Mode = "media"
	ModeSystemAudio Mode = "system-audio"
)

// RepeatMode configures playlist repetition behavior.
type RepeatMode string

const (
	RepeatOff RepeatMode = "off"
	RepeatAll RepeatMode = "all"
	RepeatOne RepeatMode = "one"
)

// Quality configures default broadcast quality / transcoding preset.
type Quality string

const (
	QualityOriginal Quality = "original"
	Quality720p     Quality = "720p"
	Quality480p     Quality = "480p"
	Quality360p     Quality = "360p"
	QualityAudio    Quality = "audio"
)

// ParseQuality validates and normalizes a quality preset name.
func ParseQuality(s string) (Quality, bool) {
	switch Quality(s) {
	case QualityOriginal, Quality720p, Quality480p, Quality360p, QualityAudio:
		return Quality(s), true
	default:
		return QualityOriginal, false
	}
}

// Snapshot is the authoritative broadcast state sent to viewers and host controls.
type Snapshot struct {
	Version           uint64        `json:"version"`
	Mode              Mode          `json:"mode"`
	StreamTitle       string        `json:"streamTitle"`
	SystemAudioDevice string        `json:"systemAudioDevice,omitempty"`
	SystemAudioFormat string        `json:"systemAudioFormat,omitempty"`
	SystemAudioURL    string        `json:"systemAudioUrl,omitempty"`
	Playing           bool          `json:"playing"`
	Muted             bool          `json:"muted"`
	Volume            int           `json:"volume"` // 0..100 server master volume
	Quality           Quality       `json:"quality"`
	Position          float64       `json:"position"`
	Rate              float64       `json:"rate"`
	Shuffle           bool          `json:"shuffle"`
	Repeat            RepeatMode    `json:"repeat"`
	Cursor            int           `json:"cursor"` // index into Queue
	CurrentTrack      *media.Track  `json:"currentTrack,omitempty"`
	Queue             []media.Track `json:"queue"`
	Viewers           int           `json:"viewers"`
	ServerTimeMs      int64         `json:"serverTimeMs"`
	StartedAtMs       int64         `json:"startedAtMs"`
	TranscodeEnabled  bool          `json:"transcodeEnabled"`
	HLSReady          bool          `json:"hlsReady"`
	MediaHLSEnabled   bool          `json:"mediaHlsEnabled,omitempty"`
	TokenlessGranted  bool          `json:"tokenlessGranted"`
}

// Engine manages synchronized broadcast state across all connected clients.
type Engine struct {
	mu                sync.RWMutex
	mode              Mode
	streamTitle       string
	systemAudioDevice string
	systemAudioFormat string
	systemAudioURL    string
	tracks            []media.Track
	order             []int // indices into tracks
	cursor            int   // index into order
	playing           bool
	muted             bool
	volume            int
	quality           Quality
	position          float64 // seconds at updatedAt
	updatedAt         time.Time
	startedAt         time.Time
	rate              float64
	shuffle           bool
	repeat            RepeatMode
	viewers           int
	viewerMap         map[string]*viewerRecord
	grantedClients    map[string]bool
	tokenlessGranted  bool
	nextViewerID      int
	viewerVersion     uint64
	version           uint64
	transcodeEnabled  bool
	hlsReady          bool
	mediaHLSEnabled   bool
	rng               *rand.Rand
	subs              map[chan Snapshot]struct{}
	stopCh            chan struct{}
	stopOnce          sync.Once
}

// Config configures a new Engine instance.
type Config struct {
	Mode              Mode
	StreamTitle       string
	SystemAudioDevice string
	SystemAudioFormat string
	SystemAudioURL    string
	Tracks            []media.Track
	Shuffle           bool
	Repeat            RepeatMode
	AutoPlay          bool
	TranscodeEnabled  bool
	MediaHLSEnabled   bool
	TokenlessGranted  bool
	Volume            int
	Quality           Quality
}

// NewEngine creates and starts a broadcast playback engine.
func NewEngine(cfg Config) *Engine {
	now := time.Now()
	if cfg.Repeat == "" {
		cfg.Repeat = RepeatAll
	}
	if cfg.StreamTitle == "" {
		if cfg.Mode == ModeSystemAudio {
			cfg.StreamTitle = "System Audio Live"
		} else {
			cfg.StreamTitle = "LAN Live Stream"
		}
	}
	vol := cfg.Volume
	if vol <= 0 || vol > 100 {
		vol = 100
	}
	qual, ok := ParseQuality(string(cfg.Quality))
	if !ok {
		qual = QualityOriginal
	}

	tracksCopy := make([]media.Track, len(cfg.Tracks))
	copy(tracksCopy, cfg.Tracks)

	order := make([]int, len(tracksCopy))
	for i := range tracksCopy {
		order[i] = i
	}

	e := &Engine{
		mode:              cfg.Mode,
		streamTitle:       cfg.StreamTitle,
		systemAudioDevice: cfg.SystemAudioDevice,
		systemAudioFormat: cfg.SystemAudioFormat,
		systemAudioURL:    cfg.SystemAudioURL,
		tracks:            tracksCopy,
		order:             order,
		cursor:            0,
		playing:           cfg.AutoPlay && (cfg.Mode == ModeSystemAudio || len(tracksCopy) > 0),
		volume:            vol,
		quality:           qual,
		position:          0,
		updatedAt:         now,
		startedAt:         now,
		rate:              1.0,
		shuffle:           false,
		repeat:            cfg.Repeat,
		viewerMap:         make(map[string]*viewerRecord),
		grantedClients:    make(map[string]bool),
		tokenlessGranted:  cfg.TokenlessGranted,
		transcodeEnabled:  cfg.TranscodeEnabled,
		mediaHLSEnabled:   cfg.MediaHLSEnabled,
		rng:               rand.New(rand.NewSource(now.UnixNano())),
		subs:              make(map[chan Snapshot]struct{}),
		stopCh:            make(chan struct{}),
	}

	if cfg.Shuffle && len(e.order) > 1 {
		e.shuffle = true
		e.rng.Shuffle(len(e.order), func(i, j int) {
			e.order[i], e.order[j] = e.order[j], e.order[i]
		})
	}

	go e.runClock()
	return e
}

// Close stops background tickers cleanly.
func (e *Engine) Close() {
	e.stopOnce.Do(func() {
		close(e.stopCh)
	})
}

func (e *Engine) runClock() {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-e.stopCh:
			return
		case <-ticker.C:
			e.checkAutoAdvance()
		}
	}
}

func (e *Engine) checkAutoAdvance() {
	e.mu.Lock()
	if e.mode != ModeMedia || !e.playing || len(e.order) == 0 {
		e.mu.Unlock()
		return
	}
	cur := e.currentTrackLocked()
	if cur == nil || cur.Duration <= 0 {
		e.mu.Unlock()
		return
	}
	pos := e.currentPositionLocked(time.Now())
	if pos < cur.Duration {
		e.mu.Unlock()
		return
	}
	e.advanceOnEndLocked()
	snap := e.snapshotLocked(time.Now())
	e.mu.Unlock()
	e.broadcast(snap)
}

func (e *Engine) advanceOnEndLocked() {
	now := time.Now()
	if e.repeat == RepeatOne {
		e.position = 0
		e.updatedAt = now
		e.version++
		return
	}
	if e.cursor+1 < len(e.order) {
		e.cursor++
		e.position = 0
		e.updatedAt = now
		e.version++
		return
	}
	if e.repeat == RepeatAll && len(e.order) > 0 {
		e.cursor = 0
		if e.shuffle && len(e.order) > 1 {
			e.rng.Shuffle(len(e.order), func(i, j int) {
				e.order[i], e.order[j] = e.order[j], e.order[i]
			})
		}
		e.position = 0
		e.updatedAt = now
		e.version++
		return
	}
	// RepeatOff and reached end of playlist: stop at end of last track
	if cur := e.currentTrackLocked(); cur != nil && cur.Duration > 0 {
		e.position = cur.Duration
	}
	e.playing = false
	e.updatedAt = now
	e.version++
}

func (e *Engine) currentTrackLocked() *media.Track {
	if e.mode != ModeMedia || len(e.order) == 0 || e.cursor < 0 || e.cursor >= len(e.order) {
		return nil
	}
	t := e.tracks[e.order[e.cursor]]
	return &t
}

func (e *Engine) currentPositionLocked(now time.Time) float64 {
	pos := e.position
	if e.playing && e.mode == ModeMedia {
		elapsed := now.Sub(e.updatedAt).Seconds() * e.rate
		if elapsed > 0 {
			pos += elapsed
		}
	}
	if cur := e.currentTrackLocked(); cur != nil && cur.Duration > 0 && pos > cur.Duration {
		pos = cur.Duration
	}
	if pos < 0 {
		pos = 0
	}
	return pos
}

func (e *Engine) snapshotLocked(now time.Time) Snapshot {
	queue := make([]media.Track, len(e.order))
	for i, idx := range e.order {
		queue[i] = e.tracks[idx]
	}
	return Snapshot{
		Version:           e.version,
		Mode:              e.mode,
		StreamTitle:       e.streamTitle,
		SystemAudioDevice: e.systemAudioDevice,
		SystemAudioFormat: e.systemAudioFormat,
		SystemAudioURL:    e.systemAudioURL,
		Playing:           e.playing,
		Muted:             e.muted,
		Volume:            e.volume,
		Quality:           e.quality,
		Position:          math.Round(e.currentPositionLocked(now)*100) / 100,
		Rate:              e.rate,
		Shuffle:           e.shuffle,
		Repeat:            e.repeat,
		Cursor:            e.cursor,
		CurrentTrack:      e.currentTrackLocked(),
		Queue:             queue,
		Viewers:           e.viewers,
		ServerTimeMs:      now.UnixMilli(),
		StartedAtMs:       e.startedAt.UnixMilli(),
		TranscodeEnabled:  e.transcodeEnabled,
		HLSReady:          e.hlsReady,
		MediaHLSEnabled:   e.mediaHLSEnabled,
		TokenlessGranted:  e.tokenlessGranted,
	}
}

// Snapshot returns the current live state.
func (e *Engine) Snapshot() Snapshot {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.snapshotLocked(time.Now())
}

// TrackByID returns a copy of a track by its stable ID.
func (e *Engine) TrackByID(id int) (media.Track, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, t := range e.tracks {
		if t.ID == id {
			return t, true
		}
	}
	return media.Track{}, false
}

// SetSystemAudioInfo updates the active system audio device name, format, and live URL.
func (e *Engine) SetSystemAudioInfo(device, format, streamURL string) {
	e.mu.Lock()
	e.systemAudioDevice = device
	e.systemAudioFormat = format
	e.systemAudioURL = streamURL
	e.version++
	snap := e.snapshotLocked(time.Now())
	e.mu.Unlock()
	e.broadcast(snap)
}

// SetHLSReady updates whether live HLS segments are ready.
func (e *Engine) SetHLSReady(ready bool) {
	e.mu.Lock()
	if e.hlsReady == ready {
		e.mu.Unlock()
		return
	}
	e.hlsReady = ready
	e.version++
	snap := e.snapshotLocked(time.Now())
	e.mu.Unlock()
	e.broadcast(snap)
}

// Play starts or resumes playback.
func (e *Engine) Play() Snapshot {
	e.mu.Lock()
	now := time.Now()
	if e.mode == ModeMedia && len(e.order) > 0 {
		// If stopped at the very end, restart from beginning
		if cur := e.currentTrackLocked(); !e.playing && cur != nil && cur.Duration > 0 && e.position >= cur.Duration-0.1 {
			e.position = 0
		}
	}
	e.playing = true
	e.updatedAt = now
	e.version++
	snap := e.snapshotLocked(now)
	e.mu.Unlock()
	e.broadcast(snap)
	return snap
}

// Pause freezes playback at the exact current timestamp.
func (e *Engine) Pause() Snapshot {
	e.mu.Lock()
	now := time.Now()
	e.position = e.currentPositionLocked(now)
	e.playing = false
	e.updatedAt = now
	e.version++
	snap := e.snapshotLocked(now)
	e.mu.Unlock()
	e.broadcast(snap)
	return snap
}

// TogglePlay switches between playing and paused.
func (e *Engine) TogglePlay() Snapshot {
	e.mu.RLock()
	playing := e.playing
	e.mu.RUnlock()
	if playing {
		return e.Pause()
	}
	return e.Play()
}

// Next advances to the next track in the active queue.
func (e *Engine) Next() Snapshot {
	e.mu.Lock()
	now := time.Now()
	if e.mode == ModeMedia && len(e.order) > 0 {
		if e.cursor+1 < len(e.order) {
			e.cursor++
		} else {
			e.cursor = 0
		}
		e.position = 0
		e.updatedAt = now
		e.version++
	}
	snap := e.snapshotLocked(now)
	e.mu.Unlock()
	e.broadcast(snap)
	return snap
}

// Prev moves to the previous track in the active queue.
func (e *Engine) Prev() Snapshot {
	e.mu.Lock()
	now := time.Now()
	if e.mode == ModeMedia && len(e.order) > 0 {
		if e.cursor > 0 {
			e.cursor--
		} else {
			e.cursor = len(e.order) - 1
		}
		e.position = 0
		e.updatedAt = now
		e.version++
	}
	snap := e.snapshotLocked(now)
	e.mu.Unlock()
	e.broadcast(snap)
	return snap
}

// Restart jumps to 0:00 of the current track.
func (e *Engine) Restart() Snapshot {
	return e.Seek(0)
}

// Seek sets the exact playback position in seconds.
func (e *Engine) Seek(pos float64) Snapshot {
	e.mu.Lock()
	now := time.Now()
	if e.mode == ModeMedia && len(e.order) > 0 {
		if pos < 0 {
			pos = 0
		}
		if cur := e.currentTrackLocked(); cur != nil && cur.Duration > 0 && pos > cur.Duration {
			pos = cur.Duration
		}
		e.position = pos
		e.updatedAt = now
		e.version++
	}
	snap := e.snapshotLocked(now)
	e.mu.Unlock()
	e.broadcast(snap)
	return snap
}

// SeekBy shifts the current playback position by delta seconds (+10, -10, +30, -30, etc.).
func (e *Engine) SeekBy(delta float64) Snapshot {
	e.mu.Lock()
	now := time.Now()
	if e.mode == ModeMedia && len(e.order) > 0 {
		pos := e.currentPositionLocked(now) + delta
		if pos < 0 {
			pos = 0
		}
		if cur := e.currentTrackLocked(); cur != nil && cur.Duration > 0 && pos > cur.Duration {
			pos = math.Max(0, cur.Duration-0.5)
		}
		e.position = pos
		e.updatedAt = now
		e.version++
	}
	snap := e.snapshotLocked(now)
	e.mu.Unlock()
	e.broadcast(snap)
	return snap
}

// SelectTrack jumps directly to a track by its stable Track.ID.
func (e *Engine) SelectTrack(trackID int) Snapshot {
	e.mu.Lock()
	now := time.Now()
	if e.mode == ModeMedia {
		for i, idx := range e.order {
			if e.tracks[idx].ID == trackID {
				e.cursor = i
				e.position = 0
				e.updatedAt = now
				e.playing = true
				e.version++
				break
			}
		}
	}
	snap := e.snapshotLocked(now)
	e.mu.Unlock()
	e.broadcast(snap)
	return snap
}

// SelectQueueIndex jumps directly to a 0-based position in the active queue.
func (e *Engine) SelectQueueIndex(pos int) (Snapshot, bool) {
	e.mu.Lock()
	now := time.Now()
	if e.mode != ModeMedia || pos < 0 || pos >= len(e.order) {
		snap := e.snapshotLocked(now)
		e.mu.Unlock()
		return snap, false
	}
	e.cursor = pos
	e.position = 0
	e.updatedAt = now
	e.playing = true
	e.version++
	snap := e.snapshotLocked(now)
	e.mu.Unlock()
	e.broadcast(snap)
	return snap, true
}

// TokenlessGranted reports whether viewers with control permission can access /control without a token.
func (e *Engine) TokenlessGranted() bool {
	e.mu.RLock()
	enabled := e.tokenlessGranted
	e.mu.RUnlock()
	return enabled
}

// SetTokenlessGranted enables or disables tokenless /control access for viewers granted control permission.
func (e *Engine) SetTokenlessGranted(enabled bool) Snapshot {
	e.mu.Lock()
	now := time.Now()
	e.tokenlessGranted = enabled
	e.viewerVersion++
	e.version++
	snap := e.snapshotLocked(now)
	e.mu.Unlock()
	e.broadcast(snap)
	return snap
}

// ToggleTokenlessGranted flips tokenless /control access for granted viewers.
func (e *Engine) ToggleTokenlessGranted() Snapshot {
	e.mu.RLock()
	cur := e.tokenlessGranted
	e.mu.RUnlock()
	return e.SetTokenlessGranted(!cur)
}

// SetShuffle enables or disables shuffle while preserving the currently playing track.
func (e *Engine) SetShuffle(enabled bool) Snapshot {
	e.mu.Lock()
	now := time.Now()
	if e.mode == ModeMedia && len(e.order) > 0 && e.shuffle != enabled {
		e.position = e.currentPositionLocked(now)
		e.updatedAt = now
		currentTrackIdx := e.order[e.cursor]
		e.shuffle = enabled

		if enabled {
			// Put current track at index 0 and shuffle the remaining tracks after it
			rest := make([]int, 0, len(e.tracks)-1)
			for i := range e.tracks {
				if i != currentTrackIdx {
					rest = append(rest, i)
				}
			}
			e.rng.Shuffle(len(rest), func(i, j int) {
				rest[i], rest[j] = rest[j], rest[i]
			})
			e.order = append([]int{currentTrackIdx}, rest...)
			e.cursor = 0
		} else {
			// Restore original order and point cursor to current track
			e.order = make([]int, len(e.tracks))
			for i := range e.tracks {
				e.order[i] = i
			}
			e.cursor = currentTrackIdx
		}
		e.version++
	} else {
		e.shuffle = enabled
		e.version++
	}
	snap := e.snapshotLocked(now)
	e.mu.Unlock()
	e.broadcast(snap)
	return snap
}

// ToggleShuffle flips shuffle mode.
func (e *Engine) ToggleShuffle() Snapshot {
	e.mu.RLock()
	cur := e.shuffle
	e.mu.RUnlock()
	return e.SetShuffle(!cur)
}

// SetRepeat updates the repeat mode.
func (e *Engine) SetRepeat(mode RepeatMode) Snapshot {
	e.mu.Lock()
	now := time.Now()
	switch mode {
	case RepeatOff, RepeatAll, RepeatOne:
		e.repeat = mode
		e.version++
	}
	snap := e.snapshotLocked(now)
	e.mu.Unlock()
	e.broadcast(snap)
	return snap
}

// CycleRepeat cycles Off -> All -> One -> Off.
func (e *Engine) CycleRepeat() Snapshot {
	e.mu.RLock()
	cur := e.repeat
	e.mu.RUnlock()
	switch cur {
	case RepeatOff:
		return e.SetRepeat(RepeatAll)
	case RepeatAll:
		return e.SetRepeat(RepeatOne)
	default:
		return e.SetRepeat(RepeatOff)
	}
}

// SetRate sets playback speed (0.5x to 2.0x).
func (e *Engine) SetRate(rate float64) Snapshot {
	e.mu.Lock()
	now := time.Now()
	if rate < 0.5 {
		rate = 0.5
	}
	if rate > 2.0 {
		rate = 2.0
	}
	e.position = e.currentPositionLocked(now)
	e.updatedAt = now
	e.rate = math.Round(rate*100) / 100
	e.version++
	snap := e.snapshotLocked(now)
	e.mu.Unlock()
	e.broadcast(snap)
	return snap
}

// SetVolume sets the server master volume (0..100) for all viewers.
func (e *Engine) SetVolume(vol int) Snapshot {
	e.mu.Lock()
	now := time.Now()
	if vol < 0 {
		vol = 0
	}
	if vol > 100 {
		vol = 100
	}
	e.volume = vol
	if vol > 0 {
		e.muted = false
	}
	e.version++
	snap := e.snapshotLocked(now)
	e.mu.Unlock()
	e.broadcast(snap)
	return snap
}

// AdjustVolume shifts the server master volume by delta (-100..+100).
func (e *Engine) AdjustVolume(delta int) Snapshot {
	e.mu.RLock()
	cur := e.volume
	e.mu.RUnlock()
	return e.SetVolume(cur + delta)
}

// SetMuted sets server-wide mute state.
func (e *Engine) SetMuted(muted bool) Snapshot {
	e.mu.Lock()
	now := time.Now()
	e.muted = muted
	e.version++
	snap := e.snapshotLocked(now)
	e.mu.Unlock()
	e.broadcast(snap)
	return snap
}

// ToggleMute toggles server-wide mute state.
func (e *Engine) ToggleMute() Snapshot {
	e.mu.RLock()
	cur := e.muted
	e.mu.RUnlock()
	return e.SetMuted(!cur)
}

// SetQuality sets the default broadcast quality preset (original, 720p, 480p, 360p, audio).
func (e *Engine) SetQuality(q Quality) Snapshot {
	parsed, ok := ParseQuality(string(q))
	if !ok {
		return e.Snapshot()
	}
	e.mu.Lock()
	now := time.Now()
	e.quality = parsed
	e.version++
	snap := e.snapshotLocked(now)
	e.mu.Unlock()
	e.broadcast(snap)
	return snap
}

// CycleQuality cycles original -> 720p -> 480p -> 360p -> audio -> original.
func (e *Engine) CycleQuality() Snapshot {
	e.mu.RLock()
	cur := e.quality
	e.mu.RUnlock()
	switch cur {
	case QualityOriginal:
		return e.SetQuality(Quality720p)
	case Quality720p:
		return e.SetQuality(Quality480p)
	case Quality480p:
		return e.SetQuality(Quality360p)
	case Quality360p:
		return e.SetQuality(QualityAudio)
	default:
		return e.SetQuality(QualityOriginal)
	}
}

// ReportTrackDuration updates unknown track duration reported by a media client.
func (e *Engine) ReportTrackDuration(trackID int, duration float64) {
	if duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) {
		return
	}
	e.mu.Lock()
	changed := false
	for i := range e.tracks {
		if e.tracks[i].ID == trackID && e.tracks[i].Duration <= 0 {
			e.tracks[i].Duration = duration
			changed = true
			e.version++
			break
		}
	}
	var snap Snapshot
	if changed {
		snap = e.snapshotLocked(time.Now())
	}
	e.mu.Unlock()
	if changed {
		e.broadcast(snap)
	}
}

// ReportTrackEnded advances playback when a track with unknown duration finishes.
func (e *Engine) ReportTrackEnded(trackID int) {
	e.mu.Lock()
	cur := e.currentTrackLocked()
	if cur == nil || cur.ID != trackID || !e.playing {
		e.mu.Unlock()
		return
	}
	// Only accept client-reported end if server duration is unknown or near the end
	now := time.Now()
	pos := e.currentPositionLocked(now)
	if cur.Duration > 0 && pos < cur.Duration-2.0 {
		e.mu.Unlock()
		return
	}
	e.advanceOnEndLocked()
	snap := e.snapshotLocked(now)
	e.mu.Unlock()
	e.broadcast(snap)
}

// AddViewer increments the live viewer count and notifies listeners.
func (e *Engine) AddViewer() int {
	e.mu.Lock()
	e.viewers++
	count := e.viewers
	e.version++
	snap := e.snapshotLocked(time.Now())
	e.mu.Unlock()
	e.broadcast(snap)
	return count
}

// RemoveViewer decrements the live viewer count and notifies listeners.
func (e *Engine) RemoveViewer() int {
	e.mu.Lock()
	if e.viewers > 0 {
		e.viewers--
	}
	count := e.viewers
	e.version++
	snap := e.snapshotLocked(time.Now())
	e.mu.Unlock()
	e.broadcast(snap)
	return count
}

// Subscribe registers a listener for state snapshots.
func (e *Engine) Subscribe() chan Snapshot {
	ch := make(chan Snapshot, 8)
	e.mu.Lock()
	e.subs[ch] = struct{}{}
	e.mu.Unlock()
	return ch
}

// Unsubscribe removes a state listener.
func (e *Engine) Unsubscribe(ch chan Snapshot) {
	e.mu.Lock()
	delete(e.subs, ch)
	e.mu.Unlock()
}

func (e *Engine) broadcast(snap Snapshot) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	for ch := range e.subs {
		select {
		case ch <- snap:
		default:
			// Drop oldest buffered state to keep slow clients on latest snapshot
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- snap:
			default:
			}
		}
	}
}
