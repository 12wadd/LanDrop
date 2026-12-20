//go:build windows

package main

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	qrcode "github.com/skip2/go-qrcode"

	"landrop/core"
)

var (
	pRegisterClassExW = user32.NewProc("RegisterClassExW")
	pCreateWindowExW  = user32.NewProc("CreateWindowExW")
	pDefWindowProcW   = user32.NewProc("DefWindowProcW")
	pShowWindow       = user32.NewProc("ShowWindow")
	pUpdateWindow     = user32.NewProc("UpdateWindow")
	pGetMessageW      = user32.NewProc("GetMessageW")
	pTranslateMessage = user32.NewProc("TranslateMessage")
	pDispatchMessageW = user32.NewProc("DispatchMessageW")
	pPostQuitMessage  = user32.NewProc("PostQuitMessage")
	pPostMessageW     = user32.NewProc("PostMessageW")
	pDestroyWindow    = user32.NewProc("DestroyWindow")
	pSendMessageW     = user32.NewProc("SendMessageW")
	pSetTimer         = user32.NewProc("SetTimer")
	pAdjustWindowRect = user32.NewProc("AdjustWindowRectEx")
	pSetWindowPos     = user32.NewProc("SetWindowPos")
	pMoveWindow       = user32.NewProc("MoveWindow")
	pLoadImageW       = user32.NewProc("LoadImageW")
	pSetWindowTextW   = user32.NewProc("SetWindowTextW")
	pGetDC            = user32.NewProc("GetDC")
	pSendMsgTimeout   = user32.NewProc("SendMessageTimeoutW")
	pReleaseDC        = user32.NewProc("ReleaseDC")

	gdi32          = syscall.NewLazyDLL("gdi32.dll")
	pCreateDIBSect = gdi32.NewProc("CreateDIBSection")
	pDeleteObject  = gdi32.NewProc("DeleteObject")
	pCreateFontW   = gdi32.NewProc("CreateFontW")

	pGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")
)

type rect struct{ Left, Top, Right, Bottom int32 }

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     syscall.Handle
	HIcon         syscall.Handle
	HCursor       syscall.Handle
	HbrBackground syscall.Handle
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       syscall.Handle
}

type msgStruct struct {
	Hwnd    syscall.Handle
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      struct{ X, Y int32 }
}

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

type bitmapInfo struct {
	Header bitmapInfoHeader
	Colors [1]uint32
}

const (
	wmDestroy = 0x0002
	wmClose   = 0x0010
	wmCommand = 0x0111
	wmTimer   = 0x0113
	wmSetFont = 0x0030
	wmApp     = 0x8000

	wsOverlapped  = 0x00000000
	wsCaption     = 0x00C00000
	wsSysMenu     = 0x00080000
	wsMinimizeBox = 0x00020000
	wsChild       = 0x40000000
	wsVisible     = 0x10000000
	wsTabStop     = 0x00010000
	bsPushButton  = 0x00000000
	wsExAppWindow = 0x00040000
	swShowNormal  = 1

	ssLeft        = 0x00000000
	ssCenter      = 0x00000001
	ssRight       = 0x00000002
	ssBitmap      = 0x0000000E
	ssCenterImage = 0x00000200

	stmSetImage = 0x0172
	imageBitmap = 0
	colorWindow = 1
	cleartype   = 5
	defaultChar = 1
	fwNormal    = 400
	fwBold      = 700
	swpNoMove   = 0x0002
	swpNoZOrder = 0x0004

	btnCopyID = 2001
	btnDirID  = 2002
	btnOpenID = 2003
	btnQuitID = 2004
)

type gui struct {
	hwnd  syscall.Handle
	hinst syscall.Handle
	app   *core.App
	scale float64

	fTitle syscall.Handle
	fBody  syscall.Handle
	fSmall syscall.Handle
	fMono  syscall.Handle

	lbTitle syscall.Handle
	lbSub   syscall.Handle
	lbAddrC syscall.Handle
	lbAddr  syscall.Handle
	lbDirC  syscall.Handle
	lbDir   syscall.Handle
	lbStatC syscall.Handle
	lbStat  syscall.Handle
	lbPrnC  syscall.Handle
	lbPrn   syscall.Handle
	lbHint  syscall.Handle
	lbFoot  syscall.Handle
	lbBuild syscall.Handle
	qrView  syscall.Handle
	qrBmp   syscall.Handle
	qrMade  string

	btnCopy syscall.Handle
	btnDir  syscall.Handle
	btnOpen syscall.Handle
	btnQuit syscall.Handle

	toast   string
	toastAt time.Time
	ticks   int
	lastSig string
	pending bool
}

