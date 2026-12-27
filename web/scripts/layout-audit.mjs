#!/usr/bin/env node
/**
 * PhoneManager v2 多分辨率自动化布局巡检脚本 (纯 Node 24 原生 ESM + CDP，零第三方依赖)
 *
 * 用法示例:
 *   node scripts/layout-audit.mjs
 *   node scripts/layout-audit.mjs --url http://127.0.0.1:5000 --screenshots --label before
 *   node scripts/layout-audit.mjs --viewports 1920x1080,1440x900,1280x720 --out .layout-audit-artifacts
 */

import { spawn, execFileSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const DEFAULT_OUT_DIR = path.resolve(__dirname, '../.layout-audit-artifacts');

const TOKEN_STORAGE_KEY = 'pm_v2_token';

// ============================================================================
// CLI 参数解析
// ============================================================================
function parseArgs(argv) {
  const opts = {
    url: (process.env.PM_AUDIT_URL || 'http://127.0.0.1:5000').replace(/\/+$/, ''),
    out: DEFAULT_OUT_DIR,
    screenshots: false,
    allScreenshots: false,
    viewports: [
      { width: 1920, height: 1080, name: '1920x1080' },
      { width: 1440, height: 900, name: '1440x900' },
      { width: 1280, height: 720, name: '1280x720' },
    ],
    label: '',
    user: process.env.PM_AUDIT_USER || 'admin',
    pass: process.env.PM_AUDIT_PASS || 'admin123',
    browser: process.env.PM_AUDIT_BROWSER || process.env.CHROME_PATH || '',
    timeoutMs: 15000,
  };

  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === '--url' && argv[i + 1]) {
      opts.url = argv[++i].replace(/\/+$/, '');
    } else if (arg.startsWith('--url=')) {
      opts.url = arg.slice('--url='.length).replace(/\/+$/, '');
    } else if (arg === '--out' && argv[i + 1]) {
      opts.out = path.resolve(process.cwd(), argv[++i]);
    } else if (arg.startsWith('--out=')) {
      opts.out = path.resolve(process.cwd(), arg.slice('--out='.length));
    } else if (arg === '--screenshots') {
      opts.screenshots = true;
    } else if (arg === '--all-screenshots') {
      opts.screenshots = true;
      opts.allScreenshots = true;
    } else if (arg === '--viewports' && argv[i + 1]) {
      opts.viewports = parseViewports(argv[++i]);
    } else if (arg.startsWith('--viewports=')) {
      opts.viewports = parseViewports(arg.slice('--viewports='.length));
    } else if (arg === '--label' && argv[i + 1]) {
      opts.label = sanitizeSlug(argv[++i]);
    } else if (arg.startsWith('--label=')) {
      opts.label = sanitizeSlug(arg.slice('--label='.length));
    } else if (arg === '--user' && argv[i + 1]) {
      opts.user = argv[++i];
    } else if (arg === '--pass' && argv[i + 1]) {
      opts.pass = argv[++i];
    } else if (arg === '--browser' && argv[i + 1]) {
      opts.browser = argv[++i];
    } else if (arg === '--help' || arg === '-h') {
      printUsage();
      process.exit(0);
    }
  }
  return opts;
}

function parseViewports(raw) {
  const list = raw
    .split(',')
    .map((s) => s.trim())
    .filter(Boolean)
    .map((part) => {
      const m = part.match(/^(\d+)x(\d+)$/i);
      if (!m) {
        throw new Error(`无效分辨率格式: "${part}"，应如 1920x1080,1440x900,1280x720`);
      }
      const width = Number(m[1]);
      const height = Number(m[2]);
      return { width, height, name: `${width}x${height}` };
    });
  if (list.length === 0) {
    throw new Error('至少需要提供一个有效分辨率');
  }
  return list;
}

function sanitizeSlug(str) {
  return String(str || '')
    .replace(/[^a-zA-Z0-9_-]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .toLowerCase();
}

function printUsage() {
  console.log(`
PhoneManager v2 多分辨率自动化布局巡检脚本

参数:
  --url <baseUrl>             目标站点地址 (默认: PM_AUDIT_URL 或 http://127.0.0.1:5000)
  --out <dir>                 报告与截图输出目录 (默认: web/.layout-audit-artifacts)
  --screenshots               保存关键页面及所有失败页面的截图
  --all-screenshots           保存全部页面与分辨率的截图
  --viewports <list>          逗号分隔分辨率列表 (默认: 1920x1080,1440x900,1280x720)
  --label <prefix>            截图与报告标签前缀 (例如 before / after)
  --user <username>           登录用户名 (默认: PM_AUDIT_USER 或 admin)
  --pass <password>           登录密码 (默认: PM_AUDIT_PASS 或 admin123)
  --browser <path>            指定 Chrome/Edge 可执行文件路径
`);
}

// ============================================================================
// Chrome / Edge 自动发现与进程托管
// ============================================================================
function findBrowserExecutable(explicitPath) {
  if (explicitPath) {
    if (fs.existsSync(explicitPath)) return explicitPath;
    throw new Error(`指定的浏览器路径不存在: ${explicitPath}`);
  }

  const localAppData = process.env.LOCALAPPDATA || '';
  const candidates =
    process.platform === 'win32'
      ? [
          'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe',
          'C:\\Program Files (x86)\\Google\\Chrome\\Application\\chrome.exe',
          localAppData ? path.join(localAppData, 'Google\\Chrome\\Application\\chrome.exe') : '',
          'C:\\Program Files (x86)\\Microsoft\\Edge\\Application\\msedge.exe',
          'C:\\Program Files\\Microsoft\\Edge\\Application\\msedge.exe',
          localAppData ? path.join(localAppData, 'Microsoft\\Edge\\Application\\msedge.exe') : '',
        ]
      : process.platform === 'darwin'
        ? [
            '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
            '/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge',
            '/Applications/Chromium.app/Contents/MacOS/Chromium',
          ]
        : [
            '/usr/bin/google-chrome',
            '/usr/bin/google-chrome-stable',
            '/usr/bin/chromium',
            '/usr/bin/chromium-browser',
            '/usr/bin/microsoft-edge',
          ];

  for (const p of candidates) {
    if (p && fs.existsSync(p)) return p;
  }

  throw new Error(
    `未找到本机 Chrome/Edge 浏览器，请安装 Chrome/Edge 或通过 --browser / PM_AUDIT_BROWSER 指定路径`,
  );
}

async function launchBrowser(executablePath) {
  const userDataDir = fs.mkdtempSync(path.join(os.tmpdir(), 'pm-layout-audit-'));
  const args = [
    '--headless=new',
    '--remote-debugging-port=0',
    '--disable-gpu',
    '--no-sandbox',
    '--disable-dev-shm-usage',
    '--disable-extensions',
    '--disable-background-networking',
    '--disable-default-apps',
    '--no-first-run',
    '--no-default-browser-check',
    '--force-device-scale-factor=1',
    '--lang=zh-CN',
    '--window-size=1920,1080',
    `--user-data-dir=${userDataDir}`,
    'about:blank',
  ];

  const child = spawn(executablePath, args, {
    stdio: ['ignore', 'pipe', 'pipe'],
    windowsHide: true,
  });

  let stderrBuf = '';
  const wsUrl = await new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      reject(new Error(`启动无头浏览器超时 (15s)。stderr:\n${stderrBuf.slice(-1500)}`));
    }, 15000);

    const onData = (chunk) => {
      const text = chunk.toString('utf8');
      stderrBuf += text;
      const m = stderrBuf.match(/DevTools listening on (ws:\/\/[^\s\r\n]+)/);
      if (m) {
        clearTimeout(timer);
        child.stderr.off('data', onData);
        resolve(m[1]);
      }
    };

    child.stderr.on('data', onData);
    child.once('error', (err) => {
      clearTimeout(timer);
      reject(err);
    });
    child.once('exit', (code, signal) => {
      clearTimeout(timer);
      reject(
        new Error(
          `无头浏览器提前退出 (code=${code}, signal=${signal})。stderr:\n${stderrBuf.slice(-1500)}`,
        ),
      );
    });
  });

  return { child, wsUrl, userDataDir };
}

