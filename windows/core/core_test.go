package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func isolateConfig(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("HOME", t.TempDir())
}

func TestSanitizeName(t *testing.T) {
	cases := map[string]string{
		"报告.pdf":           "报告.pdf",
		"../../etc/passwd": "passwd",
		`C:\Users\a\b.txt`: "b.txt",
		"a/b/c.txt":        "c.txt",
		"":                 "未命名",
		"..":               "未命名",
		`bad:name*?.txt`:   "bad_name__.txt",
		"normal 空格.docx":   "normal 空格.docx",
		"emoji😀.png":       "emoji😀.png",
	}
	for in, want := range cases {
		if got := SanitizeName(in); got != want {
			t.Errorf("SanitizeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestUniquePath(t *testing.T) {
	dir := t.TempDir()
	p1 := UniquePath(dir, "a.txt")
	if filepath.Base(p1) != "a.txt" {
		t.Fatalf("first = %s", p1)
	}
	os.WriteFile(p1, []byte("1"), 0o644)
	p2 := UniquePath(dir, "a.txt")
	if filepath.Base(p2) != "a(1).txt" {
		t.Fatalf("second = %s", p2)
	}
	os.WriteFile(p2, []byte("2"), 0o644)
	p3 := UniquePath(dir, "a.txt")
	if filepath.Base(p3) != "a(2).txt" {
		t.Fatalf("third = %s", p3)
	}
}

func upload(t *testing.T, ts *httptest.Server, token, partName, origHeader, origQuery string, body []byte) map[string]any {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", partName)
	if err != nil {
		t.Fatal(err)
	}
	fw.Write(body)
	mw.Close()

	u := ts.URL + "/upload"
	if origQuery != "" {
		u += "?fn=" + url.QueryEscape(origQuery)
	}
	req, _ := http.NewRequest("POST", u, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if token != "" {
		req.Header.Set("X-Token", token)
	}
	if origHeader != "" {
		req.Header.Set("X-Filename", url.QueryEscape(origHeader))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return out
}

func TestUploadKeepsOriginalName(t *testing.T) {
	isolateConfig(t)
	dir := t.TempDir()
	app := New(Options{Port: 18080, Dir: dir, Token: "abc123"})
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// 1) 只带 header
	out := upload(t, ts, "abc123", "tmp_deadbeef.pdf", "年度 总结.pdf", "", []byte("hello"))
	if ok, _ := out["ok"].(bool); !ok {
		t.Fatalf("上传失败: %v", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "年度 总结.pdf")); err != nil {
		t.Fatalf("用 header 传的名字没落盘: %v", err)
	}

	// 2) 只带 ?fn=
	out = upload(t, ts, "abc123", "tmp_111.pdf", "", "报价单 2026Q4.pdf", []byte("x"))
	if ok, _ := out["ok"].(bool); !ok {
		t.Fatalf("上传失败: %v", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "报价单 2026Q4.pdf")); err != nil {
		t.Fatalf("用 fn 传的名字没落盘: %v", err)
	}

	// 3) 都不带 → 落原来的 part 名
	upload(t, ts, "abc123", "plain.txt", "", "", []byte("y"))
	if _, err := os.Stat(filepath.Join(dir, "plain.txt")); err != nil {
		t.Fatalf("回退名字失败: %v", err)
	}

	// 4) 同名再传 → 加 (1)，不覆盖
	content1 := readFile(t, filepath.Join(dir, "plain.txt"))
	upload(t, ts, "abc123", "plain.txt", "", "", []byte("second"))
	if readFile(t, filepath.Join(dir, "plain.txt")) != content1 {
		t.Fatal("原文件被覆盖了")
	}
	if _, err := os.Stat(filepath.Join(dir, "plain(1).txt")); err != nil {
		t.Fatal("没有生成 plain(1).txt")
	}
}

func TestUploadNeedsToken(t *testing.T) {
	isolateConfig(t)
	dir := t.TempDir()
	app := New(Options{Port: 18081, Dir: dir, Token: "righttoken"})
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	out := upload(t, ts, "wrong", "x.txt", "", "", []byte("z"))
	if ok, _ := out["ok"].(bool); ok {
		t.Fatal("口令错了还让上传")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("目录里不该有文件: %v", entries)
	}
}

func TestDirChangeAPI(t *testing.T) {
	isolateConfig(t)
	base := t.TempDir()
	app := New(Options{Port: 18082, Dir: base, Token: "t0ken0"})
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	newDir := filepath.Join(base, "另一个目录")
	body, _ := json.Marshal(map[string]string{"dir": newDir})
	resp, err := http.Post(ts.URL+"/api/dir", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	if ok, _ := out["ok"].(bool); !ok {
		t.Fatalf("改目录失败: %v", out)
	}
	if app.Dir() != newDir {
		t.Fatalf("目录没生效: %s", app.Dir())
	}
	// 新文件应落到新目录
	upload(t, ts, "t0ken0", "n.txt", "", "", []byte("n"))
	if _, err := os.Stat(filepath.Join(newDir, "n.txt")); err != nil {
		t.Fatal("文件没落到新目录")
	}
}

func TestQRAndPair(t *testing.T) {
	isolateConfig(t)
	app := New(Options{Port: 18083, Dir: t.TempDir(), Token: "tk1234"})
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	if !strings.HasPrefix(app.Pair(), "LF1|") || !strings.Contains(app.Pair(), "|18083|tk1234") {
		t.Fatalf("配对串格式不对: %s", app.Pair())
	}
	resp, err := http.Get(ts.URL + "/qr.png")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := new(bytes.Buffer)
	buf.ReadFrom(resp.Body)
	if resp.StatusCode != 200 || buf.Len() < 200 || !bytes.HasPrefix(buf.Bytes(), []byte("\x89PNG")) {
		t.Fatalf("二维码不是 PNG: code=%d len=%d", resp.StatusCode, buf.Len())
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// 页面缩略图接口：鉴权、越界、非 PDF、正常出图
var errPage = fmt.Errorf("坏页")

func TestPageImage(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.pdf"), []byte("%PDF-1.4"), 0o644)
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hi"), 0o644)
	app := New(Options{
		Dir: dir, Token: "tk",
		PageImage: func(p string, page int) ([]byte, error) {
			if page != 2 {
				return nil, errPage
			}
			return []byte("PNGDATA"), nil
		},
		PageImageReady: func() bool { return true },
	})
	srv := httptest.NewServer(app.Handler())
	defer srv.Close()

	get := func(u string) (*http.Response, []byte) {
		res, err := http.Get(srv.URL + u)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		return res, b
	}

	if res, _ := get("/api/page?name=a.pdf&p=1"); res.StatusCode != 401 {
		t.Fatalf("没口令应 401，得到 %d", res.StatusCode)
	}
	if res, _ := get("/api/page?name=../etc/passwd&p=1&t=tk"); res.StatusCode != 404 {
		t.Fatalf("越界应 404，得到 %d", res.StatusCode)
	}
	if res, _ := get("/api/page?name=a.txt&p=1&t=tk"); res.StatusCode != 400 {
		t.Fatalf("非 PDF 应 400，得到 %d", res.StatusCode)
	}
	if res, _ := get("/api/page?name=a.pdf&p=1&t=tk"); res.StatusCode != 500 {
		t.Fatalf("渲染失败应 500，得到 %d", res.StatusCode)
	}
	res, body := get("/api/page?name=a.pdf&p=2&t=tk")
	if res.StatusCode != 200 || string(body) != "PNGDATA" {
		t.Fatalf("正常应 200 + PNG，得到 %d %q", res.StatusCode, body)
	}
	if ct := res.Header.Get("Content-Type"); ct != "image/png" {
		t.Fatalf("Content-Type 应为 image/png，得到 %q", ct)
	}
}
