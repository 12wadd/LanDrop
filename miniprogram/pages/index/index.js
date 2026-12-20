const lan = require('../../utils/lan.js');

const DEFAULT_PORT = lan.DEFAULT_PORT;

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
    showManual: false,
    manualBase: '',
    manualToken: '',
    status: '',
    statusType: '',
    busy: false,
  },

  onLoad(options) {
    // 从「换个电脑」进来时不要自动跳回去
    if (options && options.scan) return;
    // 连过电脑就自动探一下，通了直接进主界面
    if (lan.base()) this.check(true);
  },

  /* ---------- 扫码 ---------- */

  scan() {
    wx.scanCode({
      onlyFromCamera: false,
      scanType: ['qrCode'],
      success: (res) => {
        const parsed = parsePair(res.result);
        if (!parsed) {
          return wx.showModal({
            title: '不认识这个二维码',
            content:
              '请扫电脑控制面板（浏览器里那个页面）上的配对二维码。\n\n扫到的内容：' + String(res.result).slice(0, 80),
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
    wx.setStorageSync('baseUrl', 'http://' + parsed.host + ':' + parsed.port);
    wx.setStorageSync('token', parsed.token || '');
    this.setData({ showManual: false });
    this.check(false);
  },

  /* ---------- 连接检测 ---------- */

  check(silent) {
    if (!lan.base()) return;
    this.setData({ busy: true, status: '连接中…', statusType: '' });
    lan
      .ping()
      .then(() => {
        this.setData({ busy: false, status: '已连接', statusType: 'ok' });
        wx.redirectTo({ url: '/pages/home/home' });
      })
      .catch((err) => {
        this.setData({
          busy: false,
          status: silent ? '上次连的电脑没响应，重新扫码或手动配对' : (err.message || '连不上电脑'),
          statusType: 'err',
        });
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
});
