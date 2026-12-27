package netdiag

// RenderPhoneCheckHTML returns a standalone mobile-friendly (~6KB, zero external dependency)
// HTML page that automatically probes /api/v1/system/ping and /api/v1/system/ws-probe and
// reports results back to the server's active PhoneProbeSession when ?probe=<id> is present.
func RenderPhoneCheckHTML(_ string) string {
	return phoneCheckHTMLTemplate
}

const phoneCheckHTMLTemplate = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width,initial-scale=1,maximum-scale=1,user-scalable=no">
<title>PhoneManager v2 手机连通性快测</title>
<style>
*{box-sizing:border-box;margin:0;padding:0}
body{font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,"PingFang SC","Microsoft YaHei",sans-serif;background:#f3f6fb;color:#1f2937;padding:16px;line-height:1.5}
.wrap{max-width:480px;margin:0 auto}
.card{background:#fff;border-radius:14px;padding:18px;box-shadow:0 4px 16px rgba(15,23,42,.07);margin-bottom:14px}
h1{font-size:18px;font-weight:700;color:#0f172a;margin-bottom:4px}
.sub{font-size:12px;color:#64748b;word-break:break-all}
.banner{margin-top:14px;padding:12px 14px;border-radius:10px;font-size:14px;font-weight:600}
.b-wait{background:#eff6ff;color:#1d4ed8;border:1px solid #bfdbfe}
.b-ok{background:#ecfdf5;color:#047857;border:1px solid #a7f3d0}
.b-warn{background:#fffbeb;color:#b45309;border:1px solid #fde68a}
.b-err{background:#fef2f2;color:#b91c1c;border:1px solid #fecaca}
.row{display:flex;align-items:flex-start;justify-content:space-between;gap:10px;padding:12px 0;border-bottom:1px solid #f1f5f9}
.row:last-child{border-bottom:none;padding-bottom:0}
.k{font-size:14px;font-weight:600;color:#1e293b}
.d{font-size:12px;color:#64748b;margin-top:2px;word-break:break-all}
.tag{flex-shrink:0;font-size:12px;font-weight:600;padding:3px 9px;border-radius:999px}
.t-wait{background:#e2e8f0;color:#475569}
.t-ok{background:#d1fae5;color:#065f46}
.t-err{background:#fee2e2;color:#991b1b}
.meta{font-size:12px;color:#475569;display:grid;grid-template-columns:1fr 1fr;gap:8px;margin-top:8px}
.meta div{background:#f8fafc;padding:8px 10px;border-radius:8px;word-break:break-all}
.meta span{display:block;font-size:11px;color:#94a3b8}
.btn{width:100%;margin-top:12px;border:none;border-radius:10px;padding:12px;background:#1677ff;color:#fff;font-size:15px;font-weight:600;cursor:pointer}
.btn:active{opacity:.85}
.tips{font-size:12px;color:#475569;padding-left:18px;margin-top:8px}
.tips li{margin-bottom:5px}
</style>
</head>
<body>
<div class="wrap">
  <div class="card">
    <h1>PhoneManager v2 网络连通性快测</h1>
    <div class="sub" id="addr">当前访问地址：检测中...</div>
    <div class="banner b-wait" id="overall">正在测试 HTTP 与 WebSocket 隧道连通性...</div>
    <div class="row">
      <div><div class="k">1. HTTP 接口连通性</div><div class="d" id="httpDetail">等待请求 /api/v1/system/ping ...</div></div>
      <span class="tag t-wait" id="httpTag">检测中</span>
    </div>
    <div class="row">
      <div><div class="k">2. WebSocket 隧道握手</div><div class="d" id="wsDetail">等待连接 /api/v1/system/ws-probe ...</div></div>
      <span class="tag t-wait" id="wsTag">等待</span>
    </div>
    <div class="meta">
      <div><span>服务端识别的手机 IP</span><b id="clientIp">-</b></div>
      <div><span>服务端版本 / 反代</span><b id="srvInfo">-</b></div>
    </div>
    <button class="btn" id="retryBtn" type="button">重新检测</button>
  </div>
  <div class="card">
    <div class="k">异常排障参考</div>
    <ul class="tips">
      <li><b>页面完全打不开 / 超时</b>：检查电脑防火墙是否放行端口、手机与电脑是否在同一 Wi-Fi 网段、路由器是否开启「AP 隔离」。</li>
      <li><b>HTTP 正常但 WebSocket 失败</b>：若通过 Nginx/反代或 CDN 接入，请确认已配置 <code>Upgrade</code> 与 <code>Connection "upgrade"</code> 头。</li>
      <li><b>手机开启了 VPN / 代理</b>：请暂时关闭手机 VPN 或将局域网 IP 加入直连分流后重试。</li>
    </ul>
  </div>
</div>
<script>
(function(){
  var params = new URLSearchParams(location.search || '');
  var probeId = (params.get('probe') || '').replace(/[^a-zA-Z0-9_-]/g, '').slice(0, 64);
  var $ = function(id){ return document.getElementById(id); };
  $('addr').textContent = '当前访问地址：' + location.origin + (probeId ? '（已关联电脑快测 #' + probeId.slice(0, 8) + '）' : '');

  function setTag(id, cls, txt){ var el = $(id); el.className = 'tag ' + cls; el.textContent = txt; }
  function setOverall(cls, txt){ var el = $('overall'); el.className = 'banner ' + cls; el.textContent = txt; }

  async function runCheck(){
    setOverall('b-wait', '正在检测 HTTP 与 WebSocket 连通性...');
    setTag('httpTag', 't-wait', '检测中');
    setTag('wsTag', 't-wait', '等待');
    $('httpDetail').textContent = '请求 /api/v1/system/ping ...';
    $('wsDetail').textContent = '等待 HTTP 完成...';

    var httpOk = false, httpMs = 0;
    try {
      var t0 = performance.now();
      var q = probeId ? ('?probe=' + encodeURIComponent(probeId)) : '';
      var resp = await fetch('/api/v1/system/ping' + q, { cache: 'no-store' });
      httpMs = Math.max(1, Math.round(performance.now() - t0));
      var json = await resp.json();
      if (resp.ok && json && json.code === 0 && json.data && json.data.pong) {
        httpOk = true;
        setTag('httpTag', 't-ok', '通过 ' + httpMs + 'ms');
        $('httpDetail').textContent = 'HTTP 200 正常到达 PhoneManager v2 服务端';
        $('clientIp').textContent = json.data.clientIp || '-';
        $('srvInfo').textContent = (json.data.version || '-') + (json.data.viaReverseProxy ? ' (经反代)' : ' (直连)');
      } else {
        setTag('httpTag', 't-err', '异常');
        $('httpDetail').textContent = '响应异常 (HTTP ' + resp.status + ')，可能被网关或认证页劫持';
      }
    } catch (e) {
      setTag('httpTag', 't-err', '失败');
      $('httpDetail').textContent = '请求失败：' + (e && e.message ? e.message : String(e));
    }

    var wsOk = false;
    $('wsDetail').textContent = '连接 /api/v1/system/ws-probe ...';
    setTag('wsTag', 't-wait', '握手中');
    await new Promise(function(resolve){
      var done = false;
      var wsProto = location.protocol === 'https:' ? 'wss:' : 'ws:';
      var wsUrl = wsProto + '//' + location.host + '/api/v1/system/ws-probe';
      var qs = [];
      if (probeId) qs.push('probe=' + encodeURIComponent(probeId));
      if (httpMs > 0) qs.push('httpMs=' + encodeURIComponent(String(httpMs)));
      if (qs.length) wsUrl += '?' + qs.join('&');
      var t1 = performance.now();
      var ws;
      var timer = setTimeout(function(){
        if (done) return;
        done = true;
        try { if (ws) ws.close(); } catch(_){}
        setTag('wsTag', 't-err', '超时');
        $('wsDetail').textContent = 'WebSocket 握手超时（5s），请检查反代 Upgrade 头或防火墙';
        resolve();
      }, 5000);
      try {
        ws = new WebSocket(wsUrl);
      } catch (e) {
        clearTimeout(timer);
        done = true;
        setTag('wsTag', 't-err', '失败');
        $('wsDetail').textContent = '无法创建 WebSocket：' + String(e);
        resolve();
        return;
      }
      ws.onmessage = function(ev){
        if (done) return;
        var wsMs = Math.max(1, Math.round(performance.now() - t1));
        try {
          var msg = JSON.parse(ev.data || '{}');
          if (msg.ok) {
            wsOk = true;
            setTag('wsTag', 't-ok', '通过 ' + wsMs + 'ms');
            $('wsDetail').textContent = 'WebSocket 双向长连接握手成功，可正常承载 Agent 隧道';
            if (msg.clientIp && $('clientIp').textContent === '-') $('clientIp').textContent = msg.clientIp;
            try { ws.send(JSON.stringify({ type: 'metrics', httpMs: httpMs, wsMs: wsMs })); } catch(_){}
            done = true;
            clearTimeout(timer);
            setTimeout(function(){ try { ws.close(); } catch(_){} resolve(); }, 120);
          }
        } catch(_){}
      };
      ws.onerror = function(){
        if (done) return;
        done = true;
        clearTimeout(timer);
        setTag('wsTag', 't-err', '失败');
        $('wsDetail').textContent = 'WebSocket 握手被拒绝或断开，若使用 Nginx/CDN 请开启 WebSocket 支持';
        resolve();
      };
      ws.onclose = function(ev){
        if (done) return;
        done = true;
        clearTimeout(timer);
        setTag('wsTag', 't-err', '断开');
        $('wsDetail').textContent = '连接被提前关闭 (code=' + ev.code + ')';
        resolve();
      };
    });

    if (httpOk && wsOk) {
      setOverall('b-ok', '✅ 连通性全部通过！手机可正常接入此服务端' + (probeId ? '（结果已实时同步到电脑后台）' : ''));
    } else if (httpOk && !wsOk) {
      setOverall('b-warn', '⚠️ HTTP 可达但 WebSocket 握手失败，手机隧道将无法上线，请检查反代配置');
    } else {
      setOverall('b-err', '❌ 无法连通服务端，请参考下方排障指引检查防火墙与网络');
    }
  }

  $('retryBtn').addEventListener('click', runCheck);
  runCheck();
})();
</script>
</body>
</html>`
