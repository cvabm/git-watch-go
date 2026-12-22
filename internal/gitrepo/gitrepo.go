package gitrepo

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cvabm/git-watch-go/internal/config"
)

const (
	createNoWindow = 0x08000000
	cmdTimeout     = 20 * time.Second
	fetchTimeout   = 60 * time.Second
	scanDepth      = 4
)

type State string

const (
	StateUnknown  State = "unknown"
	StateChecking State = "checking"
	StateUpToDate State = "uptodate"
	StateBehind   State = "behind"
	StateError    State = "error"
)

type Result struct {
	Path          string
	Name          string
	Branch        string
	RemoteURL     string
	LocalSHA      string
	LocalTime     string
	RemoteSHA     string
	RemoteTime    string
	RemoteSubject string
	Ahead         int
	Behind        int
	State         State
	Message       string
	ShouldNotify  bool
	NotifyKey     string
}

func IsRepo(path string) bool {
	out, err := gitOutput(path, cmdTimeout, "rev-parse", "--is-inside-work-tree")
	return err == nil && strings.TrimSpace(out) == "true"
}

func Root(path string) (string, error) {
	out, err := gitOutput(path, cmdTimeout, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	return config.NormalizePath(strings.TrimSpace(out)), nil
}

func FindRepos(root string, maxDepth int) []string {
	root = config.NormalizePath(root)
	if maxDepth <= 0 {
		maxDepth = scanDepth
	}
	if IsRepo(root) {
		if repo, err := Root(root); err == nil {
			return []string{repo}
		}
		return []string{root}
	}

	var found []string
	walkRepos(root, 0, maxDepth, &found)
	return uniquePaths(found)
}

func Check(path string, prevNotified string) Result {
	path = config.NormalizePath(path)
	result := Result{
		Path:  path,
		Name:  config.DisplayName(path),
		State: StateError,
	}

	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		result.Message = "目录不存在"
		return result
	}
	if !IsRepo(path) {
		result.Message = "不是 Git 仓库"
		return result
	}

	result.Branch = gitText(path, cmdTimeout, "HEAD", "rev-parse", "--abbrev-ref", "HEAD")
	result.LocalSHA = gitText(path, cmdTimeout, "", "rev-parse", "HEAD")
	result.LocalTime = commitTime(path, "HEAD")
	result.RemoteURL = remoteURL(path)
	if result.RemoteURL == "" {
		result.Message = "没有配置远端"
		return result
	}

	if _, err := gitOutput(path, fetchTimeout, "fetch", "--all", "--prune", "--quiet"); err != nil {
		result.Message = "fetch 失败：" + err.Error()
		return result
	}

	upstream, err := resolveUpstream(path, result.Branch)
	if err != nil {
		result.Message = err.Error()
		return result
	}

	result.RemoteSHA = gitText(path, cmdTimeout, "", "rev-parse", upstream)
	if result.RemoteSHA == "" {
		result.Message = "找不到远端分支 " + upstream
		return result
	}

	result.Behind = revCount(path, "HEAD.."+upstream)
	result.Ahead = revCount(path, upstream+"..HEAD")
	result.RemoteTime = commitTime(path, upstream)
	result.RemoteSubject = gitText(path, cmdTimeout, "", "log", "-1", "--format=%h %s", upstream)

	others := otherBranchUpdates(path, result.Branch)
	result.NotifyKey = notifyKey(result.RemoteSHA, others)
	alreadyNotified := result.NotifyKey != "" && result.NotifyKey == prevNotified
	otherBehind := len(others) > 0
	result.ShouldNotify = (result.Behind > 0 || otherBehind) && !alreadyNotified

	switch {
	case result.Behind > 0:
		result.State = StateBehind
		result.Message = fmt.Sprintf("落后远端 %d 个提交", result.Behind)
	case otherBehind:
		result.State = StateBehind
		result.Message = "当前分支已同步"
	case result.Ahead > 0:
		result.State = StateUpToDate
		result.Message = fmt.Sprintf("已同步，本地超前 %d 个提交", result.Ahead)
	default:
		result.State = StateUpToDate
		result.Message = "已与远端同步"
	}
	if otherBehind {
		result.Message += "；其他分支有更新：" + formatBranchUpdates(others)
	}
	return result
}

