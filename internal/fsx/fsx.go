package fsx

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"ks-agent/internal/apperr"
)

const (
	MaxReadBytes   = 2 * 1024 * 1024
	MaxWriteBytes  = 10 * 1024 * 1024
	MaxSearchBytes = 5 * 1024 * 1024
)

var excludedDirs = map[string]bool{
	".git": true, ".hg": true, ".svn": true, "node_modules": true,
	"dist": true, "dist-server": true, "build": true, "target": true,
	".next": true, ".nuxt": true, "coverage": true, "__pycache__": true,
	".venv": true, "venv": true, ".cache": true, ".turbo": true, ".pnpm-store": true,
}

func CleanRelative(rel string) (string, error) {
	rel = strings.TrimSpace(strings.ReplaceAll(rel, "\\", "/"))
	if strings.ContainsRune(rel, 0) {
		return "", apperr.BadRequest("path contains a NUL byte")
	}
	if strings.HasPrefix(rel, "/") || (len(rel) >= 3 && rel[1] == ':' && (rel[2] == '/' || rel[2] == '\\')) {
		return "", apperr.BadRequest("path escapes project")
	}
	if rel == "" || rel == "." {
		return "", nil
	}
	clean := filepath.ToSlash(filepath.Clean(rel))
	if clean == ".." || strings.HasPrefix(clean, "../") || filepath.IsAbs(clean) {
		return "", apperr.BadRequest("path escapes project")
	}
	return clean, nil
}

func Resolve(root, rel string) (string, error) {
	clean, err := CleanRelative(rel)
	if err != nil {
		return "", err
	}
	full := filepath.Join(root, filepath.FromSlash(clean))
	absRoot, _ := filepath.Abs(root)
	absFull, _ := filepath.Abs(full)
	inside, err := isInside(absRoot, absFull)
	if err != nil || !inside {
		return "", apperr.BadRequest("path escapes project")
	}
	return absFull, nil
}

func isInside(root, child string) (bool, error) {
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		resolvedRoot = filepath.Clean(root)
	}
	resolvedChild := filepath.Clean(child)
	if resolved, err := filepath.EvalSymlinks(child); err == nil {
		resolvedChild = resolved
	} else {
		current := resolvedChild
		rest := []string{}
		for {
			parent := filepath.Dir(current)
			if parent == current {
				return false, nil
			}
			rest = append([]string{filepath.Base(current)}, rest...)
			if resolvedParent, err := filepath.EvalSymlinks(parent); err == nil {
				parts := append([]string{resolvedParent}, rest...)
				resolvedChild = filepath.Join(parts...)
				break
			}
			current = parent
		}
	}
	rel, err := filepath.Rel(resolvedRoot, resolvedChild)
	if err != nil {
		return false, err
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))), nil
}

type FileEntry struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Size *int64 `json:"size,omitempty"`
}

type Listing struct {
	Path    string      `json:"path"`
	Entries []FileEntry `json:"entries"`
}

