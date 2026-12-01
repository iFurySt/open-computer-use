package main

// Installed apps from XDG desktop entries, so an app can be named by its entry's name or id ("Files" for Nautilus).

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

type desktopEntry struct {
	ID       string // file name without.desktop
	Name     string
	Exec     string
	TryExec  string
	WMClass  string
	Terminal bool
	path     string
}

func applicationDirs() []string {
	var dirs []string
	dataHome := os.Getenv("XDG_DATA_HOME")
	if dataHome == "" {
		if home, err := os.UserHomeDir(); err == nil {
			dataHome = filepath.Join(home, ".local", "share")
		}
	}
	if dataHome != "" {
		dirs = append(dirs, filepath.Join(dataHome, "applications"), filepath.Join(dataHome, "flatpak", "exports", "share", "applications"))
	}
	dataDirs := os.Getenv("XDG_DATA_DIRS")
	if dataDirs == "" {
		dataDirs = "/usr/local/share:/usr/share"
	}
	for _, dir := range strings.Split(dataDirs, ":") {
		if dir != "" {
			dirs = append(dirs, filepath.Join(dir, "applications"))
		}
	}
	dirs = append(dirs, "/var/lib/flatpak/exports/share/applications", "/var/lib/snapd/desktop/applications")
	return dirs
}

// desktopEntries lists launchable apps; earlier directories win for an id.
func desktopEntries() []desktopEntry {
	seen := map[string]bool{}
	var entries []desktopEntry
	for _, dir := range applicationDirs() {
		_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".desktop") {
				return nil
			}
			rel, _ := filepath.Rel(dir, path)
			id := strings.TrimSuffix(strings.ReplaceAll(rel, string(filepath.Separator), "-"), ".desktop")
			if seen[id] {
				return nil
			}
			seen[id] = true
			if entry, ok := parseDesktopEntry(path, id); ok {
				entries = append(entries, entry)
			}
			return nil
		})
	}
	sort.Slice(entries, func(i, j int) bool { return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name) })
	return entries
}

func parseDesktopEntry(path, id string) (desktopEntry, bool) {
	file, err := os.Open(path)
	if err != nil {
		return desktopEntry{}, false
	}
	defer file.Close()
	entry := desktopEntry{ID: id, path: path}
	inMain := false
	hidden := false
	appType := ""
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "[") {
			inMain = line == "[Desktop Entry]"
			continue
		}
		if !inMain {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "Name":
			entry.Name = strings.TrimSpace(value)
		case "Exec":
			entry.Exec = strings.TrimSpace(value)
		case "TryExec":
			entry.TryExec = strings.TrimSpace(value)
		case "StartupWMClass":
			entry.WMClass = strings.TrimSpace(value)
		case "Terminal":
			entry.Terminal = strings.EqualFold(strings.TrimSpace(value), "true")
		case "NoDisplay", "Hidden":
			if strings.EqualFold(strings.TrimSpace(value), "true") {
				hidden = true
			}
		case "Type":
			appType = strings.TrimSpace(value)
		}
	}
	if hidden || appType != "Application" || entry.Exec == "" || entry.Name == "" {
		return desktopEntry{}, false
	}
	if entry.TryExec != "" {
		if _, err := exec.LookPath(entry.TryExec); err != nil {
			return desktopEntry{}, false
		}
	}
	return entry, true
}

// execName is the program an entry runs ("gedit" for "gedit %U").
func (e desktopEntry) execName() string {
	argv := splitExec(e.Exec)
	if len(argv) == 0 {
		return ""
	}
	if filepath.Base(argv[0]) == "env" {
		for _, arg := range argv[1:] {
			if !strings.Contains(arg, "=") {
				return filepath.Base(arg)
			}
		}
	}
	if filepath.Base(argv[0]) == "flatpak" && len(argv) > 2 {
		return argv[len(argv)-1]
	}
	return filepath.Base(argv[0])
}

func (e desktopEntry) matches(query string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return false
	}
	for _, candidate := range []string{e.ID, e.Name, e.execName(), e.WMClass} {
		if strings.ToLower(candidate) == q {
			return true
		}
	}
	// "org.gnome.gedit" names "gedit"; "Text Editor" names org.gnome.TextEditor.
	return strings.HasSuffix(strings.ToLower(e.ID), "."+q)
}

func findDesktopEntry(query string) (desktopEntry, bool) {
	for _, entry := range desktopEntries() {
		if entry.matches(query) {
			return entry, true
		}
	}
	return desktopEntry{}, false
}

// splitExec splits an Exec line into arguments (desktop entry quoting rules).
func splitExec(line string) []string {
	var args []string
	var current strings.Builder
	inQuote, escaped, has := false, false, false
	for _, r := range line {
		switch {
		case escaped:
			current.WriteRune(r)
			escaped = false
		case r == '\\':
			escaped = true
		case r == '"':
			inQuote = !inQuote
			has = true
		case (r == ' ' || r == '\t') && !inQuote:
			if has || current.Len() > 0 {
				args = append(args, current.String())
				current.Reset()
				has = false
			}
		default:
			current.WriteRune(r)
		}
	}
	if has || current.Len() > 0 {
		args = append(args, current.String())
	}
	return args
}
