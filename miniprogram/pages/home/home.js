const lan = require('../../utils/lan.js');

Page({
  data: {
    host: '',
    status: '',
    statusType: '',
    dir: '',
    printer: '',
  },

  onShow() {
    if (!lan.base()) return wx.reLaunch({ url: '/pages/index/index' });
    this.setData({ host: lan.host() });
    this.refresh();
  },

  refresh() {
    this.setData({ status: '连接中…', statusType: '' });
    lan
      .ping()
      .then((d) => {
        this.setData({
          status: '已连接',
          statusType: 'ok',
          dir: d.dir || '',
          printer: d.printer || '',
        });
      })
      .catch((err) => {
        this.setData({ status: err.message || '连不上电脑', statusType: 'err' });
      });
  },

  goFiles() {
    wx.navigateTo({ url: '/pages/files/files' });
  },

  goPrint() {
    wx.navigateTo({ url: '/pages/print/print' });
  },

  rescan() {
    wx.reLaunch({ url: '/pages/index/index?scan=1' });
  },

  unpair() {
    wx.showModal({
      title: '断开这台电脑？',
      content: '断开后需要重新扫码才能连接。',
      success: (res) => {
        if (!res.confirm) return;
        wx.removeStorageSync('baseUrl');
        wx.removeStorageSync('token');
        wx.reLaunch({ url: '/pages/index/index' });
      },
    });
  },
});