async function cleanupBrowser(browserInfo, cdpClient) {
  if (cdpClient) {
    try {
      await Promise.race([
        cdpClient.send('Browser.close'),
        sleep(1500),
      ]);
    } catch {
      // ignore
    }
    try {
      cdpClient.close();
    } catch {
      // ignore
    }
  }

  if (browserInfo?.child && browserInfo.child.exitCode === null && !browserInfo.child.killed) {
    const exited = new Promise((resolve) => {
      browserInfo.child.once('exit', resolve);
      setTimeout(resolve, 2000);
    });
    try {
      browserInfo.child.kill('SIGTERM');
    } catch {
      // ignore
    }
    await exited;

    if (browserInfo.child.exitCode === null) {
      try {
        if (process.platform === 'win32' && browserInfo.child.pid) {
          execFileSync('taskkill', ['/PID', String(browserInfo.child.pid), '/T', '/F'], {
            stdio: 'ignore',
          });
        } else {
          browserInfo.child.kill('SIGKILL');
        }
      } catch {
        // ignore
      }
    }
  }

  if (browserInfo?.userDataDir) {
    for (let attempt = 0; attempt < 6; attempt++) {
      try {
        fs.rmSync(browserInfo.userDataDir, { recursive: true, force: true });
        break;
      } catch {
        await sleep(250);
      }
    }
  }
}

// ============================================================================
// 原生 WebSocket CDP 客户端 (零依赖)
// ============================================================================
class CdpClient {
  constructor(wsUrl) {
    this.wsUrl = wsUrl;
    this.ws = null;
    this.nextId = 1;
    this.pending = new Map();
    this.eventListeners = new Map();
  }

  async connect() {
    this.ws = new WebSocket(this.wsUrl);
    await new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error('CDP WebSocket 连接超时')), 10000);
      this.ws.addEventListener('open', () => {
        clearTimeout(timer);
        resolve();
      });
      this.ws.addEventListener('error', (ev) => {
        clearTimeout(timer);
        reject(new Error(`CDP WebSocket 连接失败: ${ev?.message || 'unknown error'}`));
      });
    });

    this.ws.addEventListener('message', (ev) => {
      let msg;
      try {
        const raw = typeof ev.data === 'string' ? ev.data : Buffer.from(ev.data).toString('utf8');
        msg = JSON.parse(raw);
      } catch {
        return;
      }
      if (msg.id && this.pending.has(msg.id)) {
        const { resolve, reject, timer } = this.pending.get(msg.id);
        clearTimeout(timer);
        this.pending.delete(msg.id);
        if (msg.error) {
          reject(new Error(`CDP ${msg.error.code}: ${msg.error.message}`));
        } else {
          resolve(msg.result || {});
        }
      } else if (msg.method) {
        const listeners = this.eventListeners.get(msg.method);
        if (listeners) {
          for (const fn of listeners) {
            try {
              fn(msg.params || {}, msg.sessionId);
            } catch {
              // ignore listener errors
            }
          }
        }
      }
    });

    this.ws.addEventListener('close', () => {
      for (const [, entry] of this.pending) {
        clearTimeout(entry.timer);
        entry.reject(new Error('CDP WebSocket 已关闭'));
      }
      this.pending.clear();
    });
  }

  on(method, fn) {
    if (!this.eventListeners.has(method)) {
      this.eventListeners.set(method, new Set());
    }
    this.eventListeners.get(method).add(fn);
    return () => this.eventListeners.get(method)?.delete(fn);
  }

  send(method, params = {}, sessionId = undefined, timeoutMs = 20000) {
    if (!this.ws || this.ws.readyState !== WebSocket.OPEN) {
      return Promise.reject(new Error(`CDP 未连接，无法调用 ${method}`));
    }
    const id = this.nextId++;
    const payload = sessionId ? { id, method, params, sessionId } : { id, method, params };
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new Error(`CDP 调用超时 (${timeoutMs}ms): ${method}`));
      }, timeoutMs);
      this.pending.set(id, { resolve, reject, timer });
      this.ws.send(JSON.stringify(payload));
    });
  }

  close() {
    if (this.ws && (this.ws.readyState === WebSocket.OPEN || this.ws.readyState === WebSocket.CONNECTING)) {
      this.ws.close();
    }
  }
}

class PageSession {
  constructor(cdp, sessionId, targetId) {
    this.cdp = cdp;
    this.sessionId = sessionId;
    this.targetId = targetId;
    this.jsErrors = [];
    this._unsubs = [];
  }

  async init() {
    await this.send('Page.enable');
    await this.send('Runtime.enable');
    await this.send('DOM.enable');
    await this.send('Network.enable');

    // 在每个新文档加载前注入全局错误捕获钩子
    await this.send('Page.addScriptToEvaluateOnNewDocument', {
      source: `
        window.__pmAuditErrors = [];
        window.addEventListener('error', function(e) {
          var msg = (e && e.message) ? e.message : String(e);
          // 忽略浏览器自带 ResizeObserver 瞬时良性告警
          if (/ResizeObserver loop (limit exceeded|completed with undelivered notifications)/i.test(msg)) return;
          window.__pmAuditErrors.push({
            source: 'window.error',
            message: msg,
            filename: e && e.filename ? e.filename : '',
            lineno: e && e.lineno ? e.lineno : 0
          });
        });
        window.addEventListener('unhandledrejection', function(e) {
          var r = e && e.reason;
          var msg = r ? (r.message || String(r)) : 'Unhandled Promise rejection';
          window.__pmAuditErrors.push({
            source: 'unhandledrejection',
            message: msg
          });
        });
      `,
    });

    this._unsubs.push(
      this.cdp.on('Runtime.exceptionThrown', (params, sid) => {
        if (sid !== this.sessionId) return;
        const details = params?.exceptionDetails || {};
        const text =
          details.exception?.description ||
          details.exception?.value ||
          details.text ||
          'Uncaught exception';
        if (/ResizeObserver loop (limit exceeded|completed with undelivered notifications)/i.test(String(text))) {
          return;
        }
        this.jsErrors.push({
          source: 'cdp.exceptionThrown',
          message: String(text).slice(0, 400),
          url: details.url || '',
          lineNumber: details.lineNumber || 0,
        });
      }),
    );

    this._unsubs.push(
      this.cdp.on('Page.javascriptDialogOpening', (_params, sid) => {
        if (sid !== this.sessionId) return;
        this.send('Page.handleJavaScriptDialog', { accept: false }).catch(() => {});
      }),
    );
  }

