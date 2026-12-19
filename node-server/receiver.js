#!/usr/bin/env node
'use strict';

/**
 * 局域网接收端（Node 18+，除本目录 vendor/ 内的二维码库外无其他依赖）
 *
 * 双击启动脚本，或用：node receiver.js
 * 启动后浏览器会自动打开控制面板，面板上有配对二维码，小程序扫一下就完成配对，不用填 IP。
 *
 * 环境变量：
 *   PORT=8848            端口
 *   OUT_DIR=~/Downloads  保存目录
 *   TOKEN=abc123         固定口令（不填则每次随机生成，二维码里自带）
 *   NO_OPEN=1            启动时不自动打开浏览器
 */

const http = require('http');
const fs = require('fs');
const path = require('path');
const os = require('os');
const crypto = require('crypto');
const { exec } = require('child_process');
const QRCode = require('./vendor/qrcode.js');

const PORT = Number(process.env.PORT || 8848);
const OUT_DIR = path.resolve(
  process.env.OUT_DIR || path.join(os.homedir(), 'Downloads', '小程序收件')
);
const TOKEN = String(process.env.TOKEN || '').trim() || crypto.randomBytes(3).toString('hex');
const NO_OPEN = String(process.env.NO_OPEN || '') === '1';

fs.mkdirSync(OUT_DIR, { recursive: true });

const received = []; // 最近接收记录，最多保留 200 条

/* ---------------- 工具 ---------------- */

function lanAddresses() {
  const list = [];
  const ifs = os.networkInterfaces();
  for (const key of Object.keys(ifs)) {
    for (const it of ifs[key] || []) {
      if (it.family !== 'IPv4' || it.internal) continue;
      list.push({ iface: key, address: it.address, auto: it.address.startsWith('169.254.') });
    }
  }
  // 自动私有地址排最后，真实局域网地址优先
  return list.sort((a, b) => Number(a.auto) - Number(b.auto));
}

function pairString(ip) {
  return `LF1|${ip}|${PORT}|${TOKEN}`;
}

function qrSvg(ip, size) {
  const q = new QRCode({
    content: pairString(ip),
    width: size || 240,
    height: size || 240,
    padding: 2,
    ecl: 'M',
    color: '#111827',
    background: '#ffffff',
  });
  return q.svg();
}

