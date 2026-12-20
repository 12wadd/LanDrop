const lan = require('../../utils/lan.js');

const MODES = [1, 2, 3, 5, 6];

Page({
  data: {
    queue: [],
    status: '',
    statusType: '',
    printMode: 1,
    printer: '',
  },

  onShow() {
    if (!lan.guard()) return;

    let pm = Number(wx.getStorageSync('printMode') || 1);
    if (pm === 4) pm = 5; // 旧版「手动双面」升级为「手动 · 翻长边」
    if (MODES.indexOf(pm) < 0) pm = 1;
    this.setData({ printMode: pm });

    lan
      .ping()
      .then((d) => this.setData({ printer: d.printer || '' }))
      .catch(() => this.setData({ printer: '' }));
  },

  patch(id, obj) {
    lan.patchQueue(this, id, obj);
  },

  pickPrint(e) {
    const mode = Number(e.currentTarget.dataset.mode) || 1;
    wx.setStorageSync('printMode', mode);
    this.setData({ printMode: mode });
  },

  pickFiles() {
    lan.chooseFiles().then((files) => this.send(files));
  },

  pickMedia() {
    lan.chooseMedia().then((files) => this.send(files));
  },

  send(files) {
    lan.sendAll(this, files, this.data.printMode);
  },

  clearQueue() {
    this.setData({ queue: [] });
  },
});
