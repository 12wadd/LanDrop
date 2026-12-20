// Package core 是局域网接收端的跨平台核心：口令、目录、存储、HTTP 接口、二维码。
// 不含任何平台相关的窗口/对话框代码，方便在任意系统上单独测试。
package core

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

// File 是一条接收记录
type File struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	At   int64  `json:"at"`
}

// Store 管理保存目录和已接收列表
type Store struct {
	mu    sync.Mutex
	dir   string
	items []File
}

func NewStore(dir string) *Store {
	return &Store{dir: dir}
}

func (s *Store) Dir() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dir
}

func (s *Store) SetDir(dir string) {
	s.mu.Lock()
	s.dir = dir
	s.mu.Unlock()
}

func (s *Store) Add(f File) {
	s.mu.Lock()
	s.items = append([]File{f}, s.items...)
	if len(s.items) > 100 {
		s.items = s.items[:100]
	}
	s.mu.Unlock()
}

func (s *Store) List() []File {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]File, len(s.items))
	copy(out, s.items)
	return out
}

// SanitizeName 去掉路径分隔符和非法字符，避免写到目录之外
func SanitizeName(name string) string {
	name = strings.TrimSpace(name)
	// Windows 和 POSIX 的分隔符都切开，防止写到目录之外
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`\/:*?"<>|`, r) || r < 32 {
			return '_'
		}
		return r
	}, name)
	if name == "" || name == "." || name == ".." {
		name = "未命名"
	}
	return name
}

// UniquePath 在同名文件已存在时追加 (1)(2)…，绝不覆盖
func UniquePath(dir, name string) string {
	name = SanitizeName(name)
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	target := filepath.Join(dir, name)
	for i := 1; ; i++ {
		if _, err := os.Stat(target); os.IsNotExist(err) {
			return target
		}
		target = filepath.Join(dir, fmt.Sprintf("%s(%d)%s", stem, i, ext))
	}
}

// ---------- 配置持久化 ----------

type config struct {
	Dir string `json:"dir"`
}

func ConfigFile() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "LanDrop", "config.json")
}

// LoadSavedDir 读上次保存的目录，没有就返回空
func LoadSavedDir() string {
	b, err := os.ReadFile(ConfigFile())
	if err != nil {
		return ""
	}
	var c config
	if json.Unmarshal(b, &c) != nil {
		return ""
	}
	return strings.TrimSpace(c.Dir)
}

// ApplyDir 校验目录可用（能建、能写），成功则持久化
func ApplyDir(store *Store, dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", fmt.Errorf("目录不能为空")
	}
	if strings.HasPrefix(dir, "~") {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, strings.TrimPrefix(dir, "~"))
		}
	}
	dir = filepath.Clean(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("建不了这个目录：%v", err)
	}
	probe := filepath.Join(dir, ".landrop-write-test")
	if err := os.WriteFile(probe, []byte("ok"), 0o644); err != nil {
		return "", fmt.Errorf("这个目录不能写：%v", err)
	}
	_ = os.Remove(probe)

	store.SetDir(dir)
	_ = persistDir(dir)
	return dir, nil
}

func persistDir(dir string) error {
	p := ConfigFile()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(config{Dir: dir}, "", "  ")
	return os.WriteFile(p, b, 0o644)
}

// ---------- App ----------

