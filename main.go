package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/cvabm/git-watch-go/internal/config"
	"github.com/cvabm/git-watch-go/internal/console"
	"github.com/cvabm/git-watch-go/internal/gitrepo"
	"github.com/cvabm/git-watch-go/internal/popup"
	"github.com/cvabm/git-watch-go/internal/ui"
	"github.com/cvabm/git-watch-go/internal/watch"
	"golang.org/x/sys/windows"
)

func main() {
	once := flag.Bool("once", false, "按已保存配置检查一次后退出")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Git Watch\n")
		fmt.Fprintf(os.Stderr, "  git-watch-go           打开窗口并定时检查\n")
		fmt.Fprintf(os.Stderr, "  git-watch-go --once    按已保存配置检查一次后退出\n")
	}
	flag.Parse()

	if *once {
		console.Ensure()
		os.Exit(runOnce())
	}

	mutex, alreadyRunning := acquireSingleInstance()
	if alreadyRunning {
		activateExistingWindow()
		os.Exit(0)
	}
	if mutex != 0 {
		defer windows.CloseHandle(mutex)
	}

	if err := ui.Run(); err != nil {
		console.Ensure()
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runOnce() int {
	cfg := config.Load()
	if len(cfg.Repos) == 0 {
		fmt.Fprintln(os.Stderr, "还没有添加仓库。先运行 git-watch-go 添加目录。")
		return 1
	}

	engine := watch.New(cfg)
	notices := engine.Check()
	for _, result := range engine.Snapshot().Results {
		fmt.Printf("%s  %s  %s\n", result.Name, result.Branch, result.Message)
		fmt.Printf("  本地提交 %s\n", gitrepo.FormatCommit(result.LocalSHA, result.LocalTime))
		fmt.Printf("  远端 %s\n", gitrepo.FormatCommit(result.RemoteSHA, result.RemoteTime))
		if result.RemoteSubject != "" {
			fmt.Printf("  %s\n", result.RemoteSubject)
		}
	}
	if len(notices) == 0 {
		return 0
	}
	for _, notice := range notices {
		popup.Show(notice.Title, notice.Body)
	}
	popup.Wait(12 * time.Second)
	return 0
}
