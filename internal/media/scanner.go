package media

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// ScanOptions controls how files, directories, and playlists are discovered.
type ScanOptions struct {
	Recursive  bool
	UseFFprobe bool
}

// HasFFprobe checks whether ffprobe is available on PATH.
func HasFFprobe() bool {
	_, err := exec.LookPath("ffprobe")
	return err == nil
}

type playlistEntry struct {
	path  string
	title string
}

// LoadInputs resolves a mix of local files, folders, and playlists (.m3u, .m3u8, .pls, .json, .txt).
func LoadInputs(inputs []string, opts ScanOptions) ([]Track, error) {
	var rawEntries []playlistEntry
	seen := make(map[string]struct{})

	addFile := func(p, customTitle string) {
		abs, err := filepath.Abs(p)
		if err != nil {
			return
		}
		if _, exists := seen[abs]; exists {
			return
		}
		if _, _, _, ok := ClassifyExtension(filepath.Ext(abs)); ok {
			seen[abs] = struct{}{}
			rawEntries = append(rawEntries, playlistEntry{path: abs, title: customTitle})
		}
	}

	for _, input := range inputs {
		input = strings.TrimSpace(input)
		if input == "" {
			continue
		}
		info, err := os.Stat(input)
		if err != nil {
			return nil, fmt.Errorf("cannot access %q: %w", input, err)
		}

		if info.IsDir() {
			files, err := scanDirectory(input, opts.Recursive)
			if err != nil {
				return nil, err
			}
			for _, f := range files {
				addFile(f, "")
			}
			continue
		}

		ext := strings.ToLower(filepath.Ext(input))
		switch ext {
		case ".m3u", ".m3u8", ".txt":
			entries, err := parseM3U(input, opts.Recursive)
			if err != nil {
				return nil, err
			}
			for _, e := range entries {
				addFile(e.path, e.title)
			}
		case ".pls":
			entries, err := parsePLS(input)
			if err != nil {
				return nil, err
			}
			for _, e := range entries {
				addFile(e, "")
			}
		case ".json":
			entries, err := parseJSONPlaylist(input)
			if err != nil {
				return nil, err
			}
			for _, e := range entries {
				addFile(e, "")
			}
		default:
			if _, _, _, ok := ClassifyExtension(ext); !ok {
				return nil, fmt.Errorf("unsupported media or playlist file: %s", input)
			}
			addFile(input, "")
		}
	}

	tracks := make([]Track, 0, len(rawEntries))
	for i, e := range rawEntries {
		if t, ok := ProbeTrack(i, e.path, opts.UseFFprobe); ok {
			if e.title != "" {
				t.Title = e.title
			}
			tracks = append(tracks, t)
		}
	}
	return tracks, nil
}

func scanDirectory(root string, recursive bool) ([]string, error) {
	var found []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if path != root && (strings.HasPrefix(name, ".") || !recursive) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		if _, _, _, ok := ClassifyExtension(filepath.Ext(d.Name())); ok {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	sort.Slice(found, func(i, j int) bool {
		return naturalLess(found[i], found[j])
	})
	return found, nil
}

func resolvePlaylistEntry(playlistPath, entry string) string {
	entry = strings.TrimSpace(entry)
	entry = strings.TrimPrefix(entry, "file://")
	if entry == "" {
		return ""
	}
	if filepath.IsAbs(entry) {
		return entry
	}
	return filepath.Join(filepath.Dir(playlistPath), entry)
}

func parseM3U(path string, recursive bool) ([]playlistEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var result []playlistEntry
	pendingTitle := ""
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		line = strings.TrimPrefix(line, "\ufeff") // strip UTF-8 BOM
		if line == "" {
			continue
		}
		if strings.HasPrefix(strings.ToUpper(line), "#EXTINF:") {
			if _, title, ok := strings.Cut(line, ","); ok {
				title = strings.TrimSpace(title)
				if title != "" {
					pendingTitle = title
				}
			}
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		resolved := resolvePlaylistEntry(path, line)
		if resolved != "" {
			if info, err := os.Stat(resolved); err == nil {
				if info.IsDir() {
					if files, err := scanDirectory(resolved, recursive); err == nil {
						for _, fp := range files {
							result = append(result, playlistEntry{path: fp})
						}
					}
				} else {
					result = append(result, playlistEntry{path: resolved, title: pendingTitle})
				}
			}
		}
		pendingTitle = ""
	}
	return result, sc.Err()
}

func parsePLS(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	type indexedEntry struct {
		idx  int
		path string
	}
	var entries []indexedEntry

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(strings.ToLower(line), "file") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		idxStr := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(k)), "file")
		idx, err := strconv.Atoi(idxStr)
		if err != nil {
			continue
		}
		resolved := resolvePlaylistEntry(path, v)
		if resolved != "" {
			if _, err := os.Stat(resolved); err == nil {
				entries = append(entries, indexedEntry{idx: idx, path: resolved})
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].idx < entries[j].idx
	})
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.path
	}
	return out, nil
}

func parseJSONPlaylist(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	// Support either ["a.mp3", "b.mp3"] or {"tracks": ["a.mp3"]} or [{"path": "a.mp3"}]
	var strList []string
	if err := json.Unmarshal(data, &strList); err == nil {
		return resolveList(path, strList), nil
	}

	var objList []struct {
		Path string `json:"path"`
		File string `json:"file"`
	}
	if err := json.Unmarshal(data, &objList); err == nil && len(objList) > 0 {
		raw := make([]string, 0, len(objList))
		for _, item := range objList {
			if item.Path != "" {
				raw = append(raw, item.Path)
			} else if item.File != "" {
				raw = append(raw, item.File)
			}
		}
		return resolveList(path, raw), nil
	}

	var wrapper struct {
		Tracks []string `json:"tracks"`
		Files  []string `json:"files"`
	}
	if err := json.Unmarshal(data, &wrapper); err == nil {
		if len(wrapper.Tracks) > 0 {
			return resolveList(path, wrapper.Tracks), nil
		}
		if len(wrapper.Files) > 0 {
			return resolveList(path, wrapper.Files), nil
		}
	}
	return nil, fmt.Errorf("invalid JSON playlist format in %s", path)
}

func resolveList(playlistPath string, items []string) []string {
	var out []string
	for _, item := range items {
		resolved := resolvePlaylistEntry(playlistPath, item)
		if resolved != "" {
			if _, err := os.Stat(resolved); err == nil {
				out = append(out, resolved)
			}
		}
	}
	return out
}

// naturalLess compares strings with embedded numbers in human order (track2 < track10).
func naturalLess(a, b string) bool {
	a = strings.ToLower(a)
	b = strings.ToLower(b)
	ia, ib := 0, 0
	for ia < len(a) && ib < len(b) {
		ra, rb := rune(a[ia]), rune(b[ib])
		if unicode.IsDigit(ra) && unicode.IsDigit(rb) {
			ja := ia
			for ja < len(a) && unicode.IsDigit(rune(a[ja])) {
				ja++
			}
			jb := ib
			for jb < len(b) && unicode.IsDigit(rune(b[jb])) {
				jb++
			}
			na, _ := strconv.Atoi(a[ia:ja])
			nb, _ := strconv.Atoi(b[ib:jb])
			if na != nb {
				return na < nb
			}
			if ja-ia != jb-ib {
				return ja-ia < jb-ib
			}
			ia, ib = ja, jb
			continue
		}
		if ra != rb {
			return ra < rb
		}
		ia++
		ib++
	}
	return len(a) < len(b)
}
