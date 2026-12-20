//go:build windows

package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	ole32    = syscall.NewLazyDLL("ole32.dll")

	pMessageBoxW      = user32.NewProc("MessageBoxW")
	pLoadCursorW      = user32.NewProc("LoadCursorW")
	pOpenClipboard    = user32.NewProc("OpenClipboard")
	pEmptyClipboard   = user32.NewProc("EmptyClipboard")
	pSetClipboardData = user32.NewProc("SetClipboardData")
	pCloseClipboard   = user32.NewProc("CloseClipboard")
	pGetDpiForWindow  = user32.NewProc("GetDpiForWindow")
	pMessageBeep      = user32.NewProc("MessageBeep")

	pGlobalAlloc  = kernel32.NewProc("GlobalAlloc")
	pGlobalLock   = kernel32.NewProc("GlobalLock")
	pGlobalUnlock = kernel32.NewProc("GlobalUnlock")

	pSHBrowseFor   = shell32.NewProc("SHBrowseForFolderW")
	pSHGetPath     = shell32.NewProc("SHGetPathFromIDListW")
	pShellExecuteW = shell32.NewProc("ShellExecuteW")

	pCoInitialize  = ole32.NewProc("CoInitializeEx")
	pCoTaskMemFree = ole32.NewProc("CoTaskMemFree")
)

const (
	mbOK            = 0x00000000
	mbIconError     = 0x00000010
	mbIconInfo      = 0x00000040
	mbIconWarning   = 0x00000030
	mbTopMost       = 0x00040000
	mbSetForeground = 0x00010000
)

// messageBeep 让系统响一声（提示翻纸时用，人在别处也能听见）
func messageBeep() {
	pMessageBeep.Call(0x00000040) // MB_ICONASTERISK
}

func utf16Ptr(s string) *uint16 {
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		p, _ = syscall.UTF16PtrFromString("")
	}
	return p
}

func messageBox(owner syscall.Handle, text, title string, flags uintptr) {
	pMessageBoxW.Call(uintptr(owner),
		uintptr(unsafe.Pointer(utf16Ptr(text))),
		uintptr(unsafe.Pointer(utf16Ptr(title))),
		flags)
}

// ---------- 启动日志：GUI 程序没有控制台，一切写文件 ----------

var logFile *os.File

func initLog() {
	paths := []string{}
	if dir, err := os.UserCacheDir(); err == nil {
		paths = append(paths, filepath.Join(dir, "LanDrop"))
	}
	if dir, err := os.UserConfigDir(); err == nil {
		paths = append(paths, filepath.Join(dir, "LanDrop"))
	}
	if exe, err := os.Executable(); err == nil {
		paths = append(paths, filepath.Dir(exe))
	}
	paths = append(paths, os.TempDir())

	for _, dir := range paths {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			continue
		}
		p := filepath.Join(dir, "startup.log")
		f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			continue
		}
		logFile = f
		log.SetOutput(io.MultiWriter(f, os.Stdout))
		fmt.Fprintf(f, "\n===== %s 启动 =====\n", time.Now().Format("2006-01-02 15:04:05"))
		return
	}
	log.SetOutput(os.Stdout)
}

func logStep(format string, a ...any) {
	line := fmt.Sprintf(format, a...)
	log.Println(line)
	if logFile != nil {
		_ = logFile.Sync()
	}
}

// pickFolderNative 调系统文件夹选择框
type browseInfoW struct {
	hwndOwner      syscall.Handle
	pidlRoot       uintptr
	pszDisplayName *uint16
	lpszTitle      *uint16
	ulFlags        uint32
	lpfn           uintptr
	lParam         uintptr
	iImage         int32
}

var errCancelled = errors.New("已取消")

func pickFolderNative(owner syscall.Handle) (string, error) {
	nameBuf := make([]uint16, 260)
	bi := browseInfoW{
		hwndOwner:      owner,
		pszDisplayName: &nameBuf[0],
		lpszTitle:      utf16Ptr("选择文件保存位置"),
		// BIF_RETURNONLYFSDIRS | BIF_NEWDIALOGSTYLE | BIF_EDITBOX
		ulFlags: 0x00000001 | 0x00000040 | 0x00000010,
	}
	pidl, _, _ := pSHBrowseFor.Call(uintptr(unsafe.Pointer(&bi)))
	if pidl == 0 {
		return "", errCancelled
	}
	defer pCoTaskMemFree.Call(pidl)

	pathBuf := make([]uint16, 1024)
	ok, _, _ := pSHGetPath.Call(pidl, uintptr(unsafe.Pointer(&pathBuf[0])))
	if ok == 0 {
		return "", errors.New("没有取到路径")
	}
	p := syscall.UTF16ToString(pathBuf)
	if p == "" {
		return "", errCancelled
	}
	return p, nil
}

func openFolderNative(dir string) error {
	verb := utf16Ptr("open")
	file := utf16Ptr(dir)
	// ShellExecuteW(hwnd, op, file, params, dir, nShowCmd)
	r, _, _ := pShellExecuteW.Call(0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		0, 0, 1)
	if r <= 32 {
		return fmt.Errorf("打不开这个目录（code %d）", r)
	}
	return nil
}

func setClipboardText(hwnd syscall.Handle, text string) error {
	if r, _, _ := pOpenClipboard.Call(uintptr(hwnd)); r == 0 {
		return errors.New("剪贴板被别的程序占着")
	}
	defer pCloseClipboard.Call()
	pEmptyClipboard.Call()

	u, err := syscall.UTF16FromString(text)
	if err != nil {
		return err
	}
	size := uintptr(len(u) * 2)
	// GMEM_MOVEABLE = 0x0002
	h, _, _ := pGlobalAlloc.Call(0x0002, size)
	if h == 0 {
		return errors.New("申请内存失败")
	}
	ptr, _, _ := pGlobalLock.Call(h)
	if ptr == 0 {
		return errors.New("锁定内存失败")
	}
	copy(unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), len(u)), u)
	pGlobalUnlock.Call(h)
	// CF_UNICODETEXT = 13
	if r, _, _ := pSetClipboardData.Call(13, h); r == 0 {
		return errors.New("写入剪贴板失败")
	}
	return nil
}

func dpiOf(hwnd syscall.Handle) int {
	if err := pGetDpiForWindow.Find(); err == nil {
		if r, _, _ := pGetDpiForWindow.Call(uintptr(hwnd)); r > 0 {
			return int(r)
		}
	}
	return 96
}

const (
	idleCursor = 32512 // IDC_ARROW
)