// Options 里所有回调都可以为空，为空时对应功能返回"不支持"
type Options struct {
	Port      int
	Dir       string
	Token     string
	PickDir   func() (string, error) // 弹系统选择框
	OpenDir   func(string) error     // 在资源管理器里打开
	Quit      func()                 // 退出整个程序
	OnReceive func(File)             // 收到文件后通知界面
	Diag      func() string          // 诊断信息（界面卡死时的调用栈）
	// Print 把刚收到的文件送去打印：duplex 1=单面 2=双面长边 3=双面短边 4/5/6=手动双面
	// 返回一句给人看的说明（含打印机名），为空表示这个平台不支持打印
	Print       func(path string, duplex, copies int) (string, error)
	PrinterName func() string // 默认打印机名，用于界面展示
	// PageCount 数文档页数，用于手机端打印预览；返回 0 表示数不出来
	PageCount func(path string) (int, error)
	// PDFReady PDF 打印条件是否具备（有没有找到 SumatraPDF），给手机端提前提示
	PDFReady func() bool
	// PageImage 把文档第 page 页渲染成 PNG（缩略图预览用，目前只支持 PDF）
	PageImage func(path string, page int) ([]byte, error)
	// PageImageReady 缩略图渲染条件是否具备（有没有找到 mutool）
	PageImageReady func() bool
	// Version 版本号，回给手机端判断新旧
	Version string
}

type App struct {
	Port  int
	Token string
	store *Store
	opts  Options
	pair  string

	noteMu sync.Mutex
	note   string
}

// SetNote 记录一条给界面看的最近状态（打印中 / 打印失败之类）
func (a *App) SetNote(s string) {
	a.noteMu.Lock()
	a.note = s
	a.noteMu.Unlock()
}

// Note 返回最近一条状态
func (a *App) Note() string {
	a.noteMu.Lock()
	defer a.noteMu.Unlock()
	return a.note
}

func randomToken() string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return "abcdef"
	}
	return hex.EncodeToString(b)[:6]
}

func New(opts Options) *App {
	if opts.Port == 0 {
		opts.Port = 8848
	}
	if opts.Token == "" {
		opts.Token = randomToken()
	}
	dir := opts.Dir
	if dir == "" {
		dir = LoadSavedDir()
	}
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, "Downloads", "小程序收件")
	}
	app := &App{Port: opts.Port, Token: opts.Token, store: NewStore(dir), opts: opts}
	_ = os.MkdirAll(dir, 0o755)
	app.pair = fmt.Sprintf("LF1|%s|%d|%s", LocalIPv4(), app.Port, app.Token)
	return app
}

func (a *App) Store() *Store { return a.store }
func (a *App) Dir() string   { return a.store.Dir() }
func (a *App) Files() []File { return a.store.List() }
func (a *App) Pair() string  { return a.pair }
func (a *App) SetPairIP(ip string) {
	a.pair = fmt.Sprintf("LF1|%s|%d|%s", ip, a.Port, a.Token)
}

// LocalIPv4 找本机私有地址，优先 192.168/10./172.16-31
func routeIPv4() string {
	d := net.Dialer{Timeout: 800 * time.Millisecond}
	conn, err := d.Dial("udp", "223.5.5.5:53")
	if err != nil {
		return ""
	}
	defer conn.Close()
	ua, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || ua.IP == nil {
		return ""
	}
	ip4 := ua.IP.To4()
	if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
		return ""
	}
	return ip4.String()
}

// LocalIPv4 返回本机在局域网里的地址：先用默认路由探测，
// 避免 VMware / Hyper-V / WSL 虚拟网卡的地址被误当成局域网地址。
var (
	ipMu     sync.Mutex
	ipCached string
)

// CachedIPv4 只读上一次探测到的地址，绝不阻塞界面线程
func CachedIPv4() string {
	ipMu.Lock()
	defer ipMu.Unlock()
	if ipCached == "" {
		return "127.0.0.1"
	}
	return ipCached
}

func setCachedIP(ip string) {
	ipMu.Lock()
	if ip != "" {
		ipCached = ip
	}
	ipMu.Unlock()
}

func LocalIPv4() string {
	ip := localIPv4()
	setCachedIP(ip)
	return ip
}

