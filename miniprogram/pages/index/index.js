const DEFAULT_PORT = 8848;

function humanSize(n) {
  const v = Number(n) || 0;
  if (v < 1024) return v + ' B';
  if (v < 1048576) return (v / 1024).toFixed(1) + ' KB';
  if (v < 1073741824) return (v / 1048576).toFixed(2) + ' MB';
  return (v / 1073741824).toFixed(2) + ' GB';
}

// 兼容多种二维码内容：
// LF1|192.168.1.11|8848|ab12cd   ← 接收端面板生成
// http://192.168.1.11:8848/?t=ab12cd
// 192.168.1.11:8848
function parsePair(text) {
  const s = String(text || '').trim();
  if (!s) return null;

  if (s.indexOf('LF1|') === 0) {
    const p = s.split('|');
    if (p.length < 3 || !p[1]) return null;
    return { host: p[1], port: p[2] || String(DEFAULT_PORT), token: p[3] || '' };
  }

  const cleaned = s
    .replace(/^https?:\/\//i, '')
    .replace(/[/?#].*$/, '');
  const m = /^([0-9]{1,3}(?:\.[0-9]{1,3}){3})(?::(\d+))?$/.exec(cleaned);
  if (!m) return null;
  const tokenMatch = /[?&](?:t|token)=([\w-]+)/i.exec(s);
  return { host: m[1], port: m[2] || String(DEFAULT_PORT), token: tokenMatch ? tokenMatch[1] : '' };
}

Page({
  data: {
    paired: false,
    base: '',
    host: '',
    token: '',
    status: '',
    statusType: '',
    queue: [],
    showManual: false,
    manualBase: '',
    manualToken: '',
    printMode: 0, // 0 不打印 1 单面 2 双面长边 3 双面短边 5 手动翻长边 6 手动翻短边
    printer: '',
  },

  onLoad() {
    let pm = Number(wx.getStorageSync('printMode') || 0);
    if (pm === 4) pm = 5; // 旧版「手动双面」升级为「手动 · 翻长边」
    this.setData({ printMode: pm });
    const base = wx.getStorageSync('baseUrl') || '';
    const token = wx.getStorageSync('token') || '';
    if (base) {
      this.setData({ paired: true, base, token, host: base.replace(/^https?:\/\//, '') });
      this.check(true);
    } else {
      this.setData({ showManual: false });
    }
  },

  onShow() {
    if (this.data.paired) this.check(true);
  },

  /* ---------- 配对 ---------- */

  scan() {
    wx.scanCode({
      onlyFromCamera: false,
      scanType: ['qrCode'],
      success: (res) => {
        const parsed = parsePair(res.result);
        if (!parsed) {
          return wx.showModal({
            title: '不认识这个二维码',
            content: '请扫电脑控制面板（浏览器里那个页面）上的配对二维码。\n\n扫到的内容：' + String(res.result).slice(0, 80),
            showCancel: false,
          });
        }
        this.applyPair(parsed);
      },
      fail: (err) => {
        const msg = String((err && err.errMsg) || '');
        if (msg.indexOf('cancel') >= 0) return;
        wx.showModal({
          title: '扫码失败',
          content: '开发者工具里扫码能力受限，请用真机扫码；或者点「手动配对」填地址。',
          showCancel: false,
        });
        this.setData({ showManual: true });
      },
    });
  },

  applyPair(parsed) {
    const base = 'http://' + parsed.host + ':' + parsed.port;
    wx.setStorageSync('baseUrl', base);
    wx.setStorageSync('token', parsed.token || '');
    this.setData({
      paired: true,
      base,
      host: parsed.host + ':' + parsed.port,
      token: parsed.token || '',
      showManual: false,
      status: '配对成功，正在连接…',
      statusType: '',
    });
    this.check(false);
  },

  unpair() {
    wx.removeStorageSync('baseUrl');
    wx.removeStorageSync('token');
    this.setData({
      paired: false,
      base: '',
      host: '',
      token: '',
      status: '',
      statusType: '',
      manualBase: '',
      manualToken: '',
    });
  },

  check(silent) {
    if (!this.data.base) return;
    if (!silent) this.setData({ status: '连接中…', statusType: '' });
    wx.request({
      url: this.data.base + '/ping',
      method: 'GET',
      timeout: 4000,
      header: this.data.token ? { 'X-Token': this.data.token } : {},
      success: (res) => {
        const d = res.data || {};
        if (res.statusCode === 200 && d.ok) {
          this.setData({
            status: '已连接 · 文件保存到 ' + (d.dir || '电脑端目录'),
            statusType: 'ok',
            printer: d.printer || '',
          });
        } else {
          this.setData({ status: '电脑端没有响应（HTTP ' + res.statusCode + '）', statusType: 'err' });
        }
      },
      fail: () => {
        this.setData({
          status: '连不上电脑：确认接收端在运行、手机和电脑同一个 Wi-Fi，必要时重新扫码',
          statusType: 'err',
        });
      },
    });
  },

  /* ---------- 手动配对 ---------- */

  toggleManual() {
    this.setData({ showManual: !this.data.showManual });
  },

  onManualBase(e) {
    this.setData({ manualBase: e.detail.value });
  },

  onManualToken(e) {
    this.setData({ manualToken: e.detail.value });
  },

  manualPair() {
    let b = String(this.data.manualBase || '').trim();
    if (!b) return wx.showToast({ title: '填入电脑地址', icon: 'none' });
    b = b.replace(/^https?:\/\//i, '').replace(/[/?#].*$/, '').replace(/\/+$/, '');
    if (!/:\d+$/.test(b)) b += ':' + DEFAULT_PORT;
    this.applyPair({
      host: b.slice(0, b.lastIndexOf(':')),
      port: b.slice(b.lastIndexOf(':') + 1),
      token: String(this.data.manualToken || '').trim(),
    });
  },

  /* ---------- 打印 ---------- */

  pickPrint(e) {
    const mode = Number(e.currentTarget.dataset.mode) || 0;
    wx.setStorageSync('printMode', mode);
    this.setData({ printMode: mode });
  },

  /* ---------- 上传 ---------- */

  pickFiles() {
    if (!this.ready()) return;
    wx.chooseMessageFile({
      count: 9,
      type: 'file',
      success: (res) => {
        this.startUpload((res.tempFiles || []).map((f) => ({ path: f.path, name: f.name, size: f.size })));
      },
    });
  },

  pickMedia() {
    if (!this.ready()) return;
    wx.chooseMedia({
      count: 9,
      mediaType: ['image', 'video'],
      sourceType: ['album', 'camera'],
      success: (res) => {
        this.startUpload(
          (res.tempFiles || []).map((f, i) => ({
            path: f.tempFilePath,
            // 相册/拍摄拿不到原始文件名，用「照片_时间戳」命名，电脑端一看就懂
            name: this.stampName(f.fileType === 'video' ? '视频' : '照片', f.tempFilePath, i),
            size: f.size,
          }))
        );
      },
    });
  },

  stampName(prefix, path, i) {
    const d = new Date();
    const p = (n) => (n < 10 ? '0' + n : '' + n);
    const ts =
      '' + d.getFullYear() + p(d.getMonth() + 1) + p(d.getDate()) +
      '_' + p(d.getHours()) + p(d.getMinutes()) + p(d.getSeconds());
    const m = String(path || '').match(/\.([A-Za-z0-9]{2,5})$/);
    const ext = m ? '.' + m[1].toLowerCase() : '';
    return prefix + '_' + ts + (i ? '_' + (i + 1) : '') + ext;
  },

  ready() {
    if (this.data.paired && this.data.base) return true;
    wx.showToast({ title: '先扫电脑上的二维码', icon: 'none' });
    this.setData({ showManual: false });
    return false;
  },

  startUpload(files) {
    if (!files.length) return;
    const items = files.map((f) => ({
      id: 'f' + Date.now() + Math.random().toString(16).slice(2, 8),
      name: f.name || '未命名',
      size: f.size,
      sizeText: humanSize(f.size),
      pct: 0,
      state: '排队中',
      ok: false,
      path: f.path,
    }));

    this.setData({ queue: items.concat(this.data.queue).slice(0, 30) });

    let i = 0;
    const next = () => {
      if (i >= items.length) {
        this.setData({ status: '传输完成 · 文件在电脑的保存目录里', statusType: 'ok' });
        return;
      }
      const item = items[i++];
      this.uploadOne(item).then(next, next);
    };
    next();
  },

  uploadOne(item) {
    return new Promise((resolve) => {
      this.patch(item.id, { state: '上传中' });
      let query = item.name ? '?fn=' + encodeURIComponent(item.name) : '?fn=';
      if (this.data.printMode > 0) {
        query += '&print=1&duplex=' + this.data.printMode;
      }
      const task = wx.uploadFile({
        url: this.data.base + '/upload' + query,
        filePath: item.path,
        name: 'file',
        timeout: 600000,
        header: Object.assign(
          this.data.token ? { 'X-Token': this.data.token } : {},
          item.name ? { 'X-Filename': encodeURIComponent(item.name) } : {}
        ),
        success: (res) => {
          let payload = {};
          try {
            payload = JSON.parse(res.data || '{}');
          } catch (e) {
            payload = {};
          }
          const saved = (payload.files && payload.files[0]) || null;
          if (res.statusCode === 200 && payload.ok) {
            const pr = payload.print;
            let state = saved ? '已保存 ' + saved.name + ' · ' + humanSize(saved.size) : '已保存';
            if (pr) {
              state += pr.ok ? '\n已送印 · ' + pr.msg : '\n没打成：' + pr.msg;
            }
            this.patch(item.id, { pct: 100, ok: true, state });
          } else {
            this.patch(item.id, { state: '失败：' + (payload.error || 'HTTP ' + res.statusCode) });
          }
          resolve();
        },
        fail: (err) => {
          this.patch(item.id, {
            state: '失败：' + ((err && err.errMsg) || '网络错误') + '（同一 Wi-Fi / 电脑端是否在运行）',
          });
          resolve();
        },
      });
      task.onProgressUpdate((p) => {
        if (p.progress >= 100) return;
        this.patch(item.id, {
          pct: p.progress,
          state: '上传中 ' + humanSize(p.totalBytesSent) + ' / ' + humanSize(p.totalBytesExpectedToSend),
        });
      });
    });
  },

  patch(id, obj) {
    const queue = this.data.queue.map((it) => (it.id === id ? Object.assign({}, it, obj) : it));
    this.setData({ queue });
  },

  clearQueue() {
    this.setData({ queue: [] });
  },

  previewPanel() {
    wx.setClipboardData({ data: 'http://' + this.data.host + '/panel' });
  },
});
