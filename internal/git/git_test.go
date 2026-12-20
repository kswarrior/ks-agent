package git

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupIdentity(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_AUTHOR_NAME", "Test User")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test User")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
}

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestStatusStageCommitAndHistory(t *testing.T) {
	setupIdentity(t)
	root := t.TempDir()

	status, err := GetStatus(root)
	if err != nil {
		t.Fatal(err)
	}
	if status.IsRepo {
		t.Fatal("expected non-repo status")
	}
	if err := Init(root); err != nil {
		t.Fatal(err)
	}
	if err := Init(root); err == nil {
		t.Fatal("expected error when initializing twice")
	}

	writeFile(t, root, "hello.txt", "hello\n")
	writeFile(t, root, "dir/nested.txt", "nested\n")

	status, err = GetStatus(root)
	if err != nil {
		t.Fatal(err)
	}
	if !status.IsRepo || status.Branch == "" {
		t.Fatalf("unexpected status: %+v", status)
	}
	if status.HasCommits {
		t.Fatal("expected no commits yet")
	}
	if len(status.Files) != 2 {
		t.Fatalf("expected 2 untracked files, got %+v", status.Files)
	}
	for _, file := range status.Files {
		if !file.Untracked || file.Staged {
			t.Fatalf("expected untracked file, got %+v", file)
		}
	}

	if _, err := Commit(root, "nothing staged"); err == nil {
		t.Fatal("expected error committing without staged changes")
	}

	if err := Stage(root, []string{"hello.txt", "dir/nested.txt"}); err != nil {
		t.Fatal(err)
	}
	status, err = GetStatus(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range status.Files {
		if !file.Staged || file.Untracked {
			t.Fatalf("expected staged file, got %+v", file)
		}
	}

	if err := Unstage(root, []string{"hello.txt"}); err != nil {
		t.Fatal(err)
	}
	status, err = GetStatus(root)
	if err != nil {
		t.Fatal(err)
	}
	staged := 0
	for _, file := range status.Files {
		if file.Staged {
			staged++
		}
		if file.Path == "hello.txt" && !file.Untracked {
			t.Fatal("unstaged new file should be untracked again")
		}
	}
	if staged != 1 {
		t.Fatalf("expected 1 staged file, got %+v", status.Files)
	}

	if err := Stage(root, []string{"hello.txt"}); err != nil {
		t.Fatal(err)
	}
	hash, err := Commit(root, "Initial commit")
	if err != nil {
		t.Fatal(err)
	}
	if hash == "" {
		t.Fatal("expected commit hash")
	}

	status, err = GetStatus(root)
	if err != nil {
		t.Fatal(err)
	}
	if !status.HasCommits || len(status.Files) != 0 {
		t.Fatalf("expected clean repo with commits, got %+v", status)
	}

	commits, err := GetLog(root, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 1 || commits[0].Subject != "Initial commit" || commits[0].Author != "Test User" {
		t.Fatalf("unexpected log: %+v", commits)
	}

	branches, err := GetBranches(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(branches) != 1 || !branches[0].Current {
		t.Fatalf("unexpected branches: %+v", branches)
	}

	if err := Checkout(root, "feature/demo", true); err != nil {
		t.Fatal(err)
	}
	status, err = GetStatus(root)
	if err != nil {
		t.Fatal(err)
	}
	if status.Branch != "feature/demo" {
		t.Fatalf("expected feature/demo branch, got %q", status.Branch)
	}
	branches, err = GetBranches(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(branches) != 2 {
		t.Fatalf("expected 2 branches, got %+v", branches)
	}
	if err := Checkout(root, "does-not-exist", false); err == nil {
		t.Fatal("expected checkout failure for missing branch")
	}
}

func TestDiffDiscardAndPushWithoutRemote(t *testing.T) {
	setupIdentity(t)
	root := t.TempDir()
	if err := Init(root); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "app.txt", "one\ntwo\n")
	if err := Stage(root, []string{"app.txt"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Commit(root, "Add app"); err != nil {
		t.Fatal(err)
	}

	writeFile(t, root, "app.txt", "one\nchanged\n")
	diff, err := GetDiff(root, "app.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	if diff.Staged || diff.Untracked {
		t.Fatalf("unexpected diff flags: %+v", diff)
	}
	if !strings.Contains(diff.Text, "-two") || !strings.Contains(diff.Text, "+changed") {
		t.Fatalf("unexpected diff output:\n%s", diff.Text)
	}

	writeFile(t, root, "new.txt", "brand new\n")
	untracked, err := GetDiff(root, "new.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	if !untracked.Untracked || !strings.Contains(untracked.Text, "+brand new") {
		t.Fatalf("unexpected untracked diff: %+v", untracked)
	}

	if err := Discard(root, []string{"new.txt"}); err == nil {
		t.Fatal("expected discard to refuse untracked file")
	}
	if _, err := os.Stat(filepath.Join(root, "new.txt")); err != nil {
		t.Fatal("untracked file should not have been deleted")
	}

	if err := Discard(root, []string{"app.txt"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "app.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "one\ntwo\n" {
		t.Fatalf("expected file restored, got %q", string(data))
	}

	if _, err := Push(root); err == nil {
		t.Fatal("expected push without remote to fail")
	}
}

func TestValidation(t *testing.T) {
	setupIdentity(t)
	root := t.TempDir()

	if err := Stage(root, []string{"a.txt"}); err == nil {
		t.Fatal("expected stage to fail outside a repo")
	}
	if err := Init(root); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "a.txt", "a\n")
	if err := Stage(root, nil); err == nil {
		t.Fatal("expected stage with no paths to fail")
	}
	if err := Stage(root, []string{"../outside.txt"}); err == nil {
		t.Fatal("expected path escape to be rejected")
	}
	if err := Stage(root, []string{":(top)a.txt"}); err == nil {
		t.Fatal("expected pathspec magic to be rejected")
	}
	if err := Checkout(root, "-b", false); err == nil {
		t.Fatal("expected invalid branch name to be rejected")
	}
	if err := Checkout(root, "bad..name", true); err == nil {
		t.Fatal("expected invalid branch name to be rejected")
	}
	if _, err := Commit(root, "   "); err == nil {
		t.Fatal("expected empty commit message to be rejected")
	}
}
