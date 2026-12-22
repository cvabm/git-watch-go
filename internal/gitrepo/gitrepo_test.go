package gitrepo

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDetectsRemoteUpdate(t *testing.T) {
	root := t.TempDir()
	origin := filepath.Join(root, "origin")
	clone := filepath.Join(root, "clone")
	if err := os.MkdirAll(origin, 0o755); err != nil {
		t.Fatal(err)
	}
	initRepo(t, origin)
	runGit(t, root, "clone", origin, clone)

	writeFile(t, filepath.Join(origin, "README.md"), "two\n")
	runGit(t, origin, "add", "README.md")
	runGit(t, origin, "commit", "-m", "update")

	first := Check(clone, "")
	if first.State != StateBehind {
		t.Fatalf("first state = %s, message = %s", first.State, first.Message)
	}
	if first.Behind != 1 {
		t.Fatalf("first behind = %d", first.Behind)
	}
	if !first.ShouldNotify {
		t.Fatal("first check should notify")
	}
	if first.LocalTime == "" || first.RemoteTime == "" {
		t.Fatalf("missing commit time: local=%q remote=%q", first.LocalTime, first.RemoteTime)
	}

	second := Check(clone, first.RemoteSHA)
	if second.Behind != 1 {
		t.Fatalf("second behind = %d", second.Behind)
	}
	if second.ShouldNotify {
		t.Fatal("same remote sha should not notify again")
	}

	writeFile(t, filepath.Join(origin, "README.md"), "three\n")
	runGit(t, origin, "add", "README.md")
	runGit(t, origin, "commit", "-m", "update again")

	third := Check(clone, first.RemoteSHA)
	if third.State != StateBehind {
		t.Fatalf("third state = %s, message = %s", third.State, third.Message)
	}
	if third.Behind < 2 {
		t.Fatalf("third behind = %d", third.Behind)
	}
	if !third.ShouldNotify {
		t.Fatal("new remote sha should notify")
	}
}

func TestDetectsOtherBranchUpdate(t *testing.T) {
	root := t.TempDir()
	origin := filepath.Join(root, "origin")
	clone := filepath.Join(root, "clone")
	if err := os.MkdirAll(origin, 0o755); err != nil {
		t.Fatal(err)
	}
	initRepo(t, origin)
	runGit(t, origin, "checkout", "-b", "dev")
	writeFile(t, filepath.Join(origin, "README.md"), "dev\n")
	runGit(t, origin, "add", "README.md")
	runGit(t, origin, "commit", "-m", "dev init")
	runGit(t, origin, "checkout", "main")
	runGit(t, root, "clone", origin, clone)
	runGit(t, clone, "checkout", "dev")

	runGit(t, origin, "checkout", "main")
	writeFile(t, filepath.Join(origin, "README.md"), "main update\n")
	runGit(t, origin, "add", "README.md")
	runGit(t, origin, "commit", "-m", "main update")
	runGit(t, origin, "checkout", "dev")

	result := Check(clone, "")
	if result.State != StateBehind {
		t.Fatalf("state = %s, message = %s", result.State, result.Message)
	}
	if result.Behind != 0 {
		t.Fatalf("current branch behind = %d", result.Behind)
	}
	if !strings.Contains(result.Message, "main 落后") {
		t.Fatalf("message = %s", result.Message)
	}
	if !result.ShouldNotify {
		t.Fatal("other branch update should notify")
	}

	again := Check(clone, result.NotifyKey)
	if again.ShouldNotify {
		t.Fatal("same other-branch sha should not notify again")
	}
}

func TestPullFastForward(t *testing.T) {
	root := t.TempDir()
	origin := filepath.Join(root, "origin")
	clone := filepath.Join(root, "clone")
	if err := os.MkdirAll(origin, 0o755); err != nil {
		t.Fatal(err)
	}
	initRepo(t, origin)
	runGit(t, root, "clone", origin, clone)

	writeFile(t, filepath.Join(origin, "README.md"), "two\n")
	runGit(t, origin, "add", "README.md")
	runGit(t, origin, "commit", "-m", "update")

	if err := PullFastForward(clone); err != nil {
		t.Fatal(err)
	}
	after := Check(clone, "")
	if after.Behind != 0 || after.State != StateUpToDate {
		t.Fatalf("after pull state=%s behind=%d message=%s", after.State, after.Behind, after.Message)
	}
}

func TestPullRejectsDirtyAndDiverged(t *testing.T) {
	root := t.TempDir()
	origin := filepath.Join(root, "origin")
	clone := filepath.Join(root, "clone")
	if err := os.MkdirAll(origin, 0o755); err != nil {
		t.Fatal(err)
	}
	initRepo(t, origin)
	runGit(t, root, "clone", origin, clone)

	writeFile(t, filepath.Join(origin, "README.md"), "remote\n")
	runGit(t, origin, "add", "README.md")
	runGit(t, origin, "commit", "-m", "remote update")

	writeFile(t, filepath.Join(clone, "local.txt"), "dirty\n")
	if err := PullFastForward(clone); err == nil {
		t.Fatal("dirty worktree should refuse pull")
	}

	if err := os.Remove(filepath.Join(clone, "local.txt")); err != nil {
		t.Fatal(err)
	}
	runGit(t, clone, "config", "user.email", "git-watch@example.com")
	runGit(t, clone, "config", "user.name", "git-watch")
	writeFile(t, filepath.Join(clone, "README.md"), "local\n")
	runGit(t, clone, "add", "README.md")
	runGit(t, clone, "commit", "-m", "local update")

	if err := PullFastForward(clone); err == nil {
		t.Fatal("diverged branch should refuse pull")
	}
}

func TestFindsNestedRepos(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "group", "demo")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	initRepo(t, nested)

	found := FindRepos(root, 3)
	if len(found) != 1 {
		t.Fatalf("found %v", found)
	}
}

func initRepo(t *testing.T, dir string) {
	t.Helper()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.email", "git-watch@example.com")
	runGit(t, dir, "config", "user.name", "git-watch")
	writeFile(t, filepath.Join(dir, "README.md"), "one\n")
	runGit(t, dir, "add", "README.md")
	runGit(t, dir, "commit", "-m", "init")
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
