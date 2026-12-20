# LanDrop · 局域网传文件 手机打印（小程序+客户端）

手机 → 电脑的局域网传文件工具：**手机端是微信小程序，电脑端是真正的桌面应用**。
扫一次二维码完成配对，之后选文件就能直接传到电脑里，**不走任何服务器，文件不经云端**。

- 手机端：微信小程序（选文件 / 拍照 / 相册，保留原文件名）
- 电脑端：Windows 单文件 exe（纯 Win32，无运行时依赖，内存 2MB 级）、macOS 原生 .app（AppKit + WebKit）
- 配对：二维码内容为 `LF1|<ip>|<port>|<token>`，用户不需要手填 IP
- 传输：局域网 HTTP multipart POST，口令鉴权

## 目录结构

| 路径 | 说明 |
| --- | --- |
| `miniprogram/` | 微信小程序：首页扫码连接电脑 → 主界面「上传文件 / 在线打印」两级结构（导入微信开发者工具即可运行） |
| `windows/` | Windows 接收端（Go + Win32 API，无第三方 GUI 库） |
| `windows/print_windows.go` | 打印实现：图片走 GDI+、PDF 走 SumatraPDF、其它走系统打印谓词 |
| `windows/core/` | 与平台无关的核心：口令、目录、存储、HTTP 路由、二维码、原名解析（含单元测试） |
| `windows/allow-firewall.bat` | 一键放行 8848 入站（自动请求管理员权限） |
| `macos/main.m` | macOS 接收端外壳（Objective-C + AppKit + WKWebView） |
| `node-server/` | 早期 Node.js 版接收端（调试 / 参考用） |

## 扫码打印

手机端选好打印方式 → 选文件 → 看到**打印预览**（页数、用纸数、每张纸正反面）→ 点「开始打印」，电脑收到就送印，**不用在电脑上再做任何操作**。

小程序里就三个选项：**单面打印 / 双面打印（长边翻页）/ 双面打印（短边翻面）**，选择会记住。

打印一律打到 **Windows 的默认打印机**，电脑端窗口会显示「正在打印 / 已送印 / 打印失败」的实时状态。

| 文件类型 | 打印方式 | 双面 | 依赖 |
| --- | --- | --- | --- |
| 图片 jpg/png/bmp/gif/tif | 系统自带 GDI+ 排版打印 | 只有一面（按单面打） | 无 |
| PDF | SumatraPDF 命令行 | ✅ 双面（手动） | 发布包里已附带 `SumatraPDF.exe`（3.5.2 64 位，开源 GPLv3），和 `LanDrop.exe` 同目录即可 |
| doc / docx / rtf | Word（或 WPS）COM 接口 | ✅ 双面（手动） | 需装 Word 或 WPS |
| xlsx / pptx / txt / 其它 | 系统「打印」谓词，由默认程序打开打印 | ⚠️ 跟随系统默认设置 | 需装对应程序 |

### 自动双面 vs 手动双面

- 小程序只暴露「双面（手动）」这一条路，因为它对**没有双面器**的打印机一定有效；驱动层的自动双面（`duplex=2/3`）仍保留在接口里，换到带双面器的打印机时可直接用。
- **双面（手动）**（选项「双面打印（长边翻页）」/「双面打印（短边翻面）」）：给没有双面器的打印机用。翻长边＝像翻书一样左右翻面，翻短边＝像翻日历一样上下翻面；第二面倒过来就换另一个方向再打。程序先把**奇数页**打出来，等打印队列排空后在电脑上弹出提示窗：「把纸翻面放回，点确定」。点确定后自动打**偶数页**，一份双面文档就出来了。PDF 和 Word（doc/docx/rtf）都支持；图片本身只有一面。

Word 文档走的是 `Word.Application`（或 WPS 的 `KWps.Application`）COM 接口，Word 在后台打开、打印、关闭，不会弹到前台。双面分页靠 Word 的 `Pages` 参数（`1,3,5` / `2,4,6`），所以**手动双面在 Word 上也是真的双面**。

- 打印机本身不需要 Wi-Fi：只要它已经装在这台 Windows 上（USB 或局域网共享都行），手机这边就只管发文件
- 双面是否真正生效取决于打印机有没有双面器；没有的话驱动会自动退回单面
- PDF 只走 SumatraPDF：它支持「只打奇数页 / 只打偶数页」，手动双面才做得出来；版式也和原件一致。Word/WPS 转印会重排页面，所以不用它打 PDF。没放 `SumatraPDF.exe` 时 `/ping` 会返回 `"pdf": false`，小程序会在预览里直接提示

接口参数（手机端已经对接好，手写脚本也能用）：

```
POST /upload?fn=合同.pdf&print=1&duplex=2
```

- `print=1` 上传后立即打印，不传或 `0` 只保存
- `duplex`：`1` 单面、`2` 双面长边、`3` 双面短边、`4` 手动双面（默认 1）
- `copies`：份数，1–20（默认 1）
- 响应里多一个 `print` 对象：`{"ok":true,"msg":"打印机名 · 双面·长边翻转"}`，失败时 `ok=false` 且 `msg` 是原因

## 打印预览

手机端「在线打印」不再是"上传即打"，而是三步：

1. 选打印方式（单面 / 双面长边 / 双面短边）。
2. 选文件 → 先传到电脑（不打印）。
3. 电脑读页数并回传预览：**总页数、要几张纸、每张纸正面/背面是第几页**；图片直接显示缩略图，PDF 显示前 6 页缩略图（点一下放大）。确认后再点「开始打印」。

页数由 Word/WPS 数（PDF 也能数，Word 会把 PDF 转成文档）。数不出来时预览会提示，仍可直接打印。

