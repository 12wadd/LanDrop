// 和电脑端（LanDrop.exe / LanDrop.app）通信的公共逻辑
const DEFAULT_PORT = 8848;

function humanSize(n) {
  const v = Number(n) || 0;
  if (v < 1024) return v + ' B';
  if (v < 1048576) return (v / 1024).toFixed(1) + ' KB';
  if (v < 1073741824) return (v / 1048576).toFixed(2) + ' MB';
  return (v / 1073741824).toFixed(2) + ' GB';
}

function base() {
  return wx.getStorageSync('baseUrl') || '';
}

function token() {
  return wx.getStorageSync('token') || '';
}

function authHeader(extra) {
  const h = {};
  const t = token();
  if (t) h['X-Token'] = t;
  return Object.assign(h, extra || {});
}

function host() {
  return base().replace(/^https?:\/\//, '');
}

// ping 电脑端，成功拿到 {ok,dir,printer,print}
function ping() {
  return new Promise((resolve, reject) => {
    const b = base();
    if (!b) return reject(new Error('还没连接电脑'));
    wx.request({
      url: b + '/ping',
      method: 'GET',
      timeout: 4000,
      header: authHeader(),
      success: (res) => {
        const d = res.data || {};
        if (res.statusCode === 200 && d.ok) return resolve(d);
        reject(new Error('电脑端没有响应（HTTP ' + res.statusCode + '）'));
      },
      fail: () => reject(new Error('连不上电脑：确认接收端在运行、手机和电脑同一个 Wi-Fi')),
    });
  });
}

// 相册/拍摄拿不到原始文件名，用「照片_时间戳」命名，电脑端一看就懂
function stampName(prefix, path, i) {
  const d = new Date();
  const p = (n) => (n < 10 ? '0' + n : '' + n);
  const ts =
    '' + d.getFullYear() + p(d.getMonth() + 1) + p(d.getDate()) +
    '_' + p(d.getHours()) + p(d.getMinutes()) + p(d.getSeconds());
  const m = String(path || '').match(/\.([A-Za-z0-9]{2,5})$/);
  const ext = m ? '.' + m[1].toLowerCase() : '';
  return prefix + '_' + ts + (i ? '_' + (i + 1) : '') + ext;
}

function chooseFiles(max) {
  return new Promise((resolve) => {
    wx.chooseMessageFile({
      count: max || 9,
      type: 'file',
      success: (res) => resolve(((res && res.tempFiles) || []).map((f) => ({ path: f.path, name: f.name, size: f.size }))),
      fail: () => resolve([]),
    });
  });
}

function chooseMedia() {
  return new Promise((resolve) => {
    wx.chooseMedia({
      count: 9,
      mediaType: ['image', 'video'],
      sourceType: ['album', 'camera'],
      success: (res) => {
        const list = ((res && res.tempFiles) || []).map((f, i) => ({
          path: f.tempFilePath,
          name: stampName(f.fileType === 'video' ? '视频' : '照片', f.tempFilePath, i),
          size: f.size,
        }));
        resolve(list);
      },
      fail: () => resolve([]),
    });
  });
}

// 传一个文件；duplex 0 = 只保存不打印
function upload(item, duplex, onProgress) {
  return new Promise((resolve) => {
    let query = item.name ? '?fn=' + encodeURIComponent(item.name) : '?fn=';
    if (duplex > 0) query += '&print=1&duplex=' + duplex;
    const task = wx.uploadFile({
      url: base() + '/upload' + query,
      filePath: item.path,
      name: 'file',
      timeout: 600000,
      header: authHeader(item.name ? { 'X-Filename': encodeURIComponent(item.name) } : {}),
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
          if (pr) state += pr.ok ? '\n已送印 · ' + pr.msg : '\n没打成：' + pr.msg;
          resolve({ pct: 100, ok: true, state, saved: saved ? saved.name : item.name });
        } else {
          resolve({ state: '失败：' + (payload.error || 'HTTP ' + res.statusCode) });
        }
      },
      fail: (err) => {
        resolve({
          state: '失败：' + ((err && err.errMsg) || '网络错误') + '（同一 Wi-Fi / 电脑端是否在运行）',
        });
      },
    });
    if (onProgress) {
      task.onProgressUpdate((p) => {
        if (p.progress >= 100) return;
        onProgress(p);
      });
    }
  });
}

// 依次把一批文件传完，进度写回页面
function sendAll(page, files, duplex) {
  if (!files || !files.length) return;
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

  page.setData({ queue: items.concat(page.data.queue).slice(0, 30) });

  let i = 0;
  const next = () => {
    if (i >= items.length) {
      page.setData({ status: '传输完成 · 文件在电脑的保存目录里', statusType: 'ok' });
      return;
    }
    const item = items[i++];
    page.patch(item.id, { state: '上传中' });
    upload(item, duplex, (p) => {
      page.patch(item.id, {
        pct: p.progress,
        state: '上传中 ' + humanSize(p.totalBytesSent) + ' / ' + humanSize(p.totalBytesExpectedToSend),
      });
    }).then((r) => {
      page.patch(item.id, r);
      next();
    });
  };
  next();
}

// 页面通用：更新队列里某一项
function patchQueue(page, id, obj) {
  const queue = page.data.queue.map((it) => (it.id === id ? Object.assign({}, it, obj) : it));
  page.setData({ queue });
}

// 没连电脑就回首页
function guard() {
  if (base()) return true;
  wx.reLaunch({ url: '/pages/index/index' });
  return false;
}

module.exports = {
  DEFAULT_PORT,
  humanSize,
  base,
  token,
  host,
  authHeader,
  ping,
  stampName,
  chooseFiles,
  chooseMedia,
  upload,
  sendAll,
  patchQueue,
  guard,
};