var state *gui

func (g *gui) px(v float64) int32 { return int32(v*g.scale + 0.5) }

func createFont(pxHeight float64, weight int32, face string) syscall.Handle {
	h, _, _ := pCreateFontW.Call(
		uintptr(-int32(pxHeight+0.5)), // nHeight：负值表示字符高度
		0, 0, 0,
		uintptr(weight),
		0, 0, 0,
		defaultChar, 0, 0, cleartype, 0,
		uintptr(unsafe.Pointer(utf16Ptr(face))),
	)
	return syscall.Handle(h)
}

func runGUI(app *core.App) error {
	// Win32 窗口必须在创建它的那个 OS 线程上收消息。Go 的 goroutine 可能被调度到
	// 别的线程上，不锁线程时消息循环会"跑丢"，窗口就会变成"无响应"。
	runtime.LockOSThread()

	hinst, _, _ := pGetModuleHandleW.Call(0)
	g := &gui{hinst: syscall.Handle(hinst), app: app, scale: 1}
	state = g
	if err := g.create(); err != nil {
		return err
	}
	g.scale = float64(dpiOf(g.hwnd)) / 96
	g.buildFonts()
	g.layoutAll()
	g.refresh(true)
	logStep("界面就绪 scale=%.2f", g.scale)

	pShowWindow.Call(uintptr(g.hwnd), swShowNormal)
	pUpdateWindow.Call(uintptr(g.hwnd))
	pSetTimer.Call(uintptr(g.hwnd), 1, 1200, 0)

	go watchUI(g.hwnd)
	startHeartbeat()

	var m msgStruct
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	return nil
}

func (g *gui) buildFonts() {
	g.fTitle = createFont(21*g.scale, fwBold, "微软雅黑")
	g.fBody = createFont(13*g.scale, fwNormal, "微软雅黑")
	g.fSmall = createFont(11.5*g.scale, fwNormal, "微软雅黑")
	g.fMono = createFont(15*g.scale, fwBold, "Consolas")
}