  send(method, params = {}, timeoutMs = 20000) {
    return this.cdp.send(method, params, this.sessionId, timeoutMs);
  }

  clearJsErrors() {
    this.jsErrors = [];
  }

  async setViewport(width, height) {
    await this.send('Emulation.setDeviceMetricsOverride', {
      width,
      height,
      deviceScaleFactor: 1,
      mobile: false,
    });
  }

  async evaluate(expression, awaitPromise = true) {
    const res = await this.send('Runtime.evaluate', {
      expression,
      returnByValue: true,
      awaitPromise,
    });
    if (res.exceptionDetails) {
      const desc =
        res.exceptionDetails.exception?.description ||
        res.exceptionDetails.text ||
        'Evaluate exception';
      throw new Error(`页面脚本执行异常: ${desc}`);
    }
    return res.result?.value;
  }

  async navigate(url, timeoutMs = 15000) {
    this.clearJsErrors();
    let loaded = false;
    const loadPromise = new Promise((resolve) => {
      const off = this.cdp.on('Page.loadEventFired', (_params, sid) => {
        if (sid !== this.sessionId) return;
        loaded = true;
        off();
        resolve();
      });
      setTimeout(() => {
        if (!loaded) {
          off();
          resolve();
        }
      }, timeoutMs);
    });

    await this.send('Page.navigate', { url });
    await loadPromise;
    // 等待 React/Umi 挂载与首屏数据就绪（含 Skeleton 骨架屏）
    await this.waitForPageSettle(9000);
  }

  async waitForPageSettle(maxWaitMs = 6000) {
    const start = Date.now();
    // 1. 等待 #root 有内容且非空屏
    while (Date.now() - start < maxWaitMs) {
      const ready = await this.evaluate(`(() => {
        if (document.readyState !== 'complete') return false;
        const root = document.getElementById('root');
        if (!root || root.innerText.trim().length < 2) return false;
        const spinning = document.querySelectorAll('.ant-spin-spinning, .ant-skeleton, .ant-pro-card-loading-content');
        let visibleLoaders = 0;
        for (const sp of spinning) {
          const r = sp.getBoundingClientRect();
          if (r.width > 0 && r.height > 0) visibleLoaders++;
        }
        return visibleLoaders === 0;
      })()`).catch(() => false);
      if (ready) break;
      await sleep(180);
    }

    // 2. 等待字体加载及 2 次 rAF + ResizeObserver 稳定
    await this.evaluate(`(async () => {
      if (document.fonts && document.fonts.ready) {
        await Promise.race([document.fonts.ready, new Promise(r => setTimeout(r, 1000))]);
      }
      await new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r)));
    })()`).catch(() => {});
    await sleep(420);
  }

  async collectJsErrors() {
    const pageErrors = await this.evaluate(`(() => {
      const list = Array.isArray(window.__pmAuditErrors) ? window.__pmAuditErrors.slice() : [];
      window.__pmAuditErrors = [];
      return list;
    })()`).catch(() => []);

    const combined = [...this.jsErrors, ...pageErrors];
    this.jsErrors = [];

    // 去重（window.error 与 cdp.exceptionThrown 可能同时记录同一异常）
    const seen = new Set();
    const dedup = [];
    for (const err of combined) {
      const key = `${(err.message || '').slice(0, 120)}`;
      if (!seen.has(key)) {
        seen.add(key);
        dedup.push(err);
      }
    }
    return dedup;
  }

  async captureScreenshot(filePath) {
    const { data } = await this.send('Page.captureScreenshot', {
      format: 'png',
      fromSurface: true,
    });
    fs.mkdirSync(path.dirname(filePath), { recursive: true });
    fs.writeFileSync(filePath, Buffer.from(data, 'base64'));
  }

  async destroy() {
    for (const off of this._unsubs) off();
    this._unsubs = [];
    try {
      await this.cdp.send('Target.closeTarget', { targetId: this.targetId });
    } catch {
      // ignore
    }
  }
}

