//go:build windows

package main

// Windows 打印实现。
//
// 分三条路走，尽量不装额外东西：
//   - 图片（jpg/png/bmp/gif）：用系统自带的 GDI+（System.Drawing.Printing）直接排版打印，单/双面可控
//   - PDF：调用 SumatraPDF 的命令行（约 6MB 的绿色 exe，放在 LanDrop.exe 同目录即可），单/双面可控
//   - 其它（docx/xlsx/pptx/txt…）：走系统「打印」谓词，由默认程序打印，双面跟随系统默认设置
//
// 打印机一律用 Windows 的默认打印机。

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	duplexSimplex     = 1 // 单面
	duplexVertical    = 2 // 双面 · 长边翻转（像书本，需要打印机有自动双面器）
	duplexHorizontal  = 3 // 双面 · 短边翻转（像便签本，同上）
	duplexManual      = 4 // 手动双面（默认按翻长边提示）：先打奇数页，提示翻纸，再打偶数页
	duplexManualLong  = 5 // 手动双面 · 翻长边（像翻书，左右翻）
	duplexManualShort = 6 // 手动双面 · 翻短边（像翻日历，上下翻）
)

var (
	printerOnce sync.Once
	printerName string
)

// isManual 是否走「打两遍 + 中途翻纸」的手动双面
func isManual(d int) bool {
	return d == duplexManual || d == duplexManualLong || d == duplexManualShort
}

// flipLong 翻面方向：true=沿长边翻（左右翻，像翻书），false=沿短边翻（上下翻，像翻日历）
func flipLong(d int) bool {
	return d != duplexManualShort
}

func duplexText(d int) string {
	switch d {
	case duplexVertical:
		return "双面·长边翻转"
	case duplexHorizontal:
		return "双面·短边翻转"
	case duplexManual:
		return "手动双面（奇偶页两遍）"
	case duplexManualLong:
		return "手动双面 · 翻长边"
	case duplexManualShort:
		return "手动双面 · 翻短边"
	default:
		return "单面"
	}
}

func exeDir() string {
	p, err := os.Executable()
	if err != nil {
		return "."
	}
	return filepath.Dir(p)
}

// defaultPrinter 取默认打印机名，只查一次
func defaultPrinter() string {
	printerOnce.Do(func() {
		out, err := runPowerShell(`(Get-CimInstance Win32_Printer -Filter "Default=TRUE" | Select-Object -First 1).Name`, 15*time.Second)
		if err == nil {
			printerName = strings.TrimSpace(out)
		}
	})
	return printerName
}

func runPowerShell(script string, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(decodeConsole(out))
	if ctx.Err() != nil {
		return "", fmt.Errorf("调用 PowerShell 超时")
	}
	if err != nil {
		if text == "" {
			text = err.Error()
		}
		return "", fmt.Errorf("%s", firstLine(text))
	}
	return text, nil
}

func firstLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i > 0 {
		return strings.TrimSpace(s[:i])
	}
	if len(s) > 160 {
		return s[:160]
	}
	return strings.TrimSpace(s)
}

// printFileWindows 是交给 core.Options.Print 的实现
func printFileWindows(path string, duplex, copies int) (string, error) {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".pdf":
		return printPDF(path, duplex, copies)
	case ".jpg", ".jpeg", ".png", ".bmp", ".gif", ".tif", ".tiff":
		return printImage(path, duplex, copies)
	case ".doc", ".docx", ".rtf":
		return printWord(path, duplex, copies)
	default:
		return printViaShell(path)
	}
}

// ---------- 图片 ----------

const imagePS = `param([string]$Path,[int]$Duplex=1,[int]$Copies=1)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Drawing
$ps = New-Object System.Drawing.Printing.PrinterSettings
$name = $ps.PrinterName
if (-not $name) { Write-Output 'ERR:NOPRINTER'; exit 3 }
$doc = New-Object System.Drawing.Printing.PrintDocument
$doc.PrinterSettings.PrinterName = $name
try { $doc.PrinterSettings.Duplex = [System.Drawing.Printing.Duplex]$Duplex } catch { }
if ($Copies -gt 1) { $doc.PrinterSettings.Copies = $Copies }
$doc.DocumentName = [System.IO.Path]::GetFileName($Path)
$script:src = [System.Drawing.Image]::FromFile($Path)
$doc.add_PrintPage({
  param($sender, $e)
  $e.Graphics.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
  $b = $e.MarginBounds
  $k = [Math]::Min($b.Width / $script:src.Width, $b.Height / $script:src.Height)
  $w = [int]($script:src.Width * $k)
  $h = [int]($script:src.Height * $k)
  $x = $b.Left + [int](($b.Width - $w) / 2)
  $y = $b.Top + [int](($b.Height - $h) / 2)
  $e.Graphics.DrawImage($script:src, $x, $y, $w, $h)
})
$doc.Print()
$script:src.Dispose()
Write-Output $name
`

