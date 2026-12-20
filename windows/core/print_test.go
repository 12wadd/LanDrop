package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func uploadPrint(t *testing.T, ts *httptest.Server, token, name string, mode, duplex int, body []byte) map[string]any {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "tmp_x"+filepath.Ext(name))
	if err != nil {
		t.Fatal(err)
	}
	fw.Write(body)
	mw.Close()

	q := url.Values{}
	q.Set("fn", name)
	if mode > 0 {
		q.Set("print", "1")
		q.Set("duplex", fmt.Sprint(duplex))
	}
	req, _ := http.NewRequest("POST", ts.URL+"/upload?"+q.Encode(), &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Token", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return out
}

func TestUploadPrintQueuesJob(t *testing.T) {
	isolateConfig(t)
	dir := t.TempDir()

	type call struct {
		base   string
		duplex int
		copies int
	}
	var got *call

	app := New(Options{
		Port:  18081,
		Dir:   dir,
		Token: "abc123",
		Print: func(path string, duplex, copies int) (string, error) {
			if _, err := os.Stat(path); err != nil {
				t.Errorf("打印时文件不存在: %v", err)
			}
			got = &call{base: filepath.Base(path), duplex: duplex, copies: copies}
			return "打印机A · 双面·长边翻转", nil
		},
	})
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	out := uploadPrint(t, ts, "abc123", "合同.pdf", 1, 2, []byte("%PDF-1.4"))
	if ok, _ := out["ok"].(bool); !ok {
		t.Fatalf("上传失败: %v", out)
	}
	pr, ok := out["print"].(map[string]any)
	if !ok {
		t.Fatalf("响应里没有 print: %v", out)
	}
	if pr["ok"] != true {
		t.Fatalf("print.ok 应为 true: %v", pr)
	}
	if msg, _ := pr["msg"].(string); !strings.Contains(msg, "打印机A") {
		t.Fatalf("print.msg 不对: %q", msg)
	}
	if got == nil {
		t.Fatal("打印回调没被调用")
	}
	if got.base != "合同.pdf" || got.duplex != 2 || got.copies != 1 {
		t.Fatalf("回调参数不对: %+v", got)
	}
	if !strings.Contains(app.Note(), "已送印") {
		t.Fatalf("界面状态没更新: %q", app.Note())
	}
}

func TestUploadPrintFailureReported(t *testing.T) {
	isolateConfig(t)
	dir := t.TempDir()
	app := New(Options{
		Port:  18082,
		Dir:   dir,
		Token: "abc123",
		Print: func(path string, duplex, copies int) (string, error) {
			return "", fmt.Errorf("打印机脱机")
		},
	})
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	out := uploadPrint(t, ts, "abc123", "a.png", 1, 1, []byte("png"))
	pr, _ := out["print"].(map[string]any)
	if pr == nil || pr["ok"] != false {
		t.Fatalf("失败应回 print.ok=false: %v", out)
	}
	if msg, _ := pr["msg"].(string); !strings.Contains(msg, "脱机") {
		t.Fatalf("失败原因没回给手机: %q", msg)
	}
	if !strings.Contains(app.Note(), "打印失败") {
		t.Fatalf("界面状态应为打印失败: %q", app.Note())
	}
	// 文件本身仍要保存成功
	if _, err := os.Stat(filepath.Join(dir, "a.png")); err != nil {
		t.Fatal("打印失败不该影响文件落盘")
	}
}

func TestUploadWithoutPrintKeepsOldBehavior(t *testing.T) {
	isolateConfig(t)
	dir := t.TempDir()
	app := New(Options{Port: 18083, Dir: dir, Token: "abc123"})
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	out := uploadPrint(t, ts, "abc123", "b.txt", 0, 1, []byte("hi"))
	if out["print"] != nil {
		t.Fatalf("没选打印不该有 print 字段: %v", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "b.txt")); err != nil {
		t.Fatal("文件没落盘")
	}
}

func TestUploadManualDuplexPassesThrough(t *testing.T) {
	isolateConfig(t)
	dir := t.TempDir()
	got := 0
	app := New(Options{
		Port:  18084,
		Dir:   dir,
		Token: "abc123",
		Print: func(path string, duplex, copies int) (string, error) {
			got = duplex
			return "打印机B · 手动双面", nil
		},
	})
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	for _, want := range []int{4, 5, 6} {
		out := uploadPrint(t, ts, "abc123", "manual.pdf", 1, want, []byte("%PDF-1.4"))
		if ok, _ := out["ok"].(bool); !ok {
			t.Fatalf("上传失败: %v", out)
		}
		if got != want {
			t.Fatalf("手动双面(%d) 被吃掉了，实际传下去的是 %d", want, got)
		}
	}
}

func TestBuildPlan(t *testing.T) {
	cases := []struct {
		pages, sheets int
		lastBack      int
	}{
		{1, 1, 0},
		{2, 1, 2},
		{3, 2, 0},
		{4, 2, 4},
		{5, 3, 0},
	}
	for _, c := range cases {
		plan := BuildPlan(c.pages)
		if len(plan) != c.sheets {
			t.Fatalf("%d 页应该有 %d 张纸，实际 %d 张", c.pages, c.sheets, len(plan))
		}
		last := plan[len(plan)-1]
		back := 0
		if len(last.Back) > 0 {
			back = last.Back[0]
		}
		if back != c.lastBack {
			t.Fatalf("%d 页时最后一张纸背面应该是第 %d 页，实际 %d", c.pages, c.lastBack, back)
		}
		if plan[0].Front[0] != 1 {
			t.Fatalf("第一张纸正面应该是第 1 页")
		}
	}
}

func TestPreviewAndPrintByName(t *testing.T) {
	isolateConfig(t)
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "a.docx"), []byte("docxdata"), 0o644)

	printed := ""
	app := New(Options{
		Port:  18085,
		Dir:   dir,
		Token: "abc123",
		Print: func(path string, duplex, copies int) (string, error) {
			printed = filepath.Base(path)
			return "打印机C", nil
		},
		PageCount: func(path string) (int, error) { return 5, nil },
	})
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// 预览：5 页 → 3 张纸
	res, err := http.Get(ts.URL + "/api/preview?name=a.docx&t=abc123")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var pv struct {
		Ok    bool `json:"ok"`
		Pages int  `json:"pages"`
		Plan  []struct {
			No    int   `json:"no"`
			Front []int `json:"front"`
			Back  []int `json:"back"`
		} `json:"plan"`
	}
	if err := json.NewDecoder(res.Body).Decode(&pv); err != nil {
		t.Fatal(err)
	}
	if !pv.Ok || pv.Pages != 5 || len(pv.Plan) != 3 {
		t.Fatalf("预览结果不对：%+v", pv)
	}

	// 打印已存在的文件
	body := strings.NewReader(`{"name":"a.docx","duplex":5,"copies":1}`)
	res2, err := http.Post(ts.URL+"/api/print?t=abc123", "application/json", body)
	if err != nil {
		t.Fatal(err)
	}
	defer res2.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res2.Body).Decode(&out)
	if ok, _ := out["ok"].(bool); !ok || printed != "a.docx" {
		t.Fatalf("按名字打印失败：%v printed=%q", out, printed)
	}

	// 目录外的文件不能访问
	res3, _ := http.Get(ts.URL + "/api/preview?name=../etc/passwd&t=abc123")
	if res3 != nil {
		res3.Body.Close()
		if res3.StatusCode != 404 {
			t.Fatalf("越权访问应该 404，实际 %d", res3.StatusCode)
		}
	}
}