// ============================================================================
// 5 项核心 DOM 布局断言 (在浏览器上下文中执行)
// ============================================================================
function buildDomAuditExpression(scopeSelector = null) {
  const scopeJson = JSON.stringify(scopeSelector);
  return `(() => {
    const scopeSelector = ${scopeJson};
    const rootEl = scopeSelector ? document.querySelector(scopeSelector) : document.body;
    if (!rootEl) {
      return {
        missingScope: true,
        scopeSelector,
        pathname: window.location.pathname + window.location.search,
        violations: [{
          rule: 'scope-missing',
          severity: 'error',
          message: '目标检测容器未找到: ' + scopeSelector
        }],
        metrics: {}
      };
    }

    const violations = [];
    const vw = window.innerWidth;
    const vh = window.innerHeight;
    const docScrollWidth = document.documentElement.scrollWidth;

    function isVisible(el) {
      if (!el || !el.isConnected) return false;
      const rect = el.getBoundingClientRect();
      if (rect.width < 0.5 || rect.height < 0.5) return false;
      let cur = el;
      while (cur && cur.nodeType === 1) {
        if (cur.classList && cur.classList.contains('ant-tabs-tabpane-hidden')) return false;
        if (cur.classList && cur.classList.contains('ant-table-measure-row')) return false;
        const st = getComputedStyle(cur);
        if (st.display === 'none' || st.visibility === 'hidden') return false;
        cur = cur.parentElement;
      }
      return true;
    }

    function shortText(el, maxLen = 60) {
      return (el.innerText || el.textContent || '').replace(/\\s+/g, ' ').trim().slice(0, maxLen);
    }

    function describeEl(el) {
      const tag = el.tagName ? el.tagName.toLowerCase() : 'node';
      const cls = typeof el.className === 'string'
        ? el.className.trim().split(/\\s+/).filter(Boolean).slice(0, 3).join('.')
        : '';
      return cls ? (tag + '.' + cls) : tag;
    }

    // 统计某节点内真实文本行的视觉行数与高度（按行 top 去重）
    function measureTextLayout(el) {
      const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT, null);
      const tops = [];
      let minTop = Infinity;
      let maxBottom = -Infinity;
      let node;
      while ((node = walker.nextNode())) {
        if (!node.nodeValue || !node.nodeValue.trim()) continue;
        const parentEl = node.parentElement;
        if (!parentEl || !isVisible(parentEl)) continue;
        const range = document.createRange();
        range.selectNodeContents(node);
        const rects = range.getClientRects();
        for (const r of rects) {
          if (r.width < 0.5 || r.height < 0.5) continue;
          if (!tops.some((t) => Math.abs(t - r.top) < 6)) {
            tops.push(r.top);
          }
          if (r.top < minTop) minTop = r.top;
          if (r.bottom > maxBottom) maxBottom = r.bottom;
        }
      }
      return {
        lineCount: tops.length,
        textHeight: tops.length > 0 ? Math.round(maxBottom - minTop) : 0,
      };
    }

    // =========================================================================
    // 断言 (1): 页面横向溢出
    // =========================================================================
    if (docScrollWidth > vw + 2) {
      const offenders = [];
      const all = document.querySelectorAll('body *');
      for (const el of all) {
        if (offenders.length >= 5) break;
        if (!isVisible(el)) continue;
        const r = el.getBoundingClientRect();
        if (r.right <= vw + 4) continue;
        // 忽略位于横向滚动容器内的元素
        let insideScrollX = false;
        let p = el.parentElement;
        while (p && p !== document.documentElement) {
          const ps = getComputedStyle(p);
          if ((ps.overflowX === 'auto' || ps.overflowX === 'scroll' || ps.overflowX === 'hidden' || ps.overflowX === 'clip') && p.getBoundingClientRect().right <= vw + 2) {
            insideScrollX = true;
            break;
          }
          p = p.parentElement;
        }
        if (!insideScrollX) {
          offenders.push(describeEl(el) + '(right=' + Math.round(r.right) + ')');
        }
      }
      violations.push({
        rule: 'page-horizontal-overflow',
        severity: 'error',
        message: '页面出现横向溢出: scrollWidth=' + docScrollWidth + ' > innerWidth=' + vw,
        detail: { scrollWidth: docScrollWidth, innerWidth: vw, offenders },
      });
    }

    // 若为弹窗检测，额外断言弹窗本身不超出视口边界
    if (scopeSelector) {
      const mRect = rootEl.getBoundingClientRect();
      if (mRect.right > vw + 2 || mRect.left < -2) {
        violations.push({
          rule: 'modal-viewport-overflow',
          severity: 'error',
          message: '弹窗超出视口左右边界: left=' + Math.round(mRect.left) + ', right=' + Math.round(mRect.right) + ', vw=' + vw,
        });
      }
    }

    // =========================================================================
    // 断言 (2): Descriptions 窄单元格竖排挤压 & 内容水平溢出
    // =========================================================================
    const descCells = rootEl.querySelectorAll('.ant-descriptions-item-content, .ant-descriptions-item-label');
    for (const cell of descCells) {
      if (!isVisible(cell)) continue;
      const rect = cell.getBoundingClientRect();
      const text = shortText(cell, 80);
      if (!text) continue;
      const isLabel = cell.classList.contains('ant-descriptions-item-label');
      const tl = measureTextLayout(cell);

      // (2a) 窄单元格竖排挤压: 宽 < 85px 且高 >= 54px 且自身文本确实发生多行折排
      // 说明: 校验 tl.lineCount >= 2 && tl.textHeight >= 36 可避免同行邻格较高导致单行短标签误报
      if (rect.width < 85 && rect.height >= 54 && tl.lineCount >= 2 && tl.textHeight >= 36) {
        violations.push({
          rule: 'descriptions-narrow-vertical-squeeze',
          severity: 'error',
          message:
            (isLabel ? 'Descriptions 标签' : 'Descriptions 内容') +
            '窄格竖排挤压: ' + Math.round(rect.width) + 'x' + Math.round(rect.height) +
            'px (' + tl.lineCount + '行) "' + text + '"',
          detail: {
            kind: isLabel ? 'label' : 'content',
            width: Math.round(rect.width),
            height: Math.round(rect.height),
            lineCount: tl.lineCount,
            textHeight: tl.textHeight,
            text,
          },
        });
      }

      // (2b) 单元格内容水平溢出
      const cellStyle = getComputedStyle(cell);
      const scrollable = cellStyle.overflowX === 'auto' || cellStyle.overflowX === 'scroll';
      if (!scrollable && cell.clientWidth > 0 && cell.scrollWidth > cell.clientWidth + 3) {
        violations.push({
          rule: 'descriptions-cell-overflow',
          severity: 'error',
          message:
            (isLabel ? 'Descriptions 标签' : 'Descriptions 内容') +
            '水平溢出单元格: scrollWidth=' + cell.scrollWidth + ' > clientWidth=' + cell.clientWidth +
            ' "' + text + '"',
          detail: {
            kind: isLabel ? 'label' : 'content',
            scrollWidth: cell.scrollWidth,
            clientWidth: cell.clientWidth,
            text,
          },
        });
      }
    }

    // =========================================================================
    // 断言 (3): 表格单元格挤压、代码/令牌折碎 & 表格溢出无横滚容器
    // =========================================================================
    const tbodyCells = rootEl.querySelectorAll('.ant-table-tbody td');
    for (const td of tbodyCells) {
      if (!isVisible(td)) continue;
      if (
        td.classList.contains('ant-table-selection-column') ||
        td.classList.contains('ant-table-row-expand-icon-cell') ||
        td.closest('tr.ant-table-placeholder')
      ) {
        continue;
      }

      // (3a) 表格内 code / .pm-mono 短令牌折成多行
      const monoNodes = td.querySelectorAll('code, .pm-mono');
      for (const mono of monoNodes) {
        if (!isVisible(mono)) continue;
        if (mono.tagName === 'PRE') continue;
        // 遍历该元素内每个独立非空文本节点，避免因外层故意用两个 <div> 换行而误报
        const walker = document.createTreeWalker(mono, NodeFilter.SHOW_TEXT, null);
        let tNode;
        while ((tNode = walker.nextNode())) {
          const rawText = (tNode.nodeValue || '').trim();
          if (!rawText || rawText.length > 40) continue;
          const parentEl = tNode.parentElement;
          if (!parentEl || !isVisible(parentEl)) continue;
          const range = document.createRange();
          range.selectNodeContents(tNode);
          const rects = Array.from(range.getClientRects()).filter(
            (r) => r.width > 0.5 && r.height > 0.5,
          );
          const distinctTops = [];
          for (const r of rects) {
            if (!distinctTops.some((t) => Math.abs(t - r.top) < 6)) {
              distinctTops.push(r.top);
            }
          }
          if (distinctTops.length >= 2) {
            violations.push({
              rule: 'table-mono-code-wrap',
              severity: 'error',
              message:
                '表格代码/令牌折行(' + distinctTops.length + '行): "' + rawText + '" (td宽=' +
                Math.round(td.getBoundingClientRect().width) + 'px)',
              detail: {
                text: rawText,
                lines: distinctTops.length,
                tdWidth: Math.round(td.getBoundingClientRect().width),
                el: describeEl(mono),
              },
            });
          }
        }
      }

      // (3d) 禁止渲染出 "[object Object]" 异常文本
      const rawCellText = shortText(td, 120);
      if (rawCellText.includes('[object Object]')) {
        violations.push({
          rule: 'rendered-object-object',
          severity: 'error',
          message: '表格单元格渲染出 "[object Object]"（常见于 ProTable ellipsis:true 列在 render 中对第 1 参数 dom 调用 String(v)）',
          detail: { text: rawCellText },
        });
      }

      // (3e) 表格单元格内按钮/链接被右侧裁切（典型如 fixed:'right' 操作列宽不足）
      const tdRect = td.getBoundingClientRect();
      const actionEls = td.querySelectorAll('button, a');
      for (const act of actionEls) {
        if (!isVisible(act)) continue;
        const aRect = act.getBoundingClientRect();
        if (aRect.right > tdRect.right + 2) {
          violations.push({
            rule: 'table-action-button-clipped',
            severity: 'error',
            message:
              '表格操作按钮超出单元格右边界被裁切: "' + shortText(act, 30) + '" (btnRight=' +
              Math.round(aRect.right) + ' > tdRight=' + Math.round(tdRect.right) + ', td宽=' +
              Math.round(tdRect.width) + 'px)',
            detail: {
              text: shortText(act, 30),
              btnRight: Math.round(aRect.right),
              tdRight: Math.round(tdRect.right),
              tdWidth: Math.round(tdRect.width),
            },
          });
          break;
        }
      }

      // (3b) 表格窄 td 竖排挤压: 宽 < 95px 且高 >= 64px 且单元格内存在被折成多行的短文字
      if (tdRect.width < 95 && tdRect.height >= 64) {
        const text = shortText(td, 80);
        if (text.length >= 4) {
          const tl = measureTextLayout(td);
          if (tl.lineCount >= 3 || (tl.lineCount >= 2 && tl.textHeight >= 46)) {
            violations.push({
              rule: 'table-narrow-cell-squeeze',
              severity: 'error',
              message:
                '表格单元格挤压竖排: ' + Math.round(tdRect.width) + 'x' + Math.round(tdRect.height) +
                'px (' + tl.lineCount + '行) "' + text + '"',
              detail: {
                width: Math.round(tdRect.width),
                height: Math.round(tdRect.height),
                lineCount: tl.lineCount,
                textHeight: tl.textHeight,
                text,
              },
            });
          }
        }
      }
    }

    // (3c) .ant-table 表格宽度超出其无横向滚父容器
    const tables = rootEl.querySelectorAll('.ant-table');
    for (const antTable of tables) {
      if (!isVisible(antTable)) continue;
      const scrollHost =
        antTable.querySelector('.ant-table-content') ||
        antTable.querySelector('.ant-table-body') ||
        antTable.querySelector('.ant-table-container') ||
        antTable;
      const innerTable = scrollHost.querySelector('table');
      if (!innerTable || !isVisible(innerTable)) continue;

      const hostStyle = getComputedStyle(scrollHost);
      const hasScrollX = hostStyle.overflowX === 'auto' || hostStyle.overflowX === 'scroll';
      const hostRect = scrollHost.getBoundingClientRect();
      const tableRect = innerTable.getBoundingClientRect();

      if (!hasScrollX && (tableRect.width > hostRect.width + 4 || innerTable.scrollWidth > scrollHost.clientWidth + 4)) {
        violations.push({
          rule: 'table-overflow-no-scroll',
          severity: 'error',
          message:
            '表格超出无横向滚动容器: tableWidth=' + Math.round(Math.max(tableRect.width, innerTable.scrollWidth)) +
            ' > containerWidth=' + Math.round(hostRect.width),
          detail: {
            tableWidth: Math.round(tableRect.width),
            tableScrollWidth: innerTable.scrollWidth,
            containerWidth: Math.round(hostRect.width),
            overflowX: hostStyle.overflowX,
          },
        });
      }

      // 同时检查 .ant-table-wrapper 是否超出其直接父容器（如 ProCard body）
      const wrapper = antTable.closest('.ant-table-wrapper') || antTable;
      const parent = wrapper.parentElement;
      if (parent && isVisible(parent)) {
        const wRect = wrapper.getBoundingClientRect();
        const pRect = parent.getBoundingClientRect();
        const pStyle = getComputedStyle(parent);
        const pScrollX = pStyle.overflowX === 'auto' || pStyle.overflowX === 'scroll';
        if (!pScrollX && wRect.right > pRect.right + 4) {
          violations.push({
            rule: 'table-wrapper-overflow-parent',
            severity: 'error',
            message:
              '表格组件超出父容器右边界: tableRight=' + Math.round(wRect.right) + ' > parentRight=' + Math.round(pRect.right),
            detail: {
              tableRight: Math.round(wRect.right),
              parentRight: Math.round(pRect.right),
              parent: describeEl(parent),
            },
          });
        }
      }
    }

    // =========================================================================
    // 断言 (4): 头部 / 工具栏 / 弹窗标题溢出或裁切
    // =========================================================================
    const headerSelectors = [
      '.ant-pro-card-header',
      '.ant-modal-header',
      '.ant-page-header-heading',
      '.ant-pro-table-list-toolbar-container',
    ].join(', ');
    const headers = rootEl.querySelectorAll(headerSelectors);
    for (const hdr of headers) {
      if (!isVisible(hdr)) continue;
      const parentRect = hdr.getBoundingClientRect();
      const hdrStyle = getComputedStyle(hdr);
      const hdrScrollX = hdrStyle.overflowX === 'auto' || hdrStyle.overflowX === 'scroll';

      let headerFlagged = false;
      if (!hdrScrollX && hdr.clientWidth > 0 && hdr.scrollWidth > hdr.clientWidth + 4) {
        headerFlagged = true;
        violations.push({
          rule: 'header-overflow',
          severity: 'error',
          message:
            '头部/工具栏内容横向溢出: ' + describeEl(hdr) +
            ' scrollWidth=' + hdr.scrollWidth + ' > clientWidth=' + hdr.clientWidth +
            ' "' + shortText(hdr, 50) + '"',
          detail: {
            header: describeEl(hdr),
            scrollWidth: hdr.scrollWidth,
            clientWidth: hdr.clientWidth,
            text: shortText(hdr, 60),
          },
        });
      }

      if (!headerFlagged) {
        const children = hdr.querySelectorAll('*');
        for (const child of children) {
          if (!isVisible(child)) continue;
          if (child.closest('.ant-tooltip, .ant-popover, .ant-dropdown')) continue;
          const cRect = child.getBoundingClientRect();
          if (cRect.right > parentRect.right + 4) {
            violations.push({
              rule: 'header-child-overflow',
              severity: 'error',
              message:
                '头部/工具栏子元素超出右边界: ' + describeEl(child) +
                ' right=' + Math.round(cRect.right) + ' > parentRight=' + Math.round(parentRect.right) +
                ' (' + describeEl(hdr) + ') "' + shortText(child, 40) + '"',
              detail: {
                header: describeEl(hdr),
                child: describeEl(child),
                childRight: Math.round(cRect.right),
                parentRight: Math.round(parentRect.right),
                text: shortText(child, 50),
              },
            });
            break; // 每个 header 报告首个溢出子元素即可，避免噪音
          }
        }
      }
    }

    return {
      missingScope: false,
      pathname: window.location.pathname + window.location.search,
      violations,
      metrics: {
        innerWidth: vw,
        innerHeight: vh,
        scrollWidth: docScrollWidth,
        descCellCount: descCells.length,
        tableCount: tables.length,
        headerCount: headers.length,
      },
    };
  })()`;
}