// scriptFile 把脚本写到临时目录。
// 必须写 UTF-8 BOM + CRLF：Windows PowerShell 5.1 读没有 BOM 的文件会按 GBK 解码，
// 中文注释会吞掉换行符，导致语法错误（报的就是 .ps1 某一行 “意外的标记”）。
func scriptFile(name, body string) (string, error) {
	p := filepath.Join(os.TempDir(), name)
	body = strings.ReplaceAll(body, "\r\n", "\n")
	body = strings.ReplaceAll(body, "\n", "\r\n")
	data := append([]byte{0xEF, 0xBB, 0xBF}, []byte(body)...)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		return "", err
	}
	return p, nil
}

func printImage(path string, duplex, copies int) (string, error) {
	// 双面（含手动双面）直接交给驱动：把 2/3 写进任务，驱动自己翻纸
	manual := isManual(duplex)
	if manual {
		if flipLong(duplex) {
			duplex = duplexVertical
		} else {
			duplex = duplexHorizontal
		}
	}
	ps1, err := scriptFile("landrop-print-image.ps1", imagePS)
	if err != nil {
		return "", fmt.Errorf("写打印脚本失败：%v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-File", ps1, "-Path", path,
		"-Duplex", fmt.Sprint(duplex), "-Copies", fmt.Sprint(copies))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(decodeConsole(out))
	if ctx.Err() != nil {
		return "", fmt.Errorf("打印超时，请检查打印机是否卡纸或缺纸")
	}
	if err != nil {
		if text == "" {
			text = err.Error()
		}
		return "", fmt.Errorf("%s", firstLine(text))
	}
	printer := firstLine(text)
	if printer == "" {
		printer = defaultPrinter()
	}
	if printer == "" {
		printer = "默认打印机"
	}
	if manual {
		return printer + " · 图片只有一面，已按单面提交", nil
	}
	return printer + " · " + duplexText(duplex), nil
}

// ---------- PDF ----------

// findSumatra 找 SumatraPDF：先找同目录（绿色版），再找常见安装位置
func findSumatra() string {
	candidates := []string{
		filepath.Join(exeDir(), "SumatraPDF.exe"),
		filepath.Join(exeDir(), "tools", "SumatraPDF.exe"),
	}
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA", "ProgramW6432"} {
		base := os.Getenv(env)
		if base == "" {
			continue
		}
		candidates = append(candidates,
			filepath.Join(base, "SumatraPDF", "SumatraPDF.exe"),
			filepath.Join(base, "SumatraPDF", "SumatraPDF-3.4.6-64.exe"))
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

// findMutool 找 mutool：先找同目录（绿色版），再找常见的 MuPDF 安装位置
func findMutool() string {
	candidates := []string{
		filepath.Join(exeDir(), "mutool.exe"),
		filepath.Join(exeDir(), "tools", "mutool.exe"),
	}
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA", "ProgramW6432"} {
		base := os.Getenv(env)
		if base == "" {
			continue
		}
		candidates = append(candidates,
			filepath.Join(base, "MuPDF", "mutool.exe"),
			filepath.Join(base, "mupdf", "mutool.exe"))
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

func mutoolReady() bool { return findMutool() != "" }

// renderPagePNG 把 PDF 第 page 页渲染成宽 640 像素的 PNG（手机端缩略图用）。
// 两条路：同目录若有 mutool.exe 就用它；没有则用 Windows 自带的 Windows.Data.Pdf（pdfium，跟 Edge 同一个引擎），
// 后者不占安装包体积，Win10/11 都有。
func renderPagePNG(path string, page int) ([]byte, error) {
	if page < 1 {
		page = 1
	}
	if exe := findMutool(); exe != "" {
		return renderWithMutool(exe, path, page)
	}
	return renderWithWinRT(path, page)
}

func pageRenderReady() bool { return true }

// renderWithMutool 走 mutool 命令行
func renderWithMutool(exe, path string, page int) ([]byte, error) {
	dir, err := os.MkdirTemp("", "landrop-pv")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "p.png")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "draw", "-q", "-F", "png", "-w", "640", "-o", out, path, strconv.Itoa(page))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	o, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("渲染第 %d 页超时", page)
	}
	if err != nil {
		msg := firstLine(strings.TrimSpace(decodeConsole(o)))
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("渲染第 %d 页失败：%s", page, msg)
	}
	b, err := os.ReadFile(out)
	if err != nil || len(b) == 0 {
		return nil, fmt.Errorf("渲染第 %d 页失败：没有输出", page)
	}
	return b, nil
}

