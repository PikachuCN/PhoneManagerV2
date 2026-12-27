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

const SMALL_TABLE_TARGET_IDS = new Set([
  'devices-groups',
  'devices-provision__tokens',
  'proxy-accounts',
  'ota-config',
  'integration-openapi__keys',
  'system-users',
  'system-roles',
  'system-alerts__rules',
]);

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
      { width: 1024, height: 768, name: '1024x768' },
      { width: 768, height: 1024, name: '768x1024' },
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
  --viewports <list>          逗号分隔分辨率列表 (默认: 1920x1080,1440x900,1280x720,1024x768,768x1024)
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
// 核心 DOM 布局断言 (在浏览器上下文中执行)
// ============================================================================
function buildDomAuditExpression(scopeSelector = null, auditOptions = {}) {
  const scopeJson = JSON.stringify(scopeSelector);
  const optionsJson = JSON.stringify(auditOptions || {});
  return `(() => {
    const scopeSelector = ${scopeJson};
    const auditOptions = ${optionsJson};
    const isModalScope = scopeSelector === '__ACTIVE_MODAL__' || Boolean(scopeSelector && scopeSelector.includes('.ant-modal'));

    function findActiveModalWrap() {
      const wraps = Array.from(document.querySelectorAll('.ant-modal-wrap'));
      const visible = wraps.filter((w) => {
        const st = getComputedStyle(w);
        if (st.display === 'none' || st.visibility === 'hidden' || parseFloat(st.opacity) === 0) return false;
        const content = w.querySelector('.ant-modal-content');
        if (!content) return false;
        const r = content.getBoundingClientRect();
        return r.width > 50 && r.height > 40;
      });
      if (visible.length === 0) return null;
      visible.sort((a, b) => {
        const za = parseInt(getComputedStyle(a).zIndex || '0', 10) || 0;
        const zb = parseInt(getComputedStyle(b).zIndex || '0', 10) || 0;
        return za - zb;
      });
      return visible[visible.length - 1];
    }

    let activeModalWrap = null;
    let rootEl = document.body;
    if (scopeSelector === '__ACTIVE_MODAL__') {
      activeModalWrap = findActiveModalWrap();
      rootEl = activeModalWrap ? activeModalWrap.querySelector('.ant-modal') : null;
    } else if (scopeSelector) {
      rootEl = document.querySelector(scopeSelector);
      activeModalWrap = rootEl ? rootEl.closest('.ant-modal-wrap') : null;
    }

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
    // 断言 (0): 零右侧数据/表单抽屉断言 (.ant-drawer-content)
    // =========================================================================
    if (auditOptions.forbidDrawer !== false) {
      const drawerContents = document.querySelectorAll('.ant-drawer-content');
      for (const dc of drawerContents) {
        if (!isVisible(dc)) continue;
        if (dc.closest('.ant-pro-sider-drawer')) continue;
        const dr = dc.getBoundingClientRect();
        if (dr.width > 40 && dr.height > 40) {
          violations.push({
            rule: 'unexpected-data-drawer',
            severity: 'error',
            message:
              '检测到未消除的右侧数据/表单抽屉 (.ant-drawer-content): ' +
              Math.round(dr.width) + 'x' + Math.round(dr.height) + 'px "' + shortText(dc, 50) + '"',
            detail: {
              width: Math.round(dr.width),
              height: Math.round(dr.height),
              text: shortText(dc, 80),
            },
          });
        }
      }
    }

    // =========================================================================
    // 断言 (0b): < 1280px 紧凑视口下左侧菜单自动折叠为图标栏
    // =========================================================================
    if (!isModalScope && vw < 1280 && auditOptions.checkCompactSider) {
      const sider = document.querySelector('.ant-layout-sider.ant-pro-sider');
      if (sider && isVisible(sider)) {
        const sRect = sider.getBoundingClientRect();
        if (sRect.width > 96) {
          violations.push({
            rule: 'sider-not-collapsed-compact',
            severity: 'error',
            message:
              '视口宽度 ' + vw + 'px (< 1280px) 下左侧菜单栏未自动折叠为紧凑图标栏: siderWidth=' +
              Math.round(sRect.width) + 'px',
            detail: { vw, siderWidth: Math.round(sRect.width) },
          });
        }
      }
    }

    // =========================================================================
    // 断言 (1): 页面横向溢出 & 弹窗视口四边边界/居中断言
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

    // 若为弹窗检测，严格断言弹窗左右与上下均不超出视口边界，且居中渲染
    if (isModalScope) {
      const contentEl = rootEl.querySelector('.ant-modal-content') || rootEl;
      const mRect = contentEl.getBoundingClientRect();
      if (
        mRect.left < -2 ||
        mRect.right > vw + 2 ||
        mRect.top < -2 ||
        mRect.bottom > vh + 2
      ) {
        violations.push({
          rule: 'modal-viewport-overflow',
          severity: 'error',
          message:
            '弹窗超出视口边界: left=' + Math.round(mRect.left) +
            ', right=' + Math.round(mRect.right) +
            ', top=' + Math.round(mRect.top) +
            ', bottom=' + Math.round(mRect.bottom) +
            ' (viewport=' + vw + 'x' + vh + ')',
          detail: {
            left: Math.round(mRect.left),
            right: Math.round(mRect.right),
            top: Math.round(mRect.top),
            bottom: Math.round(mRect.bottom),
            vw,
            vh,
          },
        });
      }

      if (auditOptions.requireCenteredModal) {
        const wrapEl = activeModalWrap || rootEl.closest('.ant-modal-wrap');
        const hasCenteredCls = Boolean(wrapEl && wrapEl.classList.contains('ant-modal-centered'));
        const isFullscreenNow = mRect.width >= vw - 16 && mRect.height >= vh - 16;
        const centerDeltaX = Math.abs((mRect.left + mRect.right) / 2 - vw / 2);
        const centerDeltaY = Math.abs((mRect.top + mRect.bottom) / 2 - vh / 2);
        if (
          !isFullscreenNow &&
          !hasCenteredCls &&
          (centerDeltaX > Math.max(24, vw * 0.05) || centerDeltaY > Math.max(80, vh * 0.2))
        ) {
          violations.push({
            rule: 'modal-not-centered',
            severity: 'error',
            message:
              '弹窗未居中渲染: left=' + Math.round(mRect.left) + ', right=' + Math.round(mRect.right) +
              ', top=' + Math.round(mRect.top) + ', bottom=' + Math.round(mRect.bottom),
            detail: {
              hasCenteredCls,
              centerDeltaX: Math.round(centerDeltaX),
              centerDeltaY: Math.round(centerDeltaY),
            },
          });
        }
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

    // (3c) .ant-table 表格宽度超出其无横向滚父容器 + (3f) 中小表零横滚 + (3g) 固定列可视宽度与无文字切割
    const tables = rootEl.querySelectorAll('.ant-table');
    for (const antTable of tables) {
      if (!isVisible(antTable)) continue;
      const candidateHosts = [
        antTable.querySelector('.ant-table-body'),
        antTable.querySelector('.ant-table-content'),
        antTable.querySelector('.ant-table-container'),
        antTable,
      ].filter((h) => h && isVisible(h));
      const scrollHost = candidateHosts[0] || antTable;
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

      // (3f) vw >= 1280 下常规中小表禁止出现不必要横向溢出
      if (auditOptions.checkSmallTableNoOverflow && vw >= 1280) {
        const overflowHost = scrollHost.clientWidth > 0 && scrollHost.scrollWidth > scrollHost.clientWidth + 4;
        const overflowTable = tableRect.width > hostRect.width + 4;
        if (overflowHost || overflowTable) {
          violations.push({
            rule: 'small-table-horizontal-overflow',
            severity: 'error',
            message:
              '常规中小表在 ' + vw + 'px 下出现不必要横向溢出: scrollWidth=' +
              Math.max(scrollHost.scrollWidth, Math.round(tableRect.width)) +
              ' > clientWidth=' + scrollHost.clientWidth,
            detail: {
              targetId: auditOptions.targetId || '',
              scrollWidth: scrollHost.scrollWidth,
              clientWidth: scrollHost.clientWidth,
              tableWidth: Math.round(tableRect.width),
              containerWidth: Math.round(hostRect.width),
            },
          });
        }
      }

      // (3g) 存在 fixed 列的表格校验中间非固定可视宽度充足，且窄屏下无文字被固定列硬切割
      const headerRow =
        antTable.querySelector('.ant-table-thead tr') ||
        antTable.querySelector('.ant-table-tbody tr.ant-table-row');
      if (headerRow && isVisible(headerRow)) {
        const headerCells = Array.from(headerRow.children).filter(
          (c) => (c.tagName === 'TH' || c.tagName === 'TD') && isVisible(c),
        );
        const leftFixedCells = headerCells.filter((c) => c.classList.contains('ant-table-cell-fix-left'));
        const rightFixedCells = headerCells.filter((c) => c.classList.contains('ant-table-cell-fix-right'));
        const hasFixedCols = leftFixedCells.length > 0 || rightFixedCells.length > 0;
        const isScrollingX =
          (scrollHost.clientWidth > 0 && scrollHost.scrollWidth > scrollHost.clientWidth + 4) ||
          tableRect.width > hostRect.width + 4;

        if (hasFixedCols && isScrollingX) {
          const tableVisibleW = Math.round(hostRect.width);
          const leftFixedW = Math.round(
            leftFixedCells.reduce((acc, c) => acc + c.getBoundingClientRect().width, 0),
          );
          const rightFixedW = Math.round(
            rightFixedCells.reduce((acc, c) => acc + c.getBoundingClientRect().width, 0),
          );
          const unpinnedW = Math.max(0, tableVisibleW - leftFixedW - rightFixedW);
          const minRequiredW =
            vw < 1200
              ? Math.round(Math.max(260, tableVisibleW * 0.45))
              : Math.round(Math.max(320, tableVisibleW * 0.4));

          if (unpinnedW < minRequiredW) {
            violations.push({
              rule: 'table-fixed-columns-narrow-viewport',
              severity: 'error',
              message:
                '表格固定列占用过宽导致中间非固定可视宽度不足: 中间可用=' + unpinnedW +
                'px < 要求' + minRequiredW + 'px (总宽=' + tableVisibleW +
                'px, 左固定=' + leftFixedW + 'px, 右固定=' + rightFixedW + 'px)',
              detail: {
                tableVisibleW,
                leftFixedW,
                rightFixedW,
                unpinnedW,
                minRequiredW,
                vw,
              },
            });
          }

          if (vw < 1200) {
            const leftPinRight =
              leftFixedCells.length > 0
                ? Math.max(...leftFixedCells.map((c) => c.getBoundingClientRect().right))
                : hostRect.left;
            const rightPinLeft =
              rightFixedCells.length > 0
                ? Math.min(...rightFixedCells.map((c) => c.getBoundingClientRect().left))
                : hostRect.right;

            const bodyRows = Array.from(
              antTable.querySelectorAll('.ant-table-tbody tr.ant-table-row'),
            ).slice(0, 5);
            const rowsToCheck = bodyRows.length > 0 ? bodyRows : [headerRow];
            let clippedFound = false;
            for (const row of rowsToCheck) {
              if (clippedFound || !isVisible(row)) break;
              const cells = Array.from(row.children).filter(
                (c) =>
                  (c.tagName === 'TD' || c.tagName === 'TH') &&
                  isVisible(c) &&
                  !c.classList.contains('ant-table-cell-fix-left') &&
                  !c.classList.contains('ant-table-cell-fix-right') &&
                  !c.classList.contains('ant-table-selection-column'),
              );
              for (const cell of cells) {
                const cr = cell.getBoundingClientRect();
                const crossesRight =
                  rightFixedCells.length > 0 && cr.left < rightPinLeft - 4 && cr.right > rightPinLeft + 6;
                const crossesLeft =
                  leftFixedCells.length > 0 && cr.left < leftPinRight - 6 && cr.right > leftPinRight + 4;
                if (!crossesRight && !crossesLeft) continue;

                const walker = document.createTreeWalker(cell, NodeFilter.SHOW_TEXT, null);
                let tNode;
                let textCut = false;
                while ((tNode = walker.nextNode())) {
                  if (!tNode.nodeValue || !tNode.nodeValue.trim()) continue;
                  const pEl = tNode.parentElement;
                  if (!pEl || !isVisible(pEl)) continue;
                  const range = document.createRange();
                  range.selectNodeContents(tNode);
                  for (const r of range.getClientRects()) {
                    if (r.width < 0.5 || r.height < 0.5) continue;
                    if (
                      (crossesRight && r.left < rightPinLeft - 2 && r.right > rightPinLeft + 2) ||
                      (crossesLeft && r.left < leftPinRight - 2 && r.right > leftPinRight + 2)
                    ) {
                      textCut = true;
                      break;
                    }
                  }
                  if (textCut) break;
                }
                if (textCut) {
                  violations.push({
                    rule: 'table-fixed-column-text-clipped',
                    severity: 'error',
                    message:
                      '窄屏下表格固定列硬切割遮挡中间文字: "' + shortText(cell, 40) +
                      '" (cell=[' + Math.round(cr.left) + ',' + Math.round(cr.right) +
                      '], 固定列边界=[' + Math.round(leftPinRight) + ',' + Math.round(rightPinLeft) + '])',
                    detail: {
                      text: shortText(cell, 60),
                      cellLeft: Math.round(cr.left),
                      cellRight: Math.round(cr.right),
                      leftPinRight: Math.round(leftPinRight),
                      rightPinLeft: Math.round(rightPinLeft),
                      vw,
                    },
                  });
                  clippedFound = true;
                  break;
                }
              }
            }
          }
        }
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
    // 断言 (4): 头部 / 工具栏 / 弹窗标题溢出或裁切 & 页头零省略截断
    // =========================================================================
    const pageHeaderTexts = rootEl.querySelectorAll(
      '.ant-page-header-heading-title, .ant-page-header-heading-sub-title',
    );
    for (const hdrText of pageHeaderTexts) {
      if (!isVisible(hdrText)) continue;
      const txt = shortText(hdrText, 100);
      if (!txt) continue;
      if (hdrText.clientWidth > 0 && hdrText.scrollWidth > hdrText.clientWidth + 2) {
        const isSub = hdrText.classList.contains('ant-page-header-heading-sub-title');
        violations.push({
          rule: 'page-header-text-truncated',
          severity: 'error',
          message:
            (isSub ? '页头副标题' : '页头主标题') +
            '出现省略截断: scrollWidth=' + hdrText.scrollWidth +
            ' > clientWidth=' + hdrText.clientWidth + ' "' + txt + '"',
          detail: {
            kind: isSub ? 'subTitle' : 'title',
            scrollWidth: hdrText.scrollWidth,
            clientWidth: hdrText.clientWidth,
            text: txt,
          },
        });
      }
    }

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
  { id: 'system-users', path: '/system/users', keyPage: true },
  { id: 'system-roles', path: '/system/roles', keyPage: true },
  {
    id: 'system-alerts',
    path: '/system/alerts',
    tabs: [
      { key: 'rules', label: 'rules', keyPage: true },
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

async function clickVisibleButton(page, options) {
  const optsJson = JSON.stringify(options || {});
  return page.evaluate(`(() => {
    const opts = ${optsJson};
    const keywords = Array.isArray(opts.keywords) ? opts.keywords : [];
    const cardTitleHints = Array.isArray(opts.cardTitleHints) ? opts.cardTitleHints : [];
    const scopeSelector = opts.scopeSelector || null;
    const firstRow = Boolean(opts.firstRow);

    function isElVisible(el) {
      if (!el || !el.isConnected) return false;
      const r = el.getBoundingClientRect();
      if (r.width < 1 || r.height < 1) return false;
      let cur = el;
      while (cur && cur.nodeType === 1) {
        if (cur.classList && cur.classList.contains('ant-tabs-tabpane-hidden')) return false;
        const st = getComputedStyle(cur);
        if (st.display === 'none' || st.visibility === 'hidden') return false;
        cur = cur.parentElement;
      }
      return true;
    }

    function normText(el) {
      return (el.innerText || el.textContent || '').replace(/\\s+/g, '').trim();
    }

    const scopeRoot = scopeSelector ? document.querySelector(scopeSelector) : document;
    if (!scopeRoot) {
      return { ok: false, reason: 'scope-not-found:' + scopeSelector };
    }

    let candidates = [];
    if (firstRow) {
      const rows = Array.from(scopeRoot.querySelectorAll('.ant-table-tbody tr.ant-table-row')).filter(isElVisible);
      if (rows.length === 0) return { ok: false, reason: 'no-table-rows' };
      candidates = Array.from(rows[0].querySelectorAll('button, a')).filter(isElVisible);
    } else {
      candidates = Array.from(scopeRoot.querySelectorAll('button, a')).filter((el) => {
        if (!isElVisible(el)) return false;
        if (el.closest('.ant-modal-wrap, .ant-drawer')) return false;
        return true;
      });
    }

    // 1. 优先精确文本匹配，再按关键词顺序模糊匹配
    for (const kw of keywords) {
      const cleanKw = String(kw).replace(/\\s+/g, '');
      const exact = candidates.find((el) => normText(el) === cleanKw);
      if (exact) {
        exact.scrollIntoView({ block: 'center', inline: 'nearest' });
        exact.click();
        return { ok: true, matched: normText(exact) };
      }
    }
    for (const kw of keywords) {
      const cleanKw = String(kw).replace(/\\s+/g, '');
      const partial = candidates.find((el) => normText(el).includes(cleanKw));
      if (partial) {
        partial.scrollIntoView({ block: 'center', inline: 'nearest' });
        partial.click();
        return { ok: true, matched: normText(partial) };
      }
    }

    // 2. 回退：按所在卡片标题提示查找卡片内配置/策略按钮
    if (!firstRow && cardTitleHints.length > 0) {
      const cards = Array.from(scopeRoot.querySelectorAll('.ant-pro-card, .ant-card')).filter((c) => {
        if (!isElVisible(c)) return false;
        if (c.closest('.ant-modal-wrap, .ant-drawer')) return false;
        const txt = normText(c);
        return cardTitleHints.some((hint) => txt.includes(String(hint).replace(/\\s+/g, '')));
      });
      // 优先选择最内层（文本最短）的匹配卡片
      cards.sort((a, b) => normText(a).length - normText(b).length);
      for (const card of cards) {
        const cardBtns = Array.from(card.querySelectorAll('button, a')).filter(isElVisible);
        const btn =
          cardBtns.find((b) => {
            const t = normText(b);
            return ['配置', '策略', '设置'].some((w) => t.includes(w));
          }) || cardBtns.find((b) => Boolean(b.querySelector('.anticon-setting')));
        if (btn) {
          btn.scrollIntoView({ block: 'center', inline: 'nearest' });
          btn.click();
          return { ok: true, matched: normText(btn) || 'setting-icon-btn' };
        }
      }
    }

    return { ok: false, reason: 'button-not-found:' + keywords.join('|') };
  })()`);
}

async function waitForModalOrDrawerReady(page, expectSelector = null, maxWaitMs = 6500) {
  const start = Date.now();
  let detectedKind = 'none';
  while (Date.now() - start < maxWaitMs) {
    const state = await page.evaluate(`(() => {
      // 1. 先检查是否错误渲染出了数据/表单抽屉
      const drawers = Array.from(document.querySelectorAll('.ant-drawer-content'));
      for (const dc of drawers) {
        if (dc.closest('.ant-pro-sider-drawer')) continue;
        const st = getComputedStyle(dc);
        const r = dc.getBoundingClientRect();
        if (st.display !== 'none' && st.visibility !== 'hidden' && r.width > 80 && r.height > 80) {
          return { ready: true, kind: 'drawer' };
        }
      }

      // 2. 检查最顶层可见 Modal
      const wraps = Array.from(document.querySelectorAll('.ant-modal-wrap')).filter((w) => {
        const st = getComputedStyle(w);
        if (st.display === 'none' || st.visibility === 'hidden' || parseFloat(st.opacity) === 0) return false;
        const c = w.querySelector('.ant-modal-content');
        if (!c) return false;
        const r = c.getBoundingClientRect();
        return r.width >= 100 && r.height >= 80;
      });
      if (wraps.length === 0) return { ready: false, kind: 'none' };
      wraps.sort((a, b) => (parseInt(getComputedStyle(a).zIndex || '0', 10) || 0) - (parseInt(getComputedStyle(b).zIndex || '0', 10) || 0));
      const activeWrap = wraps[wraps.length - 1];
      const modal = activeWrap.querySelector('.ant-modal');
      const content = activeWrap.querySelector('.ant-modal-content');
      if (!modal || !content) return { ready: false, kind: 'none' };

      // 等待缩放/渐入动画结束
      if (
        modal.classList.contains('ant-zoom-enter') ||
        modal.classList.contains('ant-zoom-enter-active') ||
        modal.classList.contains('ant-fade-enter')
      ) {
        return { ready: false, kind: 'modal-animating' };
      }

      const expectSel = ${JSON.stringify(expectSelector)};
      if (expectSel && !content.querySelector(expectSel)) return { ready: false, kind: 'modal-loading' };

      const spinners = content.querySelectorAll('.ant-spin-spinning');
      for (const sp of spinners) {
        const sr = sp.getBoundingClientRect();
        if (sr.width > 0 && sr.height > 0) return { ready: false, kind: 'modal-spinning' };
      }
      return { ready: true, kind: 'modal' };
    })()`).catch(() => ({ ready: false, kind: 'none' }));

    if (state?.ready) {
      detectedKind = state.kind;
      break;
    }
    await sleep(180);
  }
  await page.evaluate(`new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r)))`).catch(() => {});
  await sleep(360);
  return { kind: detectedKind };
}

async function readActiveModalGeometry(page) {
  return page.evaluate(`(() => {
    const vw = window.innerWidth;
    const vh = window.innerHeight;
    const wraps = Array.from(document.querySelectorAll('.ant-modal-wrap')).filter((w) => {
      const st = getComputedStyle(w);
      if (st.display === 'none' || st.visibility === 'hidden' || parseFloat(st.opacity) === 0) return false;
      const c = w.querySelector('.ant-modal-content');
      if (!c) return false;
      const r = c.getBoundingClientRect();
      return r.width > 50 && r.height > 40;
    });
    if (wraps.length === 0) return { open: false, vw, vh };
    wraps.sort((a, b) => (parseInt(getComputedStyle(a).zIndex || '0', 10) || 0) - (parseInt(getComputedStyle(b).zIndex || '0', 10) || 0));
    const activeWrap = wraps[wraps.length - 1];
    const modal = activeWrap.querySelector('.ant-modal');
    const content = activeWrap.querySelector('.ant-modal-content') || modal;
    const rect = content.getBoundingClientRect();
    const hasFsClass = Boolean(
      activeWrap.classList.contains('pm-workspace-modal-fullscreen') ||
      (modal && modal.classList.contains('pm-workspace-modal-fullscreen')) ||
      content.classList.contains('pm-workspace-modal-fullscreen')
    );
    const fsBtn = activeWrap.querySelector('.pm-workspace-modal-fs-btn');
    let fsBtnVisible = false;
    if (fsBtn) {
      const br = fsBtn.getBoundingClientRect();
      const bs = getComputedStyle(fsBtn);
      fsBtnVisible = br.width > 0 && br.height > 0 && bs.display !== 'none' && bs.visibility !== 'hidden';
    }
    return {
      open: true,
      vw,
      vh,
      hasFsClass,
      hasFsBtn: Boolean(fsBtn),
      fsBtnVisible,
      rect: {
        left: Math.round(rect.left),
        right: Math.round(rect.right),
        top: Math.round(rect.top),
        bottom: Math.round(rect.bottom),
        width: Math.round(rect.width),
        height: Math.round(rect.height),
      },
    };
  })()`);
}

async function clickActiveModalFullscreenBtn(page) {
  const clicked = await page.evaluate(`(() => {
    const wraps = Array.from(document.querySelectorAll('.ant-modal-wrap')).filter((w) => {
      const st = getComputedStyle(w);
      if (st.display === 'none' || st.visibility === 'hidden' || parseFloat(st.opacity) === 0) return false;
      const c = w.querySelector('.ant-modal-content');
      return Boolean(c && c.getBoundingClientRect().width > 50);
    });
    if (wraps.length === 0) return { ok: false, reason: 'no-active-modal' };
    wraps.sort((a, b) => (parseInt(getComputedStyle(a).zIndex || '0', 10) || 0) - (parseInt(getComputedStyle(b).zIndex || '0', 10) || 0));
    const activeWrap = wraps[wraps.length - 1];
    const fsBtn = activeWrap.querySelector('.pm-workspace-modal-fs-btn');
    if (!fsBtn) return { ok: false, reason: 'fs-btn-not-found' };
    fsBtn.click();
    return { ok: true };
  })()`);
  if (clicked?.ok) {
    await sleep(320);
    await page.evaluate(`new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r)))`).catch(() => {});
    await sleep(160);
  }
  return clicked;
}

async function closeActiveModalOrDrawer(page) {
  await page.evaluate(`(() => {
    // 1. 关闭顶层可见 Modal
    const wraps = Array.from(document.querySelectorAll('.ant-modal-wrap')).filter((w) => {
      const st = getComputedStyle(w);
      return st.display !== 'none' && st.visibility !== 'hidden' && w.querySelector('.ant-modal-content');
    });
    if (wraps.length > 0) {
      wraps.sort((a, b) => (parseInt(getComputedStyle(a).zIndex || '0', 10) || 0) - (parseInt(getComputedStyle(b).zIndex || '0', 10) || 0));
      const activeWrap = wraps[wraps.length - 1];
      const closeBtn = activeWrap.querySelector('.ant-modal-close');
      if (closeBtn) {
        closeBtn.click();
      } else {
        const footerBtns = Array.from(activeWrap.querySelectorAll('.ant-modal-footer button'));
        const cancelBtn = footerBtns.find((b) => /(取消|关闭)/.test((b.innerText || '').trim()));
        if (cancelBtn) cancelBtn.click();
      }
    }

    // 2. 若意外存在数据抽屉也一并关闭
    const drawers = Array.from(document.querySelectorAll('.ant-drawer')).filter((d) => {
      if (d.classList.contains('ant-pro-sider-drawer')) return false;
      const c = d.querySelector('.ant-drawer-content');
      return Boolean(c && c.getBoundingClientRect().width > 40);
    });
    for (const d of drawers) {
      const btn = d.querySelector('.ant-drawer-close');
      if (btn) btn.click();
    }
  })()`).catch(() => {});

  const start = Date.now();
  while (Date.now() - start < 2800) {
    const stillOpen = await page.evaluate(`(() => {
      const hasModal = Array.from(document.querySelectorAll('.ant-modal-wrap')).some((w) => {
        const st = getComputedStyle(w);
        const c = w.querySelector('.ant-modal-content');
        return st.display !== 'none' && st.visibility !== 'hidden' && c && c.getBoundingClientRect().width > 40;
      });
      const hasDrawer = Array.from(document.querySelectorAll('.ant-drawer-content')).some((dc) => {
        if (dc.closest('.ant-pro-sider-drawer')) return false;
        const st = getComputedStyle(dc);
        const r = dc.getBoundingClientRect();
        return st.display !== 'none' && st.visibility !== 'hidden' && r.width > 40 && r.height > 40;
      });
      return hasModal || hasDrawer;
    })()`).catch(() => false);
    if (!stillOpen) break;
    await sleep(150);
  }
  await page.evaluate(`window.scrollTo(0, 0)`).catch(() => {});
  await sleep(200);
}

// ============================================================================
// 核心巡检执行器
// ============================================================================
async function auditTarget(page, opts, vp, targetInfo) {
  const { id, route, tab, scopeSelector, keyPage } = targetInfo;
  const auditOptions = {
    targetId: id,
    forbidDrawer: true,
    checkSmallTableNoOverflow: SMALL_TABLE_TARGET_IDS.has(id),
    checkCompactSider: route !== '/login' && !scopeSelector,
    ...(targetInfo.auditOptions || {}),
  };
  const domResult = await page.evaluate(buildDomAuditExpression(scopeSelector || null, auditOptions));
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

/**
 * 统一交互弹窗断言与截图执行器：
 * 1. 触发目标按钮 -> 断言零 .ant-drawer-content 抽屉，渲染为居中 .ant-modal
 * 2. 校验常规态全部 DOM 布局与四边视口边界并截图
 * 3. 点击 .pm-workspace-modal-fs-btn 验证正常切入全屏（可选截图与全屏态 DOM 断言）
 * 4. 再次点击 .pm-workspace-modal-fs-btn 验证正常退出全屏并还原尺寸
 * 5. 关闭弹窗清理现场
 */
async function auditWorkspaceModalInteraction(page, opts, vp, results, cfg) {
  const {
    id,
    displayName,
    route,
    clickOpts,
    expectSelector = null,
    testFullscreen = true,
    captureFullscreen = false,
    keyPage = true,
  } = cfg;

  page.clearJsErrors();
  const clicked = await clickVisibleButton(page, clickOpts);
  if (!clicked?.ok) {
    const failRes = {
      viewport: vp.name,
      id,
      route,
      tab: null,
      actualPath: route,
      passed: false,
      violationCount: 1,
      violations: [
        {
          rule: 'modal-open-failed',
          severity: 'error',
          message: `无法触发「${displayName}」按钮 (${clicked?.reason || 'unknown'})`,
        },
      ],
      metrics: {},
      screenshot: null,
    };
    results.push(failRes);
    console.log(`  [FAIL] ${vp.name} ${displayName} 无法打开 (${clicked?.reason})`);
    return;
  }

  const opened = await waitForModalOrDrawerReady(page, expectSelector, 6500);

  if (opened.kind === 'drawer') {
    const drawerRes = await auditTarget(page, opts, vp, {
      id,
      route,
      scopeSelector: null,
      auditOptions: { forbidDrawer: true, targetId: id },
      keyPage: true,
    });
    if (!drawerRes.violations.some((v) => v.rule === 'unexpected-data-drawer')) {
      drawerRes.violations.unshift({
        rule: 'unexpected-data-drawer',
        severity: 'error',
        message: `触发「${displayName}」后打开了右侧抽屉 (.ant-drawer-content)，违反居中弹窗规范`,
      });
      drawerRes.violationCount = drawerRes.violations.length;
      drawerRes.passed = false;
    }
    results.push(drawerRes);
    console.log(
      `  [FAIL] ${vp.name} ${displayName} 错误渲染为右侧抽屉 (violations=${drawerRes.violationCount})`,
    );
    await closeActiveModalOrDrawer(page);
    return;
  }

  if (opened.kind !== 'modal') {
    const timeoutRes = {
      viewport: vp.name,
      id,
      route,
      tab: null,
      actualPath: route,
      passed: false,
      violationCount: 1,
      violations: [
        {
          rule: 'modal-open-timeout',
          severity: 'error',
          message: `点击「${displayName}」后未在超时内出现居中 .ant-modal`,
        },
      ],
      metrics: {},
      screenshot: null,
    };
    results.push(timeoutRes);
    console.log(`  [FAIL] ${vp.name} ${displayName} 打开超时`);
    await closeActiveModalOrDrawer(page);
    return;
  }

  const beforeGeo = await readActiveModalGeometry(page);
  const normalRes = await auditTarget(page, opts, vp, {
    id,
    route,
    scopeSelector: '__ACTIVE_MODAL__',
    auditOptions: {
      forbidDrawer: true,
      requireCenteredModal: true,
      targetId: id,
    },
    keyPage,
  });

  let fsRes = null;

  if (testFullscreen) {
    if (!beforeGeo?.hasFsBtn || !beforeGeo?.fsBtnVisible) {
      normalRes.violations.push({
        rule: 'workspace-modal-fs-btn-missing',
        severity: 'error',
        message: `「${displayName}」缺少可见的一键全屏按钮 (.pm-workspace-modal-fs-btn)`,
      });
    } else {
      const enterClick = await clickActiveModalFullscreenBtn(page);
      const enterGeo = await readActiveModalGeometry(page);
      const enterFullWidth = Boolean(enterGeo?.open && enterGeo.rect.width >= enterGeo.vw - 16);
      const enterFullHeight = Boolean(enterGeo?.open && enterGeo.rect.height >= enterGeo.vh - 16);
      const enterInBounds = Boolean(
        enterGeo?.open &&
          enterGeo.rect.left >= -2 &&
          enterGeo.rect.right <= enterGeo.vw + 2 &&
          enterGeo.rect.top >= -2 &&
          enterGeo.rect.bottom <= enterGeo.vh + 2,
      );

      const fsEnterViolations = [];
      if (!enterClick?.ok || !enterGeo?.open || !enterFullWidth || !enterFullHeight || !enterInBounds) {
        fsEnterViolations.push({
          rule: 'workspace-modal-fullscreen-enter-failed',
          severity: 'error',
          message:
            `「${displayName}」点击全屏按钮后未正常切入全屏: ` +
            (enterGeo?.open
              ? `rect=${enterGeo.rect.width}x${enterGeo.rect.height} (left=${enterGeo.rect.left}, top=${enterGeo.rect.top}, right=${enterGeo.rect.right}, bottom=${enterGeo.rect.bottom}, vw=${enterGeo.vw}, vh=${enterGeo.vh}, hasFsClass=${enterGeo.hasFsClass})`
              : '弹窗已关闭'),
          detail: { beforeGeo, enterGeo },
        });
      }

      if (captureFullscreen && enterGeo?.open) {
        fsRes = await auditTarget(page, opts, vp, {
          id: `${id}-fullscreen`,
          route: `${route}[fullscreen]`,
          scopeSelector: '__ACTIVE_MODAL__',
          auditOptions: {
            forbidDrawer: true,
            requireCenteredModal: false,
            targetId: `${id}-fullscreen`,
          },
          keyPage: true,
        });
        for (const v of fsEnterViolations) {
          fsRes.violations.push(v);
        }
        fsRes.violationCount = fsRes.violations.length;
        fsRes.passed = fsRes.violationCount === 0;
      } else {
        for (const v of fsEnterViolations) {
          normalRes.violations.push(v);
        }
      }

      // 点击退出全屏并校验尺寸恢复
      if (enterGeo?.open) {
        const exitClick = await clickActiveModalFullscreenBtn(page);
        const exitGeo = await readActiveModalGeometry(page);
        const restoredSize = Boolean(
          exitGeo?.open &&
            (exitGeo.rect.width < exitGeo.vw - 12 ||
              exitGeo.rect.height < exitGeo.vh - 12 ||
              (Math.abs(exitGeo.rect.width - beforeGeo.rect.width) <= 24 &&
                Math.abs(exitGeo.rect.height - beforeGeo.rect.height) <= 24)),
        );
        const exitInBounds = Boolean(
          exitGeo?.open &&
            exitGeo.rect.left >= -2 &&
            exitGeo.rect.right <= exitGeo.vw + 2 &&
            exitGeo.rect.top >= -2 &&
            exitGeo.rect.bottom <= exitGeo.vh + 2,
        );
        if (!exitClick?.ok || !exitGeo?.open || exitGeo.hasFsClass || !restoredSize || !exitInBounds) {
          normalRes.violations.push({
            rule: 'workspace-modal-fullscreen-exit-failed',
            severity: 'error',
            message:
              `「${displayName}」再次点击全屏按钮后未正常退出全屏: ` +
              (exitGeo?.open
                ? `rect=${exitGeo.rect.width}x${exitGeo.rect.height}, hasFsClass=${exitGeo.hasFsClass}, before=${beforeGeo.rect.width}x${beforeGeo.rect.height}`
                : '弹窗意外关闭'),
            detail: { beforeGeo, enterGeo, exitGeo },
          });
        }
      }
    }

    // 收集切换全屏过程中可能产生的 JS 异常
    const fsJsErrors = await page.collectJsErrors();
    for (const err of fsJsErrors) {
      normalRes.violations.push({
        rule: 'uncaught-js-error',
        severity: 'error',
        message: `「${displayName}」全屏切换产生 JS 异常 (${err.source}): ${err.message}`,
        detail: err,
      });
    }
  }

  normalRes.violationCount = normalRes.violations.length;
  normalRes.passed = normalRes.violationCount === 0;
  results.push(normalRes);
  console.log(
    `  [${normalRes.passed ? 'PASS' : 'FAIL'}] ${vp.name} ${displayName} (violations=${normalRes.violationCount})`,
  );

  if (fsRes) {
    results.push(fsRes);
    console.log(
      `  [${fsRes.passed ? 'PASS' : 'FAIL'}] ${vp.name} ${displayName}[全屏] (violations=${fsRes.violationCount})`,
    );
  }

  await closeActiveModalOrDrawer(page);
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

            // OTA 版本中心 Tab 交互弹窗巡检（零抽屉 + 居中弹窗 + 全屏切换 + 截图）
            if (routeCfg.id === 'ota-releases' && tabCfg.key === 'releases') {
              await auditWorkspaceModalInteraction(page, opts, vp, results, {
                id: 'ota-storage-modal',
                displayName: 'OtaStorageConfigModal(云存储配置)',
                route: '/ota/releases#OtaStorageConfigModal',
                clickOpts: {
                  keywords: ['配置云存储', '云存储配置', '对象存储配置'],
                  cardTitleHints: ['云存储', 'R2', 'OSS'],
                },
                testFullscreen: true,
                captureFullscreen: false,
                keyPage: true,
              });

              await auditWorkspaceModalInteraction(page, opts, vp, results, {
                id: 'ota-auto-sync-modal',
                displayName: 'OtaAutoSyncPolicyModal(自动同步与升级策略)',
                route: '/ota/releases#OtaAutoSyncPolicyModal',
                clickOpts: {
                  keywords: [
                    '配置自动同步与升级策略',
                    '自动同步与升级策略',
                    '同步与升级策略',
                    '升级策略配置',
                    '策略配置',
                  ],
                  cardTitleHints: ['GitHub自动同步', '自动同步', '升级策略'],
                },
                testFullscreen: true,
                captureFullscreen: false,
                keyPage: true,
              });
            }

            if (routeCfg.id === 'ota-releases' && tabCfg.key === 'source-build') {
              await auditWorkspaceModalInteraction(page, opts, vp, results, {
                id: 'ota-source-build-config-modal',
                displayName: 'OtaSourceBuildConfigModal(源码自动构建配置)',
                route: '/ota/releases#OtaSourceBuildConfigModal',
                clickOpts: {
                  keywords: [
                    '配置自动构建策略',
                    '源码自动构建配置',
                    '自动构建配置',
                    '配置自动构建',
                    '自动构建策略',
                    '构建策略',
                  ],
                  cardTitleHints: ['源码自动同步与编译策略', '源码自动构建', '自动构建策略'],
                  scopeSelector: '.ant-tabs-tabpane-active',
                },
                testFullscreen: true,
                captureFullscreen: false,
                keyPage: true,
              });
            }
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

          // 1. 代理中转页：巡检改造后的「代理请求日志弹窗（常规 + 全屏）」
          if (routeCfg.id === 'proxy-endpoints') {
            await auditWorkspaceModalInteraction(page, opts, vp, results, {
              id: 'proxy-logs-modal',
              displayName: 'ProxyLogsModal(代理请求日志)',
              route: '/proxy/endpoints#ProxyLogsModal',
              clickOpts: {
                keywords: ['代理请求日志', '请求日志'],
              },
              testFullscreen: true,
              captureFullscreen: true,
              keyPage: true,
            });
          }

          // 2. 角色权限页：巡检改造后的「角色权限配置弹窗」
          if (routeCfg.id === 'system-roles') {
            await auditWorkspaceModalInteraction(page, opts, vp, results, {
              id: 'system-role-perm-modal',
              displayName: 'RolePermissionsModal(角色权限配置)',
              route: '/system/roles#RolePermissionsModal',
              clickOpts: {
                keywords: ['配置权限'],
                firstRow: true,
              },
              testFullscreen: true,
              captureFullscreen: false,
              keyPage: true,
            });
          }

          // 3. 若当前为 /devices/list 且存在样本设备，巡检「详情」与「远控」弹窗
          if (routeCfg.id === 'devices-list' && sampleDevice) {
            await auditWorkspaceModalInteraction(page, opts, vp, results, {
              id: 'devices-detail-modal',
              displayName: 'DeviceDetailModal(设备详情)',
              route: '/devices/list#DeviceDetailModal',
              clickOpts: {
                keywords: ['详情'],
                firstRow: true,
              },
              expectSelector: '.ant-descriptions',
              testFullscreen: true,
              captureFullscreen: false,
              keyPage: true,
            });

            await auditWorkspaceModalInteraction(page, opts, vp, results, {
              id: 'devices-remote-modal',
              displayName: 'RemoteConsoleModal(远程控制台)',
              route: '/devices/list#RemoteConsoleModal',
              clickOpts: {
                keywords: ['远控'],
                firstRow: true,
              },
              testFullscreen: true,
              captureFullscreen: false,
              keyPage: true,
            });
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