// ============================================================================
// 目标路由与交互定义
// ============================================================================
const AUTH_ROUTES = [
  { id: 'dashboard', path: '/dashboard', keyPage: true },
  { id: 'devices-wall', path: '/devices/wall', keyPage: true },
  { id: 'devices-list', path: '/devices/list', keyPage: true },
  {
    id: 'devices-provision',
    path: '/devices/provision',
    tabs: [
      { key: 'usb-provision', label: 'usb-provision', keyPage: true },
      { key: 'usb-tools', label: 'usb-tools', keyPage: false },
      { key: 'qr', label: 'qr', keyPage: true },
      { key: 'tokens', label: 'tokens', keyPage: true },
    ],
  },
  { id: 'devices-map', path: '/devices/map', keyPage: true },
  { id: 'devices-groups', path: '/devices/groups', keyPage: false },
  { id: 'proxy-endpoints', path: '/proxy/endpoints', keyPage: true },
  { id: 'proxy-accounts', path: '/proxy/accounts', keyPage: false },
  {
    id: 'ota-releases',
    path: '/ota/releases',
    tabs: [
      { key: 'releases', label: 'releases', keyPage: true },
      { key: 'tasks', label: 'tasks', keyPage: false },
      { key: 'source-build', label: 'source-build', keyPage: true },
    ],
  },
  { id: 'ota-config', path: '/ota/config', keyPage: true },
  { id: 'ota-wallpapers', path: '/ota/wallpapers', keyPage: false },
  { id: 'integration-mcms', path: '/integration/mcms', keyPage: true },
  {
    id: 'integration-openapi',
    path: '/integration/openapi',
    tabs: [
      { key: 'keys', label: 'keys', keyPage: false },
      { key: 'logs', label: 'logs', keyPage: false },
    ],
  },
  { id: 'system-users', path: '/system/users', keyPage: false },
  { id: 'system-roles', path: '/system/roles', keyPage: false },
  {
    id: 'system-alerts',
    path: '/system/alerts',
    tabs: [
      { key: 'rules', label: 'rules', keyPage: false },
      { key: 'history', label: 'history', keyPage: false },
    ],
  },
  { id: 'system-market-names', path: '/system/market-names', keyPage: false },
  { id: 'system-backup', path: '/system/backup', keyPage: false },
  { id: 'system-audit-logs', path: '/system/audit-logs', keyPage: false },
  { id: 'system-server', path: '/system/server', keyPage: true },
];

