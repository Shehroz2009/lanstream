package player

import (
	"sort"
	"strings"
	"time"
)

// ViewerInfo describes a connected viewer and whether they have control permission.
type ViewerInfo struct {
	ClientID    string `json:"clientId"`
	ShortID     int    `json:"shortId"`
	Name        string `json:"name,omitempty"`
	Device      string `json:"device"`
	IP          string `json:"ip"`
	ConnectedAt int64  `json:"connectedAtMs"`
	CanControl  bool   `json:"canControl"`
	Connections int    `json:"connections"`
}

type viewerRecord struct {
	clientID    string
	shortID     int
	name        string
	device      string
	ip          string
	connectedAt time.Time
	connections int
}

// RegisterViewer tracks an active SSE viewer connection and returns its record.
func (e *Engine) RegisterViewer(clientID, ip, device, name string) ViewerInfo {
	clientID = strings.TrimSpace(clientID)
	name = sanitizeViewerName(name)

	e.mu.Lock()
	rec, exists := e.viewerMap[clientID]
	if !exists {
		e.nextViewerID++
		rec = &viewerRecord{
			clientID:    clientID,
			shortID:     e.nextViewerID,
			name:        name,
			device:      device,
			ip:          ip,
			connectedAt: time.Now(),
			connections: 1,
		}
		e.viewerMap[clientID] = rec
	} else {
		rec.connections++
		if ip != "" {
			rec.ip = ip
		}
		if device != "" {
			rec.device = device
		}
		if name != "" {
			rec.name = name
		}
	}
	e.viewers = len(e.viewerMap)
	e.viewerVersion++
	e.version++
	info := e.toViewerInfoLocked(rec)
	snap := e.snapshotLocked(time.Now())
	e.mu.Unlock()

	e.broadcast(snap)
	return info
}

// UnregisterViewer decrements the connection count for a viewer and removes them when 0.
func (e *Engine) UnregisterViewer(clientID string) {
	e.mu.Lock()
	rec, exists := e.viewerMap[clientID]
	if !exists {
		e.mu.Unlock()
		return
	}
	rec.connections--
	if rec.connections <= 0 {
		delete(e.viewerMap, clientID)
	}
	e.viewers = len(e.viewerMap)
	e.viewerVersion++
	e.version++
	snap := e.snapshotLocked(time.Now())
	e.mu.Unlock()

	e.broadcast(snap)
}

// SetViewerName updates a viewer's display nickname.
func (e *Engine) SetViewerName(clientID, name string) bool {
	name = sanitizeViewerName(name)
	e.mu.Lock()
	rec, exists := e.viewerMap[clientID]
	if !exists {
		e.mu.Unlock()
		return false
	}
	rec.name = name
	e.viewerVersion++
	e.version++
	snap := e.snapshotLocked(time.Now())
	e.mu.Unlock()

	e.broadcast(snap)
	return true
}

// SetViewerControl grants or revokes playback control permission for a specific clientId.
func (e *Engine) SetViewerControl(clientID string, allowed bool) bool {
	clientID = strings.TrimSpace(clientID)
	if clientID == "" {
		return false
	}
	e.mu.Lock()
	if allowed {
		e.grantedClients[clientID] = true
	} else {
		delete(e.grantedClients, clientID)
	}
	e.viewerVersion++
	e.version++
	snap := e.snapshotLocked(time.Now())
	e.mu.Unlock()

	e.broadcast(snap)
	return true
}

// SetViewerControlByShortID grants or revokes control by a viewer's numeric #ShortID (for CLI).
func (e *Engine) SetViewerControlByShortID(shortID int, allowed bool) (ViewerInfo, bool) {
	e.mu.Lock()
	var target *viewerRecord
	for _, rec := range e.viewerMap {
		if rec.shortID == shortID {
			target = rec
			break
		}
	}
	if target == nil {
		e.mu.Unlock()
		return ViewerInfo{}, false
	}
	if allowed {
		e.grantedClients[target.clientID] = true
	} else {
		delete(e.grantedClients, target.clientID)
	}
	e.viewerVersion++
	e.version++
	info := e.toViewerInfoLocked(target)
	snap := e.snapshotLocked(time.Now())
	e.mu.Unlock()

	e.broadcast(snap)
	return info, true
}

// RevokeAllViewers removes playback control permissions from all viewers.
func (e *Engine) RevokeAllViewers() int {
	e.mu.Lock()
	count := len(e.grantedClients)
	if count == 0 {
		e.mu.Unlock()
		return 0
	}
	clear(e.grantedClients)
	e.viewerVersion++
	e.version++
	snap := e.snapshotLocked(time.Now())
	e.mu.Unlock()

	e.broadcast(snap)
	return count
}

// CanViewerControl reports whether the given clientId has been granted playback control.
func (e *Engine) CanViewerControl(clientID string) bool {
	if clientID == "" {
		return false
	}
	e.mu.RLock()
	allowed := e.grantedClients[clientID]
	e.mu.RUnlock()
	return allowed
}

// ViewerVersion returns a monotonic counter incremented on viewer list or permission changes.
func (e *Engine) ViewerVersion() uint64 {
	e.mu.RLock()
	v := e.viewerVersion
	e.mu.RUnlock()
	return v
}

// ListViewers returns all currently connected viewers sorted by their ShortID.
func (e *Engine) ListViewers() []ViewerInfo {
	e.mu.RLock()
	defer e.mu.RUnlock()

	list := make([]ViewerInfo, 0, len(e.viewerMap))
	for _, rec := range e.viewerMap {
		list = append(list, e.toViewerInfoLocked(rec))
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].ShortID < list[j].ShortID
	})
	return list
}

func (e *Engine) toViewerInfoLocked(rec *viewerRecord) ViewerInfo {
	return ViewerInfo{
		ClientID:    rec.clientID,
		ShortID:     rec.shortID,
		Name:        rec.name,
		Device:      rec.device,
		IP:          rec.ip,
		ConnectedAt: rec.connectedAt.UnixMilli(),
		CanControl:  e.grantedClients[rec.clientID],
		Connections: rec.connections,
	}
}

func sanitizeViewerName(name string) string {
	name = strings.TrimSpace(name)
	runes := []rune(name)
	if len(runes) > 32 {
		runes = runes[:32]
	}
	return string(runes)
}
