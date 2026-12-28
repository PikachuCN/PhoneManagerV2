import {
  AppstoreOutlined,
  CopyOutlined,
  DashboardOutlined,
  DatabaseOutlined,
  DeleteOutlined,
  DesktopOutlined,
  FileTextOutlined,
  GlobalOutlined,
  IdcardOutlined,
  KeyOutlined,
  LockOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
  StopOutlined,
  SyncOutlined,
  ThunderboltOutlined,
  UnlockOutlined,
  VideoCameraOutlined,
  WarningOutlined,
  WechatOutlined,
} from '@ant-design/icons';
import { ProCard } from '@ant-design/pro-components';
import { useAccess } from '@umijs/max';
import {
  Alert,
  Button,
  Col,
  Descriptions,
  Empty,
  Input,
  Modal,
  Progress,
  Row,
  Select,
  Space,
  Spin,
  Switch,
  Table,
  Tabs,
  Tag,
  Timeline,
  Typography,
  message,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import React, { useCallback, useEffect, useState } from 'react';
import {
  Bar,
  BarChart,
  CartesianGrid,
  Legend,
  Line,
  LineChart,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts';
import AdaptiveDescriptions from '@/components/Layout/AdaptiveDescriptions';
import DeviceRecordingsTab from './DeviceRecordingsTab';
import OsBadge from './OsBadge';
import type { RemoteOpenOptions } from './RemoteConsoleContent';
import {
  getDeviceAppEvents,
  getDeviceApps,
  getDeviceById,
  getDeviceLogs,
  getDeviceStatusHistory,
  getDeviceTraffic,
  purgeDeviceData,
  queryDeviceApps,
  resetDeviceSecret,
  sendDeviceCommand,
  setDeviceQuotaBypass,
  updateDevice,
  updateEnterprisePolicy,
} from '@/services/device';
import { getProxyOverview, testDeviceProxy } from '@/services/proxy';
import {
  copyText,
  formatBytes,
  formatSizeMB,
  formatTime,
  IP_RISK_COLOR,
  MCMS_STATUS_MAP,
  parseDeviceCustomFields,
} from '@/utils/format';
import { AGENT_PACKAGE } from '@/utils/webadb/deviceInfoCollector';

function parsePolicy(raw: API.EnterprisePolicy | string | undefined): API.EnterprisePolicy {
  if (!raw) return {};
  if (typeof raw === 'string') {
    try {
      return JSON.parse(raw);
    } catch {
      return {};
    }
  }
  return raw;
}

function renderCompactIdentifier(value?: string) {
  const text = (value || '').trim();
  if (!text) return '-';
  const isShortToken = text.length <= 20;
  return (
    <span
      className={isShortToken ? 'pm-mono pm-nowrap-code' : 'pm-mono'}
      style={{
        overflowWrap: isShortToken ? 'normal' : 'break-word',
        wordBreak: isShortToken ? 'keep-all' : 'break-word',
      }}
    >
      {text}
    </span>
  );
}

export interface DeviceDetailContentProps {
  deviceId: number | string;
  activeTab?: string;
  onTabChange?: (tab: string) => void;
  refreshKey?: number;
  onDeviceLoaded?: (device: API.Device) => void;
  onUpdated?: () => void;
  onOpenRemote?: (deviceId: number | string, options?: RemoteOpenOptions) => void;
}

const DeviceDetailContent: React.FC<DeviceDetailContentProps> = ({
  deviceId,
  activeTab,
  onTabChange,
  refreshKey = 0,
  onDeviceLoaded,
  onUpdated,
  onOpenRemote,
}) => {
  const access = useAccess();
  const [internalTab, setInternalTab] = useState('overview');
  const currentTab = activeTab ?? internalTab;

  const [loading, setLoading] = useState(false);
  const [device, setDevice] = useState<API.Device | null>(null);
  const [policy, setPolicy] = useState<API.EnterprisePolicy>({});
  const [policySaving, setPolicySaving] = useState(false);

  const [historyList, setHistoryList] = useState<API.DeviceStatusSnapshot[]>([]);
  const [trafficResp, setTrafficResp] = useState<API.DeviceTrafficResponse | null>(null);
  const [apps, setApps] = useState<API.DeviceApp[]>([]);
  const [appEvents, setAppEvents] = useState<API.DeviceAppEvent[]>([]);
  const [appsLoading, setAppsLoading] = useState(false);

  const [logs, setLogs] = useState<API.DeviceLog[]>([]);
  const [logLevel, setLogLevel] = useState<string>('');
  const [logsLoading, setLogsLoading] = useState(false);

  const [purgeConfirm, setPurgeConfirm] = useState('');
  const [newSecret, setNewSecret] = useState<string>('');
  const [proxyHost, setProxyHost] = useState<string>(() =>
    typeof window !== 'undefined' ? window.location.hostname : '127.0.0.1',
  );
  const [testingProxy, setTestingProxy] = useState(false);
  const [quotaBypassLoading, setQuotaBypassLoading] = useState(false);

  const handleTabChange = (next: string) => {
    if (activeTab === undefined) {
      setInternalTab(next);
    }
    onTabChange?.(next);
  };

  const loadDetail = useCallback(async () => {
    if (!deviceId) return;
    setLoading(true);
    try {
      const dev = await getDeviceById(deviceId);
      setDevice(dev);
      setPolicy(parsePolicy(dev.enterprisePolicy));
      onDeviceLoaded?.(dev);
    } finally {
      setLoading(false);
    }
  }, [deviceId, onDeviceLoaded]);

  const loadCharts = useCallback(async () => {
    if (!deviceId) return;
    const [hist, traf] = await Promise.all([
      getDeviceStatusHistory(deviceId, { hours: 48 }).catch(() => []),
      getDeviceTraffic(deviceId, { days: 30 }).catch(() => null),
    ]);
    setHistoryList(Array.isArray(hist) ? hist : []);
    setTrafficResp(traf);
  }, [deviceId]);

  const loadApps = useCallback(async () => {
    if (!deviceId) return;
    setAppsLoading(true);
    try {
      const [a, e] = await Promise.all([
        getDeviceApps(deviceId).catch(() => []),
        getDeviceAppEvents(deviceId, { page: 1, pageSize: 50 }).catch(() => ({ list: [], total: 0 })),
      ]);
      setApps(Array.isArray(a) ? a : []);
      setAppEvents(Array.isArray(e) ? e : e?.list || []);
    } finally {
      setAppsLoading(false);
    }
  }, [deviceId]);

  const loadLogs = useCallback(
    async (lvl = logLevel) => {
      if (!deviceId) return;
      setLogsLoading(true);
      try {
        const res = await getDeviceLogs(deviceId, {
          page: 1,
          pageSize: 100,
          level: lvl || undefined,
        });
        setLogs(Array.isArray(res) ? res : res?.list || []);
      } finally {
        setLogsLoading(false);
      }
    },
    [deviceId, logLevel],
  );

  useEffect(() => {
    setNewSecret('');
    setPurgeConfirm('');
    loadDetail();
    loadCharts();
    loadApps();
    if (access.canViewProxy) {
      getProxyOverview({ silent: true })
        .then((ov) => {
          if (ov?.publicHost) setProxyHost(ov.publicHost);
        })
        .catch(() => {});
    }
  }, [deviceId, refreshKey, loadDetail, loadCharts, loadApps, access.canViewProxy]);

  const handleQuickTestProxy = async () => {
    if (!device?.id) return;
    setTestingProxy(true);
    try {
      const res = await testDeviceProxy(device.id);
      if (res.success) {
        const ispPart = res.isp ? ` · ${res.isp}` : '';
        const latPart = res.latencyMs != null ? ` · ${res.latencyMs}ms` : '';
        message.success(`4G 出口实测通过：${res.exitIp || '-'}${ispPart}${latPart}`);
        loadDetail();
        onUpdated?.();
      } else {
        message.error(`4G 出口实测失败：${res.error || '设备离线或移动数据未就绪'}`);
      }
    } finally {
      setTestingProxy(false);
    }
  };

  useEffect(() => {
    if (currentTab !== 'logs') return;
    loadLogs();
    const timer = window.setInterval(() => loadLogs(), 5000);
    return () => window.clearInterval(timer);
  }, [currentTab, logLevel, loadLogs]);

  const sendCmd = async (cmd: string, label: string, payload?: Record<string, any>) => {
    if (!deviceId) return;
    await sendDeviceCommand(deviceId, cmd, payload);
    message.success(`已下发「${label}」指令`);
  };

  const handleTogglePolicy = async (key: keyof API.EnterprisePolicy, val: boolean) => {
    if (!deviceId) return;
    const next = { ...policy, [key]: val };
    setPolicySaving(true);
    try {
      await updateEnterprisePolicy(deviceId, next);
      setPolicy(next);
      message.success('企业模式策略已下发');
      onUpdated?.();
    } finally {
      setPolicySaving(false);
    }
  };

  const handlePurge = async () => {
    if (!deviceId) return;
    if (purgeConfirm.trim() !== 'PURGE') {
      message.error('请输入 PURGE 确认清理');
      return;
    }
    await purgeDeviceData(deviceId, 0);
    message.success('该设备的历史遥测、日志与流量记录已清理');
    setPurgeConfirm('');
    loadCharts();
    onUpdated?.();
  };

  const handleRotateSecret = () => {
    if (!deviceId) return;
    Modal.confirm({
      title: '确认重新签发该设备的一机一密密钥？',
      content: '签发后旧密钥立即失效，在线 Agent 需重新通过配机或注入新密钥重连。',
      okButtonProps: { danger: true },
      onOk: async () => {
        const res = await resetDeviceSecret(deviceId);
        setNewSecret(res.deviceSecret);
        message.success('已签发新的设备密钥');
        onUpdated?.();
      },
    });
  };

  const handleQuotaBypass = async (mode: API.DeviceQuotaBypassMode) => {
    if (!deviceId) return;
    setQuotaBypassLoading(true);
    try {
      await setDeviceQuotaBypass(deviceId, mode);
      const labelMap: Record<API.DeviceQuotaBypassMode, string> = {
        today: '已解除今日流量限流（当日内豁免熔断）',
        month: '已解除本月流量限流（当月内豁免熔断）',
        clear: '已恢复流量配额自动熔断保护',
      };
      message.success(labelMap[mode]);
      await Promise.all([loadDetail(), loadCharts()]);
      onUpdated?.();
    } finally {
      setQuotaBypassLoading(false);
    }
  };

  const mcmsMeta = MCMS_STATUS_MAP[device?.mcmsAssetStatus || ''] || {
    text: device?.mcmsAssetStatus || '未同步',
    color: 'default',
  };

  const customFields = parseDeviceCustomFields(device?.customFields);
  const effectiveOwnerName = device?.ownerName?.trim() || device?.mcmsCustodianName?.trim() || '';
  const ownerFromMcms = !device?.ownerName?.trim() && Boolean(device?.mcmsCustodianName?.trim());
  const effectiveAssetCode = device?.assetCode?.trim() || device?.mcmsAssetCode?.trim() || '';

  const trafSummary = trafficResp?.summary;
  const todayAgentBytes = trafSummary?.todayAgentBytes ?? device?.todayAgentBytes ?? 0;
  const todayProxyBytes = trafSummary?.todayProxyBytes ?? device?.todayProxyBytes ?? 0;
  const todayCellularBytes = trafSummary?.todayCellularBytes ?? device?.todayCellularBytes ?? 0;
  const monthAgentBytes = trafSummary?.monthAgentBytes ?? device?.monthAgentBytes ?? 0;
  const monthProxyBytes = trafSummary?.monthProxyBytes ?? device?.monthProxyBytes ?? 0;
  const monthCellularBytes = trafSummary?.monthCellularBytes ?? device?.monthCellularBytes ?? 0;
  const effectiveDailyQuotaMb =
    trafSummary?.effectiveDailyQuotaMb ??
    device?.effectiveDailyQuotaMb ??
    device?.dailyQuotaMb ??
    0;
  const effectiveMonthlyQuotaMb =
    trafSummary?.effectiveMonthlyQuotaMb ??
    device?.effectiveMonthlyQuotaMb ??
    device?.monthlyQuotaMb ??
    0;
  const quotaExceeded = trafSummary?.quotaExceeded ?? device?.quotaExceeded ?? false;
  const quotaReason = trafSummary?.quotaReason || device?.quotaReason || '';
  const quotaBypassPeriod = trafSummary?.quotaBypassPeriod || device?.quotaBypassPeriod || '';

  const buildQuotaBar = (usedBytes: number, quotaMb: number) => {
    if (!quotaMb || quotaMb <= 0) {
      return { enabled: false, percent: 0, strokeColor: '#1677ff', status: 'normal' as const };
    }
    const limitBytes = quotaMb * 1024 * 1024;
    const rawPct = (usedBytes / limitBytes) * 100;
    const percent = Math.min(100, Math.round(rawPct));
    const isOver = rawPct >= 100;
    const isWarn = rawPct >= 80 && !isOver;
    return {
      enabled: true,
      percent,
      strokeColor: isOver ? '#ef4444' : isWarn ? '#f59e0b' : '#1677ff',
      status: isOver ? ('exception' as const) : isWarn ? ('active' as const) : ('normal' as const),
    };
  };

  const todayQuotaUsedBytes = Math.max(todayCellularBytes, todayProxyBytes) || todayAgentBytes;
  const monthQuotaUsedBytes = Math.max(monthCellularBytes, monthProxyBytes) || monthAgentBytes;
  const dailyBar = buildQuotaBar(todayQuotaUsedBytes, effectiveDailyQuotaMb);
  const monthlyBar = buildQuotaBar(monthQuotaUsedBytes, effectiveMonthlyQuotaMb);

  const securityScore = (() => {
    let score = 100;
    if (device?.rootLikely) score -= 40;
    if (device?.screenLockSecure === false) score -= 15;
    if (device?.vpnActive) score -= 10;
    return Math.max(0, score);
  })();

  const statusChartData = historyList.map((h) => ({
    time: formatTime(h.reportTime, 'MM-DD HH:mm'),
    battery: h.batteryLevel,
    signal: h.signalStrength ?? 0,
    memUsed: h.memoryUsedMb ?? 0,
  }));

  const trafficChartData = (trafficResp?.daily || []).map((t) => ({
    date: t.date?.slice(5) || t.date,
    agentMB: Number((((t.agentTxBytes || 0) + (t.agentRxBytes || 0)) / 1024 / 1024).toFixed(2)),
    proxyMB: Number((((t.proxyTxBytes || 0) + (t.proxyRxBytes || 0)) / 1024 / 1024).toFixed(2)),
    cellularMB: Number(((t.agentCellularBytes || 0) / 1024 / 1024).toFixed(2)),
    systemMB: Number((((t.apkDownloadBytes || 0) + (t.logUploadBytes || 0)) / 1024 / 1024).toFixed(2)),
  }));

  const canRemoteWebAdbApps = Boolean(access.can('device:webadb:remote') && onOpenRemote);

  const appColumns: ColumnsType<API.DeviceApp> = [
    { title: '应用名', dataIndex: 'appName', width: 136, ellipsis: true },
    {
      title: '包名',
      dataIndex: 'packageName',
      width: 196,
      ellipsis: true,
      render: (v: string) => (
        <span className="pm-mono" style={{ fontSize: 12 }}>
          {v}
        </span>
      ),
    },
    { title: '版本', dataIndex: 'versionName', width: 88, ellipsis: true },
    {
      title: '类型',
      dataIndex: 'isSystem',
      width: 68,
      render: (v: boolean) =>
        v ? (
          <Tag style={{ marginInlineEnd: 0 }}>系统</Tag>
        ) : (
          <Tag color="blue" style={{ marginInlineEnd: 0 }}>
            第三方
          </Tag>
        ),
    },
    ...(canRemoteWebAdbApps
      ? [
          {
            title: '操作',
            key: 'actions',
            width: 102,
            fixed: 'right' as const,
            align: 'center' as const,
            render: (_: unknown, record: API.DeviceApp) =>
              record.packageName === AGENT_PACKAGE ? (
                <Tag color="purple" style={{ marginInlineEnd: 0 }}>
                  受保护
                </Tag>
              ) : (
                <Button
                  type="link"
                  size="small"
                  style={{ paddingInline: 2 }}
                  onClick={() =>
                    onOpenRemote?.(deviceId, {
                      initialMainTab: 'webadb',
                      initialWebAdbTab: 'apps',
                      targetPackage: record.packageName,
                      autoConnectWebAdb: true,
                    })
                  }
                >
                  WebADB 管控
                </Button>
              ),
          },
        ]
      : []),
  ];

  return (
    <Spin spinning={loading}>
      <Tabs
        activeKey={currentTab}
        onChange={handleTabChange}
        items={[
          {
            key: 'overview',
            label: '档案、合规与企业策略',
            children: (
              <Row gutter={[16, 16]}>
                <Col xs={24} xl={16}>
                  <ProCard
                    title={
                      <Space>
                        <IdcardOutlined style={{ color: '#2563eb' }} />
                        <span>业务归属档案与自定义字段</span>
                      </Space>
                    }
                    bordered
                    style={{ marginBottom: 16 }}
                  >
                    <AdaptiveDescriptions
                      maxColumns={3}
                      twoColMinWidth={580}
                      threeColMinWidth={960}
                      size="small"
                      bordered
                    >
                      <Descriptions.Item label="手机编号">
                        {effectiveAssetCode ? (
                          <Space size={4}>
                            <Tag color="geekblue" className="pm-mono" style={{ marginInlineEnd: 0 }}>
                              {effectiveAssetCode}
                            </Tag>
                            <Button
                              type="text"
                              size="small"
                              style={{ padding: '0 4px', height: 20 }}
                              icon={<CopyOutlined style={{ fontSize: 12 }} />}
                              onClick={() =>
                                copyText(effectiveAssetCode, `已复制手机编号 ${effectiveAssetCode}`)
                              }
                            />
                          </Space>
                        ) : (
                          '-'
                        )}
                      </Descriptions.Item>
                      <Descriptions.Item label="归属人">
                        {effectiveOwnerName ? (
                          <Space size={4} wrap>
                            <span style={{ fontWeight: 500 }}>{effectiveOwnerName}</span>
                            {ownerFromMcms && (
                              <Tag style={{ marginInlineEnd: 0, fontSize: 11 }}>MCMS 保管人</Tag>
                            )}
                          </Space>
                        ) : (
                          '-'
                        )}
                      </Descriptions.Item>
                      <Descriptions.Item label="微信号 / 业务账号">
                        {device?.wechatAccount?.trim() ? (
                          <Space size={4}>
                            <WechatOutlined style={{ color: '#16a34a' }} />
                            <span className="pm-mono">{device.wechatAccount}</span>
                            <Button
                              type="text"
                              size="small"
                              style={{ padding: '0 4px', height: 20 }}
                              icon={<CopyOutlined style={{ fontSize: 12 }} />}
                              onClick={() =>
                                copyText(
                                  device.wechatAccount || '',
                                  `已复制微信号 ${device.wechatAccount}`,
                                )
                              }
                            />
                          </Space>
                        ) : (
                          '-'
                        )}
                      </Descriptions.Item>
                      <Descriptions.Item label="所属分组">
                        {device?.groupName || '未分组'}
                      </Descriptions.Item>
                      <Descriptions.Item label="手机号码">
                        {device?.phoneNumber || '-'}
                      </Descriptions.Item>
                      <Descriptions.Item label="备注说明">
                        <span style={{ overflowWrap: 'anywhere', wordBreak: 'break-word' }}>
                          {device?.remark || '-'}
                        </span>
                      </Descriptions.Item>
                    </AdaptiveDescriptions>

                    {customFields.length > 0 && (
                      <div style={{ marginTop: 12 }}>
                        <div
                          style={{
                            fontSize: 12,
                            color: '#64748b',
                            marginBottom: 8,
                            fontWeight: 500,
                          }}
                        >
                          自定义展示字段（共 {customFields.length} 项，点击可复制内容）：
                        </div>
                        <Space size={[8, 8]} wrap>
                          {customFields.map((cf, idx) => (
                            <Tag
                              key={`${cf.label}-${idx}`}
                              color="blue"
                              style={{
                                cursor: 'pointer',
                                marginInlineEnd: 0,
                                padding: '3px 10px',
                                fontSize: 12,
                              }}
                              onClick={() => copyText(cf.value, `已复制 ${cf.label}：${cf.value}`)}
                            >
                              <span style={{ opacity: 0.78 }}>{cf.label}：</span>
                              <b className="pm-mono">{cf.value}</b>
                            </Tag>
                          ))}
                        </Space>
                      </div>
                    )}
                  </ProCard>

                  <ProCard
                    title={
                      <Space wrap size={8}>
                        <DashboardOutlined style={{ color: '#0284c7' }} />
                        <span>Agent 流量监测与日/月限额熔断保护</span>
                        {quotaExceeded ? (
                          <Tag color="error" icon={<StopOutlined />} style={{ marginInlineEnd: 0 }}>
                            超额熔断中
                          </Tag>
                        ) : quotaBypassPeriod ? (
                          <Tag color="gold" icon={<UnlockOutlined />} style={{ marginInlineEnd: 0 }}>
                            临时解封 ({quotaBypassPeriod})
                          </Tag>
                        ) : (
                          <Tag color="success" style={{ marginInlineEnd: 0 }}>
                            正常
                          </Tag>
                        )}
                      </Space>
                    }
                    bordered
                    style={{ marginBottom: 16 }}
                    headStyle={{ flexWrap: 'wrap', gap: 8 }}
                    extra={
                      access.canEditDevice && (
                        <Space size={6} wrap>
                          <Button
                            size="small"
                            icon={<UnlockOutlined />}
                            loading={quotaBypassLoading}
                            onClick={() => handleQuotaBypass('today')}
                          >
                            解除今日限流
                          </Button>
                          <Button
                            size="small"
                            icon={<UnlockOutlined />}
                            loading={quotaBypassLoading}
                            onClick={() => handleQuotaBypass('month')}
                          >
                            解除本月限流
                          </Button>
                          <Button
                            size="small"
                            danger={Boolean(quotaBypassPeriod)}
                            icon={<StopOutlined />}
                            loading={quotaBypassLoading}
                            onClick={() => handleQuotaBypass('clear')}
                          >
                            恢复限流
                          </Button>
                        </Space>
                      )
                    }
                  >
                    {quotaExceeded && (
                      <Alert
                        type="error"
                        showIcon
                        style={{ marginBottom: 14 }}
                        message="已触发流量超额熔断 · 4G 代理转发与蜂窝 OTA 已自动暂停保护"
                        description={`${
                          quotaReason || '设备流量已达到当前生效的日/月限额'
                        }。管控隧道保持极低频轻量心跳在线，可随时点击右上角「解除今日限流 / 解除本月限流」即时恢复。`}
                      />
                    )}
                    {!quotaExceeded && quotaBypassPeriod && (
                      <Alert
                        type="warning"
                        showIcon
                        style={{ marginBottom: 14 }}
                        message={`当前处于管理员临时解封期（豁免周期：${quotaBypassPeriod}）`}
                        description="该周期内流量超额自动熔断已暂时豁免；如需立即重新启用限流保护，请点击右上角「恢复限流」。"
                      />
                    )}

                    <Row gutter={[16, 16]}>
                      <Col xs={24} md={12}>
                        <div
                          style={{
                            border: '1px solid #e2e8f0',
                            borderRadius: 10,
                            padding: '12px 14px',
                            background: '#f8fafc',
                          }}
                        >
                          <div
                            style={{
                              display: 'flex',
                              justifyContent: 'space-between',
                              alignItems: 'center',
                              marginBottom: 6,
                            }}
                          >
                            <Typography.Text strong>今日流量与日限额</Typography.Text>
                            <Tag color={dailyBar.enabled ? 'blue' : 'default'} style={{ marginInlineEnd: 0 }}>
                              {dailyBar.enabled
                                ? `日限额 ${formatSizeMB(effectiveDailyQuotaMb)}`
                                : '日限额：不限'}
                            </Tag>
                          </div>
                          {dailyBar.enabled ? (
                            <Progress
                              percent={dailyBar.percent}
                              status={quotaExceeded && dailyBar.percent >= 100 ? 'exception' : dailyBar.status}
                              strokeColor={dailyBar.strokeColor}
                              format={(p) =>
                                `${formatBytes(todayQuotaUsedBytes)} / ${formatSizeMB(effectiveDailyQuotaMb)} (${p}%)`
                              }
                            />
                          ) : (
                            <div style={{ fontSize: 12, color: '#64748b', marginBottom: 6 }}>
                              当前未配置日流量上限（可在设备编辑或远程配置中设定）
                            </div>
                          )}
                          <Space size={12} wrap style={{ marginTop: 8, fontSize: 12 }}>
                            <span>
                              <span style={{ color: '#64748b' }}>Agent 总流量：</span>
                              <b className="pm-mono">{formatBytes(todayAgentBytes)}</b>
                            </span>
                            <span>
                              <span style={{ color: '#64748b' }}>4G 代理转发：</span>
                              <b className="pm-mono" style={{ color: '#1677ff' }}>
                                {formatBytes(todayProxyBytes)}
                              </b>
                            </span>
                            <span>
                              <span style={{ color: '#64748b' }}>蜂窝计量：</span>
                              <b className="pm-mono" style={{ color: '#d97706' }}>
                                {formatBytes(todayCellularBytes)}
                              </b>
                            </span>
                          </Space>
                        </div>
                      </Col>

                      <Col xs={24} md={12}>
                        <div
                          style={{
                            border: '1px solid #e2e8f0',
                            borderRadius: 10,
                            padding: '12px 14px',
                            background: '#f8fafc',
                          }}
                        >
                          <div
                            style={{
                              display: 'flex',
                              justifyContent: 'space-between',
                              alignItems: 'center',
                              marginBottom: 6,
                            }}
                          >
                            <Typography.Text strong>本月流量与月限额</Typography.Text>
                            <Tag color={monthlyBar.enabled ? 'purple' : 'default'} style={{ marginInlineEnd: 0 }}>
                              {monthlyBar.enabled
                                ? `月限额 ${formatSizeMB(effectiveMonthlyQuotaMb)}`
                                : '月限额：不限'}
                            </Tag>
                          </div>
                          {monthlyBar.enabled ? (
                            <Progress
                              percent={monthlyBar.percent}
                              status={
                                quotaExceeded && monthlyBar.percent >= 100
                                  ? 'exception'
                                  : monthlyBar.status
                              }
                              strokeColor={monthlyBar.strokeColor}
                              format={(p) =>
                                `${formatBytes(monthQuotaUsedBytes)} / ${formatSizeMB(effectiveMonthlyQuotaMb)} (${p}%)`
                              }
                            />
                          ) : (
                            <div style={{ fontSize: 12, color: '#64748b', marginBottom: 6 }}>
                              当前未配置月流量上限（可在设备编辑或远程配置中设定）
                            </div>
                          )}
                          <Space size={12} wrap style={{ marginTop: 8, fontSize: 12 }}>
                            <span>
                              <span style={{ color: '#64748b' }}>Agent 总流量：</span>
                              <b className="pm-mono">{formatBytes(monthAgentBytes)}</b>
                            </span>
                            <span>
                              <span style={{ color: '#64748b' }}>4G 代理转发：</span>
                              <b className="pm-mono" style={{ color: '#1677ff' }}>
                                {formatBytes(monthProxyBytes)}
                              </b>
                            </span>
                            <span>
                              <span style={{ color: '#64748b' }}>蜂窝计量：</span>
                              <b className="pm-mono" style={{ color: '#d97706' }}>
                                {formatBytes(monthCellularBytes)}
                              </b>
                            </span>
                          </Space>
                        </div>
                      </Col>
                    </Row>

                    <div
                      style={{
                        marginTop: 12,
                        paddingTop: 10,
                        borderTop: '1px dashed #e2e8f0',
                        fontSize: 12,
                        color: '#475569',
                        display: 'flex',
                        flexWrap: 'wrap',
                        gap: 16,
                      }}
                    >
                      <span>
                        近 30 天 Agent 总流量：
                        <b className="pm-mono">{formatBytes(trafSummary?.agentBytes ?? 0)}</b>
                      </span>
                      <span>
                        近 30 天 4G 代理转发：
                        <b className="pm-mono">{formatBytes(trafSummary?.proxyBytes ?? 0)}</b>
                      </span>
                      <span>
                        近 30 天蜂窝计量：
                        <b className="pm-mono">
                          {formatBytes(trafSummary?.agentCellularBytes ?? 0)}
                        </b>
                      </span>
                      <span>
                        近 30 天系统/OTA 开销：
                        <b className="pm-mono">{formatBytes(trafSummary?.systemBytes ?? 0)}</b>
                      </span>
                    </div>
                  </ProCard>

                  <ProCard title="设备硬件与网络档案" bordered style={{ marginBottom: 16 }}>
                    <AdaptiveDescriptions
                      maxColumns={3}
                      twoColMinWidth={580}
                      threeColMinWidth={960}
                      size="small"
                      bordered
                    >
                      <Descriptions.Item label="市场名称 / 型号">
                        {device?.marketName || `${device?.brand || ''} ${device?.model || ''}`.trim() || '-'}
                      </Descriptions.Item>
                      <Descriptions.Item label="所属分组">{device?.groupName || '未分组'}</Descriptions.Item>
                      <Descriptions.Item label="操作系统 / 固件">
                        <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                          <Space size={6} wrap>
                            <OsBadge
                              size="sm"
                              osName={device?.osName}
                              osVersion={device?.osVersion}
                              osBuild={device?.osBuild}
                              androidVersion={device?.androidVersion}
                              sdkInt={device?.sdkInt}
                            />
                            <span style={{ fontSize: 12, color: '#64748b' }}>
                              Android {device?.androidVersion || '-'} (API {device?.sdkInt || '-'})
                            </span>
                          </Space>
                          {device?.osBuild && (
                            <span
                              className="pm-mono"
                              style={{
                                fontSize: 11.5,
                                color: '#64748b',
                                overflowWrap: 'anywhere',
                                wordBreak: 'break-word',
                              }}
                            >
                              {device.osBuild}
                            </span>
                          )}
                        </div>
                      </Descriptions.Item>
                      <Descriptions.Item label="IMEI (卡1)">
                        {renderCompactIdentifier(device?.imei)}
                      </Descriptions.Item>
                      <Descriptions.Item label="IMEI (卡2)">
                        {renderCompactIdentifier(device?.imei2)}
                      </Descriptions.Item>
                      <Descriptions.Item label="序列号 (SN)">
                        {renderCompactIdentifier(device?.serialNumber)}
                      </Descriptions.Item>
                      <Descriptions.Item label="手机号 / 运营商">
                        {device?.phoneNumber || '-'} ({device?.carrier || '-'})
                      </Descriptions.Item>
                      <Descriptions.Item label="RAM / ROM">
                        {formatSizeMB(device?.totalRamMb)} /{' '}
                        {device?.totalStorageGb ? `${device.totalStorageGb} GB` : '-'}
                      </Descriptions.Item>
                      <Descriptions.Item label="Agent 版本 / 升级通道">
                        <Space size={6} wrap>
                          <span style={{ whiteSpace: 'nowrap' }}>v{device?.agentVersionName || '-'}</span>
                          <Select
                            size="small"
                            style={{ width: 112 }}
                            value={device?.agentChannel || 'stable'}
                            disabled={!access.canEditDevice}
                            onChange={async (ch) => {
                              if (!deviceId) return;
                              await updateDevice(deviceId, { agentChannel: ch });
                              message.success(`OTA 通道已切换为 ${ch}`);
                              loadDetail();
                              onUpdated?.();
                            }}
                            options={[
                              { label: 'stable 通道', value: 'stable' },
                              { label: 'beta 通道', value: 'beta' },
                              { label: 'manual 熔断/手动', value: 'manual' },
                            ]}
                          />
                        </Space>
                      </Descriptions.Item>
                      <Descriptions.Item label="本地 WiFi / IP">
                        {device?.wifiSsid || '-'} ({device?.localIp || '-'})
                      </Descriptions.Item>
                      <Descriptions.Item label="远控通道 / 输入法">
                        <Space size={4} wrap>
                          <Tag color={device?.adbdListening ? 'blue' : 'default'} style={{ marginInlineEnd: 0 }}>
                            ADB:{device?.adbdPort || 5555}
                          </Tag>
                          <Tag color={device?.accessibilityEnabled ? 'green' : 'warning'} style={{ marginInlineEnd: 0 }}>
                            无障碍:{device?.accessibilityEnabled ? '已启用' : '未启用'}
                          </Tag>
                          {device?.imeActive ? (
                            <Tag color="cyan" style={{ marginInlineEnd: 0 }}>
                              防风控输入法:已激活
                            </Tag>
                          ) : device?.imeAutoSwitch ? (
                            <Tag color="geekblue" style={{ marginInlineEnd: 0 }}>
                              防风控输入法:自动切换就绪
                            </Tag>
                          ) : device?.imeEnabled ? (
                            <Tag color="blue" style={{ marginInlineEnd: 0 }}>
                              防风控输入法:已启用
                            </Tag>
                          ) : (
                            <Tag style={{ marginInlineEnd: 0 }}>防风控输入法:未启用</Tag>
                          )}
                        </Space>
                      </Descriptions.Item>
                      <Descriptions.Item label="电池 / 温度">
                        {device?.batteryLevel != null ? `${device.batteryLevel}%` : '-'}
                        {device?.isCharging ? ' (充电中)' : ''}
                        {device?.batteryTemp ? ` · ${device.batteryTemp.toFixed(1)}°C` : ''}
                      </Descriptions.Item>
                      <Descriptions.Item label="最新定位" span={3}>
                        <span style={{ overflowWrap: 'anywhere', wordBreak: 'break-word' }}>
                          {device?.locationAddress ||
                            (device?.latitude && device?.longitude
                              ? `${device.latitude}, ${device.longitude}`
                              : '暂无定位记录')}
                        </span>
                      </Descriptions.Item>
                    </AdaptiveDescriptions>
                  </ProCard>

                  <ProCard
                    title={
                      <Space>
                        <GlobalOutlined style={{ color: '#0284c7' }} />
                        <span>出口 IP 与风险画像</span>
                      </Space>
                    }
                    bordered
                    headStyle={{ flexWrap: 'wrap', gap: 8 }}
                    extra={
                      <Button size="small" onClick={() => sendCmd('refresh_ip', '刷新公网IP')}>
                        重新探测 IP
                      </Button>
                    }
                  >
                    <AdaptiveDescriptions
                      maxColumns={3}
                      twoColMinWidth={580}
                      threeColMinWidth={960}
                      size="small"
                      bordered
                    >
                      <Descriptions.Item label="公网出口 IP">
                        {renderCompactIdentifier(device?.publicIp)}
                      </Descriptions.Item>
                      <Descriptions.Item label="归属地 / 运营商">
                        {[device?.publicIpLocation, device?.publicIpIsp].filter(Boolean).join(' · ') || '-'}
                      </Descriptions.Item>
                      <Descriptions.Item label="风险评级">
                        <Tag color={IP_RISK_COLOR[device?.publicIpRiskLevel || 'unknown'] || 'default'}>
                          {device?.publicIpRiskLevel || '待评估'}
                          {device?.publicIpRiskScore != null ? ` (${device.publicIpRiskScore}分)` : ''}
                        </Tag>
                      </Descriptions.Item>
                      <Descriptions.Item label="近30天代理流量" span={2}>
                        {formatBytes(trafficResp?.summary?.proxyBytes ?? 0)}（系统开销:{' '}
                        {formatBytes(trafficResp?.summary?.systemBytes ?? 0)}）
                      </Descriptions.Item>
                      <Descriptions.Item label="专属 4G 代理端口">
                        {device?.proxyPort ? (
                          <Space size={4} wrap>
                            <Tag
                              color={device.proxyPortEnabled ? 'green' : 'default'}
                              className="pm-mono"
                              style={{ marginInlineEnd: 0 }}
                            >
                              :{device.proxyPort}
                            </Tag>
                            <Tag color="blue" style={{ marginInlineEnd: 0 }}>
                              SOCKS5/HTTP
                            </Tag>
                            <Button
                              type="link"
                              size="small"
                              style={{ padding: '0 4px' }}
                              icon={<CopyOutlined />}
                              onClick={() =>
                                copyText(
                                  `${proxyHost}:${device.proxyPort}`,
                                  `已复制专属代理地址 ${proxyHost}:${device.proxyPort}`,
                                )
                              }
                            >
                              复制
                            </Button>
                            <Button
                              type="link"
                              size="small"
                              style={{ padding: '0 4px' }}
                              loading={testingProxy}
                              icon={<ThunderboltOutlined />}
                              onClick={handleQuickTestProxy}
                            >
                              快速实测
                            </Button>
                          </Space>
                        ) : (
                          '未分配'
                        )}
                      </Descriptions.Item>
                    </AdaptiveDescriptions>
                  </ProCard>
                </Col>

                <Col xs={24} xl={8}>
                  <ProCard
                    title={
                      <Space>
                        <DatabaseOutlined style={{ color: '#1677ff' }} />
                        <span>MCMS V5 资产台账</span>
                      </Space>
                    }
                    bordered
                    style={{ marginBottom: 16 }}
                  >
                    {device?.mcmsAssetCode ? (
                      <Descriptions column={1} size="small">
                        <Descriptions.Item label="资产编号">
                          <Tag color="geekblue" className="pm-mono">
                            {device.mcmsAssetCode}
                          </Tag>
                        </Descriptions.Item>
                        <Descriptions.Item label="台账状态">
                          <Tag color={mcmsMeta.color}>{mcmsMeta.text}</Tag>
                        </Descriptions.Item>
                        <Descriptions.Item label="当前保管人">
                          <span style={{ overflowWrap: 'anywhere', wordBreak: 'break-word' }}>
                            {device.mcmsCustodianName || '-'}
                          </span>
                        </Descriptions.Item>
                        <Descriptions.Item label="存放位置">
                          <span style={{ overflowWrap: 'anywhere', wordBreak: 'break-word' }}>
                            {device.mcmsLocation || '-'}
                          </span>
                        </Descriptions.Item>
                        <Descriptions.Item label="最近同步">
                          {formatTime(device.mcmsSyncedAt)}
                        </Descriptions.Item>
                      </Descriptions>
                    ) : (
                      <Empty
                        image={Empty.PRESENTED_IMAGE_SIMPLE}
                        description="尚未匹配到 MCMS V5 手机台账（按 IMEI/SN 自动关联）"
                      />
                    )}
                  </ProCard>

                  <ProCard
                    title={
                      <Space>
                        <SafetyCertificateOutlined style={{ color: '#16a34a' }} />
                        <span>安全合规审计</span>
                      </Space>
                    }
                    bordered
                    style={{ marginBottom: 16 }}
                  >
                    <div style={{ marginBottom: 12 }}>
                      <Progress
                        percent={securityScore}
                        status={securityScore >= 80 ? 'success' : 'exception'}
                        format={(p) => `合规分 ${p}`}
                      />
                    </div>
                    <Space direction="vertical" style={{ width: '100%' }} size={8}>
                      <div
                        style={{
                          display: 'flex',
                          justifyContent: 'space-between',
                          alignItems: 'center',
                          flexWrap: 'wrap',
                          gap: 8,
                        }}
                      >
                        <span>Root 检测</span>
                        <Tag color={device?.rootLikely ? 'red' : 'green'} style={{ marginInlineEnd: 0 }}>
                          {device?.rootLikely ? '疑似已 Root' : '未 Root'}
                        </Tag>
                      </div>
                      <div
                        style={{
                          display: 'flex',
                          justifyContent: 'space-between',
                          alignItems: 'center',
                          flexWrap: 'wrap',
                          gap: 8,
                        }}
                      >
                        <span>锁屏密码保护</span>
                        <Tag color={device?.screenLockSecure ? 'green' : 'warning'} style={{ marginInlineEnd: 0 }}>
                          {device?.screenLockSecure ? '已开启' : '未开启/未知'}
                        </Tag>
                      </div>
                      <div
                        style={{
                          display: 'flex',
                          justifyContent: 'space-between',
                          alignItems: 'center',
                          flexWrap: 'wrap',
                          gap: 8,
                        }}
                      >
                        <span>ADB / VPN 状态</span>
                        <Space size={4} wrap>
                          <Tag color={device?.adbEnabled ? 'blue' : 'default'} style={{ marginInlineEnd: 0 }}>
                            ADB:{device?.adbEnabled ? '开' : '关'}
                          </Tag>
                          <Tag color={device?.vpnActive ? 'orange' : 'default'} style={{ marginInlineEnd: 0 }}>
                            VPN:{device?.vpnActive ? '开' : '关'}
                          </Tag>
                        </Space>
                      </div>
                    </Space>
                  </ProCard>

                  <ProCard
                    title={
                      <span style={{ whiteSpace: 'normal', lineHeight: 1.4 }}>
                        企业模式策略 (Device Owner)
                      </span>
                    }
                    bordered
                    headStyle={{ flexWrap: 'wrap', gap: 8 }}
                    extra={
                      device?.isEnterpriseMode ? (
                        <Tag color="purple" style={{ marginInlineEnd: 0 }}>已激活</Tag>
                      ) : (
                        <Tag color="default" style={{ marginInlineEnd: 0 }}>未激活</Tag>
                      )
                    }
                  >
                    {!device?.isEnterpriseMode && (
                      <Alert
                        type="info"
                        showIcon
                        style={{ marginBottom: 12 }}
                        message="当前为标准托管模式。新购手机可通过「新机配机中心」扫码或 USB 启用 Device Owner 后解锁系统级防卸载策略。"
                      />
                    )}
                    <Space direction="vertical" style={{ width: '100%' }} size={10}>
                      {[
                        { key: 'uninstallBlocked', label: '禁止卸载 Agent 客户端' },
                        { key: 'disallowFactoryReset', label: '禁止恢复出厂设置' },
                        { key: 'disallowInstallUnknownSources', label: '禁止安装未知来源应用' },
                        { key: 'disallowAppsControl', label: '禁止强行停止/清除数据' },
                        { key: 'stayOnWhilePluggedIn', label: '充电时保持屏幕常亮' },
                      ].map((item) => (
                        <div
                          key={item.key}
                          style={{
                            display: 'flex',
                            justifyContent: 'space-between',
                            alignItems: 'center',
                            gap: 8,
                          }}
                        >
                          <span>{item.label}</span>
                          <Switch
                            checked={Boolean(policy[item.key])}
                            loading={policySaving}
                            disabled={!device?.isEnterpriseMode || !access.can('device:enterprise:policy')}
                            onChange={(v) => handleTogglePolicy(item.key, v)}
                          />
                        </div>
                      ))}
                      <Button
                        block
                        danger
                        icon={<LockOutlined />}
                        disabled={!device?.isEnterpriseMode || !access.can('device:enterprise:policy')}
                        onClick={() => sendCmd('lock_screen', '远程立即锁屏')}
                      >
                        企业特权：远程立即锁屏
                      </Button>
                    </Space>
                  </ProCard>
                </Col>
              </Row>
            ),
          },
          {
            key: 'telemetry',
            label: '电量、信号与流量趋势',
            children: (
              <Row gutter={[16, 16]}>
                <Col span={24}>
                  <ProCard title="电量与已用内存 (MB) 趋势" bordered>
                    {statusChartData.length > 0 ? (
                      <div style={{ width: '100%', height: 280 }}>
                        <ResponsiveContainer>
                          <LineChart data={statusChartData}>
                            <CartesianGrid strokeDasharray="3 3" stroke="#e2e8f0" />
                            <XAxis dataKey="time" tick={{ fontSize: 11 }} />
                            <YAxis />
                            <Tooltip />
                            <Legend />
                            <Line
                              type="monotone"
                              dataKey="battery"
                              name="电量 (%)"
                              stroke="#16a34a"
                              strokeWidth={2}
                              dot={false}
                            />
                            <Line
                              type="monotone"
                              dataKey="memUsed"
                              name="内存占用 (MB)"
                              stroke="#7c3aed"
                              strokeWidth={2}
                              dot={false}
                            />
                          </LineChart>
                        </ResponsiveContainer>
                      </div>
                    ) : (
                      <Empty description="暂无时序遥测快照" />
                    )}
                  </ProCard>
                </Col>
                <Col span={24}>
                  <ProCard title="近 30 天单机流量拆分 (MB)" bordered>
                    {trafficChartData.length > 0 ? (
                      <div style={{ width: '100%', height: 280 }}>
                        <ResponsiveContainer>
                          <BarChart data={trafficChartData}>
                            <CartesianGrid strokeDasharray="3 3" stroke="#e2e8f0" />
                            <XAxis dataKey="date" tick={{ fontSize: 11 }} />
                            <YAxis />
                            <Tooltip />
                            <Legend />
                            <Bar dataKey="agentMB" name="Agent 总流量 (MB)" fill="#6366f1" radius={[4, 4, 0, 0]} />
                            <Bar dataKey="proxyMB" name="4G 代理流量 (MB)" fill="#1677ff" radius={[4, 4, 0, 0]} />
                            <Bar dataKey="cellularMB" name="蜂窝计量流量 (MB)" fill="#f59e0b" radius={[4, 4, 0, 0]} />
                            <Bar dataKey="systemMB" name="系统开销 (MB)" fill="#10b981" radius={[4, 4, 0, 0]} />
                          </BarChart>
                        </ResponsiveContainer>
                      </div>
                    ) : (
                      <Empty description="暂无流量统计记录" />
                    )}
                  </ProCard>
                </Col>
              </Row>
            ),
          },
          {
            key: 'apps',
            label: (
              <Space size={4}>
                <AppstoreOutlined />
                <span>已安装应用与审计 ({apps.length})</span>
              </Space>
            ),
            children: (
              <Row gutter={[16, 16]}>
                <Col xs={24} lg={15}>
                  <ProCard
                    title="已安装应用清单"
                    bordered
                    headStyle={{ flexWrap: 'wrap', gap: 8 }}
                    extra={
                      <Space size={6} wrap>
                        {canRemoteWebAdbApps && (
                          <Button
                            size="small"
                            icon={<DesktopOutlined />}
                            onClick={() =>
                              onOpenRemote?.(deviceId, {
                                initialMainTab: 'webadb',
                                initialWebAdbTab: 'apps',
                                autoConnectWebAdb: true,
                              })
                            }
                          >
                            WebADB 应用管理
                          </Button>
                        )}
                        <Button
                          size="small"
                          type="primary"
                          icon={<SyncOutlined />}
                          onClick={async () => {
                            if (!deviceId) return;
                            await queryDeviceApps(deviceId);
                            message.success('已向设备下发「立即拉取应用清单」指令');
                            window.setTimeout(loadApps, 2000);
                          }}
                        >
                          立即拉取
                        </Button>
                        <Button size="small" icon={<ReloadOutlined />} onClick={loadApps}>
                          刷新
                        </Button>
                      </Space>
                    }
                  >
                    <Table<API.DeviceApp>
                      rowKey="packageName"
                      loading={appsLoading}
                      dataSource={apps}
                      size="small"
                      tableLayout="fixed"
                      scroll={{ x: canRemoteWebAdbApps ? 590 : 488 }}
                      pagination={{ pageSize: 15 }}
                      columns={appColumns}
                    />
                  </ProCard>
                </Col>
                <Col xs={24} lg={9}>
                  <ProCard title="应用安装 / 卸载审计时间线" bordered>
                    {appEvents.length > 0 ? (
                      <Timeline
                        items={appEvents.slice(0, 30).map((ev) => ({
                          color:
                            ev.eventType === 'installed'
                              ? 'green'
                              : ev.eventType === 'uninstalled'
                              ? 'red'
                              : 'blue',
                          children: (
                            <div style={{ fontSize: 12 }}>
                              <Space size={6}>
                                <Tag
                                  color={
                                    ev.eventType === 'installed'
                                      ? 'green'
                                      : ev.eventType === 'uninstalled'
                                      ? 'red'
                                      : 'blue'
                                  }
                                >
                                  {ev.eventType === 'installed'
                                    ? '新装'
                                    : ev.eventType === 'uninstalled'
                                    ? '卸载'
                                    : '更新'}
                                </Tag>
                                <b>{ev.appName || ev.packageName}</b>
                              </Space>
                              <div className="pm-mono" style={{ color: '#64748b', overflowWrap: 'anywhere' }}>
                                {ev.packageName}
                              </div>
                              <div style={{ color: '#94a3b8' }}>
                                {ev.oldVersionName ? `${ev.oldVersionName} → ` : ''}
                                {ev.newVersionName || ''} · {formatTime(ev.eventTime)}
                              </div>
                            </div>
                          ),
                        }))}
                      />
                    ) : (
                      <Empty description="暂无应用变更记录" />
                    )}
                  </ProCard>
                </Col>
              </Row>
            ),
          },
          {
            key: 'recordings',
            label: (
              <Space size={4}>
                <VideoCameraOutlined />
                <span>远程录屏档案</span>
              </Space>
            ),
            children: <DeviceRecordingsTab deviceId={deviceId} device={device} />,
          },
          {
            key: 'logs',
            label: (
              <Space size={4}>
                <FileTextOutlined />
                <span>实时运行日志</span>
              </Space>
            ),
            children: (
              <ProCard
                title="Agent 客户端实时上报日志（当前页每 5 秒自动刷新）"
                bordered
                headStyle={{ flexWrap: 'wrap', gap: 8 }}
                extra={
                  <Space wrap>
                    <Select
                      size="small"
                      style={{ width: 115 }}
                      value={logLevel}
                      onChange={setLogLevel}
                      options={[
                        { label: '全部级别', value: '' },
                        { label: 'ERROR', value: 'ERROR' },
                        { label: 'WARN', value: 'WARN' },
                        { label: 'INFO', value: 'INFO' },
                        { label: 'DEBUG', value: 'DEBUG' },
                      ]}
                    />
                    <Button
                      size="small"
                      icon={<ReloadOutlined />}
                      loading={logsLoading}
                      onClick={() => loadLogs()}
                    >
                      立即刷新
                    </Button>
                  </Space>
                }
              >
                <div className="pm-terminal" style={{ height: 'clamp(300px, 50dvh, 520px)' }}>
                  {logs.length === 0
                    ? '暂无客户端上报日志...'
                    : logs
                        .map(
                          (l) =>
                            `[${formatTime(l.logTime, 'MM-DD HH:mm:ss')}] [${l.level}] ${
                              l.tag ? `[${l.tag}] ` : ''
                            }${l.message}`,
                        )
                        .join('\n')}
                </div>
              </ProCard>
            ),
          },
          {
            key: 'danger',
            label: (
              <span style={{ color: '#ef4444' }}>
                <WarningOutlined /> 危险操作
              </span>
            ),
            children: (
              <Row gutter={[16, 16]}>
                <Col xs={24} md={12}>
                  <ProCard title="按设备清理历史数据" bordered>
                    <Alert
                      type="warning"
                      showIcon
                      style={{ marginBottom: 14 }}
                      message="此操作将永久删除该设备的历史遥测快照、设备日志与应用变更流水，但保留设备档案本身。"
                    />
                    <Space.Compact style={{ width: '100%' }}>
                      <Input
                        placeholder="请输入 PURGE 确认"
                        value={purgeConfirm}
                        onChange={(e) => setPurgeConfirm(e.target.value)}
                      />
                      <Button danger icon={<DeleteOutlined />} onClick={handlePurge}>
                        清理历史数据
                      </Button>
                    </Space.Compact>
                  </ProCard>
                </Col>
                <Col xs={24} md={12}>
                  <ProCard title="重新签发一机一密 DeviceSecret" bordered>
                    <Alert
                      type="error"
                      showIcon
                      style={{ marginBottom: 14 }}
                      message="若怀疑设备凭据泄漏，可立即轮换密钥并踢断当前隧道会话。"
                    />
                    <Button danger icon={<KeyOutlined />} onClick={handleRotateSecret}>
                      重新签发设备密钥
                    </Button>
                    {newSecret && (
                      <Alert
                        type="success"
                        style={{ marginTop: 12 }}
                        message="新密钥（仅展示一次，请妥善保存）"
                        description={
                          <Space wrap>
                            <Typography.Text code style={{ wordBreak: 'break-all' }}>
                              {newSecret}
                            </Typography.Text>
                            <Button size="small" onClick={() => copyText(newSecret)}>
                              复制
                            </Button>
                          </Space>
                        }
                      />
                    )}
                  </ProCard>
                </Col>
              </Row>
            ),
          },
        ]}
      />
    </Spin>
  );
};

export default DeviceDetailContent;
