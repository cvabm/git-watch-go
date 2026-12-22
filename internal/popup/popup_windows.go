package popup

import (
	"sync"
	"time"
	"unsafe"

	"github.com/tailscale/win"
	"golang.org/x/sys/windows"
)

const (
	popupWidth     = 380
	popupHeight    = 128
	popupGap       = 12
	popupLife      = 10 * time.Second
	spiGetWorkArea = 0x0030
)

var (
	gdi32            = windows.NewLazySystemDLL("gdi32.dll")
	createSolidBrush = gdi32.NewProc("CreateSolidBrush")
	frameRect        = user32Frame()
	wndProcCallback  = windows.NewCallback(wndProc)
	classOnce        sync.Once
	className        *uint16
	titleFont        win.HFONT
	bodyFont         win.HFONT
	mu               sync.Mutex
	open             = map[win.HWND]*card{}
	nextSlot         int
)

type card struct {
	title string
	body  string
}

func user32Frame() *windows.LazyProc {
	return windows.NewLazySystemDLL("user32.dll").NewProc("FrameRect")
}

func Show(title, body string) {
	ensureClass()
	slot := nextSlot
	nextSlot = (nextSlot + 1) % 4

	work := workArea()
	x := work.Right - popupWidth - 16
	y := work.Bottom - popupHeight - 12 - int32(slot)*(popupHeight+popupGap)

	hwnd := win.CreateWindowEx(
		win.WS_EX_TOPMOST|win.WS_EX_TOOLWINDOW|win.WS_EX_NOACTIVATE,
		className,
		utf16Ptr(title),
		win.WS_POPUP|win.WS_VISIBLE,
		x, y, popupWidth, popupHeight,
		0, 0, win.GetModuleHandle(nil), nil,
	)
	if hwnd == 0 {
		return
	}

	mu.Lock()
	open[hwnd] = &card{title: title, body: body}
	mu.Unlock()

	win.SetWindowPos(hwnd, win.HWND_TOPMOST, x, y, popupWidth, popupHeight, win.SWP_NOACTIVATE|win.SWP_SHOWWINDOW)
	win.SetTimer(hwnd, 1, uint32(popupLife/time.Millisecond), 0)
	win.ShowWindow(hwnd, win.SW_SHOWNOACTIVATE)
	win.UpdateWindow(hwnd)
}

func Wait(timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) && count() > 0 {
		var msg win.MSG
		if !win.PeekMessage(&msg, 0, 0, 0, win.PM_REMOVE) {
			time.Sleep(20 * time.Millisecond)
			continue
		}
		if msg.Message == win.WM_QUIT {
			return
		}
		win.TranslateMessage(&msg)
		win.DispatchMessage(&msg)
	}
	closeAll()
}

func count() int {
	mu.Lock()
	defer mu.Unlock()
	return len(open)
}

func closeAll() {
	mu.Lock()
	hwnds := make([]win.HWND, 0, len(open))
	for hwnd := range open {
		hwnds = append(hwnds, hwnd)
	}
	mu.Unlock()
	for _, hwnd := range hwnds {
		win.DestroyWindow(hwnd)
	}
}

func ensureClass() {
	classOnce.Do(func() {
		className = utf16Ptr("GitWatchGoToast")
		titleFont = makeFont("Microsoft YaHei UI", 18, win.FW_SEMIBOLD)
		bodyFont = makeFont("Microsoft YaHei UI", 14, win.FW_NORMAL)
		cursor := win.LoadCursor(0, (*uint16)(unsafe.Pointer(uintptr(win.IDC_ARROW))))
		class := win.WNDCLASSEX{
			CbSize:        uint32(unsafe.Sizeof(win.WNDCLASSEX{})),
			Style:         win.CS_HREDRAW | win.CS_VREDRAW,
			LpfnWndProc:   wndProcCallback,
			HInstance:     win.GetModuleHandle(nil),
			HCursor:       cursor,
			LpszClassName: className,
		}
		win.RegisterClassEx(&class)
	})
}

func wndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	window := win.HWND(hwnd)
	switch uint32(msg) {
	case win.WM_ERASEBKGND:
		return 1
	case win.WM_PAINT:
		paint(window)
		return 0
	case win.WM_LBUTTONUP, win.WM_TIMER:
		win.KillTimer(window, 1)
		win.DestroyWindow(window)
		return 0
	case win.WM_DESTROY:
		mu.Lock()
		delete(open, window)
		mu.Unlock()
		return 0
	}
	return win.DefWindowProc(window, uint32(msg), wParam, lParam)
}

func paint(hwnd win.HWND) {
	mu.Lock()
	item := open[hwnd]
	mu.Unlock()
	if item == nil {
		return
	}

	var ps win.PAINTSTRUCT
	hdc := win.BeginPaint(hwnd, &ps)
	defer win.EndPaint(hwnd, &ps)

	var bounds win.RECT
	win.GetClientRect(hwnd, &bounds)
	bg := solidBrush(win.RGB(31, 36, 48))
	accent := solidBrush(win.RGB(76, 141, 255))
	defer win.DeleteObject(win.HGDIOBJ(bg))
	defer win.DeleteObject(win.HGDIOBJ(accent))

	win.FillRect(hdc, &bounds, bg)
	bar := win.RECT{Left: 0, Top: 0, Right: bounds.Right, Bottom: 4}
	win.FillRect(hdc, &bar, accent)
	frame, _, _ := frameRect.Call(uintptr(hdc), uintptr(unsafe.Pointer(&bounds)), uintptr(accent))
	_ = frame

	win.SetBkMode(hdc, win.TRANSPARENT)
	old := win.SelectObject(hdc, win.HGDIOBJ(titleFont))
	defer win.SelectObject(hdc, old)

	win.SetTextColor(hdc, win.RGB(255, 255, 255))
	drawText(hdc, item.title, win.RECT{Left: 16, Top: 16, Right: bounds.Right - 16, Bottom: 42}, win.DT_LEFT|win.DT_NOPREFIX|win.DT_END_ELLIPSIS|win.DT_SINGLELINE)

	win.SelectObject(hdc, win.HGDIOBJ(bodyFont))
	win.SetTextColor(hdc, win.RGB(197, 203, 224))
	drawText(hdc, item.body, win.RECT{Left: 16, Top: 46, Right: bounds.Right - 16, Bottom: 96}, win.DT_LEFT|win.DT_NOPREFIX|win.DT_WORDBREAK)

	win.SetTextColor(hdc, win.RGB(139, 147, 167))
	drawText(hdc, "点击关闭", win.RECT{Left: 16, Top: 98, Right: bounds.Right - 16, Bottom: 120}, win.DT_LEFT|win.DT_NOPREFIX|win.DT_SINGLELINE)
}

func drawText(hdc win.HDC, text string, rect win.RECT, format uint32) {
	ptr, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return
	}
	win.DrawTextEx(hdc, ptr, -1, &rect, format, nil)
}

func workArea() win.RECT {
	var rect win.RECT
	if win.SystemParametersInfo(spiGetWorkArea, 0, unsafe.Pointer(&rect), 0) && rect.Right > rect.Left && rect.Bottom > rect.Top {
		return rect
	}
	return win.RECT{
		Right:  win.GetSystemMetrics(win.SM_CXSCREEN),
		Bottom: win.GetSystemMetrics(win.SM_CYSCREEN),
	}
}

func makeFont(face string, height, weight int32) win.HFONT {
	lf := win.LOGFONT{
		LfHeight:         -height,
		LfWeight:         weight,
		LfCharSet:        win.DEFAULT_CHARSET,
		LfQuality:        win.CLEARTYPE_QUALITY,
		LfPitchAndFamily: win.DEFAULT_PITCH | win.FF_DONTCARE,
	}
	name, err := windows.UTF16FromString(face)
	if err == nil {
		for i := 0; i < len(name) && i < win.LF_FACESIZE; i++ {
			lf.LfFaceName[i] = name[i]
		}
	}
	return win.CreateFontIndirect(&lf)
}

func solidBrush(color win.COLORREF) win.HBRUSH {
	handle, _, _ := createSolidBrush.Call(uintptr(color))
	return win.HBRUSH(handle)
}

func utf16Ptr(value string) *uint16 {
	ptr, err := windows.UTF16PtrFromString(value)
	if err != nil {
		ptr, _ = windows.UTF16PtrFromString("Git Watch")
	}
	return ptr
}