func (g *gui) create() error {
	hInst := g.hinst
	hIcon := syscall.Handle(0)
	if h, err := loadIconFromResource(hInst); err == nil {
		hIcon = h
	}
	cursor, _, _ := pLoadCursorW.Call(0, 32512)

	className := utf16Ptr("LanDropWnd")
	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		Style:         0x0003, // CS_VREDRAW | CS_HREDRAW
		LpfnWndProc:   syscall.NewCallback(wndProc),
		HInstance:     hInst,
		HIcon:         hIcon,
		HCursor:       syscall.Handle(cursor),
		HbrBackground: syscall.Handle(colorWindow + 1), // 系统窗口底色，窗口自己不用画
		LpszClassName: className,
		HIconSm:       hIcon,
	}
	if atom, _, err := pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); atom == 0 {
		return fmt.Errorf("注册窗口类失败：%v", err)
	}
	logStep("窗口类已注册")

	style := uint32(wsOverlapped | wsCaption | wsSysMenu | wsMinimizeBox)
	r := rect{0, 0, 880, 470}
	pAdjustWindowRect.Call(uintptr(unsafe.Pointer(&r)), uintptr(style), 0, uintptr(wsExAppWindow))

	hwnd, _, err := pCreateWindowExW.Call(
		uintptr(wsExAppWindow),
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(utf16Ptr("局域网接收端"))),
		uintptr(style),
		120, 80,
		uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top),
		0, 0, uintptr(hInst), 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("创建窗口失败：%v", err)
	}
	g.hwnd = syscall.Handle(hwnd)
	logStep("主窗口已创建")

	newStatic := func(text string, style uintptr) syscall.Handle {
		h, _, _ := pCreateWindowExW.Call(0,
			uintptr(unsafe.Pointer(utf16Ptr("STATIC"))),
			uintptr(unsafe.Pointer(utf16Ptr(text))),
			uintptr(wsChild|wsVisible|style),
			0, 0, 10, 10,
			uintptr(g.hwnd), 0, uintptr(hInst), 0)
		return syscall.Handle(h)
	}
	g.lbTitle = newStatic("局域网接收端", ssLeft)
	g.lbSub = newStatic("手机打开小程序，扫右边的二维码，文件直接落到这台电脑", ssLeft)
	g.lbAddrC = newStatic("接收地址", ssLeft)
	g.lbAddr = newStatic("—", ssLeft)
	g.lbDirC = newStatic("保存目录", ssLeft)
	g.lbDir = newStatic("—", ssLeft)
	g.lbStatC = newStatic("已接收", ssLeft)
	g.lbStat = newStatic("等待手机发送…", ssLeft)
	g.lbPrnC = newStatic("打印", ssLeft)
	g.lbPrn = newStatic("手机上选「单面 / 双面」后发送，会自动用默认打印机", ssLeft)
	g.lbHint = newStatic("微信扫一扫 · 同一 Wi-Fi", ssCenter)
	g.qrView = newStatic("", ssBitmap|ssCenterImage)
	g.lbFoot = newStatic("全程局域网 · 不经过任何服务器", ssLeft)
	g.lbBuild = newStatic(buildTag, ssRight)

	newBtn := func(text string, id uintptr) syscall.Handle {
		h, _, _ := pCreateWindowExW.Call(0,
			uintptr(unsafe.Pointer(utf16Ptr("BUTTON"))),
			uintptr(unsafe.Pointer(utf16Ptr(text))),
			uintptr(wsChild|wsVisible|wsTabStop|bsPushButton),
			0, 0, 10, 10,
			uintptr(g.hwnd), id, uintptr(hInst), 0)
		return syscall.Handle(h)
	}
	g.btnCopy = newBtn("复制地址和口令", btnCopyID)
	g.btnDir = newBtn("换保存目录", btnDirID)
	g.btnOpen = newBtn("打开保存文件夹", btnOpenID)
	g.btnQuit = newBtn("退出接收端", btnQuitID)
	logStep("控件已创建")
	return nil
}

func (g *gui) layoutAll() {
	s := g.scale
	place := func(h syscall.Handle, x, y, w, hh float64, font syscall.Handle) {
		pMoveWindow.Call(uintptr(h),
			uintptr(int32(x*s+0.5)), uintptr(int32(y*s+0.5)),
			uintptr(int32(w*s+0.5)), uintptr(int32(hh*s+0.5)), 1)
		if font != 0 {
			pSendMessageW.Call(uintptr(h), wmSetFont, uintptr(font), 1)
		}
	}

	// 按真实 DPI 调整客户区
	style := uintptr(wsOverlapped | wsCaption | wsSysMenu | wsMinimizeBox)
	r := rect{0, 0, int32(880*s + 0.5), int32(470*s + 0.5)}
	pAdjustWindowRect.Call(uintptr(unsafe.Pointer(&r)), style, 0, uintptr(wsExAppWindow))
	pSetWindowPos.Call(uintptr(g.hwnd), 0, 0, 0,
		uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), uintptr(swpNoMove|swpNoZOrder))

	place(g.lbTitle, 30, 20, 480, 34, g.fTitle)
	place(g.lbSub, 32, 58, 500, 22, g.fSmall)
	place(g.lbAddrC, 32, 96, 120, 18, g.fSmall)
	place(g.lbAddr, 32, 116, 480, 26, g.fMono)
	place(g.lbDirC, 32, 156, 120, 18, g.fSmall)
	place(g.lbDir, 32, 176, 480, 22, g.fBody)
	place(g.lbStatC, 32, 212, 120, 18, g.fSmall)
	place(g.lbStat, 32, 232, 480, 22, g.fBody)
	place(g.lbPrnC, 32, 266, 120, 18, g.fSmall)
	place(g.lbPrn, 32, 286, 480, 22, g.fBody)

	place(g.qrView, 552, 54, 240, 240, 0)
	place(g.lbHint, 540, 300, 264, 20, g.fSmall)

	btnH := 38.0
	y := 348.0
	x := 856.0
	gap := 10.0
	step := func(h syscall.Handle, w float64) {
		x -= w
		place(h, x, y, w, btnH, g.fBody)
		x -= gap
	}
	step(g.btnQuit, 96)
	step(g.btnOpen, 124)
	step(g.btnDir, 116)
	step(g.btnCopy, 130)

	place(g.lbFoot, 30, 408, 580, 20, g.fSmall)
	place(g.lbBuild, 660, 408, 196, 20, g.fSmall)
}