func PullBlockReason(result Result) string {
	if strings.TrimSpace(result.Path) == "" {
		return "请先选择一个仓库"
	}
	if result.State == StateChecking {
		return "正在检查，请稍后再拉取"
	}
	if result.State == StateUnknown {
		return "请先检查这个仓库"
	}
	if result.State == StateError {
		if result.Message != "" {
			return result.Message
		}
		return "这个仓库当前无法拉取"
	}
	if result.Ahead > 0 && result.Behind > 0 {
		return result.Name + " 不能拉取：本地和远端都有新提交"
	}
	if result.Behind <= 0 {
		return result.Name + " 当前分支没有落后，无需拉取"
	}
	return ""
}

func PullFastForward(path string) error {
	path = config.NormalizePath(path)
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("目录不存在")
	}
	if !IsRepo(path) {
		return fmt.Errorf("不是 Git 仓库")
	}
	if dirty, err := worktreeDirty(path); err != nil {
		return err
	} else if dirty {
		return fmt.Errorf("工作区有未提交改动，已取消拉取")
	}

	branch := gitText(path, cmdTimeout, "HEAD", "rev-parse", "--abbrev-ref", "HEAD")
	if branch == "" || branch == "HEAD" {
		return fmt.Errorf("当前处于分离 HEAD，已取消拉取")
	}
	remote := remoteURL(path)
	if remote == "" {
		return fmt.Errorf("没有配置远端")
	}

	if _, err := gitOutput(path, fetchTimeout, "fetch", "--all", "--prune", "--quiet"); err != nil {
		return fmt.Errorf("fetch 失败：%s", err.Error())
	}

	upstream, err := resolveUpstream(path, branch)
	if err != nil {
		return err
	}
	behind := revCount(path, "HEAD.."+upstream)
	ahead := revCount(path, upstream+"..HEAD")
	switch {
	case ahead > 0 && behind > 0:
		return fmt.Errorf("本地和远端都有新提交，已分叉，已取消拉取")
	case behind <= 0 && ahead > 0:
		return fmt.Errorf("当前分支已同步，本地超前 %d 个提交", ahead)
	case behind <= 0:
		return fmt.Errorf("当前分支已经同步，无需拉取")
	}

	if _, err := gitOutput(path, fetchTimeout, "pull", "--ff-only"); err != nil {
		return fmt.Errorf("拉取失败：%s", err.Error())
	}
	return nil
}

func worktreeDirty(path string) (bool, error) {
	out, err := gitOutput(path, cmdTimeout, "status", "--porcelain")
	if err != nil {
		return false, fmt.Errorf("无法检查工作区：%s", err.Error())
	}
	return strings.TrimSpace(out) != "", nil
}

type branchUpdate struct {
	Branch    string
	RemoteSHA string
	Behind    int
}

func otherBranchUpdates(path, current string) []branchUpdate {
	out := gitText(path, cmdTimeout, "", "for-each-ref", "--format=%(refname:short)\t%(upstream:short)", "refs/heads")
	if out == "" {
		return nil
	}
	var updates []branchUpdate
	for _, line := range strings.Split(out, "\n") {
		parts := strings.Split(strings.TrimSpace(line), "\t")
		if len(parts) < 2 {
			continue
		}
		branch := strings.TrimSpace(parts[0])
		upstream := strings.TrimSpace(parts[1])
		remoteSHA := gitText(path, cmdTimeout, "", "rev-parse", upstream)
		if branch == "" || upstream == "" || remoteSHA == "" || branch == current {
			continue
		}
		behind := revCount(path, branch+".."+upstream)
		if behind <= 0 {
			continue
		}
		updates = append(updates, branchUpdate{
			Branch:    branch,
			RemoteSHA: remoteSHA,
			Behind:    behind,
		})
	}
	return updates
}