func localIPv4() string {
	if ip := routeIPv4(); ip != "" {
		return ip
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return "127.0.0.1"
	}
	best := ""
	for _, it := range ifaces {
		if it.Flags&net.FlagUp == 0 || it.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := it.Addrs()
		if err != nil {
			continue
		}
		for _, ad := range addrs {
			ipnet, ok := ad.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipnet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() {
				continue
			}
			s := ip4.String()
			if strings.HasPrefix(s, "192.168.") || strings.HasPrefix(s, "10.") {
				return s
			}
			if strings.HasPrefix(s, "172.") {
				var b int
				fmt.Sscanf(s, "172.%d.", &b)
				if b >= 16 && b <= 31 {
					return s
				}
			}
			if best == "" {
				best = s
			}
		}
	}
	if best == "" {
		return "127.0.0.1"
	}
	return best
}

// Listen 从指定端口起找空闲端口
func (a *App) Listen() (net.Listener, int, error) {
	var lastErr error
	for p := a.Port; p < a.Port+10; p++ {
		ln, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", p))
		if err == nil {
			a.Port = p
			a.SetPairIP(LocalIPv4())
			return ln, p, nil
		}
		lastErr = err
	}
	return nil, 0, lastErr
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (a *App) tokenOK(r *http.Request) bool {
	h := r.Header.Get("X-Token")
	if h == "" {
		h = r.URL.Query().Get("t")
	}
	if h == "" {
		h = r.URL.Query().Get("token")
	}
	return h == a.Token
}

// Handler 返回全部 HTTP 路由
func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
		out := map[string]any{"ok": true, "app": "LanDrop", "port": a.Port,
			"print": a.opts.Print != nil}
		if a.opts.PrinterName != nil {
			out["printer"] = a.opts.PrinterName()
		}
		if a.opts.PDFReady != nil {
			out["pdf"] = a.opts.PDFReady()
		}
		// thumb：能不能把 PDF 页面渲染成缩略图（需要 mutool）
		out["thumb"] = a.opts.PageImage != nil && a.opts.PageImageReady != nil && a.opts.PageImageReady()
		out["ver"] = a.opts.Version
		writeJSON(w, 200, out)
	})
	mux.HandleFunc("/qr.png", func(w http.ResponseWriter, r *http.Request) {
		ip := r.URL.Query().Get("ip")
		pair := a.pair
		if ip != "" {
			pair = fmt.Sprintf("LF1|%s|%d|%s", ip, a.Port, a.Token)
		}
		png, err := qrcode.Encode(pair, qrcode.Medium, 300)
		if err != nil {
			http.Error(w, "二维码生成失败", 500)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	})
	mux.HandleFunc("/upload", a.handleUpload)
	mux.HandleFunc("/api/print", a.handlePrint)
	mux.HandleFunc("/api/preview", a.handlePreview)
	mux.HandleFunc("/api/raw", a.handleRaw)
	mux.HandleFunc("/api/page", a.handlePage)
	mux.HandleFunc("/api/diag", func(w http.ResponseWriter, r *http.Request) {
		if !a.tokenOK(r) {
			writeJSON(w, 401, map[string]any{"ok": false, "error": "口令错误，请重新扫码配对"})
			return
		}
		if a.opts.Diag == nil {
			writeJSON(w, 501, map[string]any{"ok": false, "error": "这个电脑端不支持诊断"})
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, a.opts.Diag())
	})
	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{
			"ok": true, "dir": a.store.Dir(), "port": a.Port,
			"files": a.store.List(), "pair": a.pair, "note": a.Note(),
		})
	})
	mux.HandleFunc("/api/dir", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeJSON(w, 200, map[string]any{"ok": true, "dir": a.store.Dir()})
			return
		}
		var body struct {
			Dir string `json:"dir"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "参数不对"})
			return
		}
		dir, err := ApplyDir(a.store, body.Dir)
		if err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "dir": dir})
	})
	mux.HandleFunc("/api/pickdir", func(w http.ResponseWriter, r *http.Request) {
		if a.opts.PickDir == nil {
			writeJSON(w, 501, map[string]any{"ok": false, "error": "这个平台不支持弹窗选目录"})
			return
		}
		picked, err := a.opts.PickDir()
		if err != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		dir, err := ApplyDir(a.store, picked)
		if err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "dir": dir})
	})
	mux.HandleFunc("/api/open", func(w http.ResponseWriter, r *http.Request) {
		if a.opts.OpenDir != nil {
			_ = a.opts.OpenDir(a.store.Dir())
		}
		w.WriteHeader(200)
	})
	mux.HandleFunc("/api/quit", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true})
		if a.opts.Quit != nil {
			go func() { time.Sleep(120 * time.Millisecond); a.opts.Quit() }()
		}
	})
	mux.HandleFunc("/panel", a.handlePanel)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "/panel", 302)
	})
	return mux
}

func (a *App) handleUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"ok": false, "error": "只接受 POST"})
		return
	}
	if !a.tokenOK(r) {
		writeJSON(w, 401, map[string]any{"ok": false, "error": "口令错误，请重新扫码配对"})
		return
	}
	// 原始文件名：优先 X-Filename 头（URL 编码），再退化到 ?fn=（已解码）
	origName := ""
	if h := r.Header.Get("X-Filename"); h != "" {
		if v, err := url.QueryUnescape(h); err == nil {
			origName = v
		} else {
			origName = h
		}
	}
	if origName == "" {
		origName = r.URL.Query().Get("fn")
	}

	mr, err := r.MultipartReader()
	if err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "需要 multipart/form-data"})
		return
	}
	// 打印参数：?print=1 / X-Print: 1，duplex 1=单面 2=双面长边 3=双面短边 4=手动 5=手动翻长边 6=手动翻短边
	wantPrint := r.URL.Query().Get("print") == "1" || r.Header.Get("X-Print") == "1"
	duplex := atoiDefault(r.URL.Query().Get("duplex"), 1)
	if duplex < 1 || duplex > 6 { // 4/5/6 = 手动双面（5 翻长边、6 翻短边）
		duplex = 1
	}
	copies := atoiDefault(r.URL.Query().Get("copies"), 1)
	if copies < 1 || copies > 20 {
		copies = 1
	}

	var saved []File
	var printRes *PrintResult
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			writeJSON(w, 500, map[string]any{"ok": false, "error": "读取失败：" + err.Error()})
			return
		}
		if part.FileName() == "" {
			_ = part.Close()
			continue
		}
		fn := part.FileName()
		if origName != "" {
			fn = origName
			origName = ""
		}
		dst := UniquePath(a.store.Dir(), fn)
		if err := os.MkdirAll(a.store.Dir(), 0o755); err != nil {
			_ = part.Close()
			writeJSON(w, 500, map[string]any{"ok": false, "error": "目录不可写：" + err.Error()})
			return
		}
		f, err := os.Create(dst)
		if err != nil {
			_ = part.Close()
			writeJSON(w, 500, map[string]any{"ok": false, "error": "写盘失败：" + err.Error()})
			return
		}
		n, copyErr := io.Copy(f, part)
		closeErr := f.Close()
		_ = part.Close()
		if copyErr != nil || closeErr != nil {
			writeJSON(w, 500, map[string]any{"ok": false, "error": "写入中断"})
			return
		}
		item := File{Name: filepath.Base(dst), Size: n, At: time.Now().UnixMilli()}
		a.store.Add(item)
		saved = append(saved, item)
		log.Printf("  ✓ %s  %s", item.Name, HumanSize(item.Size))
		if a.opts.OnReceive != nil {
			a.opts.OnReceive(item)
		}
		if wantPrint {
			pr := a.printOne(dst, item.Name, duplex, copies)
			printRes = &pr
		}
	}
	if len(saved) == 0 {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "没有收到文件字段"})
		return
	}
	out := map[string]any{"ok": true, "dir": a.store.Dir(), "files": saved}
	if printRes != nil {
		out["print"] = printRes
	}
	writeJSON(w, 200, out)
}

func (a *App) handlePanel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<!doctype html><html><head><meta charset="utf-8">
<title>局域网接收端</title>
<style>body{font:14px -apple-system,"Microsoft YaHei";background:#f6f7f9;margin:0;padding:32px;color:#111827}
.card{background:#fff;border-radius:14px;padding:20px 22px;max-width:640px;margin:0 auto 14px;box-shadow:0 2px 10px rgba(17,24,39,.06)}
.k{color:#6b7280;font-size:12px;margin-bottom:4px}.v{font-size:15px;word-break:break-all}
.b{margin-top:14px}button,a.btn{background:#111827;color:#fff;border:0;border-radius:9px;padding:9px 14px;font-size:13px;margin-right:8px;cursor:pointer;text-decoration:none;display:inline-block}
code{background:#f3f4f6;padding:2px 6px;border-radius:6px}</style></head><body>
<div class="card"><div class="k">配对口令（二维码内容）</div><div class="v"><code>%s</code></div>
<div class="k" style="margin-top:14px">保存目录</div><div class="v" id="dir">%s</div>
<div class="b"><button id="pick">更改保存目录</button><a class="btn" href="/api/open">打开保存目录</a></div></div>
<div class="card"><div class="k">已接收</div><div class="v" id="files">%d 个</div></div>
<script>
document.getElementById('pick').onclick=function(){fetch('/api/pickdir',{method:'POST'}).then(r=>r.json()).then(d=>{
  if(d.ok){document.getElementById('dir').textContent=d.dir;}else if(d.error&&d.error!=='已取消'){alert(d.error);}});};
setInterval(function(){fetch('/api/state').then(r=>r.json()).then(d=>{document.getElementById('dir').textContent=d.dir;document.getElementById('files').textContent=(d.files||[]).length+' 个';});},2000);
</script></body></html>`, html.EscapeString(a.pair), html.EscapeString(a.store.Dir()), len(a.store.List()))
}