// pdfPageCount 用系统自带的 PDF 引擎数页数（不启动 Word，省内存也不卡）
func pdfPageCount(path string) (int, error) {
	dir, err := os.MkdirTemp("", "landrop-pc")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(dir)
	script := filepath.Join(dir, "count.ps1")
	if err := os.WriteFile(script, []byte(renderScript), 0o644); err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script,
		"-In", path, "-Count")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	o, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return 0, fmt.Errorf("数页数超时")
	}
	if err != nil {
		msg := firstLine(strings.TrimSpace(decodeConsole(o)))
		if msg == "" {
			msg = err.Error()
		}
		return 0, fmt.Errorf("%s", msg)
	}
	n := 0
	fmt.Sscanf(strings.TrimSpace(decodeConsole(o)), "%d", &n)
	if n <= 0 {
		return 0, fmt.Errorf("数不出页数")
	}
	return n, nil
}

// renderWithWinRT 走系统自带的 Windows.Data.Pdf（免装任何东西）
func renderWithWinRT(path string, page int) ([]byte, error) {
	dir, err := os.MkdirTemp("", "landrop-pv")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	script := filepath.Join(dir, "render.ps1")
	if err := os.WriteFile(script, []byte(renderScript), 0o644); err != nil {
		return nil, err
	}
	out := filepath.Join(dir, "p.png")
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script,
		"-In", path, "-Page", strconv.Itoa(page), "-Width", "640", "-Out", out)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	o, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("渲染第 %d 页超时", page)
	}
	if err != nil {
		msg := firstLine(strings.TrimSpace(decodeConsole(o)))
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("渲染第 %d 页失败：%s", page, msg)
	}
	b, err := os.ReadFile(out)
	if err != nil || len(b) == 0 {
		return nil, fmt.Errorf("渲染第 %d 页失败：没有输出", page)
	}
	return b, nil
}

// renderScript 用 Windows 自带的 PDF 引擎把某一页画成 PNG
const renderScript = `param([string]$In, [int]$Page = 1, [int]$Width = 640, [string]$Out, [switch]$Count)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Runtime.WindowsRuntime | Out-Null

$opAsTask = ([System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
        $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and
        $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncOperation` + "`" + `1' })[0]
$actAsTask = ([System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
        $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and
        $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncAction' })[0]

function Await($op, $type) {
    $task = $opAsTask.MakeGenericMethod($type).Invoke($null, @($op))
    $task.Wait(-1) | Out-Null
    $task.Result
}
function AwaitAct($act) {
    $task = $actAsTask.Invoke($null, @($act))
    $task.Wait(-1) | Out-Null
}

[Windows.Storage.StorageFile, Windows.Storage, ContentType = WindowsRuntime] | Out-Null
[Windows.Data.Pdf.PdfDocument, Windows.Data.Pdf, ContentType = WindowsRuntime] | Out-Null
[Windows.Data.Pdf.PdfPageRenderOptions, Windows.Data.Pdf, ContentType = WindowsRuntime] | Out-Null
[Windows.Storage.Streams.InMemoryRandomAccessStream, Windows.Storage, ContentType = WindowsRuntime] | Out-Null

$file = Await ([Windows.Storage.StorageFile]::GetFileFromPathAsync($In)) ([Windows.Storage.StorageFile])
$doc = Await ([Windows.Data.Pdf.PdfDocument]::LoadFromFileAsync($file)) ([Windows.Data.Pdf.PdfDocument])
if ($Count) { Write-Output $doc.PageCount; exit 0 }
if ($Page -lt 1 -or $Page -gt $doc.PageCount) { throw ('ERR:PAGERANGE ' + $doc.PageCount) }

$page = $doc.GetPage($Page - 1)
$opt = New-Object Windows.Data.Pdf.PdfPageRenderOptions
$opt.DestinationWidth = [uint32]$Width
$stream = New-Object Windows.Storage.Streams.InMemoryRandomAccessStream
AwaitAct ($page.RenderToStreamAsync($stream, $opt))
$stream.Seek(0)
$src = [System.IO.WindowsRuntimeStreamExtensions]::AsStreamForRead($stream)
$dst = [System.IO.File]::Create($Out)
$src.CopyTo($dst)
$dst.Close()
$src.Close()
`

