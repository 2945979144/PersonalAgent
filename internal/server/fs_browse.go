package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

type browseEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	IsDrive bool   `json:"is_drive,omitempty"`
}

type quickShortcut struct {
	Label string `json:"label"`
	Path  string `json:"path"`
}

// handleBrowseLocalFS lists local drives and subdirectories so users can visually pick a workspace folder.
func (s *Server) handleBrowseLocalFS(w http.ResponseWriter, r *http.Request) {
	reqPath := strings.TrimSpace(r.URL.Query().Get("path"))
	shortcuts := listShortcuts()
	drives := listLocalDrives()

	if reqPath == "" {
		// Default to drives view on Windows, or user home on Unix
		if runtime.GOOS == "windows" {
			writeJSON(w, http.StatusOK, map[string]any{
				"current_path": "",
				"parent_path":  "",
				"md_count":     0,
				"shortcuts":    shortcuts,
				"drives":       drives,
				"entries":      drives,
			})
			return
		}
		home, _ := os.UserHomeDir()
		reqPath = home
	}

	absPath, err := filepath.Abs(reqPath)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid path: "+err.Error())
		return
	}
	info, err := os.Stat(absPath)
	if err != nil || !info.IsDir() {
		writeErr(w, http.StatusBadRequest, "directory not accessible: "+absPath)
		return
	}

	dirEntries, err := os.ReadDir(absPath)
	if err != nil {
		writeErr(w, http.StatusForbidden, "cannot read directory: "+err.Error())
		return
	}

	folders := make([]browseEntry, 0)
	mdCount := 0
	for _, de := range dirEntries {
		name := de.Name()
		if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "$") {
			continue
		}
		if de.IsDir() {
			if strings.EqualFold(name, "System Volume Information") || strings.EqualFold(name, "node_modules") {
				continue
			}
			folders = append(folders, browseEntry{
				Name: name,
				Path: filepath.Join(absPath, name),
			})
		} else {
			ext := strings.ToLower(filepath.Ext(name))
			if ext == ".md" || ext == ".markdown" {
				mdCount++
			}
		}
	}

	sort.Slice(folders, func(i, j int) bool {
		return strings.ToLower(folders[i].Name) < strings.ToLower(folders[j].Name)
	})

	parent := filepath.Dir(absPath)
	if parent == absPath {
		// At Windows drive root (e.g. D:\), allow navigating up to drive list ("")
		if runtime.GOOS == "windows" {
			parent = ""
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"current_path": absPath,
		"parent_path":  parent,
		"md_count":     mdCount,
		"shortcuts":    shortcuts,
		"drives":       drives,
		"entries":      folders,
	})
}

// handleCreateLocalDir creates a new subdirectory inside parent_path from the folder picker UI.
func (s *Server) handleCreateLocalDir(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ParentPath string `json:"parent_path"`
		Name       string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	parent := strings.TrimSpace(body.ParentPath)
	name := strings.TrimSpace(body.Name)
	if parent == "" || name == "" || strings.ContainsAny(name, `/\:*?"<>|`) || name == "." || name == ".." {
		writeErr(w, http.StatusBadRequest, "invalid parent_path or folder name")
		return
	}
	parentAbs, err := filepath.Abs(parent)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if info, err := os.Stat(parentAbs); err != nil || !info.IsDir() {
		writeErr(w, http.StatusBadRequest, "parent directory does not exist")
		return
	}
	target := filepath.Join(parentAbs, name)
	if err := os.MkdirAll(target, 0o755); err != nil {
		writeErr(w, http.StatusInternalServerError, "mkdir failed: "+err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"path": target,
		"name": name,
	})
}

func listLocalDrives() []browseEntry {
	if runtime.GOOS != "windows" {
		return []browseEntry{{Name: "/", Path: "/", IsDrive: true}}
	}
	drives := make([]browseEntry, 0)
	for c := 'A'; c <= 'Z'; c++ {
		root := string(c) + `:\`
		if info, err := os.Stat(root); err == nil && info.IsDir() {
			drives = append(drives, browseEntry{
				Name:    string(c) + ":",
				Path:    root,
				IsDrive: true,
			})
		}
	}
	return drives
}

func listShortcuts() []quickShortcut {
	out := make([]quickShortcut, 0)
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		out = append(out, quickShortcut{Label: "用户主目录", Path: home})
		for _, sub := range []struct {
			label string
			dir   string
		}{
			{"桌面 (Desktop)", "Desktop"},
			{"文档 (Documents)", "Documents"},
		} {
			p := filepath.Join(home, sub.dir)
			if info, err := os.Stat(p); err == nil && info.IsDir() {
				out = append(out, quickShortcut{Label: sub.label, Path: p})
			}
		}
	}
	return out
}
