import {
  CheckCircleOutlined,
  CopyOutlined,
  DeleteOutlined,
  DownOutlined,
  EditOutlined,
  ExportOutlined,
  ExclamationCircleOutlined,
  FileSearchOutlined,
  PlusOutlined,
  ReloadOutlined,
  SearchOutlined,
  SettingOutlined,
  ThunderboltOutlined,
} from '@ant-design/icons';
import {
  PageContainer,
  ProCard,
  ProFormDependency,
  ProFormDigit,
  ProFormSelect,
  ProFormSwitch,
  ProFormText,
  ProTable,
} from '@ant-design/pro-components';
import type { ActionType, ProColumns } from '@ant-design/pro-components';
import { history, useAccess } from '@umijs/max';
import {
  Alert,
  Badge,
  Button,
  Col,
  Collapse,
  Dropdown,
  Input,
  Modal,
  Radio,
  Row,
  Select,
  Space,
  Statistic,
  Switch,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd';
import type { MenuProps } from 'antd';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useDeviceWorkspace } from '@/components/Device/DeviceWorkspaceModals';
import { WorkspaceModalForm } from '@/components/Layout/WorkspaceModal';
import { useResponsiveLayout } from '@/hooks/useResponsiveLayout';
import { listDeviceGroups } from '@/services/deviceGroup';
import {
  assignProxyPorts,
  deleteProxyPort,
  getProxyOverview,
  getProxyPolicy,
  listProxyAccounts,
  listProxyPorts,
  testBatchDeviceProxy,
  toggleProxyPort,
  updateProxyPort,
} from '@/services/proxy';
import { copyText, formatBytes, formatRelativeTime } from '@/utils/format';
import ProxyBatchExportModal from './ProxyBatchExportModal';
import ProxyLogsModal from './ProxyLogsModal';
import ProxyPolicyModal from './ProxyPolicyModal';
import ProxyTestModal from './ProxyTestModal';
import {
  buildPortConnectionStrings,
  getAuthModeMeta,
  hasAllocatedPort,
  NETWORK_POLICY_OPTIONS,
  PORT_AUTH_MODE_OPTIONS,
  resolvePortCredentials,
} from './proxyHelpers';

type StatusFilter = 'all' | 'ready' | 'online' | 'failed';

const DOCKER_DEFAULT_PORT_MAX = 10100;

