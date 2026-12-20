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
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
	text := strings.TrimSpace(string(out))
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
if (-not $name) { throw '没有找到默认打印机' }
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

func scriptFile(name, body string) (string, error) {
	p := filepath.Join(os.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		return "", err
	}
	return p, nil
}

func printImage(path string, duplex, copies int) (string, error) {
	manual := isManual(duplex)
	if manual {
		duplex = duplexSimplex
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
	text := strings.TrimSpace(string(out))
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
		return printer + " · 图片只有一面，按单面打印", nil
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
		msg := firstLine(strings.TrimSpace(string(o)))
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
		msg := firstLine(strings.TrimSpace(string(o)))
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
const renderScript = `param([string]$In, [int]$Page = 1, [int]$Width = 640, [string]$Out)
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
if ($Page -lt 1 -or $Page -gt $doc.PageCount) { throw "页号超出范围（共 $($doc.PageCount) 页）" }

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
		msg := firstLine(strings.TrimSpace(string(out)))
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

	// 手动双面：打印机没有自动双面器时走这条路
	if isManual(duplex) {
		if err := sumatraPrint(exe, path, "odd", copies); err != nil {
			return "", err
		}
		waitQueueEmpty(printer, 300*time.Second)
		promptFlip(flipLong(duplex))
		if err := sumatraPrint(exe, path, "even", copies); err != nil {
			return "", err
		}
		return printer + " · " + duplexText(duplex) + "（奇偶页两遍）", nil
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

// waitQueueEmpty 等打印队列排空，再提示用户翻纸；查不到队列就返回
func waitQueueEmpty(printer string, timeout time.Duration) bool {
	name := strings.ReplaceAll(printer, "'", "''")
	script := fmt.Sprintf(`(Get-PrintJob -PrinterName '%s' -ErrorAction SilentlyContinue | Measure-Object).Count`, name)
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		out, err := runPowerShell(script, 15*time.Second)
		if err != nil {
			return false
		}
		if strings.TrimSpace(out) == "0" {
			return true
		}
		time.Sleep(1500 * time.Millisecond)
	}
	return false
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
	messageBox(0,
		"第一面已经打完（奇数页）。\n\n"+
			way+"，再放回进纸盒，点「确定」继续打第二面。\n"+
			hint,
		"手动双面 · 请翻纸", mbOK|mbIconInfo)
}

const wordPS = `param([string]$Path,[string]$Pages='',[int]$Copies=1,[switch]$Count)
$ErrorActionPreference = 'Stop'
$app = $null
foreach ($id in @('Word.Application','KWps.Application')) {
  try { $app = New-Object -ComObject $id; break } catch { }
}
if ($app -eq $null) { throw '没有装 Word 或 WPS' }
try { $app.Visible = $false } catch { }
try { $app.DisplayAlerts = 0 } catch { }
$doc = $app.Documents.Open($Path, $false, $true)
if ($Count) {
  $n = $doc.ComputeStatistics(2)
  $doc.Close(0)
  try { $app.Quit() } catch { }
  Write-Output $n
  exit 0
}
if ($Pages -ne '') {
  $doc.PrintOut([ref]$false,[ref]$false,[ref]0,[ref]'',[ref]0,[ref]0,[ref]0,[ref]$Copies,[ref]$Pages)
} else {
  $doc.PrintOut([ref]$false,[ref]$false,[ref]0,[ref]'',[ref]0,[ref]0,[ref]0,[ref]$Copies)
}
$doc.Close(0)
try { $app.Quit() } catch { }
Write-Output 'ok'
`

func execPS(ps1 string, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	all := append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", ps1}, args...)
	cmd := exec.CommandContext(ctx, "powershell.exe", all...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if ctx.Err() != nil {
		return "", fmt.Errorf("调用 Word 超时（文档可能太大或 Word 弹了对话框）")
	}
	if err != nil {
		if text == "" {
			text = err.Error()
		}
		return "", fmt.Errorf("%s", firstLine(text))
	}
	return text, nil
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
	ps1, err := scriptFile("landrop-print-word.ps1", wordPS)
	if err != nil {
		return printViaShell(path)
	}

	// 普通打印：单面 / 由驱动默认
	if !isManual(duplex) {
		if _, err := execPS(ps1, 180*time.Second, "-Path", path, "-Copies", fmt.Sprint(copies)); err != nil {
			logStep("Word 打印失败，退回系统打印：%v", err)
			return printViaShell(path)
		}
		return printer + " · Word 打好了（双面由 Word/驱动默认决定）", nil
	}

	// 手动双面：先数页数，再分两遍打
	n, err := wordPageCount(path)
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
		if _, err := execPS(ps1, 300*time.Second, "-Path", path, "-Pages", odd, "-Copies", fmt.Sprint(copies)); err != nil {
			return "", err
		}
		waitQueueEmpty(printer, 300*time.Second)
	}
	if even == "" {
		return printer + " · 只有一页，按单面打的", nil
	}
	promptFlip(flipLong(duplex))
	if _, err := execPS(ps1, 300*time.Second, "-Path", path, "-Pages", even, "-Copies", fmt.Sprint(copies)); err != nil {
		return "", err
	}
	return printer + " · " + duplexText(duplex) + "（奇偶页两遍）", nil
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
	case ".pdf", ".doc", ".docx", ".rtf":
		return wordPageCount(path)
	}
	return 0, fmt.Errorf("这个格式数不出页数")
}
