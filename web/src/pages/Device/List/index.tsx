import {
  AppstoreOutlined,
  BellOutlined,
  CopyOutlined,
  DeleteOutlined,
  DesktopOutlined,
  EditOutlined,
  EnvironmentOutlined,
  EyeOutlined,
  GlobalOutlined,
  MergeCellsOutlined,
  MinusCircleOutlined,
  PlusOutlined,
  SafetyCertificateOutlined,
  StopOutlined,
  SwapOutlined,
  ThunderboltOutlined,
  UnlockOutlined,
  UsbOutlined,
  UserOutlined,
  WechatOutlined,
} from '@ant-design/icons';
import {
  PageContainer,
  ProFormDigit,
  ProFormSelect,
  ProFormText,
  ProFormTextArea,
  ProTable,
} from '@ant-design/pro-components';
import type { ActionType, ProColumns } from '@ant-design/pro-components';
import { history, useAccess } from '@umijs/max';
import {
  Alert,
  Badge,
  Button,
  Col,
  Dropdown,
  Form,
  Input,
  Modal,
  Radio,
  Row,
  Select,
  Space,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd';
import React, { useEffect, useMemo, useRef, useState } from 'react';
import { useDeviceWorkspace } from '@/components/Device/DeviceWorkspaceModals';
import WorkspaceModal, { WorkspaceModalForm } from '@/components/Layout/WorkspaceModal';
import { useResponsiveLayout } from '@/hooks/useResponsiveLayout';
import {
  deleteDevice,
  getDeviceById,
  listDevices,
  listDuplicateDevices,
  mergeDeviceFrom,
  reactivateDevice,
  sendBatchDeviceCommand,
  setDeviceQuotaBypass,
  updateDevice,
} from '@/services/device';
import { listDeviceGroups } from '@/services/deviceGroup';
import { assignProxyPorts, getProxyOverview, testDeviceProxy } from '@/services/proxy';
import {
  copyText,
  formatBytes,
  formatRelativeTime,
  formatSizeMB,
  MCMS_STATUS_MAP,
  parseDeviceCustomFields,
  serializeDeviceCustomFields,
} from '@/utils/format';

const DeviceListPage: React.FC = () => {
  const access = useAccess();
  const { unpinTableFixed } = useResponsiveLayout();
  const actionRef = useRef<ActionType>();
  const { openDetail, openRemote, workspaceModals } = useDeviceWorkspace(() => {
    actionRef.current?.reload();
  });
  const [groups, setGroups] = useState<API.DeviceGroup[]>([]);
  const [duplicates, setDuplicates] = useState<API.DuplicateGroup[]>([]);
  const [selectedRowKeys, setSelectedRowKeys] = useState<number[]>([]);

  const [editOpen, setEditOpen] = useState(false);
  const [editingDevice, setEditingDevice] = useState<API.Device | null>(null);
  const [mergeOpen, setMergeOpen] = useState(false);
  const [merging, setMerging] = useState(false);

  const [deleteTarget, setDeleteTarget] = useState<API.Device | null>(null);
  const [deleteMode, setDeleteMode] = useState<'disable' | 'permanent'>('disable');
  const [deleteConfirmText, setDeleteConfirmText] = useState('');
  const [deleting, setDeleting] = useState(false);

  const [batchGroupOpen, setBatchGroupOpen] = useState(false);
  const [targetGroupId, setTargetGroupId] = useState<number | undefined>();
  const [proxyHost, setProxyHost] = useState<string>(() =>
    typeof window !== 'undefined' ? window.location.hostname : '127.0.0.1',
  );
  const [testingProxyId, setTestingProxyId] = useState<number | null>(null);
  const [quotaBypassingId, setQuotaBypassingId] = useState<number | null>(null);

  const handleQuotaBypass = async (record: API.Device, mode: API.DeviceQuotaBypassMode) => {
    setQuotaBypassingId(record.id);
    try {
      await setDeviceQuotaBypass(record.id, mode);
      const labelMap: Record<API.DeviceQuotaBypassMode, string> = {
        today: '已解除今日流量限流（当日内豁免熔断）',
        month: '已解除本月流量限流（当月内豁免熔断）',
        clear: '已恢复流量配额自动熔断保护',
      };
      message.success(`${record.name || `设备 #${record.id}`}：${labelMap[mode]}`);
      actionRef.current?.reload();
    } finally {
      setQuotaBypassingId(null);
    }
  };

  const editInitialValues = useMemo(() => {
    if (!editingDevice) return undefined;
    return {
      ...editingDevice,
      dailyQuotaMb: editingDevice.dailyQuotaMb ?? 0,
      monthlyQuotaMb: editingDevice.monthlyQuotaMb ?? 0,
      customFieldList: parseDeviceCustomFields(editingDevice.customFields),
    };
  }, [editingDevice]);

  const loadMeta = async () => {
    try {
      const [gList, dupList, ov] = await Promise.all([
        listDeviceGroups().catch(() => []),
        listDuplicateDevices().catch(() => []),
        access.canViewProxy ? getProxyOverview({ silent: true }).catch(() => null) : Promise.resolve(null),
      ]);
      setGroups(Array.isArray(gList) ? gList : []);
      setDuplicates(Array.isArray(dupList) ? dupList : []);
      if (ov?.publicHost) {
        setProxyHost(ov.publicHost);
      }
    } catch {}
  };

  const handleQuickTestProxy = async (record: API.Device) => {
    setTestingProxyId(record.id);
    try {
      const res = await testDeviceProxy(record.id);
      if (res.success) {
        const ispPart = res.isp ? ` · ${res.isp}` : '';
        const latPart = res.latencyMs != null ? ` · ${res.latencyMs}ms` : '';
        message.success(`4G 出口实测通过：${res.exitIp || '-'}${ispPart}${latPart}`);
        actionRef.current?.reload();
      } else {
        message.error(`4G 出口实测失败：${res.error || '设备离线或移动数据未就绪'}`);
      }
    } finally {
      setTestingProxyId(null);
    }
  };

  useEffect(() => {
    loadMeta();
  }, []);

  const openEditModal = async (record: API.Device) => {
    const fresh = await getDeviceById(record.id);
    setEditingDevice(fresh);
    setEditOpen(true);
  };

  const handleBatchCommand = async (cmd: string, label: string) => {
    if (selectedRowKeys.length === 0) return;
    await sendBatchDeviceCommand(selectedRowKeys, cmd);
    message.success(`已向 ${selectedRowKeys.length} 台设备下发「${label}」指令`);
    setSelectedRowKeys([]);
  };

  const handleBatchAssignGroup = async () => {
    if (!targetGroupId || selectedRowKeys.length === 0) {
      message.warning('请选择目标分组');
      return;
    }
    await sendBatchDeviceCommand(selectedRowKeys, 'assign_group', undefined, targetGroupId);
    message.success(`已将 ${selectedRowKeys.length} 台设备分配至新分组`);
    setBatchGroupOpen(false);
    setTargetGroupId(undefined);
    setSelectedRowKeys([]);
    actionRef.current?.reload();
  };

  const handleBatchAssignProxy = async () => {
    if (selectedRowKeys.length === 0) return;
    await assignProxyPorts({ deviceIds: selectedRowKeys, enabled: true });
    message.success(`已为 ${selectedRowKeys.length} 台设备批量分配专属 SOCKS5 代理端口`);
    setSelectedRowKeys([]);
    actionRef.current?.reload();
  };

  const handleConfirmDelete = async () => {
    if (!deleteTarget) return;
    if (deleteMode === 'permanent' && deleteConfirmText.trim() !== 'DELETE') {
      message.error('永久删除必须完整输入 DELETE 进行确认');
      return;
    }
    setDeleting(true);
    try {
      await deleteDevice(deleteTarget.id, deleteMode === 'permanent');
      message.success(deleteMode === 'permanent' ? '设备及关联数据已永久删除' : '设备已停用');
      setDeleteTarget(null);
      setDeleteMode('disable');
      setDeleteConfirmText('');
      actionRef.current?.reload();
    } finally {
      setDeleting(false);
    }
  };

  const handleMerge = async (winnerId: number, loserId: number) => {
    setMerging(true);
    try {
      await mergeDeviceFrom(winnerId, loserId);
      message.success('重复设备合并成功');
      await loadMeta();
      actionRef.current?.reload();
    } finally {
      setMerging(false);
    }
  };

  const groupValueEnum = groups.reduce<Record<string, { text: string }>>((acc, g) => {
    acc[String(g.id)] = { text: g.name };
    return acc;
  }, {});

  const columns: ProColumns<API.Device>[] = [
    {
      title: '关键词',
      dataIndex: 'keyword',
      hideInTable: true,
      fieldProps: { placeholder: '名称 / 手机编号 / 归属人 / 微信号 / UUID / IMEI / SN' },
    },
    {
      title: '设备名称 / 标识',
      dataIndex: 'name',
      width: 216,
      fixed: unpinTableFixed ? undefined : 'left',
      search: false,
      render: (_, r) => {
        const displayName = r.name || r.marketName || r.model || `设备 #${r.id}`;
        const modelText = r.marketName || `${r.brand || ''} ${r.model || ''}`.trim() || '-';
        return (
          <div style={{ minWidth: 0, maxWidth: 196 }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: 6, minWidth: 0 }}>
              <Badge status={r.isOnline ? 'success' : 'default'} style={{ flexShrink: 0 }} />
              <Tooltip title={displayName}>
                <a
                  style={{
                    fontWeight: 600,
                    overflow: 'hidden',
                    textOverflow: 'ellipsis',
                    whiteSpace: 'nowrap',
                    minWidth: 0,
                    flex: '0 1 auto',
                  }}
                  onClick={() => openDetail(r.id)}
                >
                  {displayName}
                </a>
              </Tooltip>
              {r.isEnterpriseMode && (
                <Tooltip title="企业专机模式 (Device Owner)">
                  <Tag
                    color="purple"
                    icon={<SafetyCertificateOutlined />}
                    style={{ marginInlineEnd: 0, flexShrink: 0 }}
                  >
                    DO
                  </Tag>
                </Tooltip>
              )}
            </div>
            <div
              style={{
                fontSize: 12,
                color: '#64748b',
                marginTop: 2,
                display: 'flex',
                alignItems: 'center',
                gap: 6,
                minWidth: 0,
              }}
            >
              <span
                title={modelText}
                style={{
                  overflow: 'hidden',
                  textOverflow: 'ellipsis',
                  whiteSpace: 'nowrap',
                  minWidth: 0,
                }}
              >
                {modelText}
              </span>
              {(r.mcmsAssetCode || r.assetCode) && (
                <Tag color="geekblue" style={{ marginInlineEnd: 0, fontSize: 11, flexShrink: 0 }}>
                  {r.mcmsAssetCode || r.assetCode}
                </Tag>
              )}
            </div>
          </div>
        );
      },
    },
    {
      title: '状态',
      dataIndex: 'status',
      width: 78,
      valueType: 'select',
      valueEnum: {
        active: { text: '在役', status: 'Success' },
        disabled: { text: '已停用', status: 'Default' },
        all: { text: '全部' },
      },
      render: (_, r) =>
        r.status < 0 ? <Tag color="default">已停用</Tag> : <Tag color="green">在役</Tag>,
    },
    {
      title: '在线态',
      dataIndex: 'online',
      hideInTable: true,
      valueType: 'select',
      valueEnum: { true: { text: '在线' }, false: { text: '离线' } },
    },
    {
      title: '企业模式',
      dataIndex: 'enterpriseMode',
      hideInTable: true,
      valueType: 'select',
      valueEnum: { true: { text: '企业专机 (DO)' }, false: { text: '标准模式' } },
    },
    {
      title: '分组',
      dataIndex: 'groupId',
      width: 108,
      valueType: 'select',
      valueEnum: groupValueEnum,
      render: (_, r) =>
        r.groupName ? (
          <Tag color="blue" className="pm-tag-ellipsis" style={{ maxWidth: 92, marginInlineEnd: 0 }}>
            {r.groupName}
          </Tag>
        ) : (
          <Tag style={{ marginInlineEnd: 0 }}>未分组</Tag>
        ),
    },
    {
      title: '归属人 / 微信号',
      dataIndex: 'ownerName',
      width: 162,
      search: false,
      render: (_, r) => {
        const effectiveOwner = r.ownerName?.trim() || r.mcmsCustodianName?.trim() || '';
        const fromMcms = !r.ownerName?.trim() && Boolean(r.mcmsCustodianName?.trim());
        const wechat = r.wechatAccount?.trim() || '';
        const customList = parseDeviceCustomFields(r.customFields);

        if (!effectiveOwner && !wechat && customList.length === 0) {
          return <Typography.Text type="secondary">未登记</Typography.Text>;
        }
        return (
          <div style={{ fontSize: 12, minWidth: 0 }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: 4, minWidth: 0 }}>
              <UserOutlined style={{ color: '#64748b', flexShrink: 0 }} />
              <Tooltip
                title={
                  fromMcms
                    ? `${effectiveOwner}（兼容显示 MCMS 保管人）`
                    : effectiveOwner || '未填写归属人'
                }
              >
                <span
                  style={{
                    fontWeight: effectiveOwner ? 500 : 400,
                    color: effectiveOwner ? '#0f172a' : '#94a3b8',
                    overflow: 'hidden',
                    textOverflow: 'ellipsis',
                    whiteSpace: 'nowrap',
                  }}
                >
                  {effectiveOwner || '-'}
                </span>
              </Tooltip>
              {fromMcms && (
                <Tag
                  style={{
                    marginInlineEnd: 0,
                    fontSize: 10,
                    lineHeight: '16px',
                    padding: '0 4px',
                    flexShrink: 0,
                  }}
                >
                  MCMS
                </Tag>
              )}
            </div>
            {wechat && (
              <div
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  gap: 4,
                  marginTop: 2,
                  color: '#15803d',
                  minWidth: 0,
                }}
              >
                <WechatOutlined style={{ flexShrink: 0 }} />
                <Tooltip title={`微信号/业务账号：${wechat}（点击复制）`}>
                  <span
                    className="pm-mono"
                    style={{
                      cursor: 'pointer',
                      overflow: 'hidden',
                      textOverflow: 'ellipsis',
                      whiteSpace: 'nowrap',
                    }}
                    onClick={() => copyText(wechat, `已复制微信号 ${wechat}`)}
                  >
                    {wechat}
                  </span>
                </Tooltip>
              </div>
            )}
            {customList.length > 0 && (
              <Tooltip
                title={
                  <div>
                    {customList.map((cf, idx) => (
                      <div key={idx}>
                        {cf.label}：{cf.value}
                      </div>
                    ))}
                  </div>
                }
              >
                <Tag
                  style={{
                    marginTop: 2,
                    marginInlineEnd: 0,
                    fontSize: 10,
                    lineHeight: '16px',
                  }}
                >
                  +{customList.length} 项自定义字段
                </Tag>
              </Tooltip>
            )}
          </div>
        );
      },
    },
    {
      title: '今日 / 本月流量',
      width: 196,
      search: false,
      render: (_, r) => {
        const todayMetered = Math.max(r.todayCellularBytes || 0, r.todayProxyBytes || 0);
        const todayMain = (r.todayAgentBytes || 0) > 0 ? r.todayAgentBytes || 0 : todayMetered;
        const monthMetered = Math.max(r.monthCellularBytes || 0, r.monthProxyBytes || 0);
        const monthMain = (r.monthAgentBytes || 0) > 0 ? r.monthAgentBytes || 0 : monthMetered;
        const dailyLimit = r.effectiveDailyQuotaMb ?? r.dailyQuotaMb ?? 0;
        const monthLimit = r.effectiveMonthlyQuotaMb ?? r.monthlyQuotaMb ?? 0;

        const quotaMenuItems = [
          {
            key: 'bypass-today',
            label: '解除今日限流',
            icon: <UnlockOutlined />,
            disabled: !access.canEditDevice,
            onClick: () => handleQuotaBypass(r, 'today'),
          },
          {
            key: 'bypass-month',
            label: '解除本月限流',
            icon: <UnlockOutlined />,
            disabled: !access.canEditDevice,
            onClick: () => handleQuotaBypass(r, 'month'),
          },
          {
            key: 'bypass-clear',
            label: '恢复限流',
            icon: <StopOutlined />,
            disabled: !access.canEditDevice,
            onClick: () => handleQuotaBypass(r, 'clear'),
          },
        ];

        return (
          <div style={{ fontSize: 12, minWidth: 0 }}>
            <Tooltip
              title={
                <div style={{ fontSize: 12 }}>
                  <div>
                    <b>今日</b>：Agent 总 {formatBytes(r.todayAgentBytes ?? 0)} / 4G 代理{' '}
                    {formatBytes(r.todayProxyBytes ?? 0)} / 蜂窝{' '}
                    {formatBytes(r.todayCellularBytes ?? 0)}
                    {dailyLimit > 0 ? `（限额 ${formatSizeMB(dailyLimit)}）` : '（不限额）'}
                  </div>
                  <div style={{ marginTop: 4 }}>
                    <b>本月</b>：Agent 总 {formatBytes(r.monthAgentBytes ?? 0)} / 4G 代理{' '}
                    {formatBytes(r.monthProxyBytes ?? 0)} / 蜂窝{' '}
                    {formatBytes(r.monthCellularBytes ?? 0)}
                    {monthLimit > 0 ? `（限额 ${formatSizeMB(monthLimit)}）` : '（不限额）'}
                  </div>
                  {r.quotaBypassPeriod && (
                    <div style={{ marginTop: 4, color: '#fde68a' }}>
                      当前临时解封周期：{r.quotaBypassPeriod}
                    </div>
                  )}
                  {r.quotaReason && (
                    <div style={{ marginTop: 4, color: '#fca5a5' }}>熔断原因：{r.quotaReason}</div>
                  )}
                </div>
              }
            >
              <div>
                <div>
                  <span style={{ color: '#64748b' }}>今日 </span>
                  <b className="pm-mono">{formatBytes(todayMain)}</b>
                  {dailyLimit > 0 && (
                    <span style={{ color: '#94a3b8' }}> / {formatSizeMB(dailyLimit)}</span>
                  )}
                </div>
                <div style={{ color: '#475569' }}>
                  <span style={{ color: '#64748b' }}>本月 </span>
                  <span className="pm-mono">{formatBytes(monthMain)}</span>
                  {monthLimit > 0 && (
                    <span style={{ color: '#94a3b8' }}> / {formatSizeMB(monthLimit)}</span>
                  )}
                </div>
              </div>
            </Tooltip>
            {(r.quotaExceeded || r.quotaBypassPeriod) && (
              <Space size={4} wrap style={{ marginTop: 3 }}>
                {r.quotaExceeded ? (
                  <Tooltip title={r.quotaReason || '已达日/月流量上限，4G 代理已自动暂停保护'}>
                    <Tag color="error" icon={<StopOutlined />} style={{ marginInlineEnd: 0 }}>
                      超额熔断
                    </Tag>
                  </Tooltip>
                ) : (
                  <Tag color="gold" icon={<UnlockOutlined />} style={{ marginInlineEnd: 0 }}>
                    已解封({r.quotaBypassPeriod})
                  </Tag>
                )}
                {access.canEditDevice && (
                  <Dropdown menu={{ items: quotaMenuItems }} trigger={['click']}>
                    <Button
                      type="link"
                      size="small"
                      loading={quotaBypassingId === r.id}
                      style={{ padding: 0, height: 20, fontSize: 12 }}
                    >
                      解封/恢复
                    </Button>
                  </Dropdown>
                )}
              </Space>
            )}
          </div>
        );
      },
    },
    {
      title: '网络与 4G 代理',
      dataIndex: 'publicIp',
      width: 205,
      search: false,
      render: (_, r) => (
        <div style={{ fontSize: 12, minWidth: 0 }}>
          <Space size={4} wrap>
            {r.cellularReady ? (
              <Tag color="cyan" style={{ marginInlineEnd: 0 }}>
                4G就绪
              </Tag>
            ) : (
              <Tag style={{ marginInlineEnd: 0 }}>无蜂窝</Tag>
            )}
            {r.proxyPort ? (
              <Space size={2}>
                <Tag
                  color={r.proxyPortEnabled ? 'green' : 'default'}
                  className="pm-mono"
                  style={{ marginInlineEnd: 0 }}
                >
                  :{r.proxyPort}
                </Tag>
                <Tooltip title={`一键复制代理地址 (${proxyHost}:${r.proxyPort})`}>
                  <Button
                    type="text"
                    size="small"
                    style={{ padding: '0 4px', height: 20 }}
                    icon={<CopyOutlined style={{ fontSize: 12, color: '#1677ff' }} />}
                    onClick={() =>
                      copyText(
                        `${proxyHost}:${r.proxyPort}`,
                        `已复制代理地址 ${proxyHost}:${r.proxyPort}`,
                      )
                    }
                  />
                </Tooltip>
                <Tooltip title="⚡ 快速实测 4G 出口">
                  <Button
                    type="text"
                    size="small"
                    style={{ padding: '0 4px', height: 20 }}
                    loading={testingProxyId === r.id}
                    icon={<ThunderboltOutlined style={{ fontSize: 12, color: '#16a34a' }} />}
                    onClick={() => handleQuickTestProxy(r)}
                  />
                </Tooltip>
              </Space>
            ) : null}
          </Space>
          <div style={{ color: '#475569', marginTop: 2 }} className="pm-mono pm-nowrap-code">
            {r.publicIp || '-'}
          </div>
          {r.publicIpLocation && (
            <div
              title={r.publicIpLocation}
              style={{
                color: '#94a3b8',
                fontSize: 11,
                overflow: 'hidden',
                textOverflow: 'ellipsis',
                whiteSpace: 'nowrap',
              }}
            >
              {r.publicIpLocation}
            </div>
          )}
        </div>
      ),
    },
    {
      title: '电量 / 内存 / Agent',
      width: 152,
      search: false,
      render: (_, r) => (
        <div style={{ fontSize: 12 }}>
          <div>
            电量: <b>{r.batteryLevel != null ? `${r.batteryLevel}%` : '-'}</b>
            {r.isCharging ? ' ⚡' : ''}
          </div>
          <div style={{ color: '#64748b' }}>
            v{r.agentVersionName || '-'}
            {r.memoryUsedMb ? ` · ${r.memoryUsedMb}MB` : ''}
            {r.agentChannel === 'manual' && (
              <Tag color="orange" style={{ marginLeft: 4, fontSize: 10 }}>
                手动/熔断
              </Tag>
            )}
          </div>
        </div>
      ),
    },
    {
      title: 'MCMS 资产台账',
      dataIndex: 'mcmsStatus',
      width: 132,
      valueType: 'select',
      valueEnum: {
        unbound: { text: '未关联台账' },
        in_use: { text: '在用领用' },
        in_stock: { text: '在库闲置' },
        repairing: { text: '维修中' },
        lost: { text: '已遗失' },
      },
      render: (_, r) => {
        if (!r.mcmsAssetCode) return <Typography.Text type="secondary">未关联</Typography.Text>;
        const st = MCMS_STATUS_MAP[r.mcmsAssetStatus || ''] || {
          text: r.mcmsAssetStatus || '-',
          color: 'default',
        };
        return (
          <div style={{ fontSize: 12, minWidth: 0 }}>
            <Tag color={st.color} style={{ marginInlineEnd: 0 }}>
              {st.text}
            </Tag>
            <div
              title={r.mcmsCustodianName || '无保管人'}
              style={{
                color: '#64748b',
                marginTop: 2,
                overflow: 'hidden',
                textOverflow: 'ellipsis',
                whiteSpace: 'nowrap',
              }}
            >
              {r.mcmsCustodianName || '无保管人'}
            </div>
          </div>
        );
      },
    },
    {
      title: '远程通道',
      width: 118,
      search: false,
      render: (_, r) => (
        <Space size={4} wrap>
          <Tag color={r.adbdListening ? 'blue' : 'default'} style={{ marginInlineEnd: 0 }}>
            ADB:{r.adbdPort || 5555}
          </Tag>
          {r.accessibilityEnabled && (
            <Tag color="green" style={{ marginInlineEnd: 0 }}>
              无障碍
            </Tag>
          )}
        </Space>
      ),
    },
    {
      title: '最近心跳',
      dataIndex: 'lastHeartbeatAt',
      width: 102,
      search: false,
      render: (_, r) => (
        <Tooltip title={r.lastHeartbeatAt || '-'}>
          <span style={{ fontSize: 12, color: '#64748b', whiteSpace: 'nowrap' }}>
            {formatRelativeTime(r.lastHeartbeatAt)}
          </span>
        </Tooltip>
      ),
    },
    {
      title: '操作',
      valueType: 'option',
      width: 176,
      fixed: unpinTableFixed ? undefined : 'right',
      render: (_, r) => [
        <Space key="ops" size={2}>
          <Button
            type="link"
            size="small"
            style={{ paddingInline: 2 }}
            icon={<EyeOutlined />}
            onClick={() => openDetail(r.id)}
          >
            详情
          </Button>
          {access.canRemoteControl && (
            <Button
              type="link"
              size="small"
              style={{ paddingInline: 2 }}
              icon={<DesktopOutlined />}
              onClick={() => openRemote(r.id)}
            >
              远控
            </Button>
          )}
          <Dropdown
            menu={{
              items: [
                {
                  key: 'edit',
                  label: '编辑信息',
                  icon: <EditOutlined />,
                  disabled: !access.canEditDevice,
                  onClick: () => openEditModal(r),
                },
                {
                  type: 'divider' as const,
                },
                {
                  key: 'quota-bypass-today',
                  label: '解除今日限流',
                  icon: <UnlockOutlined />,
                  disabled: !access.canEditDevice,
                  onClick: () => handleQuotaBypass(r, 'today'),
                },
                {
                  key: 'quota-bypass-month',
                  label: '解除本月限流',
                  icon: <UnlockOutlined />,
                  disabled: !access.canEditDevice,
                  onClick: () => handleQuotaBypass(r, 'month'),
                },
                {
                  key: 'quota-bypass-clear',
                  label: '恢复限流',
                  icon: <StopOutlined />,
                  disabled: !access.canEditDevice,
                  onClick: () => handleQuotaBypass(r, 'clear'),
                },
                {
                  type: 'divider' as const,
                },
                ...(r.status < 0
                  ? [
                      {
                        key: 'reactivate',
                        label: '重新启用设备',
                        onClick: async () => {
                          await reactivateDevice(r.id);
                          message.success('设备已重新启用');
                          actionRef.current?.reload();
                        },
                      },
                    ]
                  : []),
                {
                  key: 'delete',
                  label: '停用 / 删除',
                  icon: <DeleteOutlined />,
                  danger: true,
                  disabled: !access.canDeleteDevice,
                  onClick: () => {
                    setDeleteTarget(r);
                    setDeleteMode('disable');
                    setDeleteConfirmText('');
                  },
                },
              ],
            }}
          >
            <Button type="link" size="small" style={{ paddingInline: 2 }}>
              更多
            </Button>
          </Dropdown>
        </Space>,
      ],
    },
  ];

  return (
    <PageContainer title="业务手机列表">
      {duplicates.length > 0 && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          message={`检测到 ${duplicates.length} 组疑似重复设备（IMEI 或序列号相同）`}
          description="建议合并重复记录以保留最新在线通道及历史流量数据。"
          action={
            <Button
              size="small"
              type="primary"
              icon={<MergeCellsOutlined />}
              onClick={() => setMergeOpen(true)}
            >
              查看并合并
            </Button>
          }
        />
      )}

      <ProTable<API.Device>
        actionRef={actionRef}
        rowKey="id"
        size="middle"
        scroll={{ x: 1680 }}
        search={{ defaultCollapsed: true, labelWidth: 'auto' }}
        rowSelection={{
          selectedRowKeys,
          onChange: (keys) => setSelectedRowKeys(keys as number[]),
        }}
        tableAlertRender={({ selectedRowKeys: keys, onCleanSelected }) => (
          <Space size={12}>
            <span>
              已选择 <b>{keys.length}</b> 台设备
            </span>
            <a onClick={onCleanSelected}>取消选择</a>
          </Space>
        )}
        tableAlertOptionRender={() => (
          <Space size={8} wrap>
            <Button size="small" icon={<BellOutlined />} onClick={() => handleBatchCommand('ring', '响铃找机')}>
              批量响铃
            </Button>
            <Button
              size="small"
              icon={<EnvironmentOutlined />}
              onClick={() => handleBatchCommand('locate', '精确定位')}
            >
              精确定位
            </Button>
            <Button
              size="small"
              icon={<GlobalOutlined />}
              onClick={() => handleBatchCommand('refresh_ip', '刷新公网IP')}
            >
              刷新公网IP
            </Button>
            {access.canEditDevice && (
              <Button size="small" icon={<SwapOutlined />} onClick={() => setBatchGroupOpen(true)}>
                分配分组
              </Button>
            )}
            {access.canManageProxy && (
              <Button size="small" type="primary" onClick={handleBatchAssignProxy}>
                批量开专属代理端口
              </Button>
            )}
          </Space>
        )}
        toolBarRender={() => [
          <Button
            key="wall"
            icon={<AppstoreOutlined />}
            onClick={() => history.push('/devices/wall')}
          >
            仿真设备墙
          </Button>,
          access.canProvision && (
            <Button
              key="provision"
              type="primary"
              icon={<UsbOutlined />}
              onClick={() => history.push('/devices/provision')}
            >
              USB / 二维码新机配机
            </Button>
          ),
        ]}
        request={async (params) => {
          const { current, pageSize, ...rest } = params;
          const res = await listDevices({
            page: current || 1,
            pageSize: pageSize || 20,
            ...rest,
          });
          const items = Array.isArray(res) ? res : res?.list || [];
          const total = Array.isArray(res) ? res.length : res?.total ?? items.length;
          return { data: items, total, success: true };
        }}
        columns={columns}
        pagination={{ defaultPageSize: 20, showSizeChanger: true }}
      />

      <WorkspaceModalForm
        title={`编辑设备信息${editingDevice ? ` (#${editingDevice.id})` : ''}`}
        open={editOpen}
        onOpenChange={(nextOpen) => {
          setEditOpen(nextOpen);
          if (!nextOpen) {
            setEditingDevice(null);
          }
        }}
        initialValues={editInitialValues}
        modalProps={{ destroyOnClose: true }}
        grid
        rowProps={{ gutter: 16 }}
        defaultWidth="min(820px, 94vw)"
        allowFullscreen
        onFinish={async (values) => {
          if (!editingDevice) return false;
          const { customFieldList, ...rest } = values;
          await updateDevice(editingDevice.id, {
            ...rest,
            dailyQuotaMb: Number(rest.dailyQuotaMb ?? 0),
            monthlyQuotaMb: Number(rest.monthlyQuotaMb ?? 0),
            customFields: serializeDeviceCustomFields(customFieldList),
          });
          message.success('设备信息已保存，将在下一次心跳热同步至手机');
          setEditOpen(false);
          setEditingDevice(null);
          actionRef.current?.reload();
          return true;
        }}
      >
        <ProFormText
          name="name"
          label="设备名称"
          colProps={{ xs: 24, sm: 12 }}
          rules={[{ required: true }]}
        />
        <ProFormSelect
          name="groupId"
          label="所属分组"
          colProps={{ xs: 24, sm: 12 }}
          options={groups.map((g) => ({ label: g.name, value: g.id }))}
        />
        <ProFormText
          name="assetCode"
          label="手机编号"
          placeholder="例如 SJ-2026-001"
          colProps={{ xs: 24, sm: 12 }}
        />
        <ProFormText name="phoneNumber" label="手机号码" colProps={{ xs: 24, sm: 12 }} />
        <ProFormText
          name="ownerName"
          label="归属人"
          placeholder="为空时兼容显示 MCMS 保管人"
          colProps={{ xs: 24, sm: 12 }}
        />
        <ProFormText
          name="wechatAccount"
          label="微信号 / 业务账号"
          placeholder="主微信号或主业务账号"
          colProps={{ xs: 24, sm: 12 }}
        />
        <ProFormDigit
          name="dailyQuotaMb"
          label="日流量上限 (MB)"
          tooltip="单机覆盖日流量上限，0 表示跟随全局/分组远程配置默认日限额"
          colProps={{ xs: 24, sm: 12 }}
          min={0}
          fieldProps={{ precision: 0 }}
        />
        <ProFormDigit
          name="monthlyQuotaMb"
          label="月流量上限 (MB)"
          tooltip="单机覆盖月流量上限，0 表示跟随全局/分组远程配置默认月限额"
          colProps={{ xs: 24, sm: 12 }}
          min={0}
          fieldProps={{ precision: 0 }}
        />
        <ProFormSelect
          name="agentChannel"
          label="OTA 升级通道"
          colProps={{ xs: 24, sm: 12 }}
          options={[
            { label: 'stable (正式版)', value: 'stable' },
            { label: 'beta (灰度版)', value: 'beta' },
            { label: 'manual (仅手动)', value: 'manual' },
          ]}
        />
        <ProFormDigit
          name="adbdPort"
          label="本机 ADB 端口"
          colProps={{ xs: 24, sm: 12 }}
          min={1}
          max={65535}
          fieldProps={{ precision: 0 }}
        />
        <ProFormText name="tags" label="标签（逗号分隔）" colProps={{ xs: 24 }} />
        <ProFormTextArea name="remark" label="备注说明" colProps={{ xs: 24 }} />
        <Col span={24}>
          <Form.Item
            label="自定义展示字段（标签 + 内容，最多 12 项）"
            extra="将实时同步展示于手机端业务档案卡片（如抖音号、工位号、业务线），空项自动过滤"
            style={{ marginBottom: 4 }}
          >
            <Form.List name="customFieldList">
              {(fields, { add, remove }) => (
                <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
                  {fields.map(({ key, name, ...restField }) => (
                    <Row key={key} gutter={8} align="top">
                      <Col xs={24} sm={9}>
                        <Form.Item
                          {...restField}
                          name={[name, 'label']}
                          rules={[
                            { required: true, whitespace: true, message: '请输入字段标签' },
                          ]}
                          style={{ marginBottom: 0 }}
                        >
                          <Input placeholder="标签（如 抖音号 / 工位号）" maxLength={32} />
                        </Form.Item>
                      </Col>
                      <Col xs={20} sm={13}>
                        <Form.Item
                          {...restField}
                          name={[name, 'value']}
                          rules={[
                            { required: true, whitespace: true, message: '请输入展示内容' },
                          ]}
                          style={{ marginBottom: 0 }}
                        >
                          <Input placeholder="展示内容（如 dy_01 / A区-12）" maxLength={128} />
                        </Form.Item>
                      </Col>
                      <Col xs={4} sm={2} style={{ textAlign: 'right' }}>
                        <Tooltip title="删除此项">
                          <Button
                            type="text"
                            danger
                            icon={<MinusCircleOutlined />}
                            onClick={() => remove(name)}
                          />
                        </Tooltip>
                      </Col>
                    </Row>
                  ))}
                  <Button
                    type="dashed"
                    icon={<PlusOutlined />}
                    disabled={fields.length >= 12}
                    onClick={() => add({ label: '', value: '' })}
                    block
                  >
                    添加自定义展示字段 ({fields.length}/12)
                  </Button>
                </div>
              )}
            </Form.List>
          </Form.Item>
        </Col>
      </WorkspaceModalForm>

      <Modal
        title={`批量分配分组（已选 ${selectedRowKeys.length} 台设备）`}
        open={batchGroupOpen}
        onCancel={() => setBatchGroupOpen(false)}
        onOk={handleBatchAssignGroup}
        width="min(480px, 94vw)"
        centered
        destroyOnClose
      >
        <Select
          style={{ width: '100%', marginTop: 8 }}
          placeholder="选择目标设备分组"
          value={targetGroupId}
          onChange={setTargetGroupId}
          options={groups.map((g) => ({ label: g.name, value: g.id }))}
        />
      </Modal>

      <Modal
        title={`停用或永久删除设备：${deleteTarget?.name || ''}`}
        open={!!deleteTarget}
        onCancel={() => setDeleteTarget(null)}
        onOk={handleConfirmDelete}
        confirmLoading={deleting}
        okButtonProps={{ danger: deleteMode === 'permanent' }}
        okText={deleteMode === 'permanent' ? '确认永久删除' : '确认停用'}
        width="min(520px, 94vw)"
        centered
        destroyOnClose
      >
        <Radio.Group
          value={deleteMode}
          onChange={(e) => setDeleteMode(e.target.value)}
          style={{ display: 'flex', flexDirection: 'column', gap: 12, marginTop: 8 }}
        >
          <Radio value="disable">
            <b>仅停用（推荐）</b> — 保留设备档案、历史流量与日志，随时可重新启用
          </Radio>
          <Radio value="permanent">
            <span style={{ color: '#ef4444', fontWeight: 600 }}>永久删除（不可恢复）</span> —
            彻底删除设备记录、代理端口映射及全部关联历史数据
          </Radio>
        </Radio.Group>

        {deleteMode === 'permanent' && (
          <div style={{ marginTop: 16 }}>
            <Alert
              type="error"
              showIcon
              style={{ marginBottom: 10 }}
              message="高危操作确认：请在下方输入框键入 DELETE 以执行永久删除"
            />
            <Input
              placeholder="请输入 DELETE"
              value={deleteConfirmText}
              onChange={(e) => setDeleteConfirmText(e.target.value)}
            />
          </div>
        )}
      </Modal>

      <WorkspaceModal
        title="重复设备合并管理"
        subtitle={`共检测到 ${duplicates.length} 组疑似重复设备，可保留主设备并合并其余历史数据`}
        open={mergeOpen}
        onCancel={() => setMergeOpen(false)}
        footer={null}
        defaultWidth="min(860px, 94vw)"
        allowFullscreen
      >
        {duplicates.map((grp, idx) => (
          <Alert
            key={idx}
            type="info"
            style={{ marginBottom: 12 }}
            message={
              <span style={{ overflowWrap: 'anywhere', wordBreak: 'break-word' }}>
                匹配维度: {grp.matchType} = <span className="pm-mono">{grp.matchKey}</span>
              </span>
            }
            description={
              <div style={{ marginTop: 8 }}>
                {grp.devices.map((dev) => (
                  <div
                    key={dev.id}
                    style={{
                      display: 'flex',
                      justifyContent: 'space-between',
                      alignItems: 'center',
                      flexWrap: 'wrap',
                      gap: 8,
                      padding: '6px 0',
                      borderBottom: '1px dashed #e2e8f0',
                    }}
                  >
                    <Space wrap size={6} style={{ minWidth: 0, flex: '1 1 320px' }}>
                      <Badge status={dev.isOnline ? 'success' : 'default'} />
                      <b>
                        #{dev.id} {dev.name}
                      </b>
                      <span
                        className="pm-mono"
                        style={{
                          fontSize: 12,
                          color: '#64748b',
                          overflowWrap: 'anywhere',
                          wordBreak: 'break-all',
                        }}
                      >
                        {dev.deviceUuid}
                      </span>
                      <span style={{ fontSize: 12, color: '#94a3b8' }}>
                        心跳: {formatRelativeTime(dev.lastHeartbeatAt)}
                      </span>
                    </Space>
                    {grp.devices.length >= 2 && (
                      <Button
                        size="small"
                        type="primary"
                        loading={merging}
                        onClick={() => {
                          const loser = grp.devices.find((d) => d.id !== dev.id);
                          if (loser) handleMerge(dev.id, loser.id);
                        }}
                      >
                        保留此台并合并其余
                      </Button>
                    )}
                  </div>
                ))}
              </div>
            }
          />
        ))}
      </WorkspaceModal>

      {workspaceModals}
    </PageContainer>
  );
};

export default DeviceListPage;
