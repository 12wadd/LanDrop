package core

import (
	"strconv"
)

// PrintResult 是一次打印的结果，回给手机端显示
type PrintResult struct {
	OK  bool   `json:"ok"`
	Msg string `json:"msg"`
}

func atoiDefault(s string, def int) int {
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

// printOne 把刚落盘的文件交给平台打印实现，并把状态同步到界面
func (a *App) printOne(path, name string, duplex, copies int) PrintResult {
	if a.opts.Print == nil {
		return PrintResult{OK: false, Msg: "这台电脑没有开启打印功能"}
	}
	a.SetNote("正在打印：" + name)
	msg, err := a.opts.Print(path, duplex, copies)
	if err != nil {
		a.SetNote("打印失败：" + err.Error())
		return PrintResult{OK: false, Msg: err.Error()}
	}
	a.SetNote("已送印：" + name + " · " + msg)
	return PrintResult{OK: true, Msg: msg}
}