// HumanSize 人类可读体积
func HumanSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	case n < 1<<30:
		return fmt.Sprintf("%.2f MB", float64(n)/(1<<20))
	default:
		return fmt.Sprintf("%.2f GB", float64(n)/(1<<30))
	}
}

// ---------- 打印预览 / 指定文件打印 ----------

// Sheet 一张纸的正反面页号（手动双面就是按这个顺序打）
type Sheet struct {
	No    int   `json:"no"`
	Front []int `json:"front"`
	Back  []int `json:"back"`
}

// BuildPlan 把「总页数」翻译成「第几张纸的正面/反面分别是第几页」
func BuildPlan(pages int) []Sheet {
	if pages <= 0 {
		return nil
	}
	sheets := (pages + 1) / 2
	out := make([]Sheet, 0, sheets)
	for i := 1; i <= sheets; i++ {
		front := 2*i - 1
		back := 2 * i
		sh := Sheet{No: i, Front: []int{front}}
		if back <= pages {
			sh.Back = []int{back}
		}
		out = append(out, sh)
	}
	return out
}

// safeFile 只允许访问保存目录里的文件，挡掉 ../ 之类
func (a *App) safeFile(name string) (string, bool) {
	base := filepath.Base(strings.TrimSpace(name))
	if base == "" || base == "." || base == ".." {
		return "", false
	}
	full := filepath.Join(a.store.Dir(), base)
	if st, err := os.Stat(full); err != nil || st.IsDir() {
		return "", false
	}
	return full, true
}

