import {
  CheckCircleOutlined,
  CloseCircleOutlined,
  CopyOutlined,
  ExclamationCircleOutlined,
  MobileOutlined,
  QrcodeOutlined,
  ReloadOutlined,
  WifiOutlined,
} from '@ant-design/icons';
import {
  Alert,
  Button,
  Col,
  Divider,
  Row,
  Select,
  Space,
  Spin,
  Tag,
  Tooltip,
  Typography,
} from 'antd';
import { QRCodeSVG } from 'qrcode.react';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import WorkspaceModal from '@/components/Layout/WorkspaceModal';
import { createPhoneProbe, getPhoneProbeStatus } from '@/services/system';
import { copyText, formatTime } from '@/utils/format';

export function isLoopbackHostname(hostname?: string | null): boolean {
  if (!hostname) return false;
  const h = hostname.trim().toLowerCase().replace(/^\[|\]$/g, '');
  if (!h) return false;
  if (h === 'localhost' || h.endsWith('.localhost')) return true;
  if (h === '::1' || h === '0:0:0:0:0:0:0:1') return true;
  if (/^127(?:\.\d{1,3}){3}$/.test(h)) return true;
  return false;
}

export function isLoopbackUrl(rawUrl?: string | null): boolean {
  if (!rawUrl || !rawUrl.trim()) return false;
  const trimmed = rawUrl.trim();
  try {
    const withScheme = /^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(trimmed)
      ? trimmed
      : `http://${trimmed}`;
    const u = new URL(withScheme);
    return isLoopbackHostname(u.hostname);
  } catch {
    return /(^|\/\/|\s)(localhost|127\.\d{1,3}\.\d{1,3}\.\d{1,3}|\[::1\]|::1)(:|\/|$)/i.test(
      trimmed,
    );
  }
}

function summarizeUserAgent(ua?: string): string {
  if (!ua) return '未知设备';
  const parts: string[] = [];
  const androidMatch = ua.match(/Android\s+([0-9.]+)/i);
  const iosMatch = ua.match(/(?:iPhone|iPad).*?OS\s+([0-9_]+)/i);
  if (androidMatch) {
    parts.push(`Android ${androidMatch[1]}`);
  } else if (iosMatch) {
    parts.push(`iOS ${iosMatch[1].replace(/_/g, '.')}`);
  } else if (/Windows/i.test(ua)) {
    parts.push('Windows');
  } else if (/Macintosh/i.test(ua)) {
    parts.push('macOS');
  } else if (/Linux/i.test(ua)) {
    parts.push('Linux');
  }

  if (/MicroMessenger/i.test(ua)) {
    parts.push('微信内置浏览器');
  } else if (/EdgA?|Edge/i.test(ua)) {
    parts.push('Edge');
  } else if (/Chrome|CriOS/i.test(ua)) {
    parts.push('Chrome');
  } else if (/Firefox|FxiOS/i.test(ua)) {
    parts.push('Firefox');
  } else if (/Safari/i.test(ua)) {
    parts.push('Safari');
  }

  if (parts.length === 0) {
    return ua.length > 48 ? `${ua.slice(0, 48)}...` : ua;
  }
  return parts.join(' · ');
}

export interface PhoneProbeModalProps {
  open: boolean;
  onClose: () => void;
  accessibleUrls: string[];
  defaultUrl?: string;
  firewallStatus?: API.FirewallReport['overallStatus'];
}

const TROUBLESHOOT_ITEMS = [
  {
    title: '1. 电脑防火墙拦截',
    desc: 'Windows Defender 若存在隐藏阻止规则或当前处于「公用网络」，或 Linux ufw/firewalld 未放行对应端口，手机请求会被静默丢弃导致超时。',
  },
  {
    title: '2. 路由器开启了 AP 隔离 / VLAN 隔离',
    desc: '部分办公或访客 Wi-Fi 开启了客户端隔离（AP Isolation），禁止无线终端互访或访问内网主机，请改连业务内网 Wi-Fi。',
  },
  {
    title: '3. 手机在 4G/5G 或不同 Wi-Fi 网段',
    desc: '测试局域网私网 IP（如 192.168.x.x / 10.x.x.x）时，手机必须连入与电脑相同的局域网 Wi-Fi，切勿仅使用蜂窝移动流量。',
  },
  {
    title: '4. 手机开启了 VPN / 代理软件',
    desc: '手机上的全局 VPN 或 Clash 等代理应用可能劫持局域网流量，请暂时关闭 VPN 或将局域网网段加入直连白名单后重试。',
  },
];