// ============================================================================
// API 辅助: 登录 & 查询设备
// ============================================================================
async function apiLogin(baseUrl, username, password) {
  const resp = await fetch(`${baseUrl}/api/v1/auth/login`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ username, password }),
  });
  const text = await resp.text();
  let json;
  try {
    json = JSON.parse(text);
  } catch {
    throw new Error(`登录接口返回非 JSON (HTTP ${resp.status}): ${text.slice(0, 200)}`);
  }
  if (!resp.ok || (typeof json.code === 'number' && json.code !== 0)) {
    throw new Error(`登录失败 (HTTP ${resp.status}): ${json.message || text.slice(0, 200)}`);
  }
  const token = json?.data?.token;
  if (!token) {
    throw new Error(`登录响应缺少 data.token: ${text.slice(0, 200)}`);
  }
  return token;
}

async function fetchSampleDevice(baseUrl, token) {
  const resp = await fetch(`${baseUrl}/api/v1/devices?page=1&pageSize=5`, {
    headers: { Authorization: `Bearer ${token}` },
  });
  if (!resp.ok) return null;
  const json = await resp.json().catch(() => null);
  const list = Array.isArray(json?.data) ? json.data : json?.data?.list;
  if (Array.isArray(list) && list.length > 0) {
    return list[0];
  }
  return null;
}

// ============================================================================
// 页面交互辅助: 切 Tab、打开/关闭设备弹窗
// ============================================================================
async function switchAntTab(page, tabKey, tabIndex) {
  const clicked = await page.evaluate(`(() => {
    const key = ${JSON.stringify(tabKey)};
    const idx = ${JSON.stringify(tabIndex)};
    // 优先匹配顶层 PageContainer 内容区内的 Tabs data-node-key
    let tabEl = document.querySelector('.ant-tabs-tab[data-node-key="' + key + '"]');
    if (!tabEl) {
      const allTabs = Array.from(document.querySelectorAll('.ant-tabs > .ant-tabs-nav .ant-tabs-tab'));
      tabEl = allTabs[idx] || null;
    }
    if (!tabEl) return { ok: false, reason: 'tab-not-found' };
    const btn = tabEl.querySelector('.ant-tabs-tab-btn') || tabEl;
    btn.click();
    return { ok: true, activeKey: tabEl.getAttribute('data-node-key') || String(idx) };
  })()`);

  if (!clicked?.ok) return clicked;
  await sleep(300);
  await page.waitForPageSettle(4000);
  return clicked;
}

async function clickFirstRowActionButton(page, buttonLabel) {
  const res = await page.evaluate(`(() => {
    const targetText = ${JSON.stringify(buttonLabel)};
    const rows = Array.from(document.querySelectorAll('.ant-table-tbody tr.ant-table-row'));
    if (rows.length === 0) return { ok: false, reason: 'no-table-rows' };
    const row = rows[0];
    const buttons = Array.from(row.querySelectorAll('button, a'));
    const btn = buttons.find((b) => (b.innerText || b.textContent || '').replace(/\\s+/g, '').includes(targetText));
    if (!btn) return { ok: false, reason: 'button-not-found:' + targetText };
    btn.click();
    return { ok: true };
  })()`);
  return res;
}

async function waitForModalReady(page, expectSelector = null, maxWaitMs = 6000) {
  const start = Date.now();
  while (Date.now() - start < maxWaitMs) {
    const ready = await page.evaluate(`(() => {
      const wraps = Array.from(document.querySelectorAll('.ant-modal-wrap'));
      const activeWrap = wraps.find((w) => {
        const st = getComputedStyle(w);
        return st.display !== 'none' && st.visibility !== 'hidden';
      });
      if (!activeWrap) return false;
      const content = activeWrap.querySelector('.ant-modal-content');
      if (!content) return false;
      const r = content.getBoundingClientRect();
      if (r.width < 100 || r.height < 80) return false;
      const expectSel = ${JSON.stringify(expectSelector)};
      if (expectSel && !content.querySelector(expectSel)) return false;
      const spinners = content.querySelectorAll('.ant-spin-spinning');
      for (const sp of spinners) {
        const sr = sp.getBoundingClientRect();
        if (sr.width > 0 && sr.height > 0) return false;
      }
      return true;
    })()`).catch(() => false);
    if (ready) break;
    await sleep(200);
  }
  await page.evaluate(`new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r)))`).catch(() => {});
  await sleep(450);
}

async function closeActiveModal(page) {
  await page.evaluate(`(() => {
    const wraps = Array.from(document.querySelectorAll('.ant-modal-wrap'));
    const activeWrap = wraps.find((w) => getComputedStyle(w).display !== 'none');
    if (!activeWrap) return false;
    const closeBtn = activeWrap.querySelector('.ant-modal-close');
    if (closeBtn) {
      closeBtn.click();
      return true;
    }
    return false;
  })()`).catch(() => {});
  // 等待弹窗关闭动画完成
  const start = Date.now();
  while (Date.now() - start < 2500) {
    const stillOpen = await page.evaluate(`(() => {
      const wraps = Array.from(document.querySelectorAll('.ant-modal-wrap'));
      return wraps.some((w) => {
        const st = getComputedStyle(w);
        return st.display !== 'none' && w.querySelector('.ant-modal-content');
      });
    })()`).catch(() => false);
    if (!stillOpen) break;
    await sleep(150);
  }
  await sleep(200);
}

