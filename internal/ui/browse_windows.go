package ui

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"github.com/tailscale/walk"
	"github.com/tailscale/win"
)

const (
	bffmInitialized     = 1
	bffmSelChanged      = 2
	bffmEnableOK        = win.WM_USER + 101
	bffmSetSelectionW   = win.WM_USER + 103
	bifReturnOnlyFSDirs = 0x0001
	bifNewDialogStyle   = 0x0040
)

var (
	browseCallbackPtr uintptr
	browseStartPath   string
)

func init() {
	walk.AppendToWalkInit(func() {
		browseCallbackPtr = syscall.NewCallback(browseFolderCallback)
	})
}

func browseFolderCallback(hwnd win.HWND, msg uint32, lp, lParam uintptr) uintptr {
	switch msg {
	case bffmInitialized:
		if browseStartPath != "" {
			if ptr, err := syscall.UTF16PtrFromString(browseStartPath); err == nil {
				win.SendMessage(hwnd, bffmSetSelectionW, 1, uintptr(unsafe.Pointer(ptr)))
			}
		}
	case bffmSelChanged:
		var path [win.MAX_PATH]uint16
		enabled := uintptr(0)
		if win.SHGetPathFromIDList(lp, &path[0]) {
			enabled = 1
		}
		win.SendMessage(hwnd, bffmEnableOK, 0, enabled)
	}
	return 0
}

func browse(owner walk.Form, title, initial string) (string, bool) {
	var ownerHwnd win.HWND
	if owner != nil {
		ownerHwnd = owner.Handle()
	}

	browseStartPath = existingDir(initial)
	defer func() { browseStartPath = "" }()

	var display [win.MAX_PATH]uint16
	titlePtr, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return "", false
	}
	bi := win.BROWSEINFO{
		HwndOwner:      ownerHwnd,
		PszDisplayName: &display[0],
		LpszTitle:      titlePtr,
		UlFlags:        bifReturnOnlyFSDirs | bifNewDialogStyle,
		Lpfn:           browseCallbackPtr,
	}

	pidl := win.SHBrowseForFolder(&bi)
	if pidl == 0 {
		return "", false
	}
	defer win.CoTaskMemFree(pidl)

	var path [win.MAX_PATH]uint16
	if !win.SHGetPathFromIDList(pidl, &path[0]) {
		return "", false
	}
	selected := syscall.UTF16ToString(path[:])
	return selected, selected != ""
}

func existingDir(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	info, err := os.Stat(path)
	if err != nil {
		parent := filepath.Dir(path)
		if parent == path {
			return ""
		}
		return existingDir(parent)
	}
	if info.IsDir() {
		return path
	}
	return existingDir(filepath.Dir(path))
}