// sumatraPrint 让 SumatraPDF 按指定页面设置打一遍
func sumatraPrint(exe, path, setting string, copies int) error {
	if copies > 1 {
		setting = fmt.Sprintf("%s,%dx", setting, copies)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-print-to-default", "-silent", "-print-settings", setting, path)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return fmt.Errorf("打印超时，请检查打印机状态")
	}
	if err != nil {
		msg := firstLine(strings.TrimSpace(decodeConsole(out)))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("SumatraPDF 打印失败：%s", msg)
	}
	return nil
}

func printPDF(path string, duplex, copies int) (string, error) {
	exe := findSumatra()
	if exe == "" {
		return "", fmt.Errorf("打印 PDF 需要 SumatraPDF：下载便携版（约 6MB，免安装）后把 SumatraPDF.exe 放到 LanDrop.exe 同一目录。下载地址 https://www.sumatrapdfreader.org/download-free-pdf-viewer")
	}
	printer := defaultPrinter()
	if printer == "" {
		printer = "默认打印机"
	}

	// 双面（含手动双面）只提交一个任务：SumatraPDF 把 duplex 写进打印设置，
	// 打印机驱动看到双面请求后自己分正反面、自己弹翻纸提示。
	if isManual(duplex) {
		setting := "duplexlong"
		if !flipLong(duplex) {
			setting = "duplexshort"
		}
		if err := sumatraPrint(exe, path, setting, copies); err != nil {
			return "", err
		}
		return printer + " · " + duplexText(duplex) + "（已交给打印机驱动，翻纸提示由驱动弹出）", nil
	}

	setting := "simplex"
	switch duplex {
	case duplexVertical:
		setting = "duplexlong"
	case duplexHorizontal:
		setting = "duplexshort"
	}
	if err := sumatraPrint(exe, path, setting, copies); err != nil {
		return "", err
	}
	return printer + " · " + duplexText(duplex), nil
}

// waitQueueEmpty 等打印队列真的排空：spooler 里没任务、而且连续几次都没任务才算。
// 驱动有时候秒速把任务从队列里取走（打印机还在慢慢出纸），所以只看一次"0"会误判。
func waitQueueEmpty(printer string, timeout time.Duration) bool {
	name := strings.ReplaceAll(printer, "'", "''")
	script := fmt.Sprintf(`$a = @(Get-PrintJob -PrinterName '%s' -ErrorAction SilentlyContinue).Count
$b = @(Get-CimInstance Win32_PrintJob -ErrorAction SilentlyContinue | Where-Object { $_.Name -like '*%s*' }).Count
Write-Output ($a + $b)`, name, name)
	start := time.Now()
	empty := 0
	for {
		if time.Since(start) > timeout {
			return false
		}
		out, err := runPowerShell(script, 20*time.Second)
		if err == nil && strings.TrimSpace(out) == "0" {
			empty++
			if empty >= 3 && time.Since(start) >= 3*time.Second {
				return true
			}
		} else {
			empty = 0
		}
		time.Sleep(1500 * time.Millisecond)
	}
}