// ============================================================================
// 核心巡检执行器
// ============================================================================
async function auditTarget(page, opts, vp, targetInfo) {
  const { id, route, tab, scopeSelector, keyPage } = targetInfo;
  const domResult = await page.evaluate(buildDomAuditExpression(scopeSelector || null));
  const jsErrors = await page.collectJsErrors();

  const violations = Array.isArray(domResult?.violations) ? [...domResult.violations] : [];
  for (const err of jsErrors) {
    violations.push({
      rule: 'uncaught-js-error',
      severity: 'error',
      message: `未捕获页面 JS 异常 (${err.source}): ${err.message}`,
      detail: err,
    });
  }

  // 若应当已登录却意外跳回 /login，记为错误
  if (route !== '/login' && domResult?.pathname?.startsWith('/login')) {
    violations.push({
      rule: 'unexpected-login-redirect',
      severity: 'error',
      message: `页面 ${route} 意外重定向至 /login（登录态可能失效）`,
    });
  }

  let screenshotPath = null;
  const shouldShoot = opts.allScreenshots || (opts.screenshots && (keyPage || violations.length > 0));
  if (shouldShoot) {
    const prefix = opts.label ? `${opts.label}_` : '';
    const fileName = `${prefix}${vp.name}_${sanitizeSlug(id)}.png`;
    screenshotPath = path.join(opts.out, 'screenshots', fileName);
    try {
      await page.captureScreenshot(screenshotPath);
    } catch (e) {
      screenshotPath = null;
      console.warn(`  [WARN] 截图失败 (${id} @ ${vp.name}): ${e.message}`);
    }
  }

  return {
    viewport: vp.name,
    id,
    route,
    tab: tab || null,
    actualPath: domResult?.pathname || route,
    passed: violations.length === 0,
    violationCount: violations.length,
    violations,
    metrics: domResult?.metrics || {},
    screenshot: screenshotPath,
  };
}

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function printSummaryTable(results, summary) {
  console.log('\n========================================================================================');
  console.log(' PhoneManager v2 多分辨率自动化布局巡检汇总');
  console.log('========================================================================================');
  console.log(
    `${'分辨率'.padEnd(11)} | ${'目标页面 / 弹窗'.padEnd(34)} | ${'状态'.padEnd(6)} | ${'违规数'.padEnd(6)} | 主要问题`,
  );
  console.log('-'.repeat(110));

  for (const r of results) {
    const status = r.passed ? 'PASS' : 'FAIL';
    const rules = [...new Set(r.violations.map((v) => v.rule))];
    const brief = r.passed
      ? '-'
      : `${rules.join(', ')} :: ${r.violations[0]?.message?.slice(0, 72) || ''}`;
    console.log(
      `${r.viewport.padEnd(11)} | ${r.id.padEnd(34)} | ${status.padEnd(6)} | ${String(r.violationCount).padEnd(6)} | ${brief}`,
    );
  }

  console.log('-'.repeat(110));
  console.log(
    `总检查项: ${summary.totalChecks} | 通过: ${summary.passedChecks} | 失败: ${summary.failedChecks} | 违规总数: ${summary.totalViolations}`,
  );
  if (Object.keys(summary.violationsByRule).length > 0) {
    console.log('按规则分类统计:');
    for (const [rule, count] of Object.entries(summary.violationsByRule)) {
      console.log(`  - ${rule}: ${count}`);
    }
  }
  console.log('========================================================================================\n');
}

