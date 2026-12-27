import {
  ApiOutlined,
  CheckCircleFilled,
  CheckCircleOutlined,
  CloseCircleFilled,
  CloseCircleOutlined,
  CopyOutlined,
  ExclamationCircleFilled,
  ExportOutlined,
  GlobalOutlined,
  LaptopOutlined,
  MinusCircleOutlined,
  QrcodeOutlined,
  ReloadOutlined,
  SafetyOutlined,
  ThunderboltOutlined,
  UsbOutlined,
  WarningOutlined,
} from '@ant-design/icons';
import { ProCard } from '@ant-design/pro-components';
import { useAccess } from '@umijs/max';
import {
  Alert,
  Button,
  Collapse,
  Input,
  Popconfirm,
  Space,
  Table,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  applyFirewallAllow,
  getNetworkSummary,
  runNetworkDiagnostics,
} from '@/services/system';
import { copyText, formatTime } from '@/utils/format';
import PhoneProbeModal, { isLoopbackHostname, isLoopbackUrl } from './PhoneProbeModal';

export interface NetworkDiagnosticsPanelProps {
  refreshKey?: number;
}

const FIREWALL_OVERALL_META: Record<
  API.FirewallReport['overallStatus'],
  { text: string; color: string }
> = {
  ok: { text: '放行正常', color: 'success' },
  warning: { text: '存在风险 / 待确认', color: 'warning' },
  blocked: { text: '入站被拦截', color: 'error' },
  unknown: { text: '状态未知', color: 'default' },
};

const PORT_STATUS_META: Record<
  API.FirewallPortStatus['status'],
  { text: string; color: string }
> = {
  allowed: { text: '已放行', color: 'success' },
  blocked: { text: '被阻止', color: 'error' },
  not_allowed: { text: '未放行', color: 'warning' },
  disabled: { text: '未启用', color: 'default' },
  container_host: { text: '需宿主机放行', color: 'purple' },
  unknown: { text: '未知', color: 'default' },
};

const CATEGORY_META: Record<string, { label: string; color: string; order: number }> = {
  listen: { label: '监听绑定', color: 'blue', order: 1 },
  network: { label: '网卡与地址', color: 'cyan', order: 2 },
  firewall: { label: '系统防火墙', color: 'volcano', order: 3 },
  interference: { label: '代理 / VPN 干扰', color: 'orange', order: 4 },
  self_probe: { label: '本机 LAN 自测', color: 'geekblue', order: 5 },
  external: { label: '外部地址 / 反代', color: 'purple', order: 6 },
  outbound: { label: '外网与依赖', color: 'green', order: 7 },
};

const CHECK_STATUS_META: Record<
  API.DiagnosticCheckItem['status'],
  { text: string; color: string; icon: React.ReactNode; bg: string; border: string }
> = {
  pass: {
    text: '通过',
    color: 'success',
    icon: <CheckCircleFilled style={{ color: '#16a34a', fontSize: 16 }} />,
    bg: '#f8fafc',
    border: '#e2e8f0',
  },
  warn: {
    text: '警告',
    color: 'warning',
    icon: <ExclamationCircleFilled style={{ color: '#d97706', fontSize: 16 }} />,
    bg: '#fffbeb',
    border: '#fde68a',
  },
  fail: {
    text: '失败',
    color: 'error',
    icon: <CloseCircleFilled style={{ color: '#dc2626', fontSize: 16 }} />,
    bg: '#fef2f2',
    border: '#fecaca',
  },
  skip: {
    text: '跳过',
    color: 'default',
    icon: <MinusCircleOutlined style={{ color: '#94a3b8', fontSize: 16 }} />,
    bg: '#f8fafc',
    border: '#e2e8f0',
  },
};

function getCategoryMeta(cat: string) {
  return CATEGORY_META[cat] || { label: cat || '其他', color: 'default', order: 99 };
}

