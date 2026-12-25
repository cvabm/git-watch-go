package ui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/cvabm/git-watch-go/internal/config"
	"github.com/cvabm/git-watch-go/internal/gitrepo"
	"github.com/cvabm/git-watch-go/internal/popup"
	"github.com/cvabm/git-watch-go/internal/watch"
	"github.com/tailscale/walk"
	. "github.com/tailscale/walk/declarative"
)

var intervals = []struct {
	secs  int
	label string
}{
	{300, "5 分钟"},
	{600, "10 分钟"},
	{900, "15 分钟"},
	{1800, "30 分钟"},
	{3600, "60 分钟"},
}

type repoModel struct {
	walk.TableModelBase
	rows []gitrepo.Result
}

func (m *repoModel) RowCount() int { return len(m.rows) }

func (m *repoModel) Value(row, col int) any {
	item := m.rows[row]
	switch col {
	case 0:
		return item.Name
	case 1:
		return gitrepo.StateLabel(item.State)
	case 2:
		return dash(item.Branch)
	default:
		return item.Message
	}
}

type window struct {
	engine           *watch.Engine
	mw               *walk.MainWindow
	table            *walk.TableView
	model            *repoModel
	detailHint       *walk.Label
	detailName       *walk.Label
	detailMsg        *walk.Label
	detailPath       *walk.Label
	detailBranch     *walk.Label
	detailRemote     *walk.Label
	detailLocalSHA   *walk.Label
	detailLocalTime  *walk.Label
	detailRemoteSHA  *walk.Label
	detailRemoteTime *walk.Label
	detailSubject    *walk.Label
	detailDiff       *walk.Label
	detailPull       *walk.PushButton
	title            *walk.Label
	interval         *walk.ComboBox
	notify           *walk.CheckBox
	status           *walk.StatusBarItem
	checked          *walk.StatusBarItem
	appIcon          *walk.Icon
	guard            bool
	stop             chan struct{}
	check            chan struct{}
}

func Run() error {
	app, err := walk.InitApp()
	if err != nil {
		return err
	}

	w := &window{
		engine: watch.New(config.Load()),
		model:  &repoModel{},
		stop:   make(chan struct{}),
		check:  make(chan struct{}, 1),
		guard:  true,
	}
	if err := w.create(); err != nil {
		return err
	}
	w.engine.SetOnChange(func() {
		walk.App().Synchronize(w.refresh)
	})
	go w.loop()
	w.requestCheck()

	app.Run()
	close(w.stop)
	return nil
}

