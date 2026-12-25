package watch

import (
	"fmt"
	"sync"
	"time"

	"github.com/cvabm/git-watch-go/internal/config"
	"github.com/cvabm/git-watch-go/internal/gitrepo"
)

type Notice struct {
	Title string
	Body  string
}

type Snapshot struct {
	Config    config.Config
	Results   []gitrepo.Result
	Checking  bool
	Status    string
	LastCheck time.Time
}

type Engine struct {
	mu        sync.Mutex
	cfg       config.Config
	results   []gitrepo.Result
	checking  bool
	status    string
	lastCheck time.Time
	onChange  func()
}

func New(cfg config.Config) *Engine {
	results := make([]gitrepo.Result, 0, len(cfg.Repos))
	for _, repo := range cfg.Repos {
		results = append(results, gitrepo.Result{
			Path:      repo.Path,
			Name:      config.DisplayName(repo.Path),
			RemoteSHA: repo.LastRemoteSHA,
			Behind:    repo.LastBehind,
			State:     gitrepo.StateUnknown,
			Message:   "尚未检查",
		})
	}
	return &Engine{
		cfg:     cfg,
		results: results,
		status:  "准备就绪",
	}
}

func (e *Engine) SetOnChange(fn func()) {
	e.mu.Lock()
	e.onChange = fn
	e.mu.Unlock()
}

func (e *Engine) Snapshot() Snapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.snapshotLocked()
}

func (e *Engine) Due() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.checking || len(e.cfg.Repos) == 0 {
		return false
	}
	if e.lastCheck.IsZero() {
		return true
	}
	return time.Since(e.lastCheck) >= time.Duration(e.cfg.IntervalSecs)*time.Second
}

func (e *Engine) Check() []Notice {
	e.mu.Lock()
	if e.checking {
		e.mu.Unlock()
		return nil
	}
	if len(e.cfg.Repos) == 0 {
		e.status = "请先添加 Git 仓库"
		e.lastCheck = time.Now()
		e.mu.Unlock()
		e.emit()
		return nil
	}

	e.checking = true
	e.status = "正在检查远端…"
	repos := append([]config.Repo(nil), e.cfg.Repos...)
	for i := range e.results {
		e.results[i].State = gitrepo.StateChecking
		e.results[i].Message = "检查中"
	}
	e.mu.Unlock()
	e.emit()

	e.checkAll(repos)
	e.mu.Lock()
	results := append([]gitrepo.Result(nil), e.results...)
	e.mu.Unlock()
	notices := e.apply(results)
	return notices
}

func (e *Engine) AddPaths(paths []string) int {
	e.mu.Lock()
	added := 0
	for _, path := range paths {
		if e.cfg.AddRepo(path) {
			added++
			normalized := config.NormalizePath(path)
			e.results = append(e.results, gitrepo.Result{
				Path:    normalized,
				Name:    config.DisplayName(normalized),
				State:   gitrepo.StateUnknown,
				Message: "尚未检查",
			})
		}
	}
	if added > 0 {
		e.status = fmt.Sprintf("已添加 %d 个仓库", added)
		_ = config.Save(e.cfg)
	} else {
		e.status = "没有新增仓库"
	}
	e.mu.Unlock()
	e.emit()
	return added
}

func (e *Engine) Remove(path string) {
	e.mu.Lock()
	name := config.DisplayName(path)
	e.cfg.RemoveRepo(path)
	kept := e.results[:0]
	for _, result := range e.results {
		if !config.SamePath(result.Path, path) {
			kept = append(kept, result)
		}
	}
	e.results = kept
	e.status = "已移除 " + name
	_ = config.Save(e.cfg)
	e.mu.Unlock()
	e.emit()
}

func (e *Engine) SetInterval(secs int) {
	e.mu.Lock()
	e.cfg.IntervalSecs = config.NormalizeInterval(secs)
	_ = config.Save(e.cfg)
	e.mu.Unlock()
	e.emit()
}

func (e *Engine) SetNotify(enabled bool) {
	e.mu.Lock()
	e.cfg.Notify = enabled
	_ = config.Save(e.cfg)
	e.mu.Unlock()
	e.emit()
}

func (e *Engine) SetStatus(status string) {
	e.mu.Lock()
	e.status = status
	e.mu.Unlock()
	e.emit()
}