function uniquePath(filename) {
  let name = path.basename(String(filename || 'unnamed')).replace(/[\\/:*?"<>|\u0000-\u001f]/g, '_').trim();
  if (!name || name === '.' || name === '..') name = 'unnamed';
  const ext = path.extname(name);
  const stem = ext ? name.slice(0, -ext.length) : name;
  let target = path.join(OUT_DIR, name);
  let i = 1;
  while (fs.existsSync(target)) {
    target = path.join(OUT_DIR, `${stem}(${i})${ext}`);
    i += 1;
  }
  return target;
}

function json(res, code, obj) {
  const body = JSON.stringify(obj);
  res.writeHead(code, {
    'Content-Type': 'application/json; charset=utf-8',
    'Content-Length': Buffer.byteLength(body),
    'Cache-Control': 'no-store',
  });
  res.end(body);
}

function humanSize(n) {
  const v = Number(n) || 0;
  if (v < 1024) return v + ' B';
  if (v < 1048576) return (v / 1024).toFixed(1) + ' KB';
  if (v < 1073741824) return (v / 1048576).toFixed(2) + ' MB';
  return (v / 1073741824).toFixed(2) + ' GB';
}

function openFolder() {
  const cmd =
    process.platform === 'win32'
      ? `explorer "${OUT_DIR}"`
      : process.platform === 'darwin'
      ? `open "${OUT_DIR}"`
      : `xdg-open "${OUT_DIR}"`;
  exec(cmd, () => {});
}

function openBrowser(url) {
  const cmd =
    process.platform === 'win32'
      ? `start "" "${url}"`
      : process.platform === 'darwin'
      ? `open "${url}"`
      : `xdg-open "${url}"`;
  exec(cmd, () => {});
}

/* ---------------- 上传接收（流式解析 multipart） ---------------- */

function receiveUpload(req, res) {
  const ct = String(req.headers['content-type'] || '');
  const m = /boundary=(?:"([^"]+)"|([^;]+))/i.exec(ct);
  if (!m) return json(res, 400, { ok: false, error: '需要 multipart/form-data' });

  const boundary = Buffer.from('--' + (m[1] || m[2]).trim());
  const delim = Buffer.concat([Buffer.from('\r\n'), boundary]);
  const state = {
    stage: 'preamble',
    buf: Buffer.alloc(0),
    ws: null,
    fieldName: '',
    fieldBuf: '',
    pending: 0,
    saved: [],
    ended: false,
    replied: false,
    error: null,
  };

  const reply = (code, obj) => {
    if (state.replied) return;
    state.replied = true;
    json(res, code, obj);
  };

  const finishIfReady = () => {
    if (!state.ended || state.pending > 0 || state.stage !== 'done') return;
    if (state.error) return reply(500, { ok: false, error: state.error });
    if (!state.saved.length) return reply(400, { ok: false, error: '没有收到文件字段' });
    reply(200, {
      ok: true,
      dir: OUT_DIR,
      files: state.saved.map((p) => ({ name: path.basename(p), size: fs.statSync(p).size })),
    });
  };

  const openPart = (filename) => {
    const targetPath = uniquePath(filename);
    const ws = fs.createWriteStream(targetPath);
    state.ws = ws;
    state.pending += 1;
    ws.on('error', (e) => {
      state.error = '写盘失败：' + e.message;
      state.pending -= 1;
      finishIfReady();
    });
    ws.on('finish', () => {
      state.pending -= 1;
      const size = fs.statSync(targetPath).size;
      received.unshift({ name: path.basename(targetPath), size, at: Date.now() });
      if (received.length > 200) received.length = 200;
      state.saved.push(targetPath);
      console.log(`  ✓ ${path.basename(targetPath)}  ${humanSize(size)}`);
      finishIfReady();
    });
  };

  const pump = () => {
    for (;;) {
      if (state.stage === 'preamble') {
        const idx = state.buf.indexOf(boundary);
        if (idx < 0) {
          if (state.buf.length > 4096) state.buf = state.buf.slice(-boundary.length);
          return;
        }
        state.buf = state.buf.slice(idx + boundary.length);
        state.stage = 'afterBoundary';
      } else if (state.stage === 'afterBoundary') {
        if (state.buf.length < 2) return;
        const head2 = state.buf.slice(0, 2).toString('latin1');
        if (head2 === '--') {
          state.stage = 'done';
          return;
        }
        state.buf = state.buf.slice(head2 === '\r\n' ? 2 : 0);
        state.stage = 'headers';
      } else if (state.stage === 'headers') {
        const idx = state.buf.indexOf('\r\n\r\n');
        if (idx < 0) {
          if (state.buf.length > 65536) {
            state.error = '请求头过长';
            state.stage = 'done';
            return;
          }
          return;
        }
        const head = state.buf.slice(0, idx).toString('utf8');
        state.buf = state.buf.slice(idx + 4);
        const cd = /content-disposition:([^\r\n]*)/i.exec(head);
        const nameM = cd && /name="([^"]*)"/i.exec(cd[1]);
        const fileM = cd && /filename="([^"]*)"/i.exec(cd[1]);
        state.fieldName = nameM ? nameM[1] : '';
        if (fileM && fileM[1]) {
          openPart(fileM[1]);
          state.stage = 'body';
        } else {
          state.fieldBuf = '';
          state.stage = 'field';
        }
      } else if (state.stage === 'body' || state.stage === 'field') {
        const idx = state.buf.indexOf(delim);
        const isBody = state.stage === 'body';
        if (idx < 0) {
          const keep = delim.length - 1;
          if (state.buf.length > keep) {
            const chunk = state.buf.slice(0, state.buf.length - keep);
            if (isBody) state.ws.write(chunk);
            state.buf = state.buf.slice(state.buf.length - keep);
          }
          return;
        }
        const chunk = state.buf.slice(0, idx);
        if (isBody) {
          state.ws.end(chunk);
          state.ws = null;
        }
        state.buf = state.buf.slice(idx + delim.length);
        state.stage = 'afterBoundary';
      } else {
        return;
      }
    }
  };

  req.on('data', (chunk) => {
    state.buf = Buffer.concat([state.buf, chunk]);
    pump();
  });
  req.on('aborted', () => {
    if (state.ws) state.ws.destroy();
  });
  req.on('end', () => {
    state.ended = true;
    if (state.stage === 'body' && state.ws) {
      state.ws.end();
      state.ws = null;
    }
    pump();
    finishIfReady();
  });
}

function tokenOk(req, url) {
  const given = String(req.headers['x-token'] || url.searchParams.get('token') || url.searchParams.get('t') || '');
  return given === TOKEN;
}

/* ---------------- 控制面板 ---------------- */