func (g *gui) setText(h syscall.Handle, s string) {
	pSetWindowTextW.Call(uintptr(h), uintptr(unsafe.Pointer(utf16Ptr(s))))
}

// refresh 刷新文字和二维码
func (g *gui) refresh(force bool) {
	files := g.app.Files()
	addr := fmt.Sprintf("%s:%d", core.CachedIPv4(), g.app.Port)

	sig := fmt.Sprintf("%s|%s|%d|%s", g.app.Pair(), g.app.Dir(), len(files), g.app.Note())
	if force || sig != g.lastSig {
		g.lastSig = sig
		g.setText(g.lbAddr, addr)
		g.setText(g.lbDir, g.app.Dir())
		if len(files) == 0 {
			g.setText(g.lbStat, "等待手机发送…")
		} else {
			g.setText(g.lbStat, fmt.Sprintf("%d 个 · 最近：%s（%s）",
				len(files), files[0].Name, core.HumanSize(files[0].Size)))
		}
	}
	if note := g.app.Note(); note != "" {
		g.setText(g.lbPrn, note)
	} else {
		g.setText(g.lbPrn, "手机上选「单面 / 双面」后发送，会自动用默认打印机")
	}
	if g.qrMade != g.app.Pair() {
		g.qrMade = g.app.Pair()
		if hb, err := makeQRBitmap(g.app.Pair(), int(g.px(240))); err == nil {
			old, _, _ := pSendMessageW.Call(uintptr(g.qrView), stmSetImage, imageBitmap, uintptr(hb))
			if old != 0 {
				pDeleteObject.Call(old)
			}
			g.qrBmp = hb
		} else {
			logStep("二维码位图生成失败：%v", err)
			g.setText(g.lbHint, "二维码生成失败："+err.Error())
		}
	}
	if g.toast != "" && time.Since(g.toastAt) < 3000*time.Millisecond {
		g.setText(g.lbFoot, g.toast)
	} else {
		g.setText(g.lbFoot, "全程局域网 · 不经过任何服务器")
	}
}