const PhoneProbeModal: React.FC<PhoneProbeModalProps> = ({
  open,
  onClose,
  accessibleUrls,
  defaultUrl,
  firewallStatus,
}) => {
  const urlOptions = useMemo(() => {
    const seen = new Set<string>();
    const list: string[] = [];
    const pushIfValid = (u?: string) => {
      const trimmed = (u || '').trim().replace(/\/+$/, '');
      if (!trimmed || isLoopbackUrl(trimmed) || seen.has(trimmed)) return;
      seen.add(trimmed);
      list.push(trimmed);
    };
    pushIfValid(defaultUrl);
    (accessibleUrls || []).forEach(pushIfValid);
    return list;
  }, [accessibleUrls, defaultUrl]);

  const [selectedUrl, setSelectedUrl] = useState<string>('');
  const [creating, setCreating] = useState(false);
  const [createError, setCreateError] = useState<string>('');
  const [session, setSession] = useState<API.PhoneProbeSession | null>(null);
  const [sessionExpired, setSessionExpired] = useState(false);

  const reqSeqRef = useRef(0);
  const pollInFlightRef = useRef(false);
  const wasOpenRef = useRef(false);

  useEffect(() => {
    return () => {
      reqSeqRef.current += 1;
      pollInFlightRef.current = false;
    };
  }, []);

  const startSession = useCallback(async (target?: string) => {
    const reqId = ++reqSeqRef.current;
    setCreating(true);
    setCreateError('');
    setSessionExpired(false);
    try {
      const res = await createPhoneProbe(target);
      if (reqId !== reqSeqRef.current) return;
      setSession(res);
    } catch (e: any) {
      if (reqId !== reqSeqRef.current) return;
      setSession(null);
      setCreateError(e?.message || '创建扫码快测会话失败');
    } finally {
      if (reqId === reqSeqRef.current) {
        setCreating(false);
      }
    }
  }, []);

  // 弹窗从关闭变为打开时初始化选中地址并创建会话；关闭时清理状态（避免父组件重渲染导致二维码意外刷新）
  useEffect(() => {
    if (!open) {
      wasOpenRef.current = false;
      reqSeqRef.current += 1;
      pollInFlightRef.current = false;
      setSession(null);
      setCreateError('');
      setSessionExpired(false);
      return;
    }

    if (wasOpenRef.current) {
      return;
    }
    wasOpenRef.current = true;

    const initial =
      (defaultUrl && !isLoopbackUrl(defaultUrl)
        ? defaultUrl.trim().replace(/\/+$/, '')
        : '') ||
      urlOptions[0] ||
      '';
    setSelectedUrl(initial);
    startSession(initial || undefined);
  }, [open, defaultUrl, urlOptions, startSession]);

  // 打开且会话有效时每 1500ms 轮询命中结果，关闭或卸载时严格清理定时器
  useEffect(() => {
    if (!open || !session?.probeId || sessionExpired) {
      return undefined;
    }

    let cancelled = false;
    const probeId = session.probeId;
    const expiresAtMs = session.expiresAt ? new Date(session.expiresAt).getTime() : 0;

    const timer = window.setInterval(async () => {
      if (cancelled || pollInFlightRef.current) return;
      if (expiresAtMs > 0 && Date.now() > expiresAtMs) {
        setSessionExpired(true);
        return;
      }
      pollInFlightRef.current = true;
      try {
        const latest = await getPhoneProbeStatus(probeId, true);
        if (!cancelled && latest) {
          setSession(latest);
        }
      } catch {
        if (!cancelled && expiresAtMs > 0 && Date.now() > expiresAtMs) {
          setSessionExpired(true);
        }
      } finally {
        pollInFlightRef.current = false;
      }
    }, 1500);

    return () => {
      cancelled = true;
      pollInFlightRef.current = false;
      window.clearInterval(timer);
    };
  }, [open, session?.probeId, session?.expiresAt, sessionExpired]);

  const handleSelectUrl = (nextUrl: string) => {
    setSelectedUrl(nextUrl);
    startSession(nextUrl);
  };

  const hits = session?.hits || [];
  const hasFullPass = hits.some((h) => h.httpOk && h.wsOk);

  return (
    <WorkspaceModal
      open={open}
      onCancel={onClose}
      defaultWidth="min(820px, 94vw)"
      allowFullscreen
      title={
        <Space size={8}>
          <QrcodeOutlined style={{ color: '#1677ff' }} />
          <span>手机免装 App 扫码连通快测</span>
        </Space>
      }
      footer={[
        <Button
          key="regenerate"
          icon={<ReloadOutlined />}
          loading={creating}
          onClick={() => startSession(selectedUrl || undefined)}
        >
          刷新快测二维码
        </Button>,
        <Button key="close" type="primary" onClick={onClose}>
          关闭
        </Button>,
      ]}
    >
      {firewallStatus === 'blocked' && (
        <Alert
          type="error"
          showIcon
          style={{ marginBottom: 14 }}
          message="当前检测到系统防火墙正在拦截服务端入站流量"
          description="如果手机扫码后页面一直转圈打不开，请先在「服务端运行态 → 防火墙状态与放行指引」完成端口放行。"
        />
      )}
      {firewallStatus === 'warning' && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 14 }}
          message="当前防火墙配置存在风险（如公用网络或容器宿主机映射未确认）"
          description="若手机扫码无法打开测试页，请优先核查防火墙入站规则与端口映射。"
        />
      )}

      <div style={{ marginBottom: 16 }}>
        <Space wrap style={{ width: '100%', justifyContent: 'space-between' }}>
          <Typography.Text strong>选择手机要测试访问的服务端地址（已自动过滤 localhost）：</Typography.Text>
          {session?.expiresAt && (
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              本次会话有效期至 {formatTime(session.expiresAt, 'HH:mm:ss')}
            </Typography.Text>
          )}
        </Space>
        <div style={{ marginTop: 8 }}>
          {urlOptions.length > 0 ? (
            <Select
              style={{ width: '100%' }}
              value={selectedUrl || urlOptions[0]}
              onChange={handleSelectUrl}
              options={urlOptions.map((u, idx) => ({
                value: u,
                label: (
                  <Space size={8}>
                    <span className="pm-mono">{u}</span>
                    {idx === 0 && <Tag color="gold">推荐</Tag>}
                  </Space>
                ),
              }))}
            />
          ) : (
            <Alert
              type="warning"
              showIcon
              message="未检测到非回环的可访问地址"
              description="请确认服务端已监听全部网卡（如 :5000）且主机已连接局域网，或已配置有效的外部访问地址。"
            />
          )}
        </div>
      </div>

      <Row gutter={[20, 16]}>
        {/* 左侧：二维码与可复制链接 */}
        <Col xs={24} md={10}>
          <div
            style={{
              border: '1px solid #e2e8f0',
              borderRadius: 12,
              padding: 16,
              background: '#f8fafc',
              textAlign: 'center',
              height: '100%',
              display: 'flex',
              flexDirection: 'column',
              justifyContent: 'space-between',
            }}
          >
            <div>
              <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginBottom: 10 }}>
                使用手机系统相机 / 浏览器扫码
              </Typography.Text>
              <div
                style={{
                  display: 'inline-flex',
                  alignItems: 'center',
                  justifyContent: 'center',
                  padding: 12,
                  background: '#fff',
                  borderRadius: 12,
                  border: '1px solid #e2e8f0',
                  minWidth: 200,
                  maxWidth: '100%',
                  minHeight: 200,
                  boxSizing: 'border-box',
                }}
              >
                {creating ? (
                  <Spin tip="生成中..." />
                ) : createError ? (
                  <div style={{ color: '#dc2626', fontSize: 12, maxWidth: 190 }}>{createError}</div>
                ) : session?.checkPageUrl ? (
                  <QRCodeSVG
                    value={session.checkPageUrl}
                    size={192}
                    level="M"
                    style={{ maxWidth: '100%', height: 'auto', display: 'block' }}
                  />
                ) : (
                  <Typography.Text type="secondary">暂无可用快测地址</Typography.Text>
                )}
              </div>
            </div>

            {session?.checkPageUrl && (
              <div style={{ marginTop: 12, textAlign: 'left' }}>
                <div
                  className="pm-mono"
                  style={{
                    fontSize: 11,
                    color: '#334155',
                    background: '#fff',
                    border: '1px solid #e2e8f0',
                    borderRadius: 6,
                    padding: '6px 8px',
                    wordBreak: 'break-all',
                  }}
                >
                  {session.checkPageUrl}
                </div>
                <Button
                  size="small"
                  block
                  icon={<CopyOutlined />}
                  style={{ marginTop: 8 }}
                  onClick={() => copyText(session.checkPageUrl, '已复制手机快测链接')}
                >
                  复制快测链接
                </Button>
              </div>
            )}
          </div>
        </Col>

        {/* 右侧：实时连通结果或 4 步排障清单 */}
        <Col xs={24} md={14}>
          {sessionExpired && (
            <Alert
              type="warning"
              showIcon
              style={{ marginBottom: 12 }}
              message="当前快测会话已过期"
              action={
                <Button size="small" type="primary" onClick={() => startSession(selectedUrl || undefined)}>
                  重新生成
                </Button>
              }
            />
          )}

          {hits.length > 0 ? (
            <div>
              <Alert
                type={hasFullPass ? 'success' : 'warning'}
                showIcon
                style={{ marginBottom: 12 }}
                message={
                  hasFullPass
                    ? `手机连通实测成功！（已收到 ${hits.length} 台设备回传）`
                    : `已收到 ${hits.length} 台设备访问，但 WebSocket 探测尚未通过`
                }
                description={
                  hasFullPass
                    ? '手机到服务端的 HTTP 与 WebSocket 隧道通道均已验证畅通，可直接开始配机或扫码入库。'
                    : 'HTTP 页面已打开但 WebSocket 未连通，若使用了 Nginx / CDN 反向代理，请核查是否放行了 Upgrade 与 Connection 请求头。'
                }
              />

              <div style={{ maxHeight: 290, overflowY: 'auto', paddingRight: 2 }}>
                <Space direction="vertical" size={10} style={{ width: '100%' }}>
                  {hits.map((hit, index) => (
                    <div
                      key={`${hit.clientIp}-${index}`}
                      style={{
                        border: `1px solid ${hit.httpOk && hit.wsOk ? '#bbf7d0' : '#fde68a'}`,
                        background: hit.httpOk && hit.wsOk ? '#f0fdf4' : '#fffbeb',
                        borderRadius: 10,
                        padding: '10px 12px',
                      }}
                    >
                      <div
                        style={{
                          display: 'flex',
                          justifyContent: 'space-between',
                          alignItems: 'center',
                          flexWrap: 'wrap',
                          gap: 6,
                        }}
                      >
                        <Space size={6}>
                          <MobileOutlined style={{ color: '#16a34a' }} />
                          <Typography.Text strong className="pm-mono">
                            {hit.clientIp}
                          </Typography.Text>
                        </Space>
                        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                          {formatTime(hit.lastSeenAt, 'HH:mm:ss')}
                        </Typography.Text>
                      </div>

                      <Space wrap size={6} style={{ marginTop: 8 }}>
                        <Tag
                          color={hit.httpOk ? 'success' : 'error'}
                          icon={hit.httpOk ? <CheckCircleOutlined /> : <CloseCircleOutlined />}
                        >
                          HTTP {hit.httpOk ? '正常' : '失败'}
                          {hit.httpLatencyMs != null ? ` (${hit.httpLatencyMs} ms)` : ''}
                        </Tag>
                        <Tag
                          color={hit.wsOk ? 'success' : 'warning'}
                          icon={hit.wsOk ? <CheckCircleOutlined /> : <ExclamationCircleOutlined />}
                        >
                          WebSocket {hit.wsOk ? '正常' : '未通过'}
                          {hit.wsLatencyMs != null ? ` (${hit.wsLatencyMs} ms)` : ''}
                        </Tag>
                      </Space>

                      {hit.userAgent && (
                        <Tooltip title={hit.userAgent}>
                          <div
                            style={{
                              fontSize: 12,
                              color: '#475569',
                              marginTop: 6,
                              overflow: 'hidden',
                              textOverflow: 'ellipsis',
                              whiteSpace: 'nowrap',
                            }}
                          >
                            设备摘要：{summarizeUserAgent(hit.userAgent)}
                          </div>
                        </Tooltip>
                      )}
                    </div>
                  ))}
                </Space>
              </div>
            </div>
          ) : (
            <div
              style={{
                border: '1px solid #e2e8f0',
                borderRadius: 12,
                padding: '14px 16px',
                background: '#ffffff',
                height: '100%',
              }}
            >
              <Space align="center" style={{ marginBottom: 10 }}>
                <Spin size="small" />
                <Typography.Text strong>
                  正在等待手机扫码访问（每 1.5 秒自动检测回传）...
                </Typography.Text>
              </Space>
              <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginBottom: 10 }}>
                手机扫码打开页面后，会自动执行 HTTP + WebSocket 双向探测，结果将实时回显到此处。
              </Typography.Paragraph>

              <Divider style={{ margin: '10px 0' }} />

              <div style={{ fontSize: 13, fontWeight: 600, color: '#334155', marginBottom: 8 }}>
                <WifiOutlined style={{ color: '#f59e0b', marginRight: 6 }} />
                若手机扫码后打不开页面，请按以下 4 项排查：
              </div>
              <Space direction="vertical" size={8} style={{ width: '100%' }}>
                {TROUBLESHOOT_ITEMS.map((item) => (
                  <div
                    key={item.title}
                    style={{
                      background: '#f8fafc',
                      border: '1px solid #eef2f6',
                      borderRadius: 8,
                      padding: '8px 10px',
                    }}
                  >
                    <div style={{ fontSize: 12, fontWeight: 600, color: '#1e293b' }}>
                      {item.title}
                    </div>
                    <div style={{ fontSize: 12, color: '#64748b', marginTop: 2 }}>{item.desc}</div>
                  </div>
                ))}
              </Space>
            </div>
          )}
        </Col>
      </Row>
    </WorkspaceModal>
  );
};

export default PhoneProbeModal;