func (w *window) create() error {
	intervalLabels := make([]string, len(intervals))
	for i, item := range intervals {
		intervalLabels[i] = item.label
	}
	w.appIcon = loadAppIcon()

	if err := (MainWindow{
		AssignTo: &w.mw,
		Title:    "Git Watch",
		Icon:     w.appIcon,
		Font:     Font{Family: "Microsoft YaHei UI", PointSize: 9},
		MinSize:  Size{920, 600},
		Size:     Size{1040, 700},
		Layout:   VBox{Margins: Margins{Left: 14, Top: 12, Right: 14, Bottom: 10}, Spacing: 8},
		Children: []Widget{
			Composite{
				Layout: HBox{MarginsZero: true, Spacing: 8},
				Children: []Widget{
					Label{
						AssignTo: &w.title,
						Text:     "Git Watch",
						Font:     Font{Family: "Microsoft YaHei UI", PointSize: 12, Bold: true},
						MinSize:  Size{Width: 110, Height: 28},
					},
					HSpacer{},
					PushButton{Text: "添加仓库", MinSize: Size{Width: 88, Height: 28}, OnClicked: w.addRepo},
					PushButton{Text: "扫描目录", MinSize: Size{Width: 88, Height: 28}, OnClicked: w.scanDir},
					PushButton{Text: "立即检查", MinSize: Size{Width: 88, Height: 28}, OnClicked: w.requestCheck},
					PushButton{Text: "移除", MinSize: Size{Width: 72, Height: 28}, OnClicked: w.removeSelected},
					PushButton{Text: "测试通知", MinSize: Size{Width: 88, Height: 28}, OnClicked: w.testNotify},
				},
			},
			Composite{
				Layout: HBox{MarginsZero: true, Spacing: 8},
				Children: []Widget{
					Label{Text: "检查间隔", MinSize: Size{Width: 64, Height: 24}},
					ComboBox{
						AssignTo:              &w.interval,
						Model:                 intervalLabels,
						OnCurrentIndexChanged: w.intervalChanged,
						MinSize:               Size{Width: 110, Height: 24},
						MaxSize:               Size{Width: 110, Height: 28},
					},
					CheckBox{AssignTo: &w.notify, Text: "有更新时通知", MinSize: Size{Width: 120, Height: 24}, OnCheckedChanged: w.notifyChanged},
					HSpacer{},
				},
			},
			HSplitter{
				Children: []Widget{
					TableView{
						AssignTo:            &w.table,
						Model:               w.model,
						AlternatingRowBG:    true,
						LastColumnStretched: true,
						CustomHeaderHeight:  28,
						CustomRowHeight:     26,
						MinSize:             Size{Width: 500, Height: 240},
						Columns: []TableViewColumn{
							{Title: "仓库", Width: 160},
							{Title: "状态", Width: 80, StyleCell: w.styleState},
							{Title: "分支", Width: 100},
							{Title: "说明", Width: 220},
						},
						OnCurrentIndexChanged: w.showDetail,
					},
					Composite{
						Layout:  VBox{Margins: Margins{Left: 12, Top: 10, Right: 10, Bottom: 8}, Spacing: 6},
						MinSize: Size{Width: 320, Height: 240},
						Children: []Widget{
							Label{AssignTo: &w.detailHint, Text: "添加仓库后，这里会显示分支、远端和提交说明。"},
							Label{AssignTo: &w.detailName, Font: Font{Family: "Microsoft YaHei UI", PointSize: 11, Bold: true}},
							Label{AssignTo: &w.detailMsg},
							Composite{
								Layout: Grid{Columns: 3, Spacing: 8},
								Children: []Widget{
									Label{Row: 0, Column: 0, Text: "路径", MinSize: Size{Width: 72, Height: 22}},
									Label{Row: 0, Column: 1, ColumnSpan: 2, AssignTo: &w.detailPath, EllipsisMode: EllipsisPath},
									Label{Row: 1, Column: 0, Text: "分支", MinSize: Size{Width: 72, Height: 22}},
									Label{Row: 1, Column: 1, ColumnSpan: 2, AssignTo: &w.detailBranch},
									Label{Row: 2, Column: 0, Text: "远端", MinSize: Size{Width: 72, Height: 22}},
									Label{Row: 2, Column: 1, ColumnSpan: 2, AssignTo: &w.detailRemote, EllipsisMode: EllipsisEnd},
									Label{Row: 3, Column: 0, Text: "本地提交", MinSize: Size{Width: 72, Height: 22}},
									Label{Row: 3, Column: 1, AssignTo: &w.detailLocalSHA, MinSize: Size{Width: 72, Height: 22}},
									Label{Row: 3, Column: 2, AssignTo: &w.detailLocalTime},
									Label{Row: 4, Column: 0, Text: "远端提交", MinSize: Size{Width: 72, Height: 22}},
									Label{Row: 4, Column: 1, AssignTo: &w.detailRemoteSHA, MinSize: Size{Width: 72, Height: 22}},
									Label{Row: 4, Column: 2, AssignTo: &w.detailRemoteTime},
									Label{Row: 5, Column: 0, Text: "最新说明", MinSize: Size{Width: 72, Height: 22}},
									Label{Row: 5, Column: 1, ColumnSpan: 2, AssignTo: &w.detailSubject, EllipsisMode: EllipsisEnd},
									Label{Row: 6, Column: 0, Text: "差距", MinSize: Size{Width: 72, Height: 22}},
									Label{Row: 6, Column: 1, ColumnSpan: 2, AssignTo: &w.detailDiff},
								},
							},
							PushButton{
								AssignTo:  &w.detailPull,
								Text:      "拉取",
								MinSize:   Size{Width: 88, Height: 28},
								MaxSize:   Size{Width: 88, Height: 28},
								OnClicked: w.pullSelected,
							},
							VSpacer{},
						},
					},
				},
			},
		},
		StatusBarItems: []StatusBarItem{
			{AssignTo: &w.status, Width: 700, Text: "准备就绪"},
			{AssignTo: &w.checked, Width: 240, Text: "上次检查 -"},
		},
	}).Create(); err != nil {
		return err
	}
	centerMainWindow(w.mw)

	// Empty default toolbar stays visible and covers the first row.
	if tb := w.mw.ToolBar(); tb != nil {
		tb.SetVisible(false)
	}

	w.mw.SetExitOnClose(false)
	w.mw.Closing().Attach(func(canceled *bool, _ walk.CloseReason) {
		*canceled = true
		w.mw.Hide()
		w.engine.SetStatus("窗口已隐藏，程序仍在托盘里检查")
	})

	if err := w.createTray(); err != nil {
		return err
	}
	w.applySettings()
	w.refresh()
	return nil
}

