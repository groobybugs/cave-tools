package runtime

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/groobybugs/cave-tools/go/internal/jsre"
)

const (
	suggestMaxEntries = 20000
	suggestMaxHits    = 50
)

var suggestSkipDirs = map[string]bool{
	"node_modules": true,
	"dist":         true,
	"build":        true,
	"target":       true,
	"vendor":       true,
}

// SuggestPaths builds a "did you mean" hint for a missing file path.
func SuggestPaths(missingPath, cwd string) string {
	if missingPath == "" {
		return ""
	}
	absMissing := resolvePath(cwd, missingPath)
	matches := suggestSameDir(missingPath)
	if len(matches) == 0 {
		matches = suggestTree(absMissing, cwd)
	}
	if len(matches) == 0 {
		return ""
	}
	return "\n\nDid you mean one of these?\n" + strings.Join(matches, "\n")
}

// suggestSameDir is the original same-directory substring suggestion.
func suggestSameDir(missingPath string) []string {
	dir := NodeDirname(missingPath)
	base := jsre.ToLowerJS(NodeBasename(missingPath))

	handle, err := os.Open(dir)
	if err != nil {
		return nil
	}
	defer handle.Close()
	entries, err := handle.ReadDir(-1)
	if err != nil {
		return nil
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	matches := make([]string, 0, 3)
	for _, entry := range entries {
		name := entry.Name()
		lower := jsre.ToLowerJS(name)
		if !strings.Contains(lower, base) && !strings.Contains(base, lower) {
			continue
		}
		matches = append(matches, filepath.Join(dir, name))
		if len(matches) == 3 {
			break
		}
	}
	return matches
}

type suggestHit struct {
	path     string
	segments []string
	trailing int
}

func suggestTree(missingPath, cwd string) []string {
	root := ""
	cleanCwd := filepath.Clean(cwd)
	if cwd != "" && cleanCwd != "." && ContainsPath(cleanCwd, missingPath) {
		root = cleanCwd
	} else {
		dir := filepath.Dir(missingPath)
		for {
			info, err := os.Stat(dir)
			if err == nil && info.IsDir() {
				root = dir
				break
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	if root == "" || len(suggestSegments(root)) < 3 {
		return nil
	}

	base := jsre.ToLowerJS(filepath.Base(missingPath))
	missSegs := suggestSegments(missingPath)
	hits := make([]suggestHit, 0, 8)
	queue := []string{root}
	seenEntries := 0

scan:
	for len(queue) > 0 {
		dir := queue[0]
		queue = queue[1:]
		entries, err := os.ReadDir(dir)
		if err != nil {
			// An unreadable subdirectory is skipped, not fatal to the search.
			continue
		}
		sort.Slice(entries, func(i, j int) bool {
			return entries[i].Name() < entries[j].Name()
		})
		for _, entry := range entries {
			if seenEntries >= suggestMaxEntries || len(hits) >= suggestMaxHits {
				break scan
			}
			seenEntries++
			name := entry.Name()
			if entry.Type()&fs.ModeSymlink != 0 {
				continue
			}
			full := filepath.Join(dir, name)
			if entry.IsDir() {
				if strings.HasPrefix(name, ".") || suggestSkipDirs[name] {
					continue
				}
				queue = append(queue, full)
				continue
			}
			if !entry.Type().IsRegular() || jsre.ToLowerJS(name) != base {
				continue
			}
			segs := suggestSegments(full)
			hits = append(hits, suggestHit{
				path:     full,
				segments: segs,
				trailing: trailingEqualCount(segs, missSegs),
			})
		}
	}

	if len(hits) == 0 {
		return nil
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].trailing != hits[j].trailing {
			return hits[i].trailing > hits[j].trailing
		}
		if len(hits[i].segments) != len(hits[j].segments) {
			return len(hits[i].segments) < len(hits[j].segments)
		}
		return hits[i].path < hits[j].path
	})

	n := min(3, len(hits))
	out := make([]string, n)
	for i := 0; i < n; i++ {
		out[i] = hits[i].path
	}
	return out
}

func suggestSegments(p string) []string {
	parts := strings.Split(filepath.ToSlash(filepath.Clean(p)), "/")
	segs := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			segs = append(segs, part)
		}
	}
	return segs
}

func trailingEqualCount(a, b []string) int {
	n := 0
	for i := 1; i <= len(a) && i <= len(b); i++ {
		if a[len(a)-i] != b[len(b)-i] {
			break
		}
		n++
	}
	return n
}

// NodeDirname mirrors path.dirname: trailing separators are ignored, a
// separator-only path is the root, and a leading "//" is preserved (posix).
func NodeDirname(path string) string {
	if path == "" {
		return "."
	}
	volume := filepath.VolumeName(path)
	start := len(volume)
	if start > len(path) {
		start = len(path)
	}
	hasRoot := start < len(path) && os.IsPathSeparator(path[start])

	end := -1
	matchedSlash := true
	for i := len(path) - 1; i >= start && i >= 1; i-- {
		if os.IsPathSeparator(path[i]) {
			if !matchedSlash {
				end = i
				break
			}
			continue
		}
		matchedSlash = false
	}

	if end == -1 {
		if volume != "" {
			if hasRoot {
				return path[:start+1]
			}
			return volume
		}
		if hasRoot {
			return "/"
		}
		return "."
	}
	if volume != "" {
		if hasRoot && end == start {
			return path[:start+1]
		}
		return path[:end]
	}
	if hasRoot && end == 1 {
		return "//"
	}
	return path[:end]
}

// NodeBasename mirrors path.basename: the last path component without its
// trailing separators.
func NodeBasename(path string) string {
	if path == "" {
		return ""
	}
	start := len(filepath.VolumeName(path))
	if start > len(path) {
		start = len(path)
	}

	segmentStart := start
	end := -1
	matchedSlash := true
	for i := len(path) - 1; i >= start; i-- {
		if os.IsPathSeparator(path[i]) {
			if !matchedSlash {
				segmentStart = i + 1
				break
			}
			continue
		}
		if end == -1 {
			matchedSlash = false
			end = i + 1
		}
	}
	if end == -1 {
		return ""
	}
	return path[segmentStart:end]
}
