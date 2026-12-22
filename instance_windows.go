package main

import (
	"time"

	"github.com/tailscale/win"
	"golang.org/x/sys/windows"
)

const singleInstanceMutex = `Local\GitWatchGoSingleInstance`

func acquireSingleInstance() (windows.Handle, bool) {
	name, err := windows.UTF16PtrFromString(singleInstanceMutex)
	if err != nil {
		return 0, false
	}
	handle, err := windows.CreateMutex(nil, false, name)
	if err == windows.ERROR_ALREADY_EXISTS {
		if handle != 0 {
			_ = windows.CloseHandle(handle)
		}
		return 0, true
	}
	if err != nil {
		return 0, false
	}
	return handle, false
}

func activateExistingWindow() {
	title, err := windows.UTF16PtrFromString("Git Watch")
	if err != nil {
		return
	}
	var hwnd win.HWND
	for i := 0; i < 20; i++ {
		hwnd = win.FindWindow(nil, title)
		if hwnd != 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if hwnd == 0 {
		return
	}
	win.ShowWindow(hwnd, win.SW_RESTORE)
	win.ShowWindow(hwnd, win.SW_SHOW)
	win.SetForegroundWindow(hwnd)
}