func kindOf(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".pdf":
		return "pdf"
	case ".doc", ".docx", ".rtf":
		return "word"
	case ".jpg", ".jpeg", ".png", ".bmp", ".gif", ".tif", ".tiff":
		return "image"
	case ".xls", ".xlsx", ".csv":
		return "excel"
	case ".ppt", ".pptx":
		return "ppt"
	case ".txt":
		return "text"
	}
	return "other"
}

// handlePreview 返回页数、用纸数、每张纸正反面页号，供手机端做打印预览
func (a *App) handlePreview(w http.ResponseWriter, r *http.Request) {
	if !a.tokenOK(r) {
		writeJSON(w, 401, map[string]any{"ok": false, "error": "口令错误，请重新扫码配对"})
		return
	}
	name := r.URL.Query().Get("name")
	full, ok := a.safeFile(name)
	if !ok {
		writeJSON(w, 404, map[string]any{"ok": false, "error": "电脑上找不到这个文件"})
		return
	}
	st, _ := os.Stat(full)
	kind := kindOf(full)

	pages := 0
	known := false
	if kind == "image" {
		pages, known = 1, true
	} else if a.opts.PageCount != nil {
		if n, err := a.opts.PageCount(full); err == nil && n > 0 {
			pages, known = n, true
		}
	}
	out := map[string]any{
		"ok":    true,
		"name":  filepath.Base(full),
		"kind":  kind,
		"size":  st.Size(),
		"pages": pages,
		"known": known,
		"plan":  BuildPlan(pages),
		// render：这一份文件能不能出页面缩略图（PDF 需要 mutool）
		"render": kind == "pdf" && a.opts.PageImage != nil && a.opts.PageImageReady != nil && a.opts.PageImageReady(),
	}
	writeJSON(w, 200, out)
}

