package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ks-agent/internal/apperr"
	"ks-agent/internal/fsx"
)

const (
	defaultTimeout = 15 * time.Second
	networkTimeout = 90 * time.Second
	commitTimeout  = 30 * time.Second
	maxDiffBytes   = 256 * 1024
	maxLogEntries  = 100
	maxPaths       = 500
)

type FileStatus struct {
	Path      string `json:"path"`
	OldPath   string `json:"oldPath,omitempty"`
	Index     string `json:"index"`
	Worktree  string `json:"worktree"`
	Staged    bool   `json:"staged"`
	Untracked bool   `json:"untracked"`
	Conflict  bool   `json:"conflict"`
}

type Status struct {
	Available  bool         `json:"available"`
	IsRepo     bool         `json:"isRepo"`
	Branch     string       `json:"branch"`
	Detached   bool         `json:"detached"`
	Upstream   string       `json:"upstream,omitempty"`
	Ahead      int          `json:"ahead"`
	Behind     int          `json:"behind"`
	HasCommits bool         `json:"hasCommits"`
	Remote     string       `json:"remote,omitempty"`
	Files      []FileStatus `json:"files"`
}

type Diff struct {
	Path      string `json:"path"`
	Staged    bool   `json:"staged"`
	Untracked bool   `json:"untracked"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

type CommitInfo struct {
	Hash      string `json:"hash"`
	ShortHash string `json:"shortHash"`
	Subject   string `json:"subject"`
	Author    string `json:"author"`
	Date      string `json:"date"`
	Refs      string `json:"refs"`
}

type Branch struct {
	Name    string `json:"name"`
	Current bool   `json:"current"`
}

type result struct {
	stdout string
	stderr string
	code   int
}

// Available reports whether the git executable can be found.
func Available() bool {
	_, err := exec.LookPath("git")
	return err == nil
}

// IsRepo reports whether root itself contains a .git directory or file.
func IsRepo(root string) bool {
	st, err := os.Stat(filepath.Join(root, ".git"))
	return err == nil && (st.IsDir() || st.Mode().IsRegular())
}

func run(root string, timeout time.Duration, args ...string) (result, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	full := append([]string{"-C", root}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_PAGER=cat",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_MERGE_AUTOEDIT=no",
		"LC_ALL=C",
		"LANG=C",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	res := result{stdout: stdout.String(), stderr: stderr.String()}
	if ctx.Err() == context.DeadlineExceeded {
		return res, apperr.New(504, "git command timed out")
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.code = exitErr.ExitCode()
		}
		return res, err
	}
	return res, nil
}

func failure(res result, err error) error {
	msg := strings.TrimSpace(res.stderr)
	if msg == "" {
		msg = strings.TrimSpace(res.stdout)
	}
	if msg == "" && err != nil {
		msg = err.Error()
	}
	if len(msg) > 4000 {
		msg = msg[:4000]
	}
	return apperr.BadRequest("%s", msg)
}

func mustRun(root string, timeout time.Duration, args ...string) (string, error) {
	res, err := run(root, timeout, args...)
	if err != nil {
		return "", failure(res, err)
	}
	return res.stdout, nil
}

func hasCommits(root string) bool {
	res, err := run(root, defaultTimeout, "rev-parse", "--verify", "--quiet", "HEAD")
	return err == nil && strings.TrimSpace(res.stdout) != ""
}

func hasIdentity(root string) bool {
	for _, name := range []string{"GIT_AUTHOR_IDENT", "GIT_COMMITTER_IDENT"} {
		res, err := run(root, defaultTimeout, "var", name)
		if err != nil || strings.TrimSpace(res.stdout) == "" {
			return false
		}
	}
	return true
}

func remotes(root string) ([]string, error) {
	out, err := mustRun(root, defaultTimeout, "remote")
	if err != nil {
		return nil, err
	}
	names := strings.Fields(out)
	if names == nil {
		names = []string{}
	}
	return names, nil
}

func preferredRemote(names []string) string {
	for _, name := range names {
		if name == "origin" {
			return name
		}
	}
	if len(names) > 0 {
		return names[0]
	}
	return ""
}

func Init(root string) error {
	if !Available() {
		return apperr.BadRequest("git is not installed")
	}
	if IsRepo(root) {
		return apperr.BadRequest("project is already a git repository")
	}
	if _, err := mustRun(root, defaultTimeout, "init"); err != nil {
		return err
	}
	return nil
}

func GetStatus(root string) (*Status, error) {
	status := &Status{Available: Available(), Files: []FileStatus{}}
	if !status.Available || !IsRepo(root) {
		return status, nil
	}
	status.IsRepo = true
	out, err := mustRun(root, defaultTimeout,
		"-c", "core.quotepath=false",
		"status", "--porcelain=v1", "-b", "--untracked-files=all",
	)
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "## ") {
			parseBranchHeader(status, strings.TrimPrefix(line, "## "))
			continue
		}
		if len(line) < 4 {
			continue
		}
		parseFileLine(status, line)
	}
	status.HasCommits = hasCommits(root)
	if status.Detached && status.HasCommits {
		if short, err := mustRun(root, defaultTimeout, "rev-parse", "--short", "HEAD"); err == nil {
			status.Branch = strings.TrimSpace(short)
		}
	}
	if status.Branch == "" {
		status.Branch = "HEAD"
	}
	if names, err := remotes(root); err == nil {
		status.Remote = preferredRemote(names)
	}
	return status, nil
}

func parseBranchHeader(status *Status, header string) {
	header = strings.TrimSpace(header)
	for _, prefix := range []string{"No commits yet on ", "Initial commit on "} {
		if strings.HasPrefix(header, prefix) {
			status.Branch = strings.TrimSpace(strings.TrimPrefix(header, prefix))
			return
		}
	}
	if strings.HasPrefix(header, "HEAD (no branch)") {
		status.Detached = true
		status.Branch = "HEAD"
		return
	}
	names := header
	if idx := strings.Index(header, " ["); idx >= 0 {
		names = header[:idx]
		info := strings.TrimSuffix(strings.TrimSpace(header[idx+2:]), "]")
		info = strings.TrimPrefix(info, "[")
		for _, part := range strings.Split(info, ",") {
			part = strings.TrimSpace(part)
			switch {
			case strings.HasPrefix(part, "ahead "):
				status.Ahead, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(part, "ahead ")))
			case strings.HasPrefix(part, "behind "):
				status.Behind, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(part, "behind ")))
			}
		}
	}
	if idx := strings.Index(names, "..."); idx >= 0 {
		status.Branch = strings.TrimSpace(names[:idx])
		status.Upstream = strings.TrimSpace(names[idx+3:])
		return
	}
	status.Branch = strings.TrimSpace(names)
}

func parseFileLine(status *Status, line string) {
	x, y := line[0], line[1]
	path := line[3:]
	if strings.HasPrefix(line, "?? ") {
		x, y = '?', '?'
	}
	oldPath := ""
	if (x == 'R' || x == 'C') && strings.Contains(path, " -> ") {
		parts := strings.SplitN(path, " -> ", 2)
		oldPath, path = parts[0], parts[1]
	}
	status.Files = append(status.Files, FileStatus{
		Path:      path,
		OldPath:   oldPath,
		Index:     string(x),
		Worktree:  string(y),
		Staged:    x != ' ' && x != '?' && x != '!',
		Untracked: x == '?' && y == '?',
		Conflict:  conflictCode(x, y),
	})
}

func conflictCode(x, y byte) bool {
	switch string([]byte{x, y}) {
	case "DD", "AU", "UD", "UA", "DU", "AA", "UU":
		return true
	}
	return false
}

func cleanPaths(root string, paths []string) ([]string, error) {
	out := make([]string, 0, len(paths))
	seen := map[string]bool{}
	for _, raw := range paths {
		if strings.HasPrefix(strings.TrimSpace(raw), ":") {
			return nil, apperr.BadRequest("invalid path")
		}
		rel, err := fsx.CleanRelative(raw)
		if err != nil {
			return nil, apperr.BadRequest("invalid path")
		}
		if rel == "" {
			return nil, apperr.BadRequest("path is required")
		}
		if _, err := fsx.Resolve(root, rel); err != nil {
			return nil, apperr.BadRequest("invalid path")
		}
		if seen[rel] {
			continue
		}
		seen[rel] = true
		out = append(out, rel)
	}
	if len(out) == 0 {
		return nil, apperr.BadRequest("at least one path is required")
	}
	if len(out) > maxPaths {
		return nil, apperr.BadRequest("too many paths")
	}
	return out, nil
}

func isUntracked(root, rel string) bool {
	_, err := run(root, defaultTimeout, "--literal-pathspecs", "ls-files", "--error-unmatch", "--", rel)
	return err != nil
}

func GetDiff(root, path string, staged bool) (*Diff, error) {
	if !IsRepo(root) {
		return nil, apperr.BadRequest("not a git repository")
	}
	if strings.HasPrefix(strings.TrimSpace(path), ":") {
		return nil, apperr.BadRequest("invalid path")
	}
	clean, err := fsx.CleanRelative(path)
	if err != nil || clean == "" {
		return nil, apperr.BadRequest("invalid path")
	}
	if _, err := fsx.Resolve(root, clean); err != nil {
		return nil, apperr.BadRequest("invalid path")
	}
	out := &Diff{Path: clean, Staged: staged}
	if !staged && isUntracked(root, clean) {
		out.Untracked = true
		text, truncated, err := untrackedDiff(root, clean)
		if err != nil {
			return nil, err
		}
		out.Text = text
		out.Truncated = truncated
		return out, nil
	}
	args := []string{"--literal-pathspecs", "-c", "core.quotepath=false", "diff", "--no-color", "--no-ext-diff"}
	if staged {
		args = append(args, "--cached")
	}
	args = append(args, "--", clean)
	text, err := mustRun(root, defaultTimeout, args...)
	if err != nil {
		return nil, err
	}
	out.Text, out.Truncated = limitText(text, maxDiffBytes)
	return out, nil
}

func untrackedDiff(root, rel string) (string, bool, error) {
	full, err := fsx.Resolve(root, rel)
	if err != nil {
		return "", false, apperr.BadRequest("invalid path")
	}
	st, err := os.Stat(full)
	if err != nil {
		return "", false, apperr.BadRequest("file not found")
	}
	if st.IsDir() {
		return "Directory is untracked.", false, nil
	}
	if st.Size() > fsx.MaxReadBytes {
		return fmt.Sprintf("File is too large to preview (%d bytes).", st.Size()), true, nil
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return "", false, apperr.BadRequest("cannot read file: %v", err)
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return "Binary file — diff not available.", false, nil
	}
	truncated := false
	if len(data) > maxDiffBytes {
		data = data[:maxDiffBytes]
		truncated = true
	}
	content := strings.ReplaceAll(string(data), "\r\n", "\n")
	content = strings.TrimSuffix(content, "\n")
	lines := []string{}
	if content != "" {
		lines = strings.Split(content, "\n")
	}
	var b strings.Builder
	b.WriteString("diff --git a/" + rel + " b/" + rel + "\n")
	b.WriteString("new file\n")
	b.WriteString("--- /dev/null\n")
	b.WriteString("+++ b/" + rel + "\n")
	fmt.Fprintf(&b, "@@ -0,0 +1,%d @@\n", len(lines))
	for _, line := range lines {
		b.WriteString("+" + line + "\n")
	}
	return b.String(), truncated, nil
}

func limitText(text string, limit int) (string, bool) {
	if len(text) <= limit {
		return text, false
	}
	cut := text[:limit]
	if idx := strings.LastIndexByte(cut, '\n'); idx > 0 {
		cut = cut[:idx+1]
	}
	return strings.ToValidUTF8(cut, ""), true
}

func Stage(root string, paths []string) error {
	if !IsRepo(root) {
		return apperr.BadRequest("not a git repository")
	}
	clean, err := cleanPaths(root, paths)
	if err != nil {
		return err
	}
	args := append([]string{"--literal-pathspecs", "add", "-A", "--"}, clean...)
	_, err = mustRun(root, defaultTimeout, args...)
	return err
}

func Unstage(root string, paths []string) error {
	if !IsRepo(root) {
		return apperr.BadRequest("not a git repository")
	}
	clean, err := cleanPaths(root, paths)
	if err != nil {
		return err
	}
	if hasCommits(root) {
		args := append([]string{"--literal-pathspecs", "reset", "-q", "HEAD", "--"}, clean...)
		_, err = mustRun(root, defaultTimeout, args...)
		return err
	}
	args := append([]string{"--literal-pathspecs", "rm", "-r", "--cached", "-q", "--ignore-unmatch", "--"}, clean...)
	_, err = mustRun(root, defaultTimeout, args...)
	return err
}

// Discard restores tracked files with unstaged modifications from the index.
// Untracked files are never deleted.
func Discard(root string, paths []string) error {
	if !IsRepo(root) {
		return apperr.BadRequest("not a git repository")
	}
	clean, err := cleanPaths(root, paths)
	if err != nil {
		return err
	}
	for _, rel := range clean {
		if isUntracked(root, rel) {
			return apperr.BadRequest("cannot discard untracked file: %s", rel)
		}
	}
	args := append([]string{"--literal-pathspecs", "checkout", "--"}, clean...)
	_, err = mustRun(root, defaultTimeout, args...)
	return err
}

func Commit(root, message string) (string, error) {
	if !IsRepo(root) {
		return "", apperr.BadRequest("not a git repository")
	}
	message = strings.TrimSpace(message)
	if message == "" {
		return "", apperr.BadRequest("commit message is required")
	}
	if len(message) > 10000 {
		return "", apperr.BadRequest("commit message is too long")
	}
	status, err := GetStatus(root)
	if err != nil {
		return "", err
	}
	staged := false
	for _, file := range status.Files {
		if file.Staged {
			staged = true
			break
		}
	}
	if !staged {
		return "", apperr.BadRequest("no staged changes to commit")
	}
	if !hasIdentity(root) {
		return "", apperr.BadRequest(`git user identity is not configured — run: git config --global user.name "Your Name" and git config --global user.email "you@example.com"`)
	}
	if _, err := mustRun(root, commitTimeout, "commit", "-m", message); err != nil {
		return "", err
	}
	short, err := mustRun(root, defaultTimeout, "rev-parse", "--short", "HEAD")
	if err != nil {
		return "", nil
	}
	return strings.TrimSpace(short), nil
}

func GetLog(root string, limit int) ([]CommitInfo, error) {
	commits := []CommitInfo{}
	if !IsRepo(root) || !hasCommits(root) {
		return commits, nil
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > maxLogEntries {
		limit = maxLogEntries
	}
	out, err := mustRun(root, defaultTimeout,
		"-c", "core.quotepath=false",
		"log", "-n", strconv.Itoa(limit), "--format=%H%x1f%h%x1f%an%x1f%aI%x1f%D%x1f%s",
	)
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\x1f", 6)
		if len(parts) < 6 {
			continue
		}
		commits = append(commits, CommitInfo{
			Hash:      parts[0],
			ShortHash: parts[1],
			Author:    parts[2],
			Date:      parts[3],
			Refs:      strings.TrimSpace(parts[4]),
			Subject:   parts[5],
		})
	}
	return commits, nil
}

func GetBranches(root string) ([]Branch, error) {
	branches := []Branch{}
	if !IsRepo(root) {
		return branches, nil
	}
	out, err := mustRun(root, defaultTimeout, "branch", "--format=%(HEAD)%x1f%(refname:short)")
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\x1f", 2)
		if len(parts) != 2 || parts[1] == "" {
			continue
		}
		branches = append(branches, Branch{Name: parts[1], Current: strings.HasPrefix(parts[0], "*")})
	}
	sort.SliceStable(branches, func(i, j int) bool { return branches[i].Name < branches[j].Name })
	return branches, nil
}

func validBranchName(name string) bool {
	if name == "" || len(name) > 200 || name == "@" ||
		strings.HasPrefix(name, "-") || strings.HasSuffix(name, "/") ||
		strings.HasSuffix(name, ".") || strings.HasSuffix(name, ".lock") ||
		strings.Contains(name, "..") || strings.Contains(name, "//") ||
		strings.Contains(name, "@{") {
		return false
	}
	for _, r := range name {
		if r <= 0x20 || r == 0x7f || strings.ContainsRune(`~^:?*[\`, r) {
			return false
		}
	}
	return true
}

func Checkout(root, branch string, create bool) error {
	if !IsRepo(root) {
		return apperr.BadRequest("not a git repository")
	}
	name := strings.TrimSpace(branch)
	if !validBranchName(name) {
		return apperr.BadRequest("invalid branch name")
	}
	args := []string{"checkout"}
	if create {
		args = append(args, "-b")
	}
	args = append(args, name)
	_, err := mustRun(root, commitTimeout, args...)
	return err
}

func Push(root string) (string, error) {
	if !IsRepo(root) {
		return "", apperr.BadRequest("not a git repository")
	}
	status, err := GetStatus(root)
	if err != nil {
		return "", err
	}
	if status.Detached {
		return "", apperr.BadRequest("cannot push from a detached HEAD")
	}
	names, err := remotes(root)
	if err != nil {
		return "", err
	}
	remote := preferredRemote(names)
	if remote == "" {
		return "", apperr.BadRequest("no git remote configured")
	}
	args := []string{"push"}
	if status.Upstream == "" {
		if status.Branch == "" || status.Branch == "HEAD" {
			return "", apperr.BadRequest("cannot determine current branch")
		}
		args = append(args, "-u", remote, status.Branch)
	}
	out, err := mustRun(root, networkTimeout, args...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func Pull(root string) (string, error) {
	if !IsRepo(root) {
		return "", apperr.BadRequest("not a git repository")
	}
	status, err := GetStatus(root)
	if err != nil {
		return "", err
	}
	if status.Detached {
		return "", apperr.BadRequest("cannot pull on a detached HEAD")
	}
	args := []string{"pull", "--no-edit"}
	if status.Upstream == "" {
		names, err := remotes(root)
		if err != nil {
			return "", err
		}
		remote := preferredRemote(names)
		if remote == "" {
			return "", apperr.BadRequest("no git remote configured")
		}
		if status.Branch == "" || status.Branch == "HEAD" {
			return "", apperr.BadRequest("cannot determine current branch")
		}
		args = append(args, remote, status.Branch)
	}
	out, err := mustRun(root, networkTimeout, args...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}