// ============================================================================
// 主入口
// ============================================================================
async function main() {
  const opts = parseArgs(process.argv.slice(2));
  fs.mkdirSync(opts.out, { recursive: true });

  console.log(`[layout-audit] 目标地址: ${opts.url}`);
  console.log(`[layout-audit] 输出目录: ${opts.out}`);
  console.log(`[layout-audit] 分辨率档位: ${opts.viewports.map((v) => v.name).join(', ')}`);

  // 1. 通过 API 获取登录 Token & 检查样本设备
  console.log(`[layout-audit] 正在使用账号 "${opts.user}" 登录获取 Token...`);
  const token = await apiLogin(opts.url, opts.user, opts.pass);
  const sampleDevice = await fetchSampleDevice(opts.url, token);
  if (sampleDevice) {
    console.log(
      `[layout-audit] 检测到样本设备 #${sampleDevice.id} (${sampleDevice.name || sampleDevice.model || sampleDevice.deviceUuid})，将自动巡检详情弹窗、远控弹窗与独立详情页`,
    );
  } else {
    console.log('[layout-audit] 当前库中暂无设备，将跳过设备弹窗与独立详情页巡检');
  }

  // 2. 启动无头 Chrome/Edge
  const browserExec = findBrowserExecutable(opts.browser);
  console.log(`[layout-audit] 启动无头浏览器: ${browserExec}`);
  const browserInfo = await launchBrowser(browserExec);

  let cdp = null;
  let page = null;

  const onSignal = async () => {
    await cleanupBrowser(browserInfo, cdp);
    process.exit(130);
  };
  process.once('SIGINT', onSignal);
  process.once('SIGTERM', onSignal);

  const startedAt = new Date().toISOString();
  const results = [];

  try {
    cdp = new CdpClient(browserInfo.wsUrl);
    await cdp.connect();

    const { targetId } = await cdp.send('Target.createTarget', { url: 'about:blank' });
    const { sessionId } = await cdp.send('Target.attachToTarget', { targetId, flatten: true });
    page = new PageSession(cdp, sessionId, targetId);
    await page.init();

    for (const vp of opts.viewports) {
      console.log(`\n[layout-audit] >>> 开始巡检分辨率 ${vp.name} <<<`);
      await page.setViewport(vp.width, vp.height);

      // (A) 未登录态 /login
      await page.navigate(`${opts.url}/login`);
      await page.evaluate(`localStorage.removeItem(${JSON.stringify(TOKEN_STORAGE_KEY)})`);
      await page.navigate(`${opts.url}/login`);
      const loginRes = await auditTarget(page, opts, vp, {
        id: 'login',
        route: '/login',
        keyPage: true,
      });
      results.push(loginRes);
      console.log(
        `  [${loginRes.passed ? 'PASS' : 'FAIL'}] ${vp.name} /login (violations=${loginRes.violationCount})`,
      );

      // (B) 写入登录 Token
      await page.evaluate(
        `localStorage.setItem(${JSON.stringify(TOKEN_STORAGE_KEY)}, ${JSON.stringify(token)})`,
      );

      // (C) 巡检全部已登录主路由及多 Tab 页
      for (const routeCfg of AUTH_ROUTES) {
        await page.navigate(`${opts.url}${routeCfg.path}`);

        if (Array.isArray(routeCfg.tabs) && routeCfg.tabs.length > 0) {
          for (let ti = 0; ti < routeCfg.tabs.length; ti++) {
            const tabCfg = routeCfg.tabs[ti];
            const sw = await switchAntTab(page, tabCfg.key, ti);
            const targetIdStr = `${routeCfg.id}__${tabCfg.key}`;
            if (!sw?.ok) {
              results.push({
                viewport: vp.name,
                id: targetIdStr,
                route: routeCfg.path,
                tab: tabCfg.key,
                actualPath: routeCfg.path,
                passed: false,
                violationCount: 1,
                violations: [
                  {
                    rule: 'tab-switch-failed',
                    severity: 'error',
                    message: `无法切换 Tab "${tabCfg.key}" (${sw?.reason || 'unknown'})`,
                  },
                ],
                metrics: {},
                screenshot: null,
              });
              console.log(`  [FAIL] ${vp.name} ${routeCfg.path} [tab=${tabCfg.key}] 切换失败`);
              continue;
            }
            const res = await auditTarget(page, opts, vp, {
              id: targetIdStr,
              route: routeCfg.path,
              tab: tabCfg.key,
              keyPage: Boolean(tabCfg.keyPage),
            });
            results.push(res);
            console.log(
              `  [${res.passed ? 'PASS' : 'FAIL'}] ${vp.name} ${routeCfg.path} [tab=${tabCfg.key}] (violations=${res.violationCount})`,
            );
          }
        } else {
          const res = await auditTarget(page, opts, vp, {
            id: routeCfg.id,
            route: routeCfg.path,
            keyPage: Boolean(routeCfg.keyPage),
          });
          results.push(res);
          console.log(
            `  [${res.passed ? 'PASS' : 'FAIL'}] ${vp.name} ${routeCfg.path} (violations=${res.violationCount})`,
          );

          // 若当前为 /devices/list 且存在样本设备，立即测试「详情」与「远控」弹窗
          if (routeCfg.id === 'devices-list' && sampleDevice) {
            // 1. 设备详情弹窗 (DeviceDetailModal)
            page.clearJsErrors();
            const clickDetail = await clickFirstRowActionButton(page, '详情');
            if (clickDetail?.ok) {
              await waitForModalReady(page, '.ant-descriptions', 6500);
              const detailModalRes = await auditTarget(page, opts, vp, {
                id: 'devices-detail-modal',
                route: '/devices/list#DeviceDetailModal',
                scopeSelector: '.ant-modal-wrap:not([style*="display: none"]) .ant-modal',
                keyPage: true,
              });
              results.push(detailModalRes);
              console.log(
                `  [${detailModalRes.passed ? 'PASS' : 'FAIL'}] ${vp.name} DeviceDetailModal (violations=${detailModalRes.violationCount})`,
              );
              await closeActiveModal(page);
            } else {
              results.push({
                viewport: vp.name,
                id: 'devices-detail-modal',
                route: '/devices/list#DeviceDetailModal',
                tab: null,
                actualPath: '/devices/list',
                passed: false,
                violationCount: 1,
                violations: [
                  {
                    rule: 'modal-open-failed',
                    severity: 'error',
                    message: `无法在 /devices/list 点击「详情」按钮: ${clickDetail?.reason || 'unknown'}`,
                  },
                ],
                metrics: {},
                screenshot: null,
              });
              console.log(`  [FAIL] ${vp.name} DeviceDetailModal 无法打开 (${clickDetail?.reason})`);
            }

            // 2. 远程控制台弹窗 (RemoteConsoleModal)
            page.clearJsErrors();
            const clickRemote = await clickFirstRowActionButton(page, '远控');
            if (clickRemote?.ok) {
              await waitForModalReady(page, null, 6000);
              const remoteModalRes = await auditTarget(page, opts, vp, {
                id: 'devices-remote-modal',
                route: '/devices/list#RemoteConsoleModal',
                scopeSelector: '.ant-modal-wrap:not([style*="display: none"]) .ant-modal',
                keyPage: true,
              });
              results.push(remoteModalRes);
              console.log(
                `  [${remoteModalRes.passed ? 'PASS' : 'FAIL'}] ${vp.name} RemoteConsoleModal (violations=${remoteModalRes.violationCount})`,
              );
              await closeActiveModal(page);
            } else {
              results.push({
                viewport: vp.name,
                id: 'devices-remote-modal',
                route: '/devices/list#RemoteConsoleModal',
                tab: null,
                actualPath: '/devices/list',
                passed: false,
                violationCount: 1,
                violations: [
                  {
                    rule: 'modal-open-failed',
                    severity: 'error',
                    message: `无法在 /devices/list 点击「远控」按钮: ${clickRemote?.reason || 'unknown'}`,
                  },
                ],
                metrics: {},
                screenshot: null,
              });
              console.log(`  [FAIL] ${vp.name} RemoteConsoleModal 无法打开 (${clickRemote?.reason})`);
            }
          }
        }
      }

      // (D) 独立设备详情页 /devices/<id>
      if (sampleDevice) {
        const detailPath = `/devices/${sampleDevice.id}`;
        await page.navigate(`${opts.url}${detailPath}`);
        const detailPageRes = await auditTarget(page, opts, vp, {
          id: 'devices-detail-page',
          route: detailPath,
          keyPage: true,
        });
        results.push(detailPageRes);
        console.log(
          `  [${detailPageRes.passed ? 'PASS' : 'FAIL'}] ${vp.name} ${detailPath} (violations=${detailPageRes.violationCount})`,
        );
      }
    }
  } finally {
    if (page) await page.destroy();
    await cleanupBrowser(browserInfo, cdp);
  }

  // 汇总统计与报告落盘
  const violationsByRule = {};
  let totalViolations = 0;
  let passedChecks = 0;
  let failedChecks = 0;
  for (const r of results) {
    if (r.passed) passedChecks++;
    else failedChecks++;
    totalViolations += r.violationCount;
    for (const v of r.violations) {
      violationsByRule[v.rule] = (violationsByRule[v.rule] || 0) + 1;
    }
  }

  const summary = {
    label: opts.label || null,
    url: opts.url,
    startedAt,
    finishedAt: new Date().toISOString(),
    viewports: opts.viewports.map((v) => v.name),
    sampleDeviceId: sampleDevice?.id ?? null,
    totalChecks: results.length,
    passedChecks,
    failedChecks,
    totalViolations,
    violationsByRule,
  };

  const report = { summary, results };
  const reportPath = path.join(opts.out, 'report.json');
  fs.writeFileSync(reportPath, JSON.stringify(report, null, 2), 'utf8');
  if (opts.label) {
    const labeledReportPath = path.join(opts.out, `report-${opts.label}.json`);
    fs.writeFileSync(labeledReportPath, JSON.stringify(report, null, 2), 'utf8');
  }

  printSummaryTable(results, summary);
  console.log(`[layout-audit] 报告已写入: ${reportPath}`);
  process.exit(totalViolations > 0 ? 1 : 0);
}

main().catch((err) => {
  console.error(`[layout-audit] 致命错误: ${err?.stack || err}`);
  process.exit(2);
});
