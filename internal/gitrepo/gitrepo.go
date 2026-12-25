package gitrepo

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/cvabm/git-watch-go/internal/config"
)

const (
	createNoWindow = 0x08000000
	cmdTimeout     = 20 * time.Second
	fetchTimeout   = 60 * time.Second
	scanDepth      = 4
	fieldSep       = "\x1f"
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

// Check fetches the remotes and reports whether the repository is behind.
func Check(path, prevNotified string) Result {
	return check(path, prevNotified, true)
}

// CheckNoFetch reports the current state without contacting any remote. Use it
// right after a fetch or a pull has already updated the remote-tracking refs.
func CheckNoFetch(path, prevNotified string) Result {
	return check(path, prevNotified, false)
}

func check(path, prevNotified string, doFetch bool) Result {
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
	st, err := readStatus(path, false)
	if err != nil {
		result.Message = "不是 Git 仓库"
		return result
	}

	result.Branch = st.Branch
	if result.Branch == "" {
		result.Branch = "HEAD"
	}
	result.LocalSHA = st.Head
	result.RemoteURL = remoteURL(path)
	if result.RemoteURL == "" {
		result.Message = "没有配置远端"
		return result
	}

	if doFetch {
		if _, err := gitOutput(path, fetchTimeout, "fetch", "--all", "--prune", "--quiet"); err != nil {
			result.Message = "fetch 失败：" + err.Error()
			return result
		}
	}

	upstream := st.Upstream
	if upstream == "" {
		upstream, err = resolveUpstream(path, result.Branch)
		if err != nil {
			result.Message = err.Error()
			return result
		}
	}

	commits, err := showCommits(path, "HEAD", upstream)
	if err != nil {
		// The remote branch may be missing; still report what the local HEAD is.
		if local, lerr := showCommits(path, "HEAD"); lerr == nil && len(local) > 0 {
			result.LocalTime = local[0].Time
		}
		result.Message = "找不到远端分支 " + upstream
		return result
	}
	if len(commits) == 1 {
		// git show collapses identical revisions: both refs point at the same
		// commit, so local and remote details are the same.
		commits = append(commits, commits[0])
	}
	if len(commits) > 0 {
		result.LocalTime = commits[0].Time
	}
	if len(commits) > 1 {
		result.RemoteSHA = commits[1].SHA
		result.RemoteTime = commits[1].Time
		result.RemoteSubject = commits[1].Summary
	}
	if result.RemoteSHA == "" {
		result.Message = "找不到远端分支 " + upstream
		return result
	}

	result.Ahead, result.Behind = revCountBoth(path, "HEAD..."+upstream)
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
	st, err := readStatus(path, true)
	if err != nil {
		return fmt.Errorf("不是 Git 仓库")
	}
	if st.Dirty {
		return fmt.Errorf("工作区有未提交改动，已取消拉取")
	}

	branch := st.Branch
	if branch == "" {
		return fmt.Errorf("当前处于分离 HEAD，已取消拉取")
	}
	if remoteURL(path) == "" {
		return fmt.Errorf("没有配置远端")
	}

	if _, err := gitOutput(path, fetchTimeout, "fetch", "--all", "--prune", "--quiet"); err != nil {
		return fmt.Errorf("fetch 失败：%s", err.Error())
	}

	upstream := st.Upstream
	if upstream == "" {
		upstream, err = resolveUpstream(path, branch)
		if err != nil {
			return err
		}
	}
	ahead, behind := revCountBoth(path, "HEAD..."+upstream)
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

type branchStatus struct {
	Branch   string
	Head     string
	Upstream string
	Dirty    bool
}

// readStatus gets branch, upstream and HEAD in a single git call.
func readStatus(path string, untracked bool) (branchStatus, error) {
	mode := "--untracked-files=no"
	if untracked {
		mode = "--untracked-files=normal"
	}
	out, err := gitOutput(path, cmdTimeout, "status", "--porcelain=v2", "--branch", mode)
	if err != nil {
		return branchStatus{}, err
	}
	var st branchStatus
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case strings.HasPrefix(line, "# branch.oid "):
			st.Head = strings.TrimSpace(strings.TrimPrefix(line, "# branch.oid "))
		case strings.HasPrefix(line, "# branch.head "):
			st.Branch = strings.TrimSpace(strings.TrimPrefix(line, "# branch.head "))
		case strings.HasPrefix(line, "# branch.upstream "):
			st.Upstream = strings.TrimSpace(strings.TrimPrefix(line, "# branch.upstream "))
		case strings.HasPrefix(line, "#"):
		default:
			if strings.TrimSpace(line) != "" {
				st.Dirty = true
			}
		}
	}
	if st.Head == "(initial)" {
		st.Head = ""
	}
	if st.Branch == "(detached)" {
		st.Branch = ""
	}
	return st, nil
}

