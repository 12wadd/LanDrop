const lan = require('../../utils/lan.js');

// 打印机只有手动双面：单面 / 双面（长边翻页）/ 双面（短边翻面）
const MODES = [1, 5, 6];

Page({
  data: {
    mode: 1,
    printer: '',
    busy: false,
    msg: '',
    msgType: '',
    file: null,
    pv: null,
    thumb: '',
    sheets: [],
    more: 0,
    paperText: '',
    pages: [],
    big: '',
    thumbReady: false,
    pdfReady: true,
    ver: '',
    oldPc: false,
  },

  onShow() {
    if (!lan.guard()) return;

    let mode = Number(wx.getStorageSync('printMode') || 1);
    if (mode === 4) mode = 5;
    if (MODES.indexOf(mode) < 0) mode = 1;
    this.setData({ mode });

    lan
      .ping()
      .then((d) => {
        const ver = d.ver || '';
        this.setData({
          printer: d.printer || '',
          pdfReady: d.pdf !== false,
          thumbReady: d.thumb === true,
          ver,
          // 老版本电脑端没有 /api/preview，ver 为空
          oldPc: !/p([5-9]|\d{2,})/.test(ver),
        });
      })
      .catch(() => this.setData({ printer: '' }));
  },

  pickMode(e) {
    const mode = Number(e.currentTarget.dataset.mode) || 1;
    wx.setStorageSync('printMode', mode);
    const pv = this.data.pv;
    this.setData({ mode, paperText: pv && pv.known ? this.paperText(mode, pv.pages) : '' });
  },

  // 用纸数：单面一页一张，双面两张一纸
  paperText(mode, pages) {
    if (!pages || pages <= 0) return '';
    if (mode === 1) return pages + ' 张纸（单面）';
    const n = Math.ceil(pages / 2);
    return n + ' 张纸（双面' + (pages % 2 ? '，最后一张背面空白' : '') + '）';
  },

  /* ---------- 选文件 → 传到电脑 → 拉预览 ---------- */

  pickFile() {
    lan.chooseFiles(1).then((files) => {
      if (!files.length) return;
      const f = files[0];
      this.setData({
        busy: true,
        pv: null,
        thumb: '',
        file: { name: f.name || '未命名', sizeText: lan.humanSize(f.size) },
        msg: '正在传到电脑…',
        msgType: '',
      });
      lan
        .upload({ path: f.path, name: f.name, size: f.size }, 0, (p) => {
          this.setData({ msg: '正在传到电脑… ' + p.progress + '%' });
        })
        .then((r) => {
          if (!r.saved) {
            this.setData({ busy: false, msg: '没传上去：' + r.state, msgType: 'err' });
            return;
          }
          this.loadPreview(r.saved);
        });
    });
  },

  loadPreview(name) {
    this.setData({ msg: '正在读页数…' });
    wx.request({
      url: lan.base() + '/api/preview',
      data: { name },
      header: lan.authHeader(),
      timeout: 120000,
      success: (res) => {
        const d = typeof res.data === 'object' && res.data ? res.data : {};
        if (res.statusCode !== 200 || !d.ok) {
          const notAPI = typeof res.data === 'string' || !d.ok;
          let msg = '读预览失败：' + (d.error || 'HTTP ' + res.statusCode);
          if (notAPI && res.statusCode === 200) {
            msg = '电脑端还是老版本（没有预览接口）：把新包里的 LanDrop.exe 换掉旧的、重开一次';
          } else if (res.statusCode === 200) {
            msg = '读预览失败：' + (d.error || '电脑端返回异常');
          }
          this.setData({ busy: false, msg, msgType: 'err' });
          return;
        }
        // PDF 页面缩略图：电脑端用 mutool 渲染，取前 6 页
        const thumbs = [];
        if (d.kind === 'pdf' && d.render) {
          const total = d.known && d.pages > 0 ? d.pages : 3;
          const n = Math.min(total, 6);
          const t = encodeURIComponent(lan.token());
          const nm = encodeURIComponent(d.name);
          for (let i = 1; i <= n; i++) {
            thumbs.push(lan.base() + '/api/page?name=' + nm + '&p=' + i + '&t=' + t);
          }
        }
        const plan = d.plan || [];
        const head = plan.slice(0, 8);
        const sheets = head.map((s) => ({
          no: s.no,
          front: (s.front || []).join('、'),
          back: (s.back || []).length ? s.back.join('、') : '空白',
        }));
        this.setData({
          busy: false,
          pv: d,
          file: { name: d.name, sizeText: lan.humanSize(d.size) },
          sheets,
          more: Math.max(0, plan.length - head.length),
          thumb:
            d.kind === 'image'
              ? lan.base() + '/api/raw?name=' + encodeURIComponent(d.name) + '&t=' + encodeURIComponent(lan.token())
              : '',
          pages: thumbs,
          big: '',
          paperText: d.known ? this.paperText(this.data.mode, d.pages) : '',
          msg: d.kind === 'pdf' && !this.data.pdfReady
            ? '电脑上没找到 SumatraPDF，这个 PDF 打不出来：把 SumatraPDF.exe 放到 LanDrop.exe 同一目录再试'
            : '',
          msgType: d.kind === 'pdf' && !this.data.pdfReady ? 'err' : '',
        });
      },
      fail: () => this.setData({ busy: false, msg: '读预览失败：电脑没响应', msgType: 'err' }),
    });
  },

  showPage(e) {
    const src = e.currentTarget.dataset.src;
    if (src) this.setData({ big: src });
  },

  closeBig() {
    this.setData({ big: '' });
  },

  /* ---------- 打印 ---------- */

  doPrint() {
    const pv = this.data.pv;
    if (!pv || this.data.busy) return;
    const manual = this.data.mode !== 1;
    this.setData({
      busy: true,
      msg: manual ? '正在打第一面，打完电脑会弹窗提示你翻纸…' : '正在打印…',
      msgType: '',
    });
    wx.request({
      url: lan.base() + '/api/print',
      method: 'POST',
      header: lan.authHeader({ 'content-type': 'application/json' }),
      data: { name: pv.name, duplex: this.data.mode, copies: 1 },
      timeout: 600000,
      success: (res) => {
        const d = res.data || {};
        const pr = d.print || {};
        if (res.statusCode === 200 && pr.ok) {
          this.setData({ busy: false, msg: '已送印 · ' + pr.msg, msgType: 'ok' });
        } else {
          this.setData({ busy: false, msg: '没打成：' + (pr.msg || d.error || 'HTTP ' + res.statusCode), msgType: 'err' });
        }
      },
      fail: (err) => {
        this.setData({
          busy: false,
          msg: '没打成：' + ((err && err.errMsg) || '网络错误') + '（双面时要留意电脑上的翻纸弹窗）',
          msgType: 'err',
        });
      },
    });
  },

  reset() {
    this.setData({
      pv: null,
      thumb: '',
      file: null,
      sheets: [],
      more: 0,
      pages: [],
      big: '',
      paperText: '',
      msg: '',
      msgType: '',
      busy: false,
    });
  },
});