function panelHTML() {
  const ips = lanAddresses();
  const cards = ips.length
    ? ips
        .map(
          (it) => `
      <div class="pair">
        <img class="qr" src="/qr.svg?ip=${encodeURIComponent(it.address)}" alt="配对二维码" />
        <div class="ip">${it.address}:${PORT}</div>
        <div class="iface">${it.iface}${it.auto ? ' · 自动私有地址，多半连不上' : ''}</div>
      </div>`
        )
        .join('')
    : '<div class="empty">没检测到局域网 IP，先连上 Wi-Fi 或插网线</div>';

  return `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>局域网接收端</title>
<style>
  *{box-sizing:border-box;margin:0;padding:0}
  body{font-family:-apple-system,"PingFang SC","Microsoft YaHei",sans-serif;background:#f4f5f7;color:#111827;padding:28px 20px 60px}
  .wrap{max-width:760px;margin:0 auto}
  h1{font-size:19px;font-weight:650;letter-spacing:.3px}
  .sub{font-size:13px;color:#6b7280;margin-top:6px}
  .card{background:#fff;border:1px solid #e8eaee;border-radius:14px;padding:20px;margin-top:16px}
  .row{display:flex;flex-wrap:wrap;gap:20px}
  .pair{flex:0 0 auto;text-align:center}
  .qr{width:200px;height:200px;background:#fff;border:1px solid #eceef2;border-radius:10px;display:block}
  .ip{font-size:13px;color:#374151;margin-top:8px;font-variant-numeric:tabular-nums}
  .iface{font-size:11px;color:#9ca3af;margin-top:2px}
  .empty{font-size:13px;color:#b91c1c;padding:24px 0}
  .meta{display:flex;flex-direction:column;gap:10px;justify-content:center;flex:1 1 240px;min-width:220px}
  .k{font-size:12px;color:#9ca3af}
  .v{font-size:13px;color:#111827;word-break:break-all;margin-top:2px}
  .btns{display:flex;gap:10px;margin-top:16px;flex-wrap:wrap}
  button{font:inherit;font-size:13px;padding:9px 16px;border-radius:9px;border:1px solid #dfe3e9;background:#fff;color:#111827;cursor:pointer}
  button.primary{background:#1f2937;color:#fff;border-color:#1f2937}
  .files{margin-top:6px}
  .file{display:flex;justify-content:space-between;gap:14px;padding:11px 0;border-top:1px solid #f1f2f5;font-size:13px}
  .file:first-child{border-top:none}
  .file .n{flex:1;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
  .file .s{color:#6b7280;flex-shrink:0;font-variant-numeric:tabular-nums}
  .hint{font-size:12.5px;color:#6b7280;line-height:1.75;margin-top:14px}
  .hint b{color:#111827}
</style>
</head>
<body>
<div class="wrap">
  <h1>局域网接收端</h1>
  <div class="sub">手机小程序扫码即配对，文件直接落到这台电脑，不经过任何服务器。</div>

  <div class="card">
    <div class="row">
      <div class="pair">${cards}</div>
      <div class="meta">
        <div><div class="k">保存目录</div><div class="v">${OUT_DIR}</div></div>
        <div><div class="k">配对口令（二维码已包含，无需手填）</div><div class="v">${TOKEN}</div></div>
        <div><div class="k">端口</div><div class="v">${PORT}</div></div>
        <div class="btns">
          <button class="primary" onclick="document.location='/api/open'">打开保存目录</button>
          <button onclick="copyLink()">复制配对串</button>
        </div>
      </div>
    </div>
    <div class="hint">
      <b>手机怎么用：</b>打开小程序 → 点「扫电脑上的二维码」→ 对准左边二维码 → 配对成功可直接传文件。<br>
      换手机、换网络时重新扫一次即可；二维码不会变，可以留在屏幕上。<br>
      电脑和手机必须在 <b>同一个 Wi-Fi</b>。
    </div>
  </div>

  <div class="card">
    <div class="k">已接收（本机内存记录，文件本身在保存目录里）</div>
    <div class="files" id="files"><div class="file"><span class="n">暂无</span><span class="s"></span></div></div>
  </div>
</div>

<script>
function human(n){n=Number(n)||0;if(n<1024)return n+' B';if(n<1048576)return (n/1024).toFixed(1)+' KB';if(n<1073741824)return (n/1048576).toFixed(2)+' MB';return (n/1073741824).toFixed(2)+' GB'}
function t(ts){var d=new Date(ts);function p(x){return x<10?'0'+x:''+x}return p(d.getHours())+':'+p(d.getMinutes())+':'+p(d.getSeconds())}
function render(list){
  var box=document.getElementById('files');
  if(!list.length){box.innerHTML='<div class="file"><span class="n">暂无</span><span class="s"></span></div>';return}
  box.innerHTML='';
  list.forEach(function(f){
    var d=document.createElement('div');d.className='file';
    var n=document.createElement('span');n.className='n';n.textContent=f.name;
    var s=document.createElement('span');s.className='s';s.textContent=human(f.size)+' · '+t(f.at);
    d.appendChild(n);d.appendChild(s);box.appendChild(d);
  });
}
var lastSig='';
function tick(){
  fetch('/api/state').then(function(r){return r.json()}).then(function(d){
    var sig=JSON.stringify(d.files);
    if(sig!==lastSig){lastSig=sig;render(d.files)}
  }).catch(function(){});
}
function copyLink(){
  var txt='${ips.length ? pairString(ips[0].address) : ''}';
  navigator.clipboard && navigator.clipboard.writeText(txt);
  alert('已复制配对串：\\n'+txt+'\\n\\n把它手动填到小程序里也能用。');
}
tick();setInterval(tick,2000);
</script>
</body>
</html>`;
}