type commitInfo struct {
	SHA     string
	Time    string
	Summary string
}

// showCommits reads sha, commit time and subject for each revision in a single
// git call. Revisions are returned in the order they were passed.
func showCommits(path string, revs ...string) ([]commitInfo, error) {
	args := append([]string{
		"show", "-s",
		"--date=format:%Y-%m-%d %H:%M:%S",
		"--format=%H" + fieldSep + "%cd" + fieldSep + "%h %s",
	}, revs...)
	out, err := gitOutput(path, cmdTimeout, args...)
	if err != nil {
		return nil, err
	}
	var infos []commitInfo
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.SplitN(line, fieldSep, 3)
		if len(parts) < 3 {
			continue
		}
		infos = append(infos, commitInfo{SHA: parts[0], Time: parts[1], Summary: parts[2]})
	}
	return infos, nil
}

// revCountBoth returns (ahead, behind) for a symmetric range such as
// HEAD...origin/main using one rev-list call.
func revCountBoth(path, revRange string) (int, int) {
	out := gitText(path, cmdTimeout, "0\t0", "rev-list", "--left-right", "--count", revRange)
	fields := strings.Fields(out)
	if len(fields) < 2 {
		return 0, 0
	}
	ahead, _ := strconv.Atoi(fields[0])
	behind, _ := strconv.Atoi(fields[1])
	return ahead, behind
}

type branchUpdate struct {
	Branch    string
	RemoteSHA string
	Behind    int
}

// otherBranchUpdates reports local branches (other than the current one) that
// are behind their upstream. One for-each-ref call covers all branches: the
// ahead/behind counts come from %(upstream:track) and the upstream SHAs from
// the remote-tracking refs listed in the same output.
func otherBranchUpdates(path, current string) []branchUpdate {
	out, err := gitOutput(path, cmdTimeout, "for-each-ref",
		"--format=%(refname)\t%(refname:short)\t%(upstream:short)\t%(upstream:track,nobracket)\t%(objectname)",
		"refs/heads", "refs/remotes")
	if err != nil {
		return nil
	}
	type headInfo struct {
		branch   string
		upstream string
		track    string
	}
	remoteSHA := map[string]string{}
	var heads []headInfo
	for _, line := range strings.Split(out, "\n") {
		parts := strings.Split(strings.TrimRight(line, "\r"), "\t")
		if len(parts) < 5 {
			continue
		}
		full, short, upstream, track, sha := parts[0], parts[1], parts[2], parts[3], parts[4]
		switch {
		case strings.HasPrefix(full, "refs/remotes/"):
			remoteSHA[short] = sha
		case strings.HasPrefix(full, "refs/heads/"):
			heads = append(heads, headInfo{branch: short, upstream: upstream, track: track})
		}
	}
	var updates []branchUpdate
	for _, head := range heads {
		if head.branch == "" || head.upstream == "" || head.branch == current {
			continue
		}
		behind := trackBehind(head.track)
		sha := remoteSHA[head.upstream]
		if behind <= 0 || sha == "" {
			continue
		}
		updates = append(updates, branchUpdate{
			Branch:    head.branch,
			RemoteSHA: sha,
			Behind:    behind,
		})
	}
	return updates
}

// trackBehind parses the %(upstream:track,nobracket) value, e.g.
// "behind 3" or "ahead 1, behind 2".
func trackBehind(track string) int {
	for _, part := range strings.Split(track, ",") {
		part = strings.TrimSpace(part)
		if strings.HasPrefix(part, "behind ") {
			n, _ := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(part, "behind ")))
			return n
		}
	}
	return 0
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

var (
	storeCredOnce sync.Once
	storeCredOK   bool
)

// hasStoreCredentials reports whether ~/.git-credentials exists. When it does,
// git can be told to skip Git Credential Manager (a slow .NET startup on
// Windows) and read the file directly.
func hasStoreCredentials() bool {
	storeCredOnce.Do(func() {
		home, err := os.UserHomeDir()
		if err != nil {
			return
		}
		_, err = os.Stat(filepath.Join(home, ".git-credentials"))
		storeCredOK = err == nil
	})
	return storeCredOK
}

func gitOutput(dir string, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	env := append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GCM_INTERACTIVE=never",
	)
	if hasStoreCredentials() {
		// Prepend an empty helper to clear the system-level helper list, then
		// add "store". Reading ~/.git-credentials is a few milliseconds while
		// Git Credential Manager costs over a second per fetch.
		env = append(env,
			"GIT_CONFIG_COUNT=2",
			"GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0=",
			"GIT_CONFIG_KEY_1=credential.helper", "GIT_CONFIG_VALUE_1=store",
		)
	}
	cmd.Env = env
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