func (e *Engine) Pull(path string) error {
	path = config.NormalizePath(path)
	e.mu.Lock()
	if e.checking {
		e.mu.Unlock()
		return fmt.Errorf("正在检查，请稍后再拉取")
	}
	if e.cfg.Repo(path) == nil {
		e.mu.Unlock()
		return fmt.Errorf("请先选择一个仓库")
	}
	e.checking = true
	e.status = "正在拉取 " + config.DisplayName(path) + "…"
	prevNotified := ""
	if repo := e.cfg.Repo(path); repo != nil {
		prevNotified = repo.LastNotifiedSHA
	}
	for i := range e.results {
		if config.SamePath(e.results[i].Path, path) {
			e.results[i].State = gitrepo.StateChecking
			e.results[i].Message = "正在拉取"
		}
	}
	e.mu.Unlock()
	e.emit()

	pullErr := gitrepo.PullFastForward(path)
	result := gitrepo.CheckNoFetch(path, prevNotified)

	e.mu.Lock()
	for i := range e.results {
		if config.SamePath(e.results[i].Path, path) {
			e.results[i] = result
			break
		}
	}
	if repo := e.cfg.Repo(path); repo != nil && result.State != gitrepo.StateError {
		repo.LastRemoteSHA = result.RemoteSHA
		repo.LastBehind = result.Behind
	}
	_ = config.Save(e.cfg)
	e.checking = false
	if pullErr != nil {
		e.status = pullErr.Error()
	} else {
		e.status = config.DisplayName(path) + " 已快进到远端"
	}
	e.mu.Unlock()
	e.emit()
	return pullErr
}

func (e *Engine) LastBrowseDir() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cfg.LastBrowseDir
}

func (e *Engine) SetLastBrowseDir(path string) {
	path = config.NormalizePath(path)
	if path == "" {
		return
	}
	e.mu.Lock()
	e.cfg.LastBrowseDir = path
	_ = config.Save(e.cfg)
	e.mu.Unlock()
}

func (e *Engine) apply(results []gitrepo.Result) []Notice {
	e.mu.Lock()
	var notices []Notice
	behind := 0
	errors := 0
	for _, result := range results {
		if repo := e.cfg.Repo(result.Path); repo != nil {
			if result.State != gitrepo.StateError {
				repo.LastRemoteSHA = result.RemoteSHA
				repo.LastBehind = result.Behind
			}
			if result.ShouldNotify {
				notices = append(notices, Notice{
					Title: result.Name + " 有远端更新",
					Body:  notifyDetail(result),
				})
				if result.NotifyKey != "" {
					repo.LastNotifiedSHA = result.NotifyKey
				} else {
					repo.LastNotifiedSHA = result.RemoteSHA
				}
			}
		}
		if result.State == gitrepo.StateBehind {
			behind++
		}
		if result.State == gitrepo.StateError {
			errors++
		}
	}
	_ = config.Save(e.cfg)
	e.results = results
	e.checking = false
	e.lastCheck = time.Now()
	switch {
	case len(notices) > 0:
		e.status = fmt.Sprintf("%d 个仓库有远端更新，已弹出右下角通知", behind)
	case behind > 0:
		e.status = fmt.Sprintf("%d 个仓库有远端更新", behind)
	case errors > 0:
		e.status = fmt.Sprintf("检查完成，%d 个仓库失败", errors)
	default:
		e.status = "全部已同步"
	}
	notify := e.cfg.Notify
	e.mu.Unlock()
	e.emit()
	if !notify {
		return nil
	}
	return notices
}

func (e *Engine) snapshotLocked() Snapshot {
	results := append([]gitrepo.Result(nil), e.results...)
	cfg := e.cfg
	cfg.Repos = append([]config.Repo(nil), e.cfg.Repos...)
	return Snapshot{
		Config:    cfg,
		Results:   results,
		Checking:  e.checking,
		Status:    e.status,
		LastCheck: e.lastCheck,
	}
}

func (e *Engine) emit() {
	e.mu.Lock()
	fn := e.onChange
	e.mu.Unlock()
	if fn != nil {
		fn()
	}
}

const maxConcurrentChecks = 8

// checkAll checks every repo concurrently (bounded) and writes each result into
// e.results as soon as it is ready, so the UI updates per repo instead of
// waiting for the slowest one.
func (e *Engine) checkAll(repos []config.Repo) {
	limit := len(repos)
	if limit > maxConcurrentChecks {
		limit = maxConcurrentChecks
	}
	if limit < 1 {
		return
	}
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	for _, repo := range repos {
		wg.Add(1)
		go func(repo config.Repo) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			result := gitrepo.Check(repo.Path, repo.LastNotifiedSHA)
			e.mu.Lock()
			for i := range e.results {
				if config.SamePath(e.results[i].Path, result.Path) {
					e.results[i] = result
					break
				}
			}
			e.mu.Unlock()
			e.emit()
		}(repo)
	}
	wg.Wait()
}

func notifyDetail(result gitrepo.Result) string {
	if result.RemoteSubject == "" {
		return result.Message
	}
	return result.Message + " · " + result.RemoteSubject
}