// driverCanDuplex 问打印机驱动支不支持双面（没有双面器的驱动通常把"手动双面"报成支持）。
// 支持就把双面交给驱动处理——驱动打完全自己提醒你翻纸，跟 WPS 里的表现一样。
func driverCanDuplex(printer string) bool {
	name := strings.ReplaceAll(strings.TrimSpace(printer), "'", "''")
	set := ""
	if name != "" {
		set = fmt.Sprintf("$ps.PrinterName = '%s'", name)
	}
	script := fmt.Sprintf(`Add-Type -AssemblyName System.Drawing -ErrorAction SilentlyContinue
$ps = New-Object System.Drawing.Printing.PrinterSettings
%s
if ($ps.IsValid -and $ps.CanDuplex) { 'yes' } else { 'no' }`, set)
	out, err := runPowerShell(script, 25*time.Second)
	if err != nil {
		logStep("探测双面能力失败：%v", err)
		return false
	}
	return strings.Contains(strings.ToLower(out), "yes")
}

// ---------- 其它格式：交给系统默认程序 ----------

func printViaShell(path string) (string, error) {
	quoted := "'" + strings.ReplaceAll(path, "'", "''") + "'"
	_, err := runPowerShell(fmt.Sprintf("Start-Process -FilePath %s -Verb Print", quoted), 60*time.Second)
	if err != nil {
		return "", fmt.Errorf("这台电脑没有能打印这种文件的程序：%s", err.Error())
	}
	printer := defaultPrinter()
	if printer == "" {
		printer = "默认打印机"
	}
	return printer + " · 双面跟随系统默认设置（手动双面只支持 PDF）", nil
}

// ---------- Word / WPS（doc、docx、rtf） ----------

// promptFlip 手动双面时提示用户翻纸，long=true 提示左右翻（沿长边）
func promptFlip(long bool) {
	way := "像翻书一样，把整叠纸【左右翻面】（沿长边翻转）"
	hint := "这样第二面才是正的。"
	if !long {
		way = "像翻日历一样，把整叠纸【上下翻面】（沿短边翻转）"
		hint = "如果第二面倒过来了，改用「手动双面 · 翻长边」再打一次。"
	}
	messageBeep()
	messageBox(0,
		"第一面已经打完（奇数页）。\n\n"+
			way+"，再放回进纸盒，点「确定」继续打第二面。\n"+
			hint,
		"手动双面 · 请翻纸", mbOK|mbIconWarning|mbTopMost|mbSetForeground)
	logStep("已提示翻纸，等待用户确认")
}

// Word/WPS 打印脚本。
// 注意：脚本内容保持纯 ASCII，并且 scriptFile 会加 BOM —— PowerShell 5.1 对
// 无 BOM 的 UTF-8 会按本地代码页解码，中文会把换行吃掉造成语法错误。
// PrintOut 位置参数：Range, OutputFileName, PrintToFile, Collate, Copies, Pages, PageType
//
//	Range=0（wdPrintAllDocument）打全部；Range=4（wdPrintRangeOfPages）+ Pages="1,3" 只打指定页
//
// Options.PrintBackground 关掉，PrintOut 才会等到真正送进队列再返回，两遍打不会抢跑。
const wordPS = `param([string]$Path,[string]$Pages='',[int]$Copies=1,[switch]$Count)
$ErrorActionPreference = 'Stop'
$app = $null
$used = ''
foreach ($id in @('KWps.Application','Word.Application')) {
  try { $app = New-Object -ComObject $id; $used = $id; break } catch { }
}
if ($app -eq $null) { Write-Output 'ERR:NOOFFICE'; exit 3 }
try { $app.Visible = $false } catch { }
try { $app.DisplayAlerts = 0 } catch { }
try { $app.Options.PrintBackground = $false } catch { }
$doc = $null
try { $doc = $app.Documents.Open($Path, $false, $true) } catch { $doc = $app.Documents.Open($Path) }
if ($Count) {
  $n = $doc.ComputeStatistics(2)
  $doc.Close(0)
  try { $app.Quit() } catch { }
  Write-Output $n
  exit 0
}
$rng = 0
if ($Pages -ne '') { $rng = 4 }
$out = ''
$ptf = $false
$col = $true
$cop = $Copies
$pgs = $Pages.Replace('|', ',')
$ptype = 0
$doc.PrintOut([ref]$rng,[ref]$out,[ref]$ptf,[ref]$col,[ref]$cop,[ref]$pgs,[ref]$ptype)
$doc.Close(0)
try { $app.Quit() } catch { }
Write-Output ('ok ' + $used)
`