PDF 缩略图不需要装任何东西：优先用同目录的 `mutool.exe`（MuPDF），没有就用 Windows 自带的 `Windows.Data.Pdf`（和 Edge 同一个 pdfium 引擎，由 PowerShell 调用）。

对应接口：

| 接口 | 作用 |
| --- | --- |
| `GET /api/preview?name=<文件名>` | 返回页数 `pages`、是否数得出 `known`、每张纸的 `plan` |
| `GET /ping` | 含 `print`、`printer`、`pdf`（是否已具备 SumatraPDF）、`thumb`（能否出缩略图）、`ver`（版本号） |
| `GET /api/raw?name=<文件名>` | 原样输出文件（图片预览用） |
| `GET /api/page?name=<文件名>&p=2` | 把 PDF 第 2 页渲染成宽 640 的 PNG（缩略图用） |
| `POST /api/print` | body `{"name":"x.pdf","duplex":5,"copies":1}`，打印电脑上已有的文件 |

> 只允许访问保存目录里的文件，`../` 之类的路径会被拒绝。

## 协议

```
GET  /ping                 存活探测，返回 ok
GET  /qr.png?ip=1.2.3.4    二维码 PNG
GET  /panel                控制面板（macOS 版内嵌页面）
GET  /api/state            当前状态 JSON
POST /api/dir  {"dir":""}  切换保存目录
POST /upload               上传（multipart 字段 file）
```

- 鉴权：请求头 `X-Token: <口令>`，或查询参数 `?t=` / `?token=`
- 原始文件名：请求头 `X-Filename`（URL 编码）或查询参数 `?fn=`（已解码）
- 同名文件不覆盖，自动追加序号
- 默认端口 8848（被占用时依次 +1 探测），默认保存目录 `~/Downloads/小程序收件`
- 口令为 6 位十六进制随机串，写入配置文件 `os.UserConfigDir()/LanDrop/config.json`

## 构建

Windows（在任意平台交叉编译）：

```bash
cd windows
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 \
  go build -trimpath -ldflags "-H=windowsgui -s -w" -o LanDrop.exe .
```

图标与清单需要先打成 `rsrc_windows_amd64.syso`（用 `rsrc` 工具，参数见 `windows/tools/ico`）。

运行测试：

```bash
cd windows && go test ./core
```

macOS：

```bash
cd macos
clang -fobjc-arc -framework Cocoa -framework WebKit main.m -o 局域网接收端
```

## 使用

1. Windows 双击 `LanDrop.exe`（首次可能提示"已保护你的电脑"，点「更多信息 → 仍要运行」；随后防火墙弹窗**务必勾选「专用网络」并允许**，否则手机连不上，补救办法见「常见问题」）
2. 窗口显示二维码、接收地址与口令
3. 手机微信打开小程序 → 扫码配对 → 选文件上传
4. 文件落到电脑保存目录，文件名保持原样

## 常见问题

### 手机提示「不是同一个 Wi-Fi」，但明明连的是同一个

这句话是个误导性的提示，真实含义是**手机请求不到电脑**（小程序向电脑 `8848` 端口发 `/ping`，超时了）。按顺序排查：

**1）先确认电脑地址对不对**

电脑装了 VMware / Hyper-V / WSL / Docker 时，程序可能把虚拟网卡地址（`172.x`、`192.168.56.x`）当成局域网地址写进二维码，手机根本到不了。
看窗口里的「接收地址」，应该是 `192.168.1.x`、`192.168.0.x` 这种你家路由器的网段。本仓库的 `core.LocalIPv4()` 已改为先用默认路由探测，优先取真正上网的那块网卡。

**2）Windows 防火墙挡了——这是最常见的原因**

第一次运行时弹出的「Windows 安全警报」如果点了取消，程序会被**永久拦截**，之后不会再弹窗。手动加一条入站规则即可：

```
Win + R  →  wf.msc  →  入站规则  →  新建规则
→ 端口  →  TCP  →  特定本地端口填 8848  →  允许连接
→ 三个配置文件全勾（域 / 专用 / 公用）  →  名称填 LanDrop  →  完成
```

嫌手动点太麻烦，可以直接双击仓库里的 `windows/allow-firewall.bat`（会自己请求管理员权限，一条命令搞定）：

```bat
netsh advfirewall firewall add rule name="LanDrop 8848" ^
  dir=in action=allow protocol=TCP localport=8848 profile=any
```

> 实测：这一步是 Windows 端「扫码后连不上」的决定性修复。

**3）小程序必须在开发版 / 真机调试里跑**

正式版和体验版会强制校验合法域名，所有 `http://IP` 请求会被微信直接拦掉，表现就是这个提示。开发者工具里记得勾选「不校验合法域名」。

**4）路由器开了 AP 隔离 / 访客网络**

这两种模式会把同一 Wi-Fi 下的设备互相隔离，手机和电脑彼此不可见。关掉即可。

**最快的验证方式**：手机浏览器（不是微信）打开 `http://电脑窗口里的地址:8848/ping`
能出 `ok` 说明网络通了，问题在小程序端；打不开说明是网络层（第 2、4 条）。

## 已知限制

- 仅限同一局域网（手机与电脑连同一 Wi-Fi，且路由器未开启 AP 隔离）
- Windows 首次运行需在防火墙弹窗中允许「专用网络」；点过取消的话需手动加 8848 入站规则（见上）
- 小程序正式版 / 体验版会校验合法域名，局域网 `http://IP` 请求需在开发版 / 真机调试中勾选「不校验合法域名」

## License

MIT