func (w *window) createTray() error {
	icon := w.appIcon
	if icon == nil {
		icon = walk.IconInformation()
	}
	ni, err := walk.NewNotifyIcon()
	if err != nil {
		return err
	}
	if err := ni.SetIcon(icon); err != nil {
		return err
	}
	if err := ni.SetToolTip("Git Watch：定时检查远端更新"); err != nil {
		return err
	}
	ni.MouseDown().Attach(func(_ int, _ int, button walk.MouseButton) {
		if button == walk.LeftButton {
			w.mw.Show()
		}
	})

	openAction := walk.NewAction()
	_ = openAction.SetText("打开")
	openAction.Triggered().Attach(func() { w.mw.Show() })

	checkAction := walk.NewAction()
	_ = checkAction.SetText("立即检查")
	checkAction.Triggered().Attach(w.requestCheck)

	exitAction := walk.NewAction()
	_ = exitAction.SetText("退出")
	exitAction.Triggered().Attach(func() { walk.App().Exit(0) })

	menu := ni.ContextMenu().Actions()
	_ = menu.Add(openAction)
	_ = menu.Add(checkAction)
	_ = menu.Add(exitAction)
	return ni.SetVisible(true)
}

func (w *window) loop() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-w.stop:
			return
		case <-w.check:
			w.finishCheck(w.engine.Check())
		case <-ticker.C:
			if w.engine.Due() {
				w.finishCheck(w.engine.Check())
			}
		}
	}
}

func (w *window) requestCheck() {
	select {
	case w.check <- struct{}{}:
	default:
	}
}

func (w *window) finishCheck(notices []watch.Notice) {
	if len(notices) == 0 {
		return
	}
	walk.App().Synchronize(func() {
		for _, notice := range notices {
			popup.Show(notice.Title, notice.Body)
		}
	})
}

func (w *window) refresh() {
	snap := w.engine.Snapshot()
	selected := w.selectedPath()
	w.model.rows = snap.Results
	w.model.PublishRowsReset()
	// walk's TableView repaints on RowsReset without invalidating the ListView
	// (LVSICF_NOINVALIDATEALL), and an owner-drawn ListView only re-reads row
	// text when an item is redrawn. Without an explicit redraw the rows keep
	// showing their old text, e.g. stuck at "检查中".
	if n := len(w.model.rows); n > 0 {
		w.model.PublishRowsChanged(0, n-1)
	}
	w.restoreSelection(selected)
	if w.table != nil && w.table.CurrentIndex() < 0 && len(w.model.rows) > 0 {
		_ = w.table.SetCurrentIndex(0)
	}
	w.showDetail()
	if w.status != nil {
		_ = w.status.SetText(snap.Status)
	}
	w.updatePullButton()
	if w.checked != nil {
		label := "上次检查 -"
		if !snap.LastCheck.IsZero() {
			label = "上次检查 " + snap.LastCheck.Format("15:04:05")
		}
		_ = w.checked.SetText(label)
	}
}