// handlePage 把文档某一页渲染成 PNG 缩略图（目前只支持 PDF，走 mutool）
func (a *App) handlePage(w http.ResponseWriter, r *http.Request) {
	if !a.tokenOK(r) {
		writeJSON(w, 401, map[string]any{"ok": false, "error": "口令错误，请重新扫码配对"})
		return
	}
	full, ok := a.safeFile(r.URL.Query().Get("name"))
	if !ok {
		writeJSON(w, 404, map[string]any{"ok": false, "error": "电脑上找不到这个文件"})
		return
	}
	kind := kindOf(full)
	if kind == "image" { // 图片就是原图
		http.ServeFile(w, r, full)
		return
	}
	if kind != "pdf" {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "只有 PDF 和图片能出缩略图"})
		return
	}
	if a.opts.PageImage == nil {
		writeJSON(w, 501, map[string]any{"ok": false, "error": "这个电脑端不支持缩略图"})
		return
	}
	page := atoiDefault(r.URL.Query().Get("p"), 1)
	if page < 1 {
		page = 1
	}
	png, err := a.opts.PageImage(full, page)
	if err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "max-age=600")
	_, _ = w.Write(png)
}

// handleRaw 把文件本身吐出去（图片预览用）
func (a *App) handleRaw(w http.ResponseWriter, r *http.Request) {
	if !a.tokenOK(r) {
		writeJSON(w, 401, map[string]any{"ok": false, "error": "口令错误，请重新扫码配对"})
		return
	}
	full, ok := a.safeFile(r.URL.Query().Get("name"))
	if !ok {
		writeJSON(w, 404, map[string]any{"ok": false, "error": "电脑上找不到这个文件"})
		return
	}
	http.ServeFile(w, r, full)
}

// handlePrint 打印一个已经在电脑上的文件（手机端预览确认后再打）
func (a *App) handlePrint(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"ok": false, "error": "只接受 POST"})
		return
	}
	if !a.tokenOK(r) {
		writeJSON(w, 401, map[string]any{"ok": false, "error": "口令错误，请重新扫码配对"})
		return
	}
	var req struct {
		Name   string `json:"name"`
		Duplex int    `json:"duplex"`
		Copies int    `json:"copies"`
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	_ = json.Unmarshal(body, &req)
	if req.Duplex == 0 {
		req.Duplex = atoiDefault(r.URL.Query().Get("duplex"), 1)
	}
	if req.Copies < 1 || req.Copies > 20 {
		req.Copies = 1
	}
	if req.Duplex < 1 || req.Duplex > 6 {
		req.Duplex = 1
	}
	full, ok := a.safeFile(req.Name)
	if !ok {
		writeJSON(w, 404, map[string]any{"ok": false, "error": "电脑上找不到这个文件"})
		return
	}
	pr := a.printOne(full, filepath.Base(full), req.Duplex, req.Copies)
	writeJSON(w, 200, map[string]any{"ok": pr.OK, "print": pr})
}