/* ---------------- 服务 ---------------- */

const server = http.createServer((req, res) => {
  const url = new URL(req.url, `http://${req.headers.host || 'localhost'}`);
  const pathname = url.pathname;
  const ip = String(req.socket.remoteAddress || '').replace('::ffff:', '');

  if (req.method === 'GET' && (pathname === '/panel' || pathname === '/')) {
    const html = panelHTML();
    res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8', 'Cache-Control': 'no-store' });
    return res.end(html);
  }

  if (req.method === 'GET' && pathname === '/qr.svg') {
    const want = String(url.searchParams.get('ip') || '');
    const ips = lanAddresses();
    const target = ips.find((it) => it.address === want) || ips[0];
    if (!target) {
      res.writeHead(404, { 'Content-Type': 'text/plain; charset=utf-8' });
      return res.end('no lan ip');
    }
    const svg = qrSvg(target.address, 240);
    res.writeHead(200, { 'Content-Type': 'image/svg+xml; charset=utf-8', 'Cache-Control': 'no-store' });
    return res.end(svg);
  }

  if (req.method === 'GET' && pathname === '/ping') {
    return json(res, 200, {
      ok: true,
      name: os.hostname(),
      dir: OUT_DIR,
      tokenOk: tokenOk(req, url),
      time: Date.now(),
    });
  }

  if (req.method === 'GET' && pathname === '/api/state') {
    return json(res, 200, { files: received, dir: OUT_DIR, port: PORT });
  }

  if (req.method === 'GET' && pathname === '/api/open') {
    openFolder();
    res.writeHead(302, { Location: '/panel' });
    return res.end();
  }

  if (req.method === 'POST' && pathname === '/upload') {
    const stamp = new Date().toLocaleTimeString('zh-CN', { hour12: false });
    if (!tokenOk(req, url)) {
      console.log(`[${stamp}] ${ip} 口令不匹配，已拒绝`);
      req.resume();
      return json(res, 401, { ok: false, error: '口令错误，请重新扫码配对' });
    }
    console.log(`[${stamp}] ${ip} 开始上传`);
    res.on('finish', () => console.log(`[${stamp}] ${ip} 上传结束 (${res.statusCode})`));
    return receiveUpload(req, res);
  }

  json(res, 404, { ok: false, error: 'not found' });
});

server.on('error', (e) => {
  if (e.code === 'EADDRINUSE') {
    console.error(`端口 ${PORT} 已被占用。换端口：PORT=8849 node receiver.js（面板和二维码会自动用新端口）`);
  } else {
    console.error('启动失败：', e.message);
  }
  process.exit(1);
});

server.listen(PORT, '0.0.0.0', () => {
  const panel = `http://127.0.0.1:${PORT}/panel`;
  console.log('\n局域网接收端已启动');
  console.log('保存目录：' + OUT_DIR);
  console.log('控制面板：' + panel);
  console.log('\n配对二维码在控制面板里，小程序扫一下即可，不用手填 IP。');
  const ips = lanAddresses();
  if (!ips.length) console.log('没检测到局域网 IP，检查 Wi-Fi / 网线。');
  for (const it of ips) console.log(`  ${it.address}:${PORT}   (${it.iface})`);
  console.log('\n按 Ctrl+C 停止。\n');
  if (!NO_OPEN) openBrowser(panel);
});