func (w *window) applySettings() {
	snap := w.engine.Snapshot()
	w.guard = true
	defer func() { w.guard = false }()
	if w.interval != nil {
		_ = w.interval.SetCurrentIndex(intervalIndex(snap.Config.IntervalSecs))
	}
	if w.notify != nil {
		w.notify.SetChecked(snap.Config.Notify)
	}
}

func (w *window) addRepo() {
	path, ok := browse(w.mw, "选择 Git 仓库目录", w.browseStart())
	if !ok {
		return
	}
	w.engine.SetLastBrowseDir(path)
	root, err := gitrepo.Root(path)
	if err != nil || !gitrepo.IsRepo(path) {
		w.engine.SetStatus("所选目录不是 Git 仓库，可改用「扫描目录」")
		return
	}
	if w.engine.AddPaths([]string{root}) > 0 {
		w.requestCheck()
	}
}

func (w *window) scanDir() {
	path, ok := browse(w.mw, "选择要扫描的目录", w.browseStart())
	if !ok {
		return
	}
	w.engine.SetLastBrowseDir(path)
	found := gitrepo.FindRepos(path, 4)
	if len(found) == 0 {
		w.engine.SetStatus("这个目录下没有找到 Git 仓库")
		return
	}
	if w.engine.AddPaths(found) > 0 {
		w.requestCheck()
	}
}

func (w *window) removeSelected() {
	path := w.selectedPath()
	if path == "" {
		return
	}
	w.engine.Remove(path)
}

func (w *window) testNotify() {
	popup.Show("Git Watch", "通知测试：有远端更新时，会在屏幕右下角弹出提示。")
	w.engine.SetStatus("已在屏幕右下角弹出测试通知")
}

func (w *window) intervalChanged() {
	if w.guard || w.interval == nil {
		return
	}
	index := w.interval.CurrentIndex()
	if index < 0 || index >= len(intervals) {
		return
	}
	w.engine.SetInterval(intervals[index].secs)
}

func (w *window) notifyChanged() {
	if w.guard || w.notify == nil {
		return
	}
	w.engine.SetNotify(w.notify.Checked())
}

func (w *window) showDetail() {
	if w.detailName == nil {
		return
	}
	index := -1
	if w.table != nil {
		index = w.table.CurrentIndex()
	}
	if index < 0 || index >= len(w.model.rows) {
		w.setDetailVisible(false)
		w.updatePullButton()
		return
	}
	item := w.model.rows[index]
	w.setDetailVisible(true)
	_ = w.detailName.SetText(item.Name)
	_ = w.detailMsg.SetText(item.Message)
	_ = w.detailPath.SetText(item.Path)
	_ = w.detailBranch.SetText(dash(item.Branch))
	_ = w.detailRemote.SetText(dash(item.RemoteURL))
	_ = w.detailLocalSHA.SetText(gitrepo.ShortSHA(item.LocalSHA))
	_ = w.detailLocalTime.SetText(dash(item.LocalTime))
	_ = w.detailRemoteSHA.SetText(gitrepo.ShortSHA(item.RemoteSHA))
	_ = w.detailRemoteTime.SetText(dash(item.RemoteTime))
	_ = w.detailSubject.SetText(dash(item.RemoteSubject))
	_ = w.detailDiff.SetText(fmt.Sprintf("落后 %d · 超前 %d", item.Behind, item.Ahead))
	w.updatePullButton()
}

func (w *window) updatePullButton() {
	if w.detailPull == nil {
		return
	}
	item, ok := w.selectedResult()
	if !ok {
		w.detailPull.SetEnabled(false)
		_ = w.detailPull.SetToolTipText("请先选择一个仓库")
		return
	}
	if w.engine.Snapshot().Checking {
		w.detailPull.SetEnabled(false)
		_ = w.detailPull.SetToolTipText("正在检查，请稍后再拉取")
		return
	}
	if reason := gitrepo.PullBlockReason(item); reason != "" {
		w.detailPull.SetEnabled(false)
		_ = w.detailPull.SetToolTipText(reason)
		return
	}
	w.detailPull.SetEnabled(true)
	_ = w.detailPull.SetToolTipText("快进拉取当前分支，不会自动合并分叉")
}