const ProxyEndpointsPage: React.FC = () => {
  const access = useAccess();
  const actionRef = useRef<ActionType>();
  const { unpinTableFixed } = useResponsiveLayout();
  const { openDetail, workspaceModals } = useDeviceWorkspace(() => {
    refreshAll();
  });

  const [overview, setOverview] = useState<API.ProxyOverview | null>(null);
  const [policy, setPolicy] = useState<API.DedicatedProxyPolicy | null>(null);
  const [ports, setPorts] = useState<API.DeviceProxyPort[]>([]);
  const [portsLoading, setPortsLoading] = useState(false);

  const [accounts, setAccounts] = useState<API.ProxyAccount[]>([]);
  const [groups, setGroups] = useState<API.DeviceGroup[]>([]);

  // Client-side quick filter state
  const [keyword, setKeyword] = useState('');
  const [statusFilter, setStatusFilter] = useState<StatusFilter>('all');

  // Modals state
  const [policyModalOpen, setPolicyModalOpen] = useState(false);
  const [exportModalOpen, setExportModalOpen] = useState(false);
  const [logsModalOpen, setLogsModalOpen] = useState(false);
  const [logsDeviceId, setLogsDeviceId] = useState<number | undefined>(undefined);
  const [testingRecord, setTestingRecord] = useState<API.DeviceProxyPort | null>(null);

  // Batch test state
  const [batchTesting, setBatchTesting] = useState(false);
  const [batchModalOpen, setBatchModalOpen] = useState(false);
  const [batchProtocol, setBatchProtocol] = useState<'socks5' | 'http'>('socks5');
  const [batchTargetUrl, setBatchTargetUrl] = useState('');

  // Edit single port state
  const [editPortOpen, setEditPortOpen] = useState(false);
  const [editingPort, setEditingPort] = useState<API.DeviceProxyPort | null>(null);
  const [assigningDeviceId, setAssigningDeviceId] = useState<number | null>(null);

  // Advanced :1080 smart routing state
  const [routeMode, setRouteMode] = useState<'device' | 'sticky' | 'pool'>('device');
  const [genUser, setGenUser] = useState('');
  const [genPass, setGenPass] = useState('');
  const [genDeviceKey, setGenDeviceKey] = useState('');
  const [genGroupCode, setGenGroupCode] = useState('default');
  const [genSessionId, setGenSessionId] = useState('shop01');

  const loadMetaAndPorts = useCallback(async () => {
    setPortsLoading(true);
    try {
      const [ov, pol, portList, acc, grp] = await Promise.all([
        getProxyOverview().catch(() => null),
        getProxyPolicy().catch(() => null),
        listProxyPorts().catch(() => []),
        listProxyAccounts().catch(() => []),
        listDeviceGroups().catch(() => []),
      ]);
      setOverview(ov);
      setPolicy(pol || ov?.policy || null);

      const pList = Array.isArray(portList) ? portList : [];
      setPorts(pList);
      if (pList.length > 0 && !genDeviceKey) {
        setGenDeviceKey(pList[0].assetCode || String(pList[0].deviceId));
      }

      const accList = Array.isArray(acc) ? acc : [];
      setAccounts(accList);
      if (accList.length > 0) {
        setGenUser((prev) => {
          const found = accList.find((a) => a.username === prev);
          const target = found || accList[0];
          setGenPass(target.password || '');
          return target.username;
        });
      } else {
        setGenUser('');
        setGenPass('');
      }

      const gList = Array.isArray(grp) ? grp : [];
      setGroups(gList);
      if (gList.length > 0) {
        setGenGroupCode((prev) =>
          gList.some((g) => g.code === prev) ? prev : gList[0].code,
        );
      }
    } finally {
      setPortsLoading(false);
    }
  }, [genDeviceKey]);

  const refreshAll = useCallback(() => {
    loadMetaAndPorts();
  }, [loadMetaAndPorts]);

  useEffect(() => {
    loadMetaAndPorts();
  }, []); // eslint-disable-line react-hooks/exhaustive-deps

  const host =
    overview?.publicHost ||
    (typeof window !== 'undefined' ? window.location.hostname : '127.0.0.1');

  const unifiedPort = useMemo(() => {
    const addr = overview?.unifiedAddr || ':1080';
    const parts = addr.split(':');
    return Number(parts[parts.length - 1]) || 1080;
  }, [overview?.unifiedAddr]);

  const effectivePolicy = policy || overview?.policy || null;
  const policyMeta = getAuthModeMeta(effectivePolicy?.authMode || 'lan_no_auth');

  // Filter counts & filtered rows
  const filterCounts = useMemo(() => {
    let ready = 0;
    let online = 0;
    let failed = 0;
    ports.forEach((p) => {
      if (p.isOnline) {
        online += 1;
        if (p.cellularReady) ready += 1;
      }
      if (p.lastTestStatus === 'failed') failed += 1;
    });
    return { all: ports.length, ready, online, failed };
  }, [ports]);

  const filteredPorts = useMemo(() => {
    const kw = keyword.trim().toLowerCase();
    return ports.filter((p) => {
      if (statusFilter === 'ready' && !(p.isOnline && p.cellularReady)) return false;
      if (statusFilter === 'online' && !p.isOnline) return false;
      if (statusFilter === 'failed' && p.lastTestStatus !== 'failed') return false;

      if (!kw) return true;
      const fields = [
        p.deviceName,
        p.assetCode,
        p.port ? String(p.port) : '',
        p.lastExitIp,
        p.devicePublicIp,
        p.lastExitIsp,
        p.carrier,
        p.lastExitLocation,
        p.devicePublicIpLocation,
        p.groupName,
      ];
      return fields.some((f) => f && String(f).toLowerCase().includes(kw));
    });
  }, [ports, statusFilter, keyword]);

  // Check if any port exceeds portPoolMax or Docker default 10100
  const portRangeNotice = useMemo(() => {
    const poolMax = overview?.portPoolMax || 19999;
    const allocated = ports.filter((p) => hasAllocatedPort(p));
    const overPool = allocated.filter((p) => p.port > poolMax);
    const overDocker = allocated.filter((p) => p.port > DOCKER_DEFAULT_PORT_MAX);
    if (overPool.length > 0) {
      return `检测到 ${overPool.length} 台设备的专属端口超出当前配置端口池上限 (${poolMax})，请检查防火墙或端口池范围设置。`;
    }
    if (overDocker.length > 0) {
      return `温馨提示：当前有 ${overDocker.length} 台手机端口大于 ${DOCKER_DEFAULT_PORT_MAX}。若服务端采用 Docker 部署，默认 docker-compose.yml 仅映射 10000-10100 端口段，如需从宿主机外部访问，请同步扩展容器端口映射。`;
    }
    return '';
  }, [ports, overview?.portPoolMax]);

  const handleRunBatchTest = async (opts?: {
    protocol?: 'socks5' | 'http';
    targetUrl?: string;
  }) => {
    setBatchTesting(true);
    try {
      const res = await testBatchDeviceProxy({
        onlyOnline: true,
        protocol: opts?.protocol || 'socks5',
        targetUrl: opts?.targetUrl?.trim() || undefined,
      });
      if (res.total === 0) {
        message.info('当前没有在线手机可执行批量实测');
      } else if (res.failed === 0) {
        message.success(
          `批量实测全部通过：共 ${res.total} 台在线手机，成功 ${res.succeeded} 台（总耗时 ${res.durationMs} ms）`,
        );
      } else {
        message.warning(
          `批量实测完成：共 ${res.total} 台，成功 ${res.succeeded} 台，异常 ${res.failed} 台（可筛选「最近实测异常」排查）`,
        );
      }
      setBatchModalOpen(false);
      await loadMetaAndPorts();
    } finally {
      setBatchTesting(false);
    }
  };

  const handleAssignSinglePort = async (record: API.DeviceProxyPort) => {
    setAssigningDeviceId(record.deviceId);
    try {
      await assignProxyPorts({ deviceIds: [record.deviceId], enabled: true });
      message.success(`已为「${record.deviceName || `设备 #${record.deviceId}`}」生成专属代理端口`);
      await loadMetaAndPorts();
    } finally {
      setAssigningDeviceId(null);
    }
  };

  const handleOpenEditPort = async (record: API.DeviceProxyPort) => {
    const latestList = await listProxyPorts().catch(() => []);
    const fresh =
      (Array.isArray(latestList) ? latestList : []).find(
        (item) => item.deviceId === record.deviceId,
      ) || record;
    setEditingPort({
      ...fresh,
      authMode:
        fresh.authMode ||
        (fresh.authRequired === false ? 'no_auth' : 'inherit'),
      networkPolicy: fresh.networkPolicy || 'cellular_strict',
    });
    setEditPortOpen(true);
  };

  // Advanced :1080 connection strings
  const routedUsername =
    routeMode === 'pool'
      ? genUser
      : routeMode === 'device'
      ? `${genUser}__dev-${genDeviceKey || '1'}`
      : `${genUser}__grp-${genGroupCode || 'default'}__sid-${genSessionId || 'shop01'}`;

  const encodedUnifiedAuth = genUser
    ? `${encodeURIComponent(routedUsername)}:${encodeURIComponent(genPass)}@`
    : '';
  const unifiedSocksUri = `socks5h://${encodedUnifiedAuth}${host}:${unifiedPort}`;
  const unifiedHttpUri = `http://${encodedUnifiedAuth}${host}:${unifiedPort}`;
  const unifiedCurlCmd = `curl -x ${unifiedSocksUri} https://4.ipw.cn`;

  const columns: ProColumns<API.DeviceProxyPort>[] = [
    {
      title: '手机设备',
      dataIndex: 'deviceName',
      width: 215,
      fixed: unpinTableFixed ? undefined : 'left',
      render: (_, r) => {
        const carrierLabel = [r.carrier, r.networkType].filter(Boolean).join(' ');
        return (
          <div>
            <Space size={6}>
              <Badge status={r.isOnline ? 'success' : 'default'} />
              <a style={{ fontWeight: 600 }} onClick={() => openDetail(r.deviceId)}>
                {r.deviceName || `设备 #${r.deviceId}`}
              </a>
            </Space>
            <div style={{ fontSize: 12, color: '#64748b', marginTop: 3 }}>
              <Space size={4} wrap>
                {r.assetCode && (
                  <Tag color="geekblue" style={{ marginInlineEnd: 0 }}>
                    {r.assetCode}
                  </Tag>
                )}
                {r.cellularReady ? (
                  <Tag color="cyan" style={{ marginInlineEnd: 0 }}>
                    4G就绪
                  </Tag>
                ) : (
                  <Tag style={{ marginInlineEnd: 0 }}>无蜂窝</Tag>
                )}
                {carrierLabel && (
                  <span style={{ color: '#475569', fontSize: 11 }}>{carrierLabel}</span>
                )}
              </Space>
            </div>
          </div>
        );
      },
    },
    {
      title: '专属代理端口（双协议）',
      dataIndex: 'port',
      width: 235,
      render: (_, r) => {
        const allocated = hasAllocatedPort(r);
        if (!allocated) {
          return (
            <Space size={6} wrap>
              <Tag style={{ marginInlineEnd: 0 }}>未分配</Tag>
              {access.canManageProxy && (
                <Button
                  type="primary"
                  ghost
                  size="small"
                  icon={<PlusOutlined />}
                  loading={assigningDeviceId === r.deviceId}
                  onClick={() => handleAssignSinglePort(r)}
                >
                  一键生成端口
                </Button>
              )}
            </Space>
          );
        }

        const conn = buildPortConnectionStrings(host, r, effectivePolicy);
        const overDocker = r.port > DOCKER_DEFAULT_PORT_MAX;
        const overPool = overview?.portPoolMax ? r.port > overview.portPoolMax : false;

        return (
          <div>
            <Space size={4} wrap>
              <Tag
                color={r.listening ? 'green' : 'default'}
                className="pm-mono pm-nowrap-code"
                style={{ fontSize: 13, fontWeight: 600, marginInlineEnd: 0 }}
              >
                :{r.port}
              </Tag>
              <Tag color="blue" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                SOCKS5 / HTTP
              </Tag>
              {(overPool || overDocker) && (
                <Tooltip
                  title={
                    overPool
                      ? `端口大于端口池上限 (${overview?.portPoolMax})`
                      : '若使用 Docker 部署，请确认容器已映射 >10100 端口段'
                  }
                >
                  <ExclamationCircleOutlined style={{ color: '#d97706', fontSize: 13 }} />
                </Tooltip>
              )}
              <Dropdown
                menu={{
                  items: [
                    {
                      key: 'host_port',
                      label: `① 免密直连 IP:端口 (${conn.hostPort})`,
                      onClick: () =>
                        copyText(conn.hostPort, `已复制直连代理地址 ${conn.hostPort}`),
                    },
                    {
                      key: 'socks5',
                      label: '② SOCKS5 完整连接串 (socks5h://...)',
                      onClick: () => copyText(conn.socks5Uri, '已复制 SOCKS5 完整连接串'),
                    },
                    {
                      key: 'http',
                      label: '③ HTTP 代理连接串 (http://...)',
                      onClick: () => copyText(conn.httpUri, '已复制 HTTP 代理连接串'),
                    },
                    {
                      key: 'fingerprint',
                      label: '④ 指纹浏览器格式 (IP:端口:账号:密码)',
                      onClick: () =>
                        copyText(conn.fingerprintLine, '已复制指纹浏览器代理格式'),
                    },
                    {
                      key: 'curl',
                      label: '⑤ curl 命令行实测命令',
                      onClick: () => copyText(conn.curlCommand, '已复制 curl 实测命令'),
                    },
                  ],
                }}
              >
                <Button
                  type="link"
                  size="small"
                  style={{ padding: '0 4px' }}
                  icon={<CopyOutlined />}
                  onClick={() =>
                    copyText(conn.hostPort, `已复制代理地址 ${conn.hostPort}`)
                  }
                >
                  复制 <DownOutlined style={{ fontSize: 10 }} />
                </Button>
              </Dropdown>
            </Space>
          </div>
        );
      },
    },
    {
      title: '监听开关',
      dataIndex: 'enabled',
      width: 92,
      render: (_, r) => {
        if (!hasAllocatedPort(r)) {
          return <Typography.Text type="secondary">-</Typography.Text>;
        }
        return (
          <Switch
            checked={r.enabled}
            disabled={!access.canManageProxy}
            checkedChildren="监听"
            unCheckedChildren="停用"
            onChange={async (checked) => {
              await toggleProxyPort(r.deviceId, checked);
              message.success(
                checked ? `已启动专属端口 :${r.port}` : `已停止专属端口 :${r.port}`,
              );
              loadMetaAndPorts();
            }}
          />
        );
      },
    },
    {
      title: '生效接入鉴权',
      width: 175,
      render: (_, r) => {
        if (!hasAllocatedPort(r)) {
          return <Typography.Text type="secondary">-</Typography.Text>;
        }
        const cred = resolvePortCredentials(r, effectivePolicy);
        const meta = getAuthModeMeta(cred.effectiveMode);
        const isCustomMode = r.authMode && r.authMode !== 'inherit';

        return (
          <Tooltip
            title={
              <div style={{ fontSize: 12, lineHeight: 1.7 }}>
                <div>
                  <b>{meta.label}</b>
                </div>
                <div>{meta.description}</div>
                <div>生效账号：{cred.hasCredentials ? cred.username : '免密'}</div>
                {cred.hasCredentials && (
                  <div>生效密码：{cred.password || '(空)'}</div>
                )}
                <div>
                  IP 白名单：{cred.ipWhitelist || '不限（内网自动免密信任）'}
                </div>
              </div>
            }
          >
            <div style={{ fontSize: 12, cursor: 'help' }}>
              <Tag color={meta.color} style={{ marginInlineEnd: 0 }}>
                {meta.shortLabel}
              </Tag>
              <div style={{ color: '#64748b', marginTop: 2, fontSize: 11 }}>
                {cred.hasCredentials ? `账号: ${cred.username}` : '直连无需密码'}
                {isCustomMode ? ' · 单机配置' : ''}
              </div>
            </div>
          </Tooltip>
        );
      },
    },
    {
      title: '最近实测 4G 出口',
      width: 210,
      render: (_, r) => {
        const displayIp = r.lastExitIp || r.devicePublicIp || '';
        const displayLoc = [
          r.lastExitLocation || r.devicePublicIpLocation,
          r.lastExitIsp || r.carrier,
        ]
          .filter(Boolean)
          .join(' · ');

        return (
          <div style={{ fontSize: 12 }}>
            <Space size={4} wrap>
              <span className="pm-mono pm-nowrap-code">{displayIp || '-'}</span>
              {r.lastTestStatus === 'failed' ? (
                <Tooltip title={r.lastTestError || '最近一次代理全链路实测未通过'}>
                  <Tag color="error" style={{ marginInlineEnd: 0, cursor: 'help' }}>
                    实测异常
                  </Tag>
                </Tooltip>
              ) : r.lastLatencyMs ? (
                <Tag
                  color={r.lastLatencyMs < 300 ? 'green' : 'blue'}
                  style={{ marginInlineEnd: 0 }}
                >
                  {r.lastLatencyMs}ms
                </Tag>
              ) : null}
            </Space>
            {r.lastTestStatus === 'failed' && r.lastTestError ? (
              <Tooltip title={r.lastTestError}>
                <div
                  style={{
                    color: '#dc2626',
                    fontSize: 11,
                    marginTop: 2,
                    overflow: 'hidden',
                    textOverflow: 'ellipsis',
                    whiteSpace: 'nowrap',
                    maxWidth: 192,
                    cursor: 'help',
                  }}
                >
                  {r.lastTestError}
                </div>
              </Tooltip>
            ) : (
              <div
                style={{
                  color: '#94a3b8',
                  fontSize: 11,
                  marginTop: 2,
                  overflow: 'hidden',
                  textOverflow: 'ellipsis',
                  whiteSpace: 'nowrap',
                  maxWidth: 192,
                }}
                title={displayLoc || undefined}
              >
                {displayLoc ||
                  (r.lastTestedAt ? `测于 ${formatRelativeTime(r.lastTestedAt)}` : '尚未实测')}
              </div>
            )}
          </div>
        );
      },
    },
    {
      title: '流量 / 并发',
      width: 125,
      render: (_, r) => (
        <div style={{ fontSize: 12, whiteSpace: 'nowrap' }}>
          <div>{formatBytes((r.totalTxBytes || 0) + (r.totalRxBytes || 0))}</div>
          <div style={{ color: '#64748b', fontSize: 11 }}>
            活跃并发: {r.activeConns ?? 0}
          </div>
        </div>
      ),
    },
    {
      title: '操作',
      width: 150,
      fixed: unpinTableFixed ? undefined : 'right',
      render: (_, r) => {
        const allocated = hasAllocatedPort(r);
        const moreItems: MenuProps['items'] = [];

        if (allocated && access.canManageProxy) {
          moreItems.push({
            key: 'edit',
            icon: <EditOutlined />,
            label: '编辑端口',
            onClick: () => handleOpenEditPort(r),
          });
        }

        moreItems.push({
          key: 'logs',
          icon: <FileSearchOutlined />,
          label: '查看该机日志',
          onClick: () => {
            setLogsDeviceId(r.deviceId);
            setLogsModalOpen(true);
          },
        });

        if (allocated && access.canManageProxy) {
          moreItems.push({ type: 'divider' });
          moreItems.push({
            key: 'release',
            icon: <DeleteOutlined />,
            label: '释放端口',
            danger: true,
            onClick: () => {
              Modal.confirm({
                title: `确认释放专属端口 :${r.port}？`,
                content: '释放后随时可点击「一键生成端口」恢复。',
                okText: '确认释放',
                okType: 'danger',
                cancelText: '取消',
                centered: true,
                onOk: async () => {
                  await deleteProxyPort(r.deviceId);
                  message.success(`已释放端口 :${r.port}`);
                  await loadMetaAndPorts();
                },
              });
            },
          });
        }

        return (
          <Space size={4} wrap={false}>
            <Button
              type="link"
              size="small"
              style={{ padding: '0 4px' }}
              icon={<ThunderboltOutlined />}
              onClick={() => setTestingRecord(r)}
            >
              实测
            </Button>
            <Dropdown menu={{ items: moreItems }} trigger={['click']}>
              <Button type="link" size="small" style={{ padding: '0 4px' }}>
                更多 <DownOutlined style={{ fontSize: 10 }} />
              </Button>
            </Dropdown>
          </Space>
        );
      },
    },
  ];

  return (
    <PageContainer
      title="4G/5G 代理中转站"
      subTitle="手机上线自动生成固定专属端口（10000+设备ID），同端口原生兼容 SOCKS5 与 HTTP/HTTPS 双协议，支持内网免密直连与公网统一账密防盗刷"
      extra={[
        <Button
          key="refresh"
          icon={<ReloadOutlined />}
          loading={portsLoading}
          onClick={refreshAll}
        >
          刷新状态
        </Button>,
      ]}
    >
      {/* 顶部 4 张核心统计与全局接入策略卡片 */}
      <Row gutter={[16, 16]} style={{ marginBottom: 16 }}>
        <Col xs={24} sm={12} xl={6}>
          <ProCard bordered style={{ height: '100%' }}>
            <Statistic
              title="4G 蜂窝就绪 / 在线手机"
              value={overview?.cellularReadyDevices ?? filterCounts.ready}
              suffix={`/ ${overview?.onlineDevices ?? filterCounts.online}`}
              valueStyle={{ color: '#16a34a', fontWeight: 700 }}
            />
            <div style={{ fontSize: 12, color: '#64748b', marginTop: 6 }}>
              授权在役手机总数：{overview?.totalDevices ?? ports.length} 台
            </div>
          </ProCard>
        </Col>

        <Col xs={24} sm={12} xl={6}>
          <ProCard bordered style={{ height: '100%' }}>
            <Statistic
              title="已监听专属端口 / 总在役手机"
              value={overview?.dedicatedPortsActive ?? 0}
              suffix={`/ ${overview?.totalDevices ?? ports.length}`}
              valueStyle={{ color: '#2563eb', fontWeight: 700 }}
            />
            <div style={{ fontSize: 12, color: '#64748b', marginTop: 6 }}>
              端口池范围：
              <span className="pm-mono">
                {overview ? `${overview.portPoolMin}-${overview.portPoolMax}` : '10000-19999'}
              </span>
            </div>
          </ProCard>
        </Col>

        <Col xs={24} sm={12} xl={6}>
          <ProCard bordered style={{ height: '100%' }}>
            <div
              style={{
                display: 'flex',
                justifyContent: 'space-between',
                alignItems: 'center',
                gap: 6,
                flexWrap: 'nowrap',
              }}
            >
              <span
                style={{
                  color: 'rgba(0, 0, 0, 0.45)',
                  fontSize: 14,
                  whiteSpace: 'nowrap',
                }}
              >
                默认接入策略
              </span>
              {access.canManageProxy && (
                <Button
                  type="link"
                  size="small"
                  style={{ padding: 0, height: 'auto', whiteSpace: 'nowrap', flexShrink: 0 }}
                  icon={<SettingOutlined />}
                  onClick={() => setPolicyModalOpen(true)}
                >
                  策略设置
                </Button>
              )}
            </div>
            <div style={{ marginTop: 6 }}>
              <Tag color={policyMeta.color} style={{ fontSize: 13, padding: '2px 8px' }}>
                {policyMeta.label}
              </Tag>
            </div>
            <div style={{ marginTop: 8 }}>
              <Space size={4} wrap>
                <Tag color="blue" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                  SOCKS5 + HTTP 双协议
                </Tag>
                <Tag
                  color={effectivePolicy?.autoAssignOnConnect !== false ? 'green' : 'default'}
                  style={{ marginInlineEnd: 0, fontSize: 11 }}
                >
                  {effectivePolicy?.autoAssignOnConnect !== false
                    ? '上线自动配端口'
                    : '手动分配端口'}
                </Tag>
              </Space>
            </div>
          </ProCard>
        </Col>

        <Col xs={24} sm={12} xl={6}>
          <ProCard bordered style={{ height: '100%' }}>
            <Statistic
              title="活跃连接 / 累计代理流量"
              value={overview?.activeConns ?? 0}
              suffix={
                <span style={{ fontSize: 14, color: '#475569' }}>
                  并发 ·{' '}
                  {formatBytes(
                    (overview?.totalTxBytes || 0) + (overview?.totalRxBytes || 0),
                  )}
                </span>
              }
              valueStyle={{ color: '#7c3aed', fontWeight: 700 }}
            />
            <div style={{ fontSize: 12, color: '#64748b', marginTop: 6 }}>
              代理访问地址：<span className="pm-mono">{host}</span>
              {overview?.serverPublicIp ? ` (服务端出口 ${overview.serverPublicIp})` : ''}
            </div>
          </ProCard>
        </Col>
      </Row>

      {portRangeNotice && (
        <Alert
          type="info"
          showIcon
          closable
          style={{ marginBottom: 16 }}
          message={portRangeNotice}
        />
      )}

      {/* 独立清爽筛选条：搜索框 + 状态筛选按钮组 */}
      <ProCard
        bordered
        bodyStyle={{ padding: '12px 16px' }}
        style={{ marginBottom: 12 }}
      >
        <div
          style={{
            display: 'flex',
            flexWrap: 'wrap',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: 10,
          }}
        >
          <Input
            allowClear
            prefix={<SearchOutlined style={{ color: '#94a3b8' }} />}
            placeholder="搜索设备名 / 资产号 / 端口 / 出口IP / 运营商"
            value={keyword}
            onChange={(e) => setKeyword(e.target.value)}
            style={{ width: 'min(260px, 100%)', flex: '0 1 260px' }}
          />
          <Space size={[6, 6]} wrap>
            {(
              [
                { value: 'all', label: `全部 (${filterCounts.all})` },
                { value: 'ready', label: `在线且4G就绪 (${filterCounts.ready})` },
                { value: 'online', label: `仅在线 (${filterCounts.online})` },
                { value: 'failed', label: `最近实测异常 (${filterCounts.failed})` },
              ] as { value: StatusFilter; label: string }[]
            ).map((item) => (
              <Button
                key={item.value}
                size="small"
                type={statusFilter === item.value ? 'primary' : 'default'}
                onClick={() => setStatusFilter(item.value)}
              >
                {item.label}
              </Button>
            ))}
          </Space>
        </div>
      </ProCard>

      {/* 主视图：全量手机 4G 专属代理端口表 */}
      <ProTable<API.DeviceProxyPort>
        actionRef={actionRef}
        rowKey="deviceId"
        loading={portsLoading}
        dataSource={filteredPorts}
        search={false}
        options={false}
        scroll={{ x: 'max-content' }}
        headerTitle="手机 4G/5G 专属代理端口列表"
        toolBarRender={() => [
          <Space key="toolbar-actions" size={[8, 8]} wrap>
            <Space.Compact>
              <Button
                type="primary"
                icon={<ThunderboltOutlined />}
                loading={batchTesting}
                onClick={() => handleRunBatchTest()}
              >
                一键批量实测
              </Button>
              <Dropdown
                menu={{
                  items: [
                    {
                      key: 'custom-batch',
                      label: '指定目标网址 / 切换协议批量实测...',
                      onClick: () => setBatchModalOpen(true),
                    },
                  ],
                }}
              >
                <Button type="primary" icon={<DownOutlined />} disabled={batchTesting} />
              </Dropdown>
            </Space.Compact>
            <Button
              icon={<ExportOutlined />}
              onClick={() => setExportModalOpen(true)}
            >
              批量导出代理
            </Button>
            <Button
              icon={<FileSearchOutlined />}
              onClick={() => {
                setLogsDeviceId(undefined);
                setLogsModalOpen(true);
              }}
            >
              代理请求日志
            </Button>
            {access.canManageProxy && (
              <Button
                icon={<SettingOutlined />}
                onClick={() => setPolicyModalOpen(true)}
              >
                全局接入策略
              </Button>
            )}
          </Space>,
        ]}
        columns={columns}
        pagination={{ defaultPageSize: 20, showSizeChanger: true }}
      />

      {/* 底部默认收起的高级折叠面板：:1080 统一单端口智能路由 */}
      <Collapse
        defaultActiveKey={[]}
        style={{ marginTop: 16, background: '#fff' }}
        items={[
          {
            key: 'unified-routing',
            label: (
              <Space wrap>
                <span style={{ fontWeight: 600 }}>
                  高级模式：统一单端口智能路由（:{unifiedPort}）— 适用于云防火墙仅开放单端口或爬虫按用户名后缀动态轮询
                </span>
                <Tag color="blue" icon={<CheckCircleOutlined />}>
                  同样支持 SOCKS5 + HTTP
                </Tag>
              </Space>
            ),
            children: (
              <div>
                <Alert
                  type="info"
                  showIcon
                  style={{ marginBottom: 14 }}
                  message="常规软件（指纹浏览器、抓包/测试工具、同局域网业务脚本）请直接使用上方列表中的「一机一专属端口」（如 :10001、:10002）；仅在云服务器安全组不便开放 10000+ 端口段，或分布式爬虫需通过单个端口按用户名后缀动态切机轮询时使用本模式。"
                />

                {accounts.length === 0 ? (
                  <Alert
                    type="warning"
                    showIcon
                    message={`尚未创建统一智能路由入口（:${unifiedPort}）访问账号`}
                    description="单端口智能路由通过代理账号鉴权并控制可路由的手机分组范围与并发配额，请先创建至少一个代理访问账号。"
                    action={
                      <Button
                        type="primary"
                        size="small"
                        onClick={() => history.push('/proxy/accounts')}
                      >
                        前往创建代理账号
                      </Button>
                    }
                  />
                ) : (
                  <>
                    <Row gutter={[12, 12]} align="middle">
                      <Col xs={24} sm={12} lg={routeMode === 'pool' ? 8 : routeMode === 'sticky' ? 5 : 6}>
                        <Select
                          style={{ width: '100%' }}
                          value={routeMode}
                          onChange={setRouteMode}
                          options={[
                            { label: '精准指定单机 (__dev-)', value: 'device' },
                            { label: '分组粘性会话 (__grp-__sid-)', value: 'sticky' },
                            { label: '授权池自动轮询', value: 'pool' },
                          ]}
                        />
                      </Col>
                      <Col xs={24} sm={12} lg={routeMode === 'pool' ? 8 : 5}>
                        <Select
                          style={{ width: '100%' }}
                          value={genUser}
                          placeholder="选择代理账号"
                          onChange={(val) => {
                            setGenUser(val);
                            const matched = accounts.find((a) => a.username === val);
                            if (matched) setGenPass(matched.password || '');
                          }}
                          options={accounts.map((a) => ({
                            label: `${a.username}${a.enabled ? '' : ' (已禁用)'}`,
                            value: a.username,
                          }))}
                        />
                      </Col>
                      <Col xs={24} sm={12} lg={routeMode === 'pool' ? 8 : routeMode === 'sticky' ? 4 : 5}>
                        <Input.Password
                          value={genPass}
                          onChange={(e) => setGenPass(e.target.value)}
                          placeholder="自动带出该账号真实密码"
                        />
                      </Col>
                      {routeMode === 'device' && (
                        <Col xs={24} sm={12} lg={8}>
                          <Select
                            showSearch
                            optionFilterProp="label"
                            style={{ width: '100%' }}
                            value={genDeviceKey}
                            onChange={setGenDeviceKey}
                            placeholder="选择目标手机"
                            options={ports.map((d) => ({
                              label: `${d.deviceName || `设备 #${d.deviceId}`} (${
                                d.assetCode || `#${d.deviceId}`
                              })`,
                              value: d.assetCode || String(d.deviceId),
                            }))}
                          />
                        </Col>
                      )}
                      {routeMode === 'sticky' && (
                        <>
                          <Col xs={24} sm={12} lg={5}>
                            <Select
                              style={{ width: '100%' }}
                              value={genGroupCode}
                              onChange={setGenGroupCode}
                              placeholder="分组编码"
                              options={groups.map((g) => ({
                                label: `${g.name} (${g.code})`,
                                value: g.code,
                              }))}
                            />
                          </Col>
                          <Col xs={24} sm={12} lg={5}>
                            <Input
                              value={genSessionId}
                              onChange={(e) => setGenSessionId(e.target.value)}
                              placeholder="粘性会话 ID (如 shop01)"
                            />
                          </Col>
                        </>
                      )}
                    </Row>

                    <div
                      style={{
                        marginTop: 12,
                        background: '#f8fafc',
                        border: '1px solid #e2e8f0',
                        borderRadius: 8,
                        padding: 12,
                      }}
                    >
                      <Space direction="vertical" size={8} style={{ width: '100%' }}>
                        <Space wrap>
                          <Tag color="blue">SOCKS5 连接串</Tag>
                          <Typography.Text
                            code
                            style={{ wordBreak: 'break-all', overflowWrap: 'anywhere' }}
                          >
                            {unifiedSocksUri}
                          </Typography.Text>
                          <Button
                            size="small"
                            type="primary"
                            icon={<CopyOutlined />}
                            onClick={() => copyText(unifiedSocksUri, '已复制 SOCKS5 连接串')}
                          >
                            复制 SOCKS5
                          </Button>
                        </Space>
                        <Space wrap>
                          <Tag color="cyan">HTTP 代理串</Tag>
                          <Typography.Text
                            code
                            style={{ wordBreak: 'break-all', overflowWrap: 'anywhere' }}
                          >
                            {unifiedHttpUri}
                          </Typography.Text>
                          <Button
                            size="small"
                            icon={<CopyOutlined />}
                            onClick={() => copyText(unifiedHttpUri, '已复制 HTTP 代理连接串')}
                          >
                            复制 HTTP
                          </Button>
                        </Space>
                        <Space wrap>
                          <Tag>命令行验证</Tag>
                          <Typography.Text
                            code
                            style={{ wordBreak: 'break-all', overflowWrap: 'anywhere' }}
                          >
                            {unifiedCurlCmd}
                          </Typography.Text>
                          <Button
                            size="small"
                            icon={<CopyOutlined />}
                            onClick={() => copyText(unifiedCurlCmd, '已复制 curl 命令')}
                          >
                            复制 curl
                          </Button>
                        </Space>
                      </Space>
                    </div>
                  </>
                )}
              </div>
            ),
          },
        ]}
      />

      {/* 自定义参数批量实测弹窗 */}
      <Modal
        title="批量实测在线手机 4G 代理端口"
        open={batchModalOpen}
        onCancel={() => setBatchModalOpen(false)}
        confirmLoading={batchTesting}
        okText="开始并发实测"
        width="min(560px, 94vw)"
        centered
        onOk={() =>
          handleRunBatchTest({ protocol: batchProtocol, targetUrl: batchTargetUrl })
        }
        destroyOnClose
      >
        <Space direction="vertical" size={14} style={{ width: '100%', marginTop: 8 }}>
          <div>
            <div style={{ fontSize: 12, color: '#475569', marginBottom: 6 }}>测试代理协议</div>
            <Radio.Group
              value={batchProtocol}
              onChange={(e) => setBatchProtocol(e.target.value)}
              optionType="button"
              buttonStyle="solid"
            >
              <Radio.Button value="socks5">SOCKS5 协议</Radio.Button>
              <Radio.Button value="http">HTTP/HTTPS 代理协议</Radio.Button>
            </Radio.Group>
          </div>
          <div>
            <div style={{ fontSize: 12, color: '#475569', marginBottom: 6 }}>
              可选目标测试网址（留空仅探测 4G 公网出口 IP 与防泄漏状态）
            </div>
            <Input
              allowClear
              value={batchTargetUrl}
              onChange={(e) => setBatchTargetUrl(e.target.value)}
              placeholder="例如 https://www.baidu.com 或您的目标业务站点 URL"
            />
            <Space size={6} wrap style={{ marginTop: 8 }}>
              {['', 'https://www.baidu.com', 'https://www.qq.com', 'https://www.google.com'].map(
                (u) => (
                  <Tag
                    key={u || 'exit-only'}
                    color={batchTargetUrl === u ? 'blue' : 'default'}
                    style={{ cursor: 'pointer' }}
                    onClick={() => setBatchTargetUrl(u)}
                  >
                    {u || '仅测4G公网出口'}
                  </Tag>
                ),
              )}
            </Space>
          </div>
        </Space>
      </Modal>

      {/* 单机专属端口编辑弹窗（>=6 字段，grid 两列布局，居中可全屏） */}
      <WorkspaceModalForm
        title={`编辑专属代理端口 — ${editingPort?.deviceName || `设备 #${editingPort?.deviceId ?? ''}`}`}
        open={editPortOpen}
        onOpenChange={setEditPortOpen}
        initialValues={editingPort || undefined}
        grid
        rowProps={{ gutter: 16 }}
        defaultWidth="min(760px, 94vw)"
        allowFullscreen
        onFinish={async (values) => {
          if (!editingPort) return false;
          const mode = values.authMode || 'inherit';
          const authRequired =
            mode === 'no_auth'
              ? false
              : mode === 'inherit'
              ? effectivePolicy?.authMode !== 'no_auth'
              : true;
          await updateProxyPort(editingPort.deviceId, {
            ...values,
            authMode: mode,
            authRequired,
          });
          message.success('专属端口配置已保存');
          setEditPortOpen(false);
          loadMetaAndPorts();
          return true;
        }}
      >
        <ProFormDigit
          name="port"
          label="专属监听端口"
          colProps={{ xs: 24, sm: 12 }}
          rules={[{ required: true, message: '请输入监听端口号' }]}
          min={1024}
          max={65535}
        />
        <ProFormSelect
          name="networkPolicy"
          label="手机蜂窝出网策略"
          colProps={{ xs: 24, sm: 12 }}
          options={NETWORK_POLICY_OPTIONS}
        />
        <ProFormSelect
          name="authMode"
          label="接入鉴权方式"
          colProps={{ xs: 24, sm: 12 }}
          options={PORT_AUTH_MODE_OPTIONS}
        />
        <ProFormSwitch name="enabled" label="启用端口监听" colProps={{ xs: 24, sm: 12 }} />

        <ProFormDependency name={['authMode']}>
          {({ authMode }) =>
            authMode === 'custom_auth' ? (
              <>
                <ProFormText
                  name="username"
                  label="独立认证账号"
                  colProps={{ xs: 24, sm: 12 }}
                  rules={[{ required: true, message: '请填写独立认证账号' }]}
                />
                <ProFormText
                  name="password"
                  label="独立认证密码"
                  colProps={{ xs: 24, sm: 12 }}
                  rules={[{ required: true, message: '请填写独立认证密码' }]}
                  fieldProps={{ className: 'pm-mono' }}
                />
              </>
            ) : null
          }
        </ProFormDependency>

        <ProFormText
          name="ipWhitelist"
          label="单机附加来源 IP 白名单（可选，逗号分隔 IP 或 CIDR）"
          colProps={{ span: 24 }}
          placeholder="留空则仅使用全局策略规则"
        />
      </WorkspaceModalForm>

      {/* 四大专属子面板 */}
      <ProxyPolicyModal
        open={policyModalOpen}
        onOpenChange={setPolicyModalOpen}
        initialPolicy={effectivePolicy}
        onSaved={loadMetaAndPorts}
      />

      <ProxyTestModal
        open={Boolean(testingRecord)}
        record={testingRecord}
        host={host}
        policy={effectivePolicy}
        onClose={() => setTestingRecord(null)}
        onTested={loadMetaAndPorts}
      />

      <ProxyBatchExportModal
        open={exportModalOpen}
        onClose={() => setExportModalOpen(false)}
        ports={ports}
        host={host}
        policy={effectivePolicy}
      />

      <ProxyLogsModal
        open={logsModalOpen}
        onClose={() => setLogsModalOpen(false)}
        ports={ports}
        canManage={access.canManageProxy}
        initialDeviceId={logsDeviceId}
      />

      {workspaceModals}
    </PageContainer>
  );
};

export default ProxyEndpointsPage;