func formatBranchUpdates(updates []branchUpdate) string {
	parts := make([]string, 0, len(updates))
	for _, item := range updates {
		parts = append(parts, fmt.Sprintf("%s 落后 %d", item.Branch, item.Behind))
	}
	return strings.Join(parts, "，")
}

func notifyKey(remoteSHA string, others []branchUpdate) string {
	parts := []string{remoteSHA}
	for _, item := range others {
		parts = append(parts, item.Branch+"="+item.RemoteSHA)
	}
	return strings.Join(parts, "|")
}

func commitTime(path, rev string) string {
	return gitText(path, cmdTimeout, "", "log", "-1", "--date=format:%Y-%m-%d %H:%M:%S", "--format=%cd", rev)
}

func FormatCommit(sha, when string) string {
	text := ShortSHA(sha)
	if strings.TrimSpace(when) == "" {
		return text
	}
	return text + "  " + when
}

func ShortSHA(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	if sha == "" {
		return "-"
	}
	return sha
}

func StateLabel(state State) string {
	switch state {
	case StateUpToDate:
		return "同步"
	case StateBehind:
		return "有更新"
	case StateError:
		return "失败"
	case StateChecking:
		return "检查中"
	default:
		return "未检查"
	}
}

func remoteURL(path string) string {
	if url := gitText(path, cmdTimeout, "", "remote", "get-url", "origin"); url != "" {
		return url
	}
	remotes := gitText(path, cmdTimeout, "", "remote")
	for _, name := range strings.Split(remotes, "\n") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if url := gitText(path, cmdTimeout, "", "remote", "get-url", name); url != "" {
			return url
		}
	}
	return ""
}

func resolveUpstream(path, branch string) (string, error) {
	if upstream := gitText(path, cmdTimeout, "", "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}"); upstream != "" {
		return upstream, nil
	}
	if branch != "" && branch != "HEAD" {
		candidate := "origin/" + branch
		if _, err := gitOutput(path, cmdTimeout, "rev-parse", "--verify", candidate); err == nil {
			return candidate, nil
		}
	}
	if _, err := gitOutput(path, cmdTimeout, "rev-parse", "--verify", "origin/HEAD"); err == nil {
		return "origin/HEAD", nil
	}
	return "", fmt.Errorf("当前分支没有对应的远端分支")
}

func revCount(path, revRange string) int {
	out := gitText(path, cmdTimeout, "0", "rev-list", "--count", revRange)
	n, _ := strconv.Atoi(out)
	return n
}

func gitOutput(dir string, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GCM_INTERACTIVE=never",
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}

	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if ctx.Err() == context.DeadlineExceeded {
		return "", fmt.Errorf("操作超时")
	}
	if err != nil {
		if text == "" {
			return "", err
		}
		return "", fmt.Errorf("%s", text)
	}
	return string(out), nil
}

func walkRepos(dir string, depth, maxDepth int, found *[]string) {
	if depth > maxDepth {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if skipDir(name) {
			continue
		}
		path := filepath.Join(dir, name)
		if _, err := os.Stat(filepath.Join(path, ".git")); err == nil {
			*found = append(*found, config.NormalizePath(path))
			continue
		}
		walkRepos(path, depth+1, maxDepth, found)
	}
}

func skipDir(name string) bool {
	switch name {
	case ".git", "node_modules", "target", "dist", "build", "vendor", ".idea", ".vscode", "__pycache__":
		return true
	default:
		return false
	}
}

func uniquePaths(paths []string) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, path := range paths {
		key := strings.ToLower(path)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, path)
	}
	return out
}

func gitText(path string, timeout time.Duration, fallback string, args ...string) string {
	out, err := gitOutput(path, timeout, args...)
	if err != nil {
		return fallback
	}
	out = strings.TrimSpace(out)
	if out == "" {
		return fallback
	}
	return out
}
