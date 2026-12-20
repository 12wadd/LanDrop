//go:build !windows

package main

import "fmt"

// 非 Windows 平台的占位实现：仓库以 Windows 端为主，其它平台不接打印
func printFileWindows(path string, duplex, copies int) (string, error) {
	return "", fmt.Errorf("这个平台还不支持打印")
}

func defaultPrinter() string { return "" }