func (w *window) pullSelected() {
	item, ok := w.selectedResult()
	if !ok {
		w.engine.SetStatus("请先选择一个仓库")
		return
	}
	if reason := gitrepo.PullBlockReason(item); reason != "" {
		w.engine.SetStatus(reason)
		return
	}
	path := item.Path
	go func() {
		_ = w.engine.Pull(path)
	}()
}

func (w *window) selectedResult() (gitrepo.Result, bool) {
	if w.table == nil {
		return gitrepo.Result{}, false
	}
	index := w.table.CurrentIndex()
	if index < 0 || index >= len(w.model.rows) {
		return gitrepo.Result{}, false
	}
	return w.model.rows[index], true
}

func (w *window) setDetailVisible(visible bool) {
	if w.detailHint != nil {
		w.detailHint.SetVisible(!visible)
	}
	for _, label := range []*walk.Label{
		w.detailName, w.detailMsg, w.detailPath, w.detailBranch, w.detailRemote,
		w.detailLocalSHA, w.detailLocalTime, w.detailRemoteSHA, w.detailRemoteTime,
		w.detailSubject, w.detailDiff,
	} {
		if label != nil {
			label.SetVisible(visible)
		}
	}
	if w.detailPull != nil {
		w.detailPull.SetVisible(visible)
	}
}

func (w *window) styleState(style *walk.CellStyle) {
	if style.Col() != 1 || style.Row() < 0 || style.Row() >= len(w.model.rows) {
		return
	}
	switch w.model.rows[style.Row()].State {
	case gitrepo.StateBehind:
		style.TextColor = walk.RGB(176, 112, 0)
	case gitrepo.StateError:
		style.TextColor = walk.RGB(196, 48, 48)
	case gitrepo.StateUpToDate:
		style.TextColor = walk.RGB(24, 128, 64)
	case gitrepo.StateChecking:
		style.TextColor = walk.RGB(40, 96, 196)
	}
}

func (w *window) selectedPath() string {
	if w.table == nil {
		return ""
	}
	index := w.table.CurrentIndex()
	if index < 0 || index >= len(w.model.rows) {
		return ""
	}
	return w.model.rows[index].Path
}

func (w *window) restoreSelection(path string) {
	if w.table == nil || path == "" {
		return
	}
	for i, row := range w.model.rows {
		if config.SamePath(row.Path, path) {
			_ = w.table.SetCurrentIndex(i)
			return
		}
	}
}

func (w *window) browseStart() string {
	if dir := w.engine.LastBrowseDir(); dir != "" {
		return dir
	}
	snap := w.engine.Snapshot()
	if len(snap.Config.Repos) > 0 {
		return filepath.Dir(snap.Config.Repos[0].Path)
	}
	return ""
}

func centerMainWindow(mw *walk.MainWindow) {
	if mw == nil {
		return
	}
	bounds := mw.BoundsPixels()
	work := mw.Monitor().WorkArea()
	x := work.X + (work.Width-bounds.Width)/2
	y := work.Y + (work.Height-bounds.Height)/2
	_ = mw.SetBoundsPixels(walk.Rectangle{
		X:      x,
		Y:      y,
		Width:  bounds.Width,
		Height: bounds.Height,
	})
}

func loadAppIcon() *walk.Icon {
	// rsrc embeds the manifest as ID 1, then the icon group as ID 2.
	for _, id := range []int{2, 7, 1} {
		icon, err := walk.NewIconFromResourceId(id)
		if err == nil && icon != nil {
			return icon
		}
	}
	if icon, err := walk.NewIconFromFile("assets/icon.ico"); err == nil && icon != nil {
		return icon
	}
	return walk.IconApplication()
}

func intervalIndex(secs int) int {
	secs = config.NormalizeInterval(secs)
	for i, item := range intervals {
		if item.secs == secs {
			return i
		}
	}
	return 0
}

func dash(value string) string {
	if strings.TrimSpace(value) == "" {
		return "-"
	}
	return value
}