// wordDuplexPS：把双面临时设成打印机默认（Set-PrintConfiguration），让 Word 打一个
// 普通任务，翻纸提示由打印机驱动自己弹；打完立刻还原。改不了（没权限）就输出
// ERR:SETDUPLEX，Go 那边退回「自己分两遍」。
const wordDuplexPS = `param([string]$Path,[string]$Edge='long',[int]$Copies=1)
$ErrorActionPreference = 'Stop'
$pr = (Get-CimInstance Win32_Printer -Filter "Default=TRUE" | Select-Object -First 1).Name
if (-not $pr) { Write-Output 'ERR:NOPRINTER'; exit 3 }
$mode = 'TwoSidedLongEdge'
if ($Edge -eq 'short') { $mode = 'TwoSidedShortEdge' }
$old = $null
try {
  $old = (Get-PrintConfiguration -PrinterName $pr).DuplexingMode
  Set-PrintConfiguration -PrinterName $pr -DuplexingMode $mode
} catch {
  Write-Output ('ERR:SETDUPLEX ' + $_.Exception.Message)
  exit 4
}
$err = ''
$used = ''
try {
  $app = $null
  foreach ($id in @('KWps.Application','Word.Application')) {
    try { $app = New-Object -ComObject $id; $used = $id; break } catch { }
  }
  if ($app -eq $null) { throw 'ERR:NOOFFICE' }
  try { $app.Visible = $false } catch { }
  try { $app.DisplayAlerts = 0 } catch { }
  try { $app.Options.PrintBackground = $false } catch { }
  $doc = $null
  try { $doc = $app.Documents.Open($Path, $false, $true) } catch { $doc = $app.Documents.Open($Path) }
  if ($Copies -gt 1) {
    $rng = 0
    $out = ''
    $ptf = $false
    $col = $true
    $cop = $Copies
    $pgs = ''
    $ptype = 0
    $doc.PrintOut([ref]$rng,[ref]$out,[ref]$ptf,[ref]$col,[ref]$cop,[ref]$pgs,[ref]$ptype)
  } else {
    $doc.PrintOut()
  }
  Start-Sleep -Seconds 2
  $doc.Close(0)
  try { $app.Quit() } catch { }
} catch {
  $err = $_.Exception.Message
} finally {
  if ($old) { try { Set-PrintConfiguration -PrinterName $pr -DuplexingMode $old } catch { } }
}
if ($err -ne '') { Write-Output $err; exit 5 }
Write-Output ('ok ' + $used)
`

func execPS(ps1 string, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	all := append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", ps1}, args...)
	cmd := exec.CommandContext(ctx, "powershell.exe", all...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(decodeConsole(out))
	if ctx.Err() != nil {
		return "", fmt.Errorf("调用 Word 超时（文档可能太大或 Word 弹了对话框）")
	}
	if err != nil {
		if text == "" {
			text = err.Error()
		}
		if msg := mapPSError(text); msg != "" {
			return "", fmt.Errorf("%s", msg)
		}
		return "", fmt.Errorf("%s", firstLine(text))
	}
	if msg := mapPSError(text); msg != "" {
		return "", fmt.Errorf("%s", msg)
	}
	return text, nil
}

// mapPSError 把脚本里用 ASCII 打出来的错误码翻译成中文（脚本保持纯 ASCII，避免编码坑）
func mapPSError(text string) string {
	switch {
	case strings.Contains(text, "ERR:NOOFFICE"):
		return "这台电脑没装 Word 或 WPS，打不了 Word 文档（可先另存为 PDF 再打）"
	case strings.Contains(text, "ERR:NOPRINTER"):
		return "没找到默认打印机，请先在系统里设好默认打印机"
	case strings.Contains(text, "ERR:SETDUPLEX"):
		return "改不了打印机默认设置（可能没有管理员权限）"
	case strings.Contains(text, "ERR:TOPDF"):
		return "WPS 没能把文档转成 PDF（可能是文档损坏或 WPS 弹了对话框）"
	}
	return ""
}

// pageList 生成 "1,3,5" 这样的页码范围字符串（Word 的 Pages 参数用）
func pageList(n int, odd bool) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		if (i%2 == 1) != odd {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		fmt.Fprint(&b, i)
	}
	return b.String()
}

