//go:build windows

package main

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"runtime/debug"
	"time"

	"landrop/core"
)

// buildTag 会画在窗口页脚，方便确认客户端版本
var buildTag = "2026-12-20 p17"

func main() {
	initLog()
	defer func() {
		if r := recover(); r != nil {
			msg := fmt.Sprintf("启动失败，原因：\n%v\n\n%v", r, string(debug.Stack()))
			logStep("panic: %v\n%s", r, string(debug.Stack()))
			messageBox(0, msg, "局域网接收端 · 崩溃了", mbOK|mbIconError)
			os.Exit(1)
		}
	}()
	logStep("程序启动 build=%s", buildTag)

	// 系统文件夹对话框需要单线程套间
	if err := pCoInitialize.Find(); err == nil {
		pCoInitialize.Call(0, 2) // COINIT_APARTMENTTHREADED
		logStep("COM 初始化完成")
	}

	app := core.New(core.Options{
		Port:    defaultPort(),
		PickDir: func() (string, error) { return pickFolderNative(0) },
		OpenDir: openFolderNative,
		Quit: func() {
			logStep("收到退出指令")
			os.Exit(0)
		},
		Print:          printFileWindows,
		PrinterName:    defaultPrinter,
		PageCount:      pageCountWindows,
		PDFReady:       func() bool { return findSumatra() != "" },
		PageImage:      renderPagePNG,
		PageImageReady: pageRenderReady,
		Version:        buildTag,
		Diag:           HangReport,
		OnReceive: func(f core.File) {
			if state != nil && state.hwnd != 0 {
				pPostMessageW.Call(uintptr(state.hwnd), wmApp+1, 0, 0)
			}
		},
	})
	logStep("配置就绪 端口=%d 目录=%s", app.Port, app.Dir())

	ln, port, err := app.Listen()
	if err != nil {
		messageBox(0, "端口 8848~8857 都被占用了：\n"+err.Error(), "启动失败", mbOK|mbIconError)
		logStep("监听失败：%v", err)
		os.Exit(1)
	}
	app.Port = port
	app.SetPairIP(core.LocalIPv4())
	logStep("已监听 %d，配对内容 %s", port, app.Pair())

	srv := &http.Server{Handler: app.Handler()}
	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			logStep("服务退出：%v", err)
		}
	}()
	go func() {
		// 每 5 秒刷新一次本机 IP（切换 Wi-Fi 后二维码要跟着变）
		for {
			time.Sleep(5 * time.Second)
			app.SetPairIP(core.LocalIPv4())
		}
	}()

	if err := runGUI(app); err != nil {
		logStep("窗口失败：%v", err)
		messageBox(0, err.Error()+"\n\n日志："+core.ConfigFile(), "窗口创建失败", mbOK|mbIconError)
		os.Exit(1)
	}
	logStep("正常退出")
}

func defaultPort() int {
	return 8848
}

var _ = log.Println