// makeQRBitmap 直接把二维码画进一张 32 位位图，交给 STATIC 控件显示
func makeQRBitmap(pair string, size int) (syscall.Handle, error) {
	if size < 64 {
		size = 240
	}
	q, err := qrcode.New(pair, qrcode.Medium)
	if err != nil {
		return 0, err
	}
	grid := q.Bitmap()
	n := len(grid)
	if n == 0 {
		return 0, fmt.Errorf("空的二维码")
	}
	scale := float64(size) / float64(n)
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	for i := range img.Pix {
		img.Pix[i] = 0xFF
	}
	for y := 0; y < size; y++ {
		gy := int(float64(y) / scale)
		if gy >= n {
			gy = n - 1
		}
		for x := 0; x < size; x++ {
			gx := int(float64(x) / scale)
			if gx >= n {
				gx = n - 1
			}
			if grid[gy][gx] {
				o := y*img.Stride + x*4
				img.Pix[o] = 0x22
				img.Pix[o+1] = 0x18
				img.Pix[o+2] = 0x11
			}
		}
	}

	screen, _, _ := pGetDC.Call(0)
	if screen == 0 {
		return 0, fmt.Errorf("拿不到屏幕 DC")
	}
	defer pReleaseDC.Call(0, screen)

	bi := bitmapInfo{Header: bitmapInfoHeader{
		Size:     uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		Width:    int32(size),
		Height:   -int32(size),
		Planes:   1,
		BitCount: 32,
	}}
	var bits unsafe.Pointer
	hbm, _, _ := pCreateDIBSect.Call(screen, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hbm == 0 || bits == nil {
		return 0, fmt.Errorf("CreateDIBSection 失败")
	}
	dst := unsafe.Slice((*byte)(bits), size*size*4)
	copy(dst, img.Pix)
	return syscall.Handle(hbm), nil
}

func wndProc(hwnd syscall.Handle, msg uint32, wParam, lParam uintptr) uintptr {
	g := state
	switch msg {
	case wmCommand:
		if g != nil {
			switch uint32(wParam & 0xFFFF) {
			case btnCopyID:
				text := fmt.Sprintf("地址：%s:%d\n口令：%s", core.CachedIPv4(), g.app.Port, g.app.Token)
				if err := setClipboardText(hwnd, text); err != nil {
					messageBox(hwnd, err.Error(), "复制失败", mbOK|mbIconError)
				} else {
					g.toast = "已复制到剪贴板，可以粘到微信里发给朋友"
					g.toastAt = time.Now()
					g.refresh(true)
				}
			case btnDirID:
				if dir, err := pickFolderNative(hwnd); err == nil {
					if applied, err := core.ApplyDir(g.app.Store(), dir); err != nil {
						messageBox(hwnd, err.Error(), "这个目录用不了", mbOK|mbIconError)
					} else {
						g.toast = "保存目录已改为：" + applied
						g.toastAt = time.Now()
						g.refresh(true)
					}
				}
			case btnOpenID:
				if err := openFolderNative(g.app.Dir()); err != nil {
					messageBox(hwnd, err.Error(), "打不开文件夹", mbOK|mbIconError)
				}
			case btnQuitID:
				pDestroyWindow.Call(uintptr(hwnd))
			}
		}
		return 0

	case wmTimer:
		if g != nil {
			g.ticks++
			if g.ticks%5 == 0 {
				g.app.SetPairIP(core.CachedIPv4())
			}
			if g.toast != "" && time.Since(g.toastAt) > 3200*time.Millisecond {
				g.toast = ""
			}
			force := g.pending
			g.pending = false
			g.refresh(force)
		}
		return 0

	case wmApp + 1:
		// 收到文件的通知只做标记，真正刷新交给定时器，消息泵绝不在这里被拖住
		if g != nil {
			g.pending = true
		}
		return 0

	case wmClose:
		pDestroyWindow.Call(uintptr(hwnd))
		return 0

	case wmDestroy:
		pPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(uintptr(hwnd), uintptr(msg), wParam, lParam)
	return r
}

func loadIconFromResource(hInst syscall.Handle) (syscall.Handle, error) {
	if err := pLoadImageW.Find(); err != nil {
		return 0, err
	}
	h, _, err := pLoadImageW.Call(uintptr(hInst), 2, 1, 0, 0, 0x8000) // IMAGE_ICON, LR_SHARED
	if h == 0 {
		return 0, fmt.Errorf("没有图标资源：%v", err)
	}
	return syscall.Handle(h), nil
}

// watchUI 每 2 秒确认界面线程还活着；一旦 1.5 秒内不回消息，
// 就把所有 goroutine 的调用栈写进临时文件并记进日志，方便定位到底卡在哪。
func watchUI(hwnd syscall.Handle) {
	var res uintptr
	for {
		time.Sleep(2 * time.Second)
		if hwnd == 0 {
			continue
		}
		ok, _, _ := pSendMsgTimeout.Call(uintptr(hwnd), 0, 0, 0, 0x0002, 1500, uintptr(unsafe.Pointer(&res)))
		if ok == 0 {
			dumpHang()
		}
	}
}

func dumpHang() {
	buf := make([]byte, 1<<20)
	n := runtime.Stack(buf, true)
	body := "时间：" + time.Now().Format("2006-01-02 15:04:05") + "\n界面线程 1.5 秒没有响应，下面是全部 goroutine 的调用栈：\n\n" + string(buf[:n])
	p := HangFile()
	_ = os.WriteFile(p, []byte(body), 0o644)
	logStep("界面无响应，诊断已写到 %s", p)
}

// HangFile 诊断文件路径，跟日志放一起，方便一起发回来
func HangFile() string {
	return filepath.Join(filepath.Dir(core.ConfigFile()), "landrop-hang.txt")
}

// HangReport 给 /api/diag 用：没有卡死就返回最近日志末尾，卡死过就返回诊断
func HangReport() string {
	if b, err := os.ReadFile(HangFile()); err == nil && len(b) > 0 {
		return string(b)
	}
	return "没有卡死记录"
}

// startHeartbeat 每 3 秒往日志里写一行，凭这个能看出程序本身有没有在跑
func startHeartbeat() {
	go func() {
		for {
			time.Sleep(3 * time.Second)
			logStep("心跳 goroutines=%d", runtime.NumGoroutine())
		}
	}()
}