func printWord(path string, duplex, copies int) (string, error) {
	printer := defaultPrinter()
	if printer == "" {
		printer = "默认打印机"
	}

	// 双面：WPS/Word 的 COM 打印不吃「双面」这个属性（改打印机默认设置也会被
	// WPS 自己缓存的打印配置盖掉，实测四张纸连打、驱动不弹窗），所以改成：
	// 先用 WPS 自己把文档导出成 PDF（版式跟打印一致），再用 SumatraPDF 带着
	// duplex 设置打——这才是真正把双面属性交给打印机驱动的那条路。
	if duplex != duplexSimplex {
		if msg, err, ok := wordViaPDF(path, duplex, copies); ok {
			return printer + " · " + msg, nil
		} else if err != nil {
			logStep("Word 转 PDF 后打印失败：%v", err)
		}
		logStep("转 PDF 那条路走不通，退回自己分两遍")
	}

	ps1, err := scriptFile("landrop-print-word.ps1", wordPS)
	if err != nil {
		return printViaShell(path)
	}

	// 单面（或上面没能交给驱动时）
	if !isManual(duplex) {
		if _, err := execPS(ps1, 180*time.Second, "-Path", path, "-Copies", fmt.Sprint(copies)); err != nil {
			logStep("Word 打印失败，退回系统打印：%v", err)
			return printViaShell(path)
		}
		return printer + " · 单面", nil
	}

	// 兜底的手动双面：先数页数（docx 直接读文件里存的页数，不启动 Office），再分两遍打
	n, err := docxPages(path)
	if err != nil || n <= 0 {
		n, err = wordPageCount(path)
	}
	if err != nil || n <= 0 {
		logStep("数页数失败，退回单面：%v", err)
		if _, err := execPS(ps1, 180*time.Second, "-Path", path, "-Copies", fmt.Sprint(copies)); err != nil {
			return printViaShell(path)
		}
		return printer + " · 数不出页数，按单面打的", nil
	}
	odd := pageList(n, true)
	even := pageList(n, false)
	if odd != "" {
		if _, err := execPS(ps1, 300*time.Second, "-Path", path, "-Pages", strings.ReplaceAll(odd, ",", "|"), "-Copies", fmt.Sprint(copies)); err != nil {
			return "", err
		}
		time.Sleep(2500 * time.Millisecond)
	}
	if even == "" {
		return printer + " · 只有一页，按单面打的", nil
	}
	promptFlip(flipLong(duplex))
	if _, err := execPS(ps1, 300*time.Second, "-Path", path, "-Pages", strings.ReplaceAll(even, ",", "|"), "-Copies", fmt.Sprint(copies)); err != nil {
		return "", err
	}
	return printer + " · " + duplexText(duplex) + fmt.Sprintf("（%d 页 · 先打 %s，翻纸后打 %s）", n, odd, even), nil
}

// wordToPDFPS 用 WPS/Word 自己把文档导出成 PDF（版式跟它打印出来的一致）
const wordToPDFPS = `param([string]$Path,[string]$Out)
$ErrorActionPreference = 'Stop'
if (Test-Path $Out) { Remove-Item $Out -Force }
$app = $null
foreach ($id in @('KWps.Application','Word.Application')) {
  try { $app = New-Object -ComObject $id; break } catch { }
}
if ($app -eq $null) { Write-Output 'ERR:NOOFFICE'; exit 3 }
try { $app.Visible = $false } catch { }
try { $app.DisplayAlerts = 0 } catch { }
$doc = $null
try { $doc = $app.Documents.Open($Path, $false, $true) } catch { $doc = $app.Documents.Open($Path) }
$done = $false
try { $doc.ExportAsFixedFormat($Out, 17); $done = $true } catch { }
if (-not $done) {
  try { $doc.SaveAs($Out, 17); $done = $true } catch { }
}
try { $doc.Close(0) } catch { }
try { $app.Quit() } catch { }
if (-not (Test-Path $Out)) { Write-Output 'ERR:TOPDF'; exit 6 }
Write-Output 'ok'
`