const NetworkDiagnosticsPanel: React.FC<NetworkDiagnosticsPanelProps> = ({ refreshKey }) => {
  const access = useAccess();
  const [loadingSummary, setLoadingSummary] = useState(false);
  const [summary, setSummary] = useState<API.NetworkSummary | null>(null);

  const [allowingFw, setAllowingFw] = useState(false);

  const [targetUrl, setTargetUrl] = useState('');
  const [diagLoading, setDiagLoading] = useState(false);
  const [diagReport, setDiagReport] = useState<API.FullDiagnosticReport | null>(null);

  const [probeOpen, setProbeOpen] = useState(false);
  const [probeDefaultUrl, setProbeDefaultUrl] = useState<string | undefined>(undefined);

  const loadSummary = useCallback(async () => {
    setLoadingSummary(true);
    try {
      const data = await getNetworkSummary();
      setSummary(data);
    } catch {
      // 错误提示已由 apiRequest 处理
    } finally {
      setLoadingSummary(false);
    }
  }, []);

  useEffect(() => {
    loadSummary();
  }, [loadSummary, refreshKey]);

  const handleOpenProbe = (url?: string) => {
    const candidate = url && !isLoopbackUrl(url) ? url : summary?.recommendedUrl;
    setProbeDefaultUrl(candidate || undefined);
    setProbeOpen(true);
  };

  const handleAllowFirewall = async () => {
    setAllowingFw(true);
    try {
      const res = await applyFirewallAllow();
      if (res?.firewall) {
        setSummary((prev) => (prev ? { ...prev, firewall: res.firewall } : prev));
      }
      if (res?.applied) {
        message.success(res.message || '防火墙入站规则已成功放行');
      } else if (res?.needElevation) {
        message.warning(res.message || '当前服务端无管理员权限，请复制下方命令在管理员终端手动执行');
      } else {
        message.info(res?.message || '防火墙放行操作已返回');
      }
      await loadSummary();
    } finally {
      setAllowingFw(false);
    }
  };

  const handleRunDiagnostics = async () => {
    setDiagLoading(true);
    try {
      const report = await runNetworkDiagnostics(targetUrl);
      setDiagReport(report);
      if (report?.summary) {
        setSummary(report.summary);
      }
      if (report.overallStatus === 'pass') {
        message.success(`全链路网络检测完成：${report.passCount} 项全部通过`);
      } else if (report.overallStatus === 'warn') {
        message.warning(
          `全链路网络检测完成：${report.passCount} 通过，${report.warnCount} 项警告`,
        );
      } else {
        message.error(
          `全链路网络检测发现 ${report.failCount} 项阻断问题，请查看下方排障建议`,
        );
      }
    } finally {
      setDiagLoading(false);
    }
  };

  const browserOnLoopback =
    typeof window !== 'undefined' && isLoopbackHostname(window.location.hostname);

  const localDebugUrl = useMemo(() => {
    if (summary?.localDebugUrl) {
      return summary.localDebugUrl.replace(/\/+$/, '');
    }
    if (
      summary?.listen?.port &&
      (summary.listen.bindsAll || summary.listen.isLoopback)
    ) {
      return `http://localhost:${summary.listen.port}`;
    }
    return '';
  }, [
    summary?.localDebugUrl,
    summary?.listen?.port,
    summary?.listen?.bindsAll,
    summary?.listen?.isLoopback,
  ]);

  const showSwitchToLocalhost =
    typeof window !== 'undefined' &&
    !window.isSecureContext &&
    !browserOnLoopback &&
    window.location.protocol !== 'https:' &&
    Boolean(localDebugUrl);

  const localSwitchUrl = useMemo(() => {
    if (!localDebugUrl || typeof window === 'undefined') {
      return '';
    }
    return `${localDebugUrl}${window.location.pathname}${window.location.search}${window.location.hash}`;
  }, [localDebugUrl]);

  const recommendedSwitchUrl = useMemo(() => {
    if (!browserOnLoopback || !summary?.recommendedUrl || isLoopbackUrl(summary.recommendedUrl)) {
      return '';
    }
    try {
      const base = summary.recommendedUrl.replace(/\/+$/, '');
      return `${base}${window.location.pathname}${window.location.search}${window.location.hash}`;
    } catch {
      return summary.recommendedUrl;
    }
  }, [browserOnLoopback, summary?.recommendedUrl]);

  const { primaryAddresses, secondaryAddresses } = useMemo(() => {
    const all = summary?.addresses || [];
    const primary: API.NetworkInterfaceAddress[] = [];
    const secondary: API.NetworkInterfaceAddress[] = [];
    all.forEach((addr) => {
      if (addr.category === 'physical_lan' || addr.category === 'public') {
        primary.push(addr);
      } else {
        secondary.push(addr);
      }
    });
    return { primaryAddresses: primary, secondaryAddresses: secondary };
  }, [summary?.addresses]);

  const hasValidExternalUrl = Boolean(
    summary?.externalUrl &&
      !summary?.externalUrlIsLoopback &&
      !isLoopbackUrl(summary.externalUrl),
  );

  const sortedChecks = useMemo(() => {
    const items = diagReport?.checks || [];
    return [...items].sort((a, b) => {
      const oa = getCategoryMeta(a.category).order;
      const ob = getCategoryMeta(b.category).order;
      return oa - ob;
    });
  }, [diagReport?.checks]);

  const fw = summary?.firewall;
  const fwMeta = FIREWALL_OVERALL_META[fw?.overallStatus || 'unknown'];
  const canAutoAllowFirewall = Boolean(fw?.canAutoAllow && access.canManageConfig);
  const autoAllowDisabledTip = !access.canManageConfig
    ? '当前账号缺少系统配置管理权限 (config:manage)，请复制下方放行命令由管理员执行'
    : fw?.inContainer
    ? '服务端运行在容器内，无法自动修改宿主机防火墙，请复制下方命令在宿主机管理员终端执行'
    : '当前服务端未以管理员 / root 权限运行，请复制下方放行命令并在管理员终端中执行';

  const portColumns: ColumnsType<API.FirewallPortStatus> = [
    {
      title: '端口 / 协议',
      key: 'port',
      width: 145,
      render: (_, r) => (
        <Space size={6}>
          <Typography.Text strong className="pm-mono pm-nowrap-code">
            {(r.protocol || 'TCP').toUpperCase()} {r.port}
          </Typography.Text>
          {r.required && <Tag color="blue" style={{ marginInlineEnd: 0 }}>必需</Tag>}
        </Space>
      ),
    },
    {
      title: '服务名称',
      dataIndex: 'serviceName',
      width: 140,
      ellipsis: true,
    },
    {
      title: '放行状态',
      dataIndex: 'status',
      width: 115,
      render: (status: API.FirewallPortStatus['status']) => {
        const meta = PORT_STATUS_META[status] || PORT_STATUS_META.unknown;
        return <Tag color={meta.color}>{meta.text}</Tag>;
      },
    },
    {
      title: '诊断说明',
      dataIndex: 'reason',
      width: 220,
      ellipsis: true,
    },
    {
      title: '命中防火墙规则',
      dataIndex: 'matchedRules',
      width: 180,
      render: (rules?: string[]) =>
        rules && rules.length > 0 ? (
          <Space size={[4, 4]} wrap>
            {rules.map((rule, idx) => (
              <Tooltip key={`${rule}-${idx}`} title={rule}>
                <Tag
                  className="pm-mono pm-tag-ellipsis"
                  style={{ marginInlineEnd: 0, maxWidth: 160 }}
                >
                  {rule}
                </Tag>
              </Tooltip>
            ))}
          </Space>
        ) : (
          <Typography.Text type="secondary">-</Typography.Text>
        ),
    },
  ];

  const interference = summary?.proxyInterference;
  const envProxyEntries = Object.entries(interference?.envProxies || {});

  return (
    <div style={{ marginBottom: 16 }}>
      {/* 1. 监听与可访问地址卡片 */}
      <ProCard
        bordered
        loading={loadingSummary && !summary}
        style={{ marginBottom: 16 }}
        headStyle={{ flexWrap: 'wrap', gap: 8 }}
        title={
          <Space wrap>
            <GlobalOutlined style={{ color: '#1677ff' }} />
            <span>网络监听与手机可访问地址</span>
            {summary?.listen &&
              (summary.listen.isLoopback ? (
                <Tag color="error" icon={<CloseCircleOutlined />}>
                  仅回环监听 ({summary.listen.boundAddr})
                </Tag>
              ) : summary.listen.bindsAll ? (
                <Tag color="success" icon={<CheckCircleOutlined />}>
                  全网卡监听 ({summary.listen.boundAddr})
                </Tag>
              ) : (
                <Tag color="blue">指定网卡监听 ({summary.listen.boundAddr})</Tag>
              ))}
            {summary?.listen?.dualStack && <Tag color="geekblue">IPv4/IPv6 双栈</Tag>}
            {summary?.inContainer && <Tag color="purple">容器环境</Tag>}
          </Space>
        }
        extra={
          <Space wrap>
            <Button
              size="small"
              icon={<QrcodeOutlined />}
              type="primary"
              ghost
              onClick={() => handleOpenProbe(summary?.recommendedUrl)}
            >
              手机扫码快测
            </Button>
            <Button
              size="small"
              icon={<ReloadOutlined />}
              loading={loadingSummary}
              onClick={loadSummary}
            >
              刷新
            </Button>
          </Space>
        }
      >
        {browserOnLoopback && (
          <Alert
            type="info"
            showIcon
            style={{ marginBottom: 14 }}
            message={
              <Space wrap>
                <span>
                  当前浏览器正通过 <Typography.Text code>localhost</Typography.Text>{' '}
                  访问（本地测试及未配 HTTPS 时，USB WebADB 配机与 Passkey 必须保留使用{' '}
                  <Typography.Text code>localhost</Typography.Text>
                  ）；给手机配置接入地址或扫码检测时，请使用下方推荐的局域网 / 外部地址。
                </span>
                {recommendedSwitchUrl && (
                  <Button
                    type="link"
                    size="small"
                    icon={<ExportOutlined />}
                    style={{ padding: 0, height: 'auto' }}
                    onClick={() => {
                      window.open(recommendedSwitchUrl, '_blank', 'noopener,noreferrer');
                    }}
                  >
                    在新标签页用局域网地址打开
                  </Button>
                )}
              </Space>
            }
          />
        )}

        {summary?.listen?.isLoopback && (
          <Alert
            type="error"
            showIcon
            style={{ marginBottom: 14 }}
            message={`服务端当前仅绑定在本机回环地址 (${summary.listen.boundAddr})，外部手机无法连接！`}
            description={
              summary.listen.warning ||
              '请将 PM_HTTP_ADDR（或配置文件 server.httpAddr）修改为 ":5000" 或 "0.0.0.0:5000" 后重启服务端以监听全部网卡。'
            }
          />
        )}

        {summary?.externalUrlIsLoopback && (
          <Alert
            type="warning"
            showIcon
            style={{ marginBottom: 14 }}
            message={`配置的 ExternalURL (${summary.externalUrl}) 指向回环地址，已自动降级忽略`}
            description="请修改 PM_EXTERNAL_URL 为真实局域网 IP 或公网域名，以免生成不可用的配机与 OTA 链接。"
          />
        )}

        {/* 推荐手机访问地址列表 */}
        <div style={{ marginBottom: 12 }}>
          <div
            style={{
              fontSize: 13,
              fontWeight: 600,
              color: '#334155',
              marginBottom: 8,
              display: 'flex',
              justifyContent: 'space-between',
              alignItems: 'center',
              flexWrap: 'wrap',
              gap: 8,
            }}
          >
            <span>推荐手机接入地址（物理局域网与外部地址）</span>
            {summary?.checkedAt && (
              <Typography.Text type="secondary" style={{ fontSize: 12, fontWeight: 400 }}>
                检测于 {formatTime(summary.checkedAt, 'HH:mm:ss')} ({summary.durationMs} ms)
              </Typography.Text>
            )}
          </div>

          <Space direction="vertical" size={8} style={{ width: '100%' }}>
            {hasValidExternalUrl && summary?.externalUrl && (
              <div
                style={{
                  display: 'flex',
                  justifyContent: 'space-between',
                  alignItems: 'center',
                  flexWrap: 'wrap',
                  gap: 10,
                  padding: '10px 14px',
                  borderRadius: 10,
                  border: '1px solid #c7d2fe',
                  background: '#eef2ff',
                }}
              >
                <Space wrap size={8}>
                  <Typography.Text strong className="pm-mono" style={{ fontSize: 14, wordBreak: 'break-all' }}>
                    {summary.externalUrl}
                  </Typography.Text>
                  <Tag color="purple">外部配置地址 (ExternalURL)</Tag>
                  {summary.recommendedUrl === summary.externalUrl && (
                    <Tag color="gold">★ 推荐手机访问</Tag>
                  )}
                </Space>
                <Space size={6}>
                  <Button
                    size="small"
                    icon={<CopyOutlined />}
                    onClick={() => copyText(summary.externalUrl!, '已复制外部访问地址')}
                  >
                    复制
                  </Button>
                  <Button
                    size="small"
                    type="primary"
                    ghost
                    icon={<QrcodeOutlined />}
                    onClick={() => handleOpenProbe(summary.externalUrl)}
                  >
                    手机扫码快测
                  </Button>
                </Space>
              </div>
            )}

            {primaryAddresses.map((addr) => {
              const isRec = addr.recommended || addr.url === summary?.recommendedUrl;
              return (
                <div
                  key={`${addr.interfaceName}-${addr.ip}-${addr.url}`}
                  style={{
                    display: 'flex',
                    justifyContent: 'space-between',
                    alignItems: 'center',
                    flexWrap: 'wrap',
                    gap: 10,
                    padding: '10px 14px',
                    borderRadius: 10,
                    border: `1px solid ${isRec ? '#93c5fd' : '#e2e8f0'}`,
                    background: isRec ? '#eff6ff' : '#f8fafc',
                  }}
                >
                  <Space wrap size={8}>
                    <Typography.Text strong className="pm-mono" style={{ fontSize: 14, wordBreak: 'break-all' }}>
                      {addr.url}
                    </Typography.Text>
                    {isRec && <Tag color="gold">★ 推荐手机访问</Tag>}
                    {addr.primaryRoute && <Tag color="green">默认出口网卡</Tag>}
                    <Tag color={addr.category === 'public' ? 'magenta' : 'blue'}>
                      {addr.category === 'public' ? '公网直连' : '物理局域网'}
                    </Tag>
                    <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                      {addr.interfaceName}
                      {addr.cidr ? ` (${addr.cidr})` : ''}
                    </Typography.Text>
                  </Space>
                  <Space size={6}>
                    <Button
                      size="small"
                      icon={<CopyOutlined />}
                      onClick={() => copyText(addr.url, '已复制接入地址')}
                    >
                      复制
                    </Button>
                    <Button
                      size="small"
                      icon={<QrcodeOutlined />}
                      onClick={() => handleOpenProbe(addr.url)}
                    >
                      手机扫码快测
                    </Button>
                  </Space>
                </div>
              );
            })}

            {!hasValidExternalUrl && primaryAddresses.length === 0 && summary && (
              <Alert
                type="warning"
                showIcon
                message="未发现可用的物理局域网或公网 IPv4 地址"
                description="请检查本机网络连接，或展开下方虚拟/VPN 网卡列表查看可用地址。"
              />
            )}
          </Space>
        </div>

        {/* 本机调试地址（仅本机测试 / WebADB / Passkey 专用） */}
        {localDebugUrl && (
          <div
            style={{
              display: 'flex',
              justifyContent: 'space-between',
              alignItems: 'center',
              flexWrap: 'wrap',
              gap: 10,
              padding: '8px 12px',
              borderRadius: 8,
              border: '1px dashed #cbd5e1',
              background: '#fafafa',
              marginBottom: 12,
            }}
          >
            <Space wrap size={8}>
              <LaptopOutlined style={{ color: '#64748b' }} />
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                本机调试地址：
              </Typography.Text>
              <Typography.Text className="pm-mono" style={{ fontSize: 13, color: '#334155' }}>
                {localDebugUrl}
              </Typography.Text>
              <Tag color="geekblue" style={{ marginInlineEnd: 0 }}>
                本机测试 / WebADB / Passkey 专用
              </Tag>
              <Tag color="orange" style={{ marginInlineEnd: 0 }}>
                手机不可访问
              </Tag>
            </Space>
            <Space size={6} wrap>
              <Button
                size="small"
                icon={<CopyOutlined />}
                onClick={() => copyText(localDebugUrl, '已复制本机调试地址')}
              >
                复制
              </Button>
              {showSwitchToLocalhost && localSwitchUrl && (
                <Button
                  size="small"
                  type="primary"
                  ghost
                  icon={<UsbOutlined />}
                  onClick={() => {
                    window.location.href = localSwitchUrl;
                  }}
                >
                  切到 localhost 启用 WebADB
                </Button>
              )}
            </Space>
          </div>
        )}

        {/* 监听端口概览（SOCKS5 / TLS 隧道） */}
        {(summary?.socks5?.enabled || summary?.tunnelTls?.enabled) && (
          <div
            style={{
              display: 'flex',
              flexWrap: 'wrap',
              gap: 16,
              padding: '8px 12px',
              background: '#f8fafc',
              border: '1px solid #e2e8f0',
              borderRadius: 8,
              fontSize: 12,
              color: '#475569',
              marginBottom: 12,
            }}
          >
            {summary?.socks5?.enabled && (
              <Space size={6} wrap>
                <Typography.Text strong style={{ fontSize: 12 }}>
                  SOCKS5 代理监听：
                </Typography.Text>
                <span className="pm-mono">{summary.socks5.unifiedAddr}</span>
                {summary.socks5.effectiveHost && (
                  <span>
                    （对外推荐主机 <Typography.Text code>{summary.socks5.effectiveHost}</Typography.Text>）
                  </span>
                )}
                <span>
                  · 专属端口池 {summary.socks5.portPoolMin}-{summary.socks5.portPoolMax}
                </span>
              </Space>
            )}
            {summary?.tunnelTls?.enabled && (
              <Space size={6}>
                <Typography.Text strong style={{ fontSize: 12 }}>
                  TLS 隧道监听：
                </Typography.Text>
                <span className="pm-mono">
                  {summary.tunnelTls.addr || `:${summary.tunnelTls.port}`}
                </span>
              </Space>
            )}
          </div>
        )}

        {/* 代理 / VPN 干扰提示 */}
        {interference?.hasInterference && (
          <Alert
            type="warning"
            showIcon
            style={{ marginBottom: 12 }}
            message="检测到本机存在系统代理或 VPN / TUN 虚拟网卡，可能干扰局域网连通或自检探测"
            description={
              <div style={{ fontSize: 12 }}>
                {(interference.warnings || []).map((w, idx) => (
                  <div key={idx}>• {w}</div>
                ))}
                {interference.winSystemProxyEnabled && interference.winSystemProxyServer && (
                  <div style={{ marginTop: 4 }}>
                    Windows 系统代理：<Typography.Text code>{interference.winSystemProxyServer}</Typography.Text>
                    {interference.winProxyBypass ? `（绕过列表: ${interference.winProxyBypass}）` : ''}
                  </div>
                )}
                {envProxyEntries.length > 0 && (
                  <div style={{ marginTop: 4 }}>
                    代理环境变量：
                    {envProxyEntries.map(([k, v]) => (
                      <Tag key={k} className="pm-mono" style={{ marginLeft: 4 }}>
                        {k}={v}
                      </Tag>
                    ))}
                  </div>
                )}
                {(interference.activeVpnInterfaces || []).length > 0 && (
                  <div style={{ marginTop: 4 }}>
                    活跃 VPN/TUN 网卡：
                    {interference.activeVpnInterfaces.map((n) => (
                      <Tag key={n} color="orange" style={{ marginLeft: 4 }}>
                        {n}
                      </Tag>
                    ))}
                  </div>
                )}
              </div>
            }
          />
        )}

        {/* 折叠展示虚拟/VPN 网卡 */}
        {secondaryAddresses.length > 0 && (
          <Collapse
            size="small"
            style={{ background: '#f8fafc' }}
            items={[
              {
                key: 'virtual-nics',
                label: (
                  <Space size={8}>
                    <span>虚拟网卡与 VPN / 组网地址（默认折叠，避免配机误选）</span>
                    <Tag style={{ marginInlineEnd: 0 }}>{secondaryAddresses.length} 个</Tag>
                  </Space>
                ),
                children: (
                  <Space direction="vertical" size={8} style={{ width: '100%' }}>
                    {secondaryAddresses.map((addr) => (
                      <div
                        key={`${addr.interfaceName}-${addr.ip}-${addr.url}`}
                        style={{
                          display: 'flex',
                          justifyContent: 'space-between',
                          alignItems: 'center',
                          flexWrap: 'wrap',
                          gap: 8,
                          padding: '8px 10px',
                          background: '#fff',
                          border: '1px solid #e2e8f0',
                          borderRadius: 8,
                        }}
                      >
                        <Space wrap size={6}>
                          <Typography.Text className="pm-mono">{addr.url}</Typography.Text>
                          <Tag color={addr.category === 'vpn_tunnel' ? 'cyan' : 'default'}>
                            {addr.category === 'vpn_tunnel'
                              ? 'VPN / 组网'
                              : addr.category === 'link_local'
                              ? '链路本地'
                              : '虚拟网卡'}
                          </Tag>
                          {addr.virtualVendor && <Tag color="orange">{addr.virtualVendor}</Tag>}
                          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                            {addr.interfaceName}
                            {addr.cidr ? ` · ${addr.cidr}` : ''}
                            {addr.ipVersion === 'ipv6' ? ' · IPv6' : ''}
                          </Typography.Text>
                        </Space>
                        <Space size={6}>
                          <Button
                            size="small"
                            type="link"
                            icon={<CopyOutlined />}
                            onClick={() => copyText(addr.url, '已复制地址')}
                          >
                            复制
                          </Button>
                          {addr.category === 'vpn_tunnel' && (
                            <Button
                              size="small"
                              type="link"
                              icon={<QrcodeOutlined />}
                              onClick={() => handleOpenProbe(addr.url)}
                            >
                              扫码快测
                            </Button>
                          )}
                        </Space>
                      </div>
                    ))}
                  </Space>
                ),
              },
            ]}
          />
        )}
      </ProCard>

      {/* 2. 防火墙状态与放行指引卡片 */}
      <ProCard
        bordered
        loading={loadingSummary && !summary}
        style={{ marginBottom: 16 }}
        headStyle={{ flexWrap: 'wrap', gap: 8 }}
        title={
          <Space wrap size={[6, 6]}>
            <SafetyOutlined style={{ color: fw?.overallStatus === 'blocked' ? '#dc2626' : '#1677ff' }} />
            <span>防火墙状态与入站放行指引</span>
            {fw && <Tag color={fwMeta.color}>{fwMeta.text}</Tag>}
            {fw?.engine && <Tag>{fw.engine}</Tag>}
            {(fw?.activeProfiles || []).map((p) => (
              <Tag key={p} color={/public|公用/i.test(p) ? 'error' : 'blue'}>
                配置: {p}
              </Tag>
            ))}
            {fw && (
              <Tag color={fw.isAdmin ? 'green' : 'default'}>
                {fw.isAdmin ? '管理员 / Root 权限' : '非管理员进程'}
              </Tag>
            )}
          </Space>
        }
        extra={
          canAutoAllowFirewall ? (
            <Popconfirm
              title="确认自动放行防火墙入站端口？"
              description="将清理与本程序冲突的阻止规则，并为必需服务端口添加入站放行规则（操作将计入审计日志）。"
              okText="确认放行"
              cancelText="取消"
              onConfirm={handleAllowFirewall}
            >
              <Button
                type="primary"
                danger={fw?.overallStatus === 'blocked'}
                icon={<SafetyOutlined />}
                loading={allowingFw}
              >
                一键放行防火墙
              </Button>
            </Popconfirm>
          ) : (
            <Tooltip title={autoAllowDisabledTip}>
              <span>
                <Button disabled icon={<SafetyOutlined />}>
                  一键放行防火墙
                </Button>
              </span>
            </Tooltip>
          )
        }
      >
        {fw?.exeBlocked && (
          <Alert
            type="error"
            showIcon
            style={{ marginBottom: 12 }}
            message="严重拦截：Windows 防火墙存在针对当前服务程序的隐藏「阻止 (Block)」入站规则！"
            description={
              <div>
                <div>
                  首次启动时若取消或关闭了 Defender 弹窗，系统会自动写入本程序入站阻止规则，导致局域网所有手机访问全部超时。
                </div>
                {fw.exePath && (
                  <div className="pm-mono" style={{ fontSize: 12, marginTop: 4 }}>
                    被阻止程序路径：{fw.exePath}
                  </div>
                )}
              </div>
            }
          />
        )}

        {fw?.publicProfileRisk && (
          <Alert
            type="error"
            showIcon
            style={{ marginBottom: 12 }}
            message="高风险：当前网络处于「公用网络 (Public)」配置文件，默认拒绝入站连接！"
            description="在公用网络模式下，即使手机连在同一局域网 Wi-Fi，访问本机服务端口也会被 Windows 防火墙拦截。建议在系统网络设置中改为「专用网络」，或运行下方放行命令。"
          />
        )}

        {(fw?.issues || []).length > 0 && (
          <Alert
            type={fw?.overallStatus === 'blocked' ? 'error' : 'warning'}
            showIcon
            style={{ marginBottom: 12 }}
            message="防火墙巡检发现以下问题"
            description={
              <ul style={{ margin: 0, paddingLeft: 18 }}>
                {fw!.issues.map((issue, i) => (
                  <li key={i}>{issue}</li>
                ))}
              </ul>
            }
          />
        )}

        <Table<API.FirewallPortStatus>
          size="small"
          bordered
          pagination={false}
          scroll={{ x: 'max-content' }}
          rowKey={(r) => `${r.protocol}-${r.port}-${r.serviceName}`}
          columns={portColumns}
          dataSource={fw?.ports || []}
          locale={{ emptyText: '暂无端口检测数据' }}
        />

        {(fw?.fixCommands || []).length > 0 && (
          <div style={{ marginTop: 14 }}>
            <div style={{ fontSize: 13, fontWeight: 600, color: '#334155', marginBottom: 8 }}>
              放行命令指引（点击复制后在对应终端执行）：
            </div>
            <Space direction="vertical" size={10} style={{ width: '100%' }}>
              {fw!.fixCommands.map((cmd, idx) => (
                <div
                  key={`${cmd.title}-${idx}`}
                  style={{
                    border: '1px solid #e2e8f0',
                    borderRadius: 10,
                    overflow: 'hidden',
                    background: '#f8fafc',
                  }}
                >
                  <div
                    style={{
                      display: 'flex',
                      justifyContent: 'space-between',
                      alignItems: 'center',
                      flexWrap: 'wrap',
                      gap: 8,
                      padding: '8px 12px',
                      borderBottom: '1px solid #e2e8f0',
                    }}
                  >
                    <Space wrap size={6}>
                      <Typography.Text strong style={{ fontSize: 13 }}>
                        {cmd.title}
                      </Typography.Text>
                      <Tag color="geekblue">{cmd.shell}</Tag>
                      {cmd.requiresAdmin && <Tag color="orange">需管理员 / root 权限</Tag>}
                    </Space>
                    <Button
                      size="small"
                      icon={<CopyOutlined />}
                      onClick={() => copyText(cmd.command, '已复制防火墙放行命令')}
                    >
                      复制命令
                    </Button>
                  </div>
                  <pre
                    className="pm-mono"
                    style={{
                      margin: 0,
                      padding: '10px 12px',
                      background: '#0f172a',
                      color: '#e2e8f0',
                      fontSize: 12,
                      overflowX: 'auto',
                      whiteSpace: 'pre-wrap',
                      wordBreak: 'break-all',
                    }}
                  >
                    {cmd.command}
                  </pre>
                  {cmd.note && (
                    <div
                      style={{
                        padding: '6px 12px',
                        fontSize: 12,
                        color: '#64748b',
                        borderTop: '1px solid #e2e8f0',
                      }}
                    >
                      说明：{cmd.note}
                    </div>
                  )}
                </div>
              ))}
            </Space>
          </div>
        )}
      </ProCard>

      {/* 3. 全链路一键网络检测区块 */}
      <ProCard
        bordered
        headStyle={{ flexWrap: 'wrap', gap: 8 }}
        title={
          <Space wrap>
            <ApiOutlined style={{ color: '#1677ff' }} />
            <span>全链路一键网络检测（排查防火墙 / 代理 / 反代 TLS & WebSocket / 外网）</span>
          </Space>
        }
      >
        <div
          style={{
            display: 'flex',
            flexWrap: 'wrap',
            alignItems: 'center',
            gap: 12,
            marginBottom: 14,
          }}
        >
          <div style={{ flex: '1 1 320px', minWidth: 0 }}>
            <Input
              allowClear
              value={targetUrl}
              onChange={(e) => setTargetUrl(e.target.value)}
              onPressEnter={handleRunDiagnostics}
              placeholder="留空自动检测本机推荐局域网与 ExternalURL，也可输入反代域名（如 https://pm.example.com）"
            />
          </div>
          <Space wrap style={{ flexShrink: 0 }}>
            <Button
              type="primary"
              icon={<ThunderboltOutlined />}
              loading={diagLoading}
              onClick={handleRunDiagnostics}
            >
              开始全链路网络检测
            </Button>
            <Button
              icon={<QrcodeOutlined />}
              onClick={() =>
                handleOpenProbe(
                  targetUrl.trim() && !isLoopbackUrl(targetUrl)
                    ? targetUrl.trim()
                    : summary?.recommendedUrl,
                )
              }
            >
              手机扫码快测
            </Button>
          </Space>
        </div>

        {!diagReport ? (
          <Alert
            type="info"
            showIcon
            message="点击「开始全链路网络检测」，将在 6 秒内并发完成 7 大维度深度体检"
            description="覆盖：端口监听绑定、物理/虚拟网卡分类、系统防火墙策略、本机代理与 VPN/TUN 干扰、本机 LAN HTTP+WebSocket 绕代理自测、外部域名/反代 TLS 证书与 WebSocket Upgrade 穿透、外网 DNS / 公网 IP / GitHub OTA 依赖连通性。"
          />
        ) : (
          <div>
            <Alert
              type={
                diagReport.overallStatus === 'pass'
                  ? 'success'
                  : diagReport.overallStatus === 'warn'
                  ? 'warning'
                  : 'error'
              }
              showIcon
              style={{ marginBottom: 14 }}
              message={
                <Space wrap size={10}>
                  <Typography.Text strong>
                    {diagReport.overallStatus === 'pass'
                      ? '全链路网络检测通过'
                      : diagReport.overallStatus === 'warn'
                      ? '全链路检测完成（存在警告项）'
                      : '全链路检测发现阻断问题'}
                  </Typography.Text>
                  <Tag color="success">通过 {diagReport.passCount}</Tag>
                  <Tag color="warning">警告 {diagReport.warnCount}</Tag>
                  <Tag color="error">失败 {diagReport.failCount}</Tag>
                  <Typography.Text type="secondary" style={{ fontSize: 12, wordBreak: 'break-all' }}>
                    总耗时 {diagReport.durationMs} ms · 检测于{' '}
                    {formatTime(diagReport.checkedAt, 'HH:mm:ss')}
                    {diagReport.targetUrl ? ` · 目标 ${diagReport.targetUrl}` : ''}
                  </Typography.Text>
                </Space>
              }
            />

            <Space direction="vertical" size={10} style={{ width: '100%' }}>
              {sortedChecks.map((item) => {
                const st = CHECK_STATUS_META[item.status] || CHECK_STATUS_META.skip;
                const cat = getCategoryMeta(item.category);
                return (
                  <div
                    key={item.id}
                    style={{
                      border: `1px solid ${st.border}`,
                      background: st.bg,
                      borderRadius: 10,
                      padding: '10px 14px',
                    }}
                  >
                    <div
                      style={{
                        display: 'flex',
                        justifyContent: 'space-between',
                        alignItems: 'center',
                        flexWrap: 'wrap',
                        gap: 8,
                        minWidth: 0,
                      }}
                    >
                      <Space wrap size={8}>
                        {st.icon}
                        <Tag color={cat.color} style={{ marginInlineEnd: 0 }}>
                          {cat.label}
                        </Tag>
                        <Typography.Text strong>{item.name}</Typography.Text>
                      </Space>
                      <Space size={6} style={{ flexShrink: 0 }}>
                        {item.latencyMs != null && (
                          <Tag className="pm-mono" style={{ marginInlineEnd: 0 }}>
                            {item.latencyMs} ms
                          </Tag>
                        )}
                        <Tag color={st.color} style={{ marginInlineEnd: 0 }}>
                          {st.text}
                        </Tag>
                      </Space>
                    </div>

                    <div
                      style={{
                        marginTop: 6,
                        fontSize: 13,
                        color: '#1e293b',
                        wordBreak: 'break-word',
                        overflowWrap: 'anywhere',
                      }}
                    >
                      {item.summary}
                    </div>

                    {item.detail && (
                      <div
                        className="pm-mono"
                        style={{
                          marginTop: 6,
                          fontSize: 12,
                          color: '#475569',
                          background: 'rgba(255, 255, 255, 0.72)',
                          border: '1px solid #e2e8f0',
                          borderRadius: 6,
                          padding: '6px 8px',
                          whiteSpace: 'pre-wrap',
                          wordBreak: 'break-all',
                          overflowX: 'auto',
                        }}
                      >
                        {item.detail}
                      </div>
                    )}

                    {item.suggestion && (
                      <div
                        style={{
                          marginTop: 6,
                          fontSize: 12,
                          color: item.status === 'fail' ? '#991b1b' : '#92400e',
                          display: 'flex',
                          alignItems: 'flex-start',
                          gap: 6,
                          minWidth: 0,
                        }}
                      >
                        <WarningOutlined style={{ marginTop: 3, flexShrink: 0 }} />
                        <span style={{ minWidth: 0, flex: 1, wordBreak: 'break-word', overflowWrap: 'anywhere' }}>
                          排障建议：{item.suggestion}
                        </span>
                      </div>
                    )}
                  </div>
                );
              })}
            </Space>
          </div>
        )}
      </ProCard>

      <PhoneProbeModal
        open={probeOpen}
        onClose={() => setProbeOpen(false)}
        accessibleUrls={summary?.accessibleUrls || []}
        defaultUrl={probeDefaultUrl}
        firewallStatus={summary?.firewall?.overallStatus}
      />
    </div>
  );
};

export default NetworkDiagnosticsPanel;