func List(root, rel string) (*Listing, error) {
	full, err := Resolve(root, rel)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(full)
	if err != nil {
		return nil, apperr.BadRequest("cannot read directory: %v", err)
	}
	out := []FileEntry{}
	for _, e := range entries {
		if e.Type()&os.ModeSymlink != 0 {
			continue
		}
		item := FileEntry{Name: e.Name(), Type: "file"}
		if e.IsDir() {
			item.Type = "dir"
		} else {
			info, err := e.Info()
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			size := info.Size()
			item.Size = &size
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Type != out[j].Type {
			return out[i].Type == "dir"
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	if len(out) > 2000 {
		out = out[:2000]
	}
	return &Listing{Path: rel, Entries: out}, nil
}

type FileContent struct {
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	Binary  bool   `json:"binary"`
	Content string `json:"content"`
}

func Read(root, rel string) (*FileContent, error) {
	full, err := Resolve(root, rel)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(full)
	if err != nil {
		return nil, apperr.NotFound("file not found")
	}
	if info.IsDir() {
		return nil, apperr.BadRequest("path is a directory")
	}
	if info.Size() > MaxReadBytes {
		return nil, apperr.BadRequest("file is too large to read")
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return nil, apperr.BadRequest("cannot read file: %v", err)
	}
	binary := bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data)
	content := string(data)
	if binary {
		content = ""
	}
	return &FileContent{Path: rel, Size: info.Size(), Binary: binary, Content: content}, nil
}

func Write(root, rel, content string, appendMode bool) error {
	full, err := Resolve(root, rel)
	if err != nil {
		return err
	}
	if len(content) > MaxWriteBytes {
		return apperr.BadRequest("content is too large")
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return apperr.BadRequest("cannot create parent directory: %v", err)
	}
	flags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	if appendMode {
		flags = os.O_CREATE | os.O_WRONLY | os.O_APPEND
	}
	f, err := os.OpenFile(full, flags, 0o644)
	if err != nil {
		return apperr.BadRequest("cannot write file: %v", err)
	}
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		return apperr.BadRequest("cannot write file: %v", err)
	}
	return f.Close()
}

func CreateDir(root, rel string) error {
	full, err := Resolve(root, rel)
	if err != nil {
		return err
	}
	return os.MkdirAll(full, 0o755)
}

func Delete(root, rel string) error {
	full, err := Resolve(root, rel)
	if err != nil {
		return err
	}
	if full == root {
		return apperr.BadRequest("cannot delete project root")
	}
	if err := os.RemoveAll(full); err != nil {
		return apperr.BadRequest("cannot delete path: %v", err)
	}
	return nil
}

func Move(root, from, to string) error {
	src, err := Resolve(root, from)
	if err != nil {
		return err
	}
	dst, err := Resolve(root, to)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.Rename(src, dst)
}

func Copy(root, from, to string) error {
	src, err := Resolve(root, from)
	if err != nil {
		return err
	}
	dst, err := Resolve(root, to)
	if err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return apperr.NotFound("source not found")
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

type Info struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Size    int64  `json:"size"`
	ModTime int64  `json:"modTime"`
}

func FileInfo(root, rel string) (*Info, error) {
	full, err := Resolve(root, rel)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(full)
	if err != nil {
		return nil, apperr.NotFound("path not found")
	}
	typ := "file"
	if info.IsDir() {
		typ = "dir"
	}
	return &Info{Path: rel, Name: info.Name(), Type: typ, Size: info.Size(), ModTime: info.ModTime().UnixMilli()}, nil
}

type SearchMatch struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Column  int    `json:"column"`
	Content string `json:"content"`
}

func Grep(root, rel, pattern string, caseSensitive, regexMode bool, maxResults int) ([]SearchMatch, error) {
	if maxResults <= 0 || maxResults > 1000 {
		maxResults = 200
	}
	base, err := Resolve(root, rel)
	if err != nil {
		return nil, err
	}
	var re *regexp.Regexp
	if regexMode {
		flags := ""
		if !caseSensitive {
			flags = "(?i)"
		}
		re, err = regexp.Compile(flags + pattern)
		if err != nil {
			return nil, apperr.BadRequest("invalid regular expression: %v", err)
		}
	}
	needle := pattern
	if !caseSensitive {
		needle = strings.ToLower(needle)
	}
	matches := []SearchMatch{}
	walkErr := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && excludedDirs[d.Name()] && path != base {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		st, err := d.Info()
		if err != nil || st.Size() > MaxSearchBytes {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer f.Close()
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		lineNo := 0
		for scanner.Scan() {
			lineNo++
			line := scanner.Text()
			hit := false
			col := 0
			if re != nil {
				if loc := re.FindStringIndex(line); loc != nil {
					hit, col = true, utf8.RuneCountInString(line[:loc[0]])
				}
			} else {
				hay := line
				if !caseSensitive {
					hay = strings.ToLower(line)
				}
				if idx := strings.Index(hay, needle); idx >= 0 {
					hit, col = true, utf8.RuneCountInString(line[:idx])
				}
			}
			if hit {
				relPath, _ := filepath.Rel(base, path)
				matches = append(matches, SearchMatch{File: filepath.ToSlash(relPath), Line: lineNo, Column: col, Content: strings.TrimRight(line, "\r")})
				if len(matches) >= maxResults {
					return errors.New("limit")
				}
			}
		}
		return nil
	})
	if walkErr != nil && walkErr.Error() != "limit" {
		return nil, walkErr
	}
	return matches, nil
}

type Match struct {
	File   string
	Line   int
	Column int
	Text   string
}

var winAbs = regexp.MustCompile(`^[A-Za-z]:[\\/]`)

func Edit(root, rel, oldText, newText string, replaceAll bool) (int, error) {
	full, err := Resolve(root, rel)
	if err != nil {
		return 0, err
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return 0, apperr.NotFound("file not found")
	}
	if oldText == "" {
		return 0, apperr.BadRequest("old text is required")
	}
	count := strings.Count(string(data), oldText)
	if count == 0 {
		return 0, apperr.BadRequest("old text not found in file")
	}
	if !replaceAll {
		count = 1
	}
	updated := strings.Replace(string(data), oldText, newText, count)
	if err := os.WriteFile(full, []byte(updated), 0o644); err != nil {
		return 0, err
	}
	return count, nil
}

func BinaryName(path string) string { return fmt.Sprintf("%q", filepath.Base(path)) }