// wordViaPDF 把 Word/WPS 文档转成临时 PDF，再用 SumatraPDF 带 duplex 设置打印，
// 双面属性由 SumatraPDF 写进打印任务，打印机驱动自己弹翻纸提示。
func wordViaPDF(path string, duplex, copies int) (string, error, bool) {
	exe := findSumatra()
	if exe == "" {
		return "", fmt.Errorf("没有 SumatraPDF"), false
	}
	ps1, err := scriptFile("landrop-word-topdf.ps1", wordToPDFPS)
	if err != nil {
		return "", err, false
	}
	dir, err := os.MkdirTemp("", "landrop-topdf")
	if err != nil {
		return "", err, false
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "landrop-print.pdf")
	if _, err := execPS(ps1, 300*time.Second, "-Path", path, "-Out", out); err != nil {
		return "", err, false
	}
	if st, err := os.Stat(out); err != nil || st.Size() == 0 {
		return "", fmt.Errorf("转出来的 PDF 是空的"), false
	}
	setting := "duplexlong"
	switch duplex {
	case duplexHorizontal, duplexManualShort:
		setting = "duplexshort"
	}
	if err := sumatraPrint(exe, out, setting, copies); err != nil {
		return "", err, true
	}
	return duplexText(duplex) + "（WPS 转 PDF 后交给打印机驱动，翻纸提示由驱动弹出）", nil, true
}

// wordByDriverDuplex 把双面设置临时写进打印机默认设置，让 Word 打一个任务，
// 驱动自己处理翻纸；打完立刻还原。delegated=false 表示改不了设置（多半没权限）。
func wordByDriverDuplex(path string, duplex, copies int) (string, error, bool) {
	edge := "long"
	switch duplex {
	case duplexHorizontal, duplexManualShort:
		edge = "short"
	}
	ps1, err := scriptFile("landrop-print-word-duplex.ps1", wordDuplexPS)
	if err != nil {
		return "", nil, false
	}
	if _, err := execPS(ps1, 600*time.Second, "-Path", path, "-Edge", edge, "-Copies", fmt.Sprint(copies)); err != nil {
		if strings.Contains(err.Error(), "改不了打印机默认设置") {
			return "", nil, false
		}
		return "", err, true
	}
	if isManual(duplex) {
		return duplexText(duplex) + "（已交给打印机驱动，翻纸提示由驱动弹出）", nil, true
	}
	return duplexText(duplex), nil, true
}

var reDocxPages = regexp.MustCompile(`<Pages>(\d+)</Pages>`)

// docxPages 从 docx（本质是 zip）的 docProps/app.xml 里读 Word 存好的页数。
// 预览和打印前都用它，不启动 Word/WPS，4G 内存的机器不会被拖死。
func docxPages(path string) (int, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return 0, err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if !strings.EqualFold(f.Name, "docProps/app.xml") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return 0, err
		}
		b, err := io.ReadAll(io.LimitReader(rc, 1<<20))
		rc.Close()
		if err != nil {
			return 0, err
		}
		if m := reDocxPages.FindSubmatch(b); len(m) == 2 {
			if v, _ := strconv.Atoi(string(m[1])); v > 0 {
				return v, nil
			}
		}
	}
	return 0, fmt.Errorf("这份 docx 里没记页数")
}

// wordPageCount 用 Word/WPS 打开文档数页数（PDF 也能数：Word 会把 PDF 转成文档）
func wordPageCount(path string) (int, error) {
	ps1, err := scriptFile("landrop-print-word.ps1", wordPS)
	if err != nil {
		return 0, err
	}
	out, err := execPS(ps1, 120*time.Second, "-Path", path, "-Count")
	if err != nil {
		return 0, err
	}
	n := 0
	fmt.Sscanf(strings.TrimSpace(out), "%d", &n)
	if n <= 0 {
		return 0, fmt.Errorf("数不出页数")
	}
	return n, nil
}

// pageCountWindows 给打印预览用：图片固定 1 页，Word/PDF 交给 Word 数，其它数不出来返回 0
func pageCountWindows(path string) (int, error) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg", ".png", ".bmp", ".gif", ".tif", ".tiff":
		return 1, nil
	case ".pdf":
		if n, err := pdfPageCount(path); err == nil {
			return n, nil
		}
		return wordPageCount(path)
	case ".docx":
		if n, err := docxPages(path); err == nil && n > 0 {
			return n, nil
		}
		return wordPageCount(path)
	case ".doc", ".rtf":
		return wordPageCount(path)
	}
	return 0, fmt.Errorf("这个格式数不出页数")
}
