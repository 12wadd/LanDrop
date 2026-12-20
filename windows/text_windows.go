//go:build windows

package main

import (
	"strings"
	"syscall"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"
)

var (
	procMB2WC           = syscall.NewLazyDLL("kernel32.dll").NewProc("MultiByteToWideChar")
	procGetConsoleCPOut = syscall.NewLazyDLL("kernel32.dll").NewProc("GetConsoleOutputCP")
)

// decodeConsole 把外部程序输出的原始字节转成 UTF-8。
// PowerShell 的报错/提示是按控制台代码页写出来的（简体中文是 936/GBK），
// 直接 string() 会变成一串乱码，用户看不懂哪一步错了。
func decodeConsole(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	if utf8.Valid(b) {
		return string(b)
	}
	cp := uintptr(936)
	if v, _, _ := procGetConsoleCPOut.Call(); v != 0 && v != 65001 {
		cp = v
	}
	n, _, _ := procMB2WC.Call(cp, 0, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), 0, 0)
	if n == 0 {
		return string(b)
	}
	buf := make([]uint16, n)
	procMB2WC.Call(cp, 0, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), uintptr(unsafe.Pointer(&buf[0])), n)
	return string(utf16.Decode(buf))
}

// firstLineConsole 取第一行非空输出（已经解过码）
func firstLineConsole(b []byte) string {
	return firstLine(strings.TrimSpace(decodeConsole(b)))
}
