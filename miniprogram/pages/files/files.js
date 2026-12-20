const lan = require('../../utils/lan.js');

Page({
  data: {
    queue: [],
    status: '',
    statusType: '',
  },

  onShow() {
    lan.guard();
  },

  patch(id, obj) {
    lan.patchQueue(this, id, obj);
  },

  pickFiles() {
    lan.chooseFiles().then((files) => lan.sendAll(this, files, 0));
  },

  pickMedia() {
    lan.chooseMedia().then((files) => lan.sendAll(this, files, 0));
  },

  clearQueue() {
    this.setData({ queue: [] });
  },
});
