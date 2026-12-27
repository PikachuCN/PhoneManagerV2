import {
  CheckCircleOutlined,
  CopyOutlined,
  DeleteOutlined,
  EditOutlined,
  GlobalOutlined,
  PlusOutlined,
  ReloadOutlined,
  ThunderboltOutlined,
} from '@ant-design/icons';
import {
  ModalForm,
  PageContainer,
  ProCard,
  ProFormDigit,
  ProFormSelect,
  ProFormSwitch,
  ProFormText,
  ProTable,
} from '@ant-design/pro-components';
import type { ActionType, ProColumns } from '@ant-design/pro-components';
import { useAccess } from '@umijs/max';
import {
  Alert,
  Badge,
  Button,
  Col,
  Input,
  Modal,
  Popconfirm,
  Row,
  Select,
  Space,
  Statistic,
  Switch,
  Tag,
  Typography,
  message,
} from 'antd';
import React, { useEffect, useState } from 'react';
import { useDeviceWorkspace } from '@/components/Device/DeviceWorkspaceModals';
import { listDevices } from '@/services/device';
import { listDeviceGroups } from '@/services/deviceGroup';
import {
  assignProxyPorts,
  deleteProxyPort,
  getProxyOverview,
  listProxyAccounts,
  listProxyPorts,
  testDeviceProxy,
  toggleProxyPort,
  updateProxyPort,
} from '@/services/proxy';
import { copyText, formatBytes, formatRelativeTime } from '@/utils/format';

const NETWORK_POLICY_OPTIONS = [
  { label: '严格蜂窝 4G/5G (cellular_strict)', value: 'cellular_strict' },
  { label: '优先蜂窝回退默认 (cellular_preferred)', value: 'cellular_preferred' },
  { label: '跟随系统网络 (system_default)', value: 'system_default' },
];

const ProxyEndpointsPage: React.FC = () => {
  const access = useAccess();
  const actionRef = React.useRef<ActionType>();
  const { openDetail, workspaceModals } = useDeviceWorkspace(() => {
    actionRef.current?.reload();
  });
  const [overview, setOverview] = useState<API.ProxyOverview | null>(null);
  const [accounts, setAccounts] = useState<API.ProxyAccount[]>([]);
  const [groups, setGroups] = useState<API.DeviceGroup[]>([]);
  const [devices, setDevices] = useState<API.Device[]>([]);

  const [routeMode, setRouteMode] = useState<'pool' | 'device' | 'sticky'>('device');
  const [genUser, setGenUser] = useState('proxy');
  const [genPass, setGenPass] = useState('your_password');
  const [genDeviceKey, setGenDeviceKey] = useState('1');
  const [genGroupCode, setGenGroupCode] = useState('default');
  const [genSessionId, setGenSessionId] = useState('shop01');

  const [assignOpen, setAssignOpen] = useState(false);
  const [editPortOpen, setEditPortOpen] = useState(false);
  const [editingPort, setEditingPort] = useState<API.DeviceProxyPort | null>(null);
  const [testingId, setTestingId] = useState<number | null>(null);

  const loadMeta = async () => {
    const [ov, acc, grp, devRes] = await Promise.all([
      getProxyOverview().catch(() => null),
      listProxyAccounts().catch(() => []),
      listDeviceGroups().catch(() => []),
      listDevices({ page: 1, pageSize: 200 }).catch(() => ({ list: [], total: 0 })),
    ]);
    setOverview(ov);
    const accList = Array.isArray(acc) ? acc : [];
    setAccounts(accList);
    if (accList.length > 0) setGenUser(accList[0].username);
    const gList = Array.isArray(grp) ? grp : [];
    setGroups(gList);
    if (gList.length > 0) setGenGroupCode(gList[0].code);
    const dList = Array.isArray(devRes) ? devRes : devRes?.list || [];
    setDevices(dList);
    if (dList.length > 0) setGenDeviceKey(dList[0].mcmsAssetCode || dList[0].assetCode || String(dList[0].id));
  };

  useEffect(() => {
    loadMeta();
  }, []);

  const host =
    overview?.publicHost || (typeof window !== 'undefined' ? window.location.hostname : '127.0.0.1');
  const unifiedPort = (() => {
    const addr = overview?.unifiedAddr || ':1080';
    const parts = addr.split(':');
    return Number(parts[parts.length - 1]) || 1080;
  })();

  const routedUsername =
    routeMode === 'pool'
      ? genUser
      : routeMode === 'device'
      ? `${genUser}__dev-${genDeviceKey}`
      : `${genUser}__grp-${genGroupCode}__sid-${genSessionId}`;

  const socksUri = `socks5://${routedUsername}:${genPass}@${host}:${unifiedPort}`;
  const curlCmd = `curl -x socks5h://${routedUsername}:${genPass}@${host}:${unifiedPort} https://4.ipw.cn`;

  const handleTestProxy = async (record: API.DeviceProxyPort) => {
    setTestingId(record.deviceId);
    try {
      const res = await testDeviceProxy(record.deviceId, record.networkPolicy);
      if (res.success) {
        Modal.success({
          title: `4G 代理实测通过 — ${record.deviceName || `设备 #${record.deviceId}`}`,
          content: (
            <div style={{ lineHeight: 2 }}>
              <div>
                真实出口公网 IP: <Tag color="green" className="pm-mono">{res.exitIp || '-'}</Tag>
              </div>
              <div>运营商 / ISP: <b>{res.isp || '-'}</b></div>
              <div>地理归属: <b>{res.location || '-'}</b></div>
              <div>端到端延迟: <Tag color="blue">{res.latencyMs ?? '-'} ms</Tag></div>
            </div>
          ),
        });
        actionRef.current?.reload();
      } else {
        Modal.error({
          title: '代理出口实测失败',
          content: res.error || '设备隧道不可达或未开启蜂窝数据网络',
        });
      }
    } finally {
      setTestingId(null);
    }
  };

  const columns: ProColumns<API.DeviceProxyPort>[] = [
    {
      title: '设备',
      dataIndex: 'deviceName',
      width: 210,
      fixed: 'left',
      render: (_, r) => (
        <div>
          <Space size={6}>
            <Badge status={r.isOnline ? 'success' : 'default'} />
            <a style={{ fontWeight: 600 }} onClick={() => openDetail(r.deviceId)}>
              {r.deviceName || `设备 #${r.deviceId}`}
            </a>
          </Space>
          <div style={{ fontSize: 12, color: '#64748b', marginTop: 2 }}>
            <Space size={4} wrap>
              {r.assetCode && <Tag color="geekblue" style={{ marginInlineEnd: 0 }}>{r.assetCode}</Tag>}
              {r.cellularReady ? (
                <Tag color="cyan" style={{ marginInlineEnd: 0 }}>4G就绪</Tag>
              ) : (
                <Tag style={{ marginInlineEnd: 0 }}>无蜂窝</Tag>
              )}
            </Space>
          </div>
        </div>
      ),
    },
    {
      title: '专属监听端口',
      dataIndex: 'port',
      width: 145,
      render: (_, r) => (
        <Space size={4}>
          <Tag color={r.listening ? 'green' : 'blue'} className="pm-mono pm-nowrap-code" style={{ fontSize: 13 }}>
            :{r.port}
          </Tag>
          <Button
            type="link"
            size="small"
            icon={<CopyOutlined />}
            onClick={() => {
              const authPart = r.authRequired && r.username ? `${r.username}:${r.password || '***'}@` : '';
              copyText(`socks5://${authPart}${host}:${r.port}`, '已复制专属代理连接串');
            }}
          />
        </Space>
      ),
    },
    {
      title: '启停状态',
      dataIndex: 'enabled',
      width: 95,
      render: (_, r) => (
        <Switch
          checked={r.enabled}
          disabled={!access.canManageProxy}
          onChange={async (checked) => {
            await toggleProxyPort(r.deviceId, checked);
            message.success(checked ? `已启动端口 :${r.port}` : `已停止端口 :${r.port}`);
            actionRef.current?.reload();
          }}
        />
      ),
    },
    {
      title: '出网策略',
      dataIndex: 'networkPolicy',
      width: 155,
      render: (_, r) => (
        <Tag color={r.networkPolicy === 'cellular_strict' ? 'purple' : 'default'}>
          {r.networkPolicy || 'cellular_strict'}
        </Tag>
      ),
    },
    {
      title: '鉴权 / 白名单',
      width: 165,
      render: (_, r) => (
        <div style={{ fontSize: 12 }}>
          <div>{r.authRequired ? `账号: ${r.username || '-'}` : '免密(IP白名单)'}</div>
          <div style={{ color: '#64748b' }}>白名单: {r.ipWhitelist || '不限'}</div>
        </div>
      ),
    },
    {
      title: '累计流量 / 并发',
      width: 145,
      render: (_, r) => (
        <div style={{ fontSize: 12 }}>
          <div>{formatBytes((r.totalTxBytes || 0) + (r.totalRxBytes || 0))}</div>
          <div style={{ color: '#64748b' }}>活跃并发: {r.activeConns ?? 0}</div>
        </div>
      ),
    },
    {
      title: '最近实测出口 IP',
      width: 185,
      render: (_, r) => (
        <div style={{ fontSize: 12 }}>
          <Space size={4} wrap>
            <span className="pm-mono pm-nowrap-code">{r.lastExitIp || '-'}</span>
            {r.lastLatencyMs ? (
              <Tag color="blue" style={{ marginInlineEnd: 0 }}>{r.lastLatencyMs}ms</Tag>
            ) : null}
          </Space>
          <div style={{ color: '#94a3b8' }}>
            {r.lastExitLocation || formatRelativeTime(r.lastTestedAt)}
          </div>
        </div>
      ),
    },
    {
      title: '操作',
      valueType: 'option',
      width: 215,
      fixed: 'right',
      render: (_, r) => [
        <Button
          key="test"
          type="link"
          size="small"
          icon={<ThunderboltOutlined />}
          loading={testingId === r.deviceId}
          onClick={() => handleTestProxy(r)}
        >
          实测 4G 出口
        </Button>,
        access.canManageProxy && (
          <Button
            key="edit"
            type="link"
            size="small"
            icon={<EditOutlined />}
            onClick={() => {
              setEditingPort(r);
              setEditPortOpen(true);
            }}
          >
            编辑
          </Button>
        ),
        access.canManageProxy && (
          <Popconfirm
            key="del"
            title={`确认释放端口 :${r.port}？`}
            onConfirm={async () => {
              await deleteProxyPort(r.deviceId);
              message.success('专属端口已释放');
              actionRef.current?.reload();
            }}
          >
            <Button type="link" size="small" danger icon={<DeleteOutlined />}>
              释放
            </Button>
          </Popconfirm>
        ),
      ],
    },
  ];

  return (
    <PageContainer
      title="4G/5G SOCKS5 代理中转中心"
      subTitle="基于自研 Smux v2 反向隧道与手机端 NIO 蜂窝网卡绑定，支持「统一智能路由端口」与「单机专属端口池」双模式"
      extra={[
        <Button
          key="refresh"
          icon={<ReloadOutlined />}
          onClick={() => {
            loadMeta();
            actionRef.current?.reload();
          }}
        >
          刷新状态
        </Button>,
      ]}
    >
      <Row gutter={[16, 16]} style={{ marginBottom: 16 }}>
        <Col xs={12} md={6}>
          <ProCard bordered style={{ height: '100%' }}>
            <Statistic
              title="统一智能路由入口"
              value={`${host}:${unifiedPort}`}
              prefix={<GlobalOutlined style={{ color: '#1677ff' }} />}
              valueStyle={{ fontSize: 'clamp(14px, 1.3vw, 18px)', overflowWrap: 'anywhere' }}
            />
          </ProCard>
        </Col>
        <Col xs={12} md={6}>
          <ProCard bordered style={{ height: '100%' }}>
            <Statistic
              title="4G 蜂窝就绪 / 在线设备"
              value={overview?.cellularReadyDevices ?? 0}
              suffix={`/ ${overview?.onlineDevices ?? 0}`}
              valueStyle={{ color: '#16a34a' }}
            />
          </ProCard>
        </Col>
        <Col xs={12} md={6}>
          <ProCard bordered style={{ height: '100%' }}>
            <Statistic
              title="活跃专属端口 / 活跃并发"
              value={overview?.dedicatedPortsActive ?? 0}
              suffix={`/ ${overview?.activeConns ?? 0}`}
              valueStyle={{ color: '#7c3aed' }}
            />
          </ProCard>
        </Col>
        <Col xs={12} md={6}>
          <ProCard bordered style={{ height: '100%' }}>
            <Statistic
              title="累计代理总流量"
              value={formatBytes((overview?.totalTxBytes || 0) + (overview?.totalRxBytes || 0))}
            />
          </ProCard>
        </Col>
      </Row>

      <ProCard
        title="统一入口智能路由连接串生成器（适配指纹浏览器 / 爬虫脚本）"
        bordered
        style={{ marginBottom: 16 }}
        headStyle={{ flexWrap: 'wrap', gap: 8 }}
        extra={
          <Tag color="blue" icon={<CheckCircleOutlined />}>
            端口池: {overview ? `${overview.portPoolMin}-${overview.portPoolMax}` : '10000-19999'}
          </Tag>
        }
      >
        <Row gutter={[12, 12]} align="middle">
          <Col xs={24} md={5}>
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
          <Col xs={12} md={4}>
            <Select
              style={{ width: '100%' }}
              value={genUser}
              onChange={setGenUser}
              placeholder="代理账号"
              options={
                accounts.length > 0
                  ? accounts.map((a) => ({ label: a.username, value: a.username }))
                  : [{ label: 'proxy', value: 'proxy' }]
              }
            />
          </Col>
          <Col xs={12} md={4}>
            <Input value={genPass} onChange={(e) => setGenPass(e.target.value)} placeholder="代理密码" />
          </Col>
          {routeMode === 'device' && (
            <Col xs={24} md={6}>
              <Select
                showSearch
                style={{ width: '100%' }}
                value={genDeviceKey}
                onChange={setGenDeviceKey}
                placeholder="选择目标设备"
                options={devices.map((d) => ({
                  label: `${d.name} (${d.mcmsAssetCode || d.assetCode || `#${d.id}`})`,
                  value: d.mcmsAssetCode || d.assetCode || String(d.id),
                }))}
              />
            </Col>
          )}
          {routeMode === 'sticky' && (
            <>
              <Col xs={12} md={4}>
                <Select
                  style={{ width: '100%' }}
                  value={genGroupCode}
                  onChange={setGenGroupCode}
                  placeholder="分组编码"
                  options={groups.map((g) => ({ label: `${g.name} (${g.code})`, value: g.code }))}
                />
              </Col>
              <Col xs={12} md={4}>
                <Input
                  value={genSessionId}
                  onChange={(e) => setGenSessionId(e.target.value)}
                  placeholder="粘性会话 ID (如 shop01)"
                />
              </Col>
            </>
          )}
        </Row>

        <Alert
          type="info"
          style={{ marginTop: 12 }}
          message={
            <Space direction="vertical" size={6} style={{ width: '100%' }}>
              <Space wrap>
                <span>SOCKS5 连接串:</span>
                <Typography.Text code style={{ wordBreak: 'break-all', overflowWrap: 'anywhere' }}>
                  {socksUri}
                </Typography.Text>
                <Button size="small" type="primary" icon={<CopyOutlined />} onClick={() => copyText(socksUri)}>
                  复制连接串
                </Button>
              </Space>
              <Space wrap>
                <span>命令行验证:</span>
                <Typography.Text code style={{ wordBreak: 'break-all', overflowWrap: 'anywhere' }}>
                  {curlCmd}
                </Typography.Text>
                <Button size="small" icon={<CopyOutlined />} onClick={() => copyText(curlCmd)}>
                  复制 curl
                </Button>
              </Space>
            </Space>
          }
        />
      </ProCard>

      <ProTable<API.DeviceProxyPort>
        headerTitle="单机专属 SOCKS5 端口池"
        actionRef={actionRef}
        rowKey="deviceId"
        search={false}
        scroll={{ x: 1340 }}
        toolBarRender={() => [
          access.canManageProxy && (
            <Button key="assign" type="primary" icon={<PlusOutlined />} onClick={() => setAssignOpen(true)}>
              批量分配专属端口
            </Button>
          ),
        ]}
        request={async () => {
          const list = await listProxyPorts();
          return { data: Array.isArray(list) ? list : [], success: true };
        }}
        columns={columns}
        pagination={{ defaultPageSize: 20 }}
      />

      <ModalForm
        title="批量分配单机专属 SOCKS5 端口"
        open={assignOpen}
        onOpenChange={setAssignOpen}
        grid
        rowProps={{ gutter: 16 }}
        width="min(640px, 94vw)"
        modalProps={{ destroyOnClose: true }}
        initialValues={{ networkPolicy: 'cellular_strict', enabled: true, authRequired: true }}
        onFinish={async (values) => {
          await assignProxyPorts(values as any);
          message.success('专属代理端口分配完成');
          setAssignOpen(false);
          actionRef.current?.reload();
          loadMeta();
          return true;
        }}
      >
        <ProFormSelect
          name="deviceIds"
          label="选择目标设备"
          colProps={{ span: 24 }}
          mode="multiple"
          rules={[{ required: true, message: '请至少选择一台设备' }]}
          options={devices.map((d) => ({
            label: `${d.name}${d.proxyPort ? ` (当前 :${d.proxyPort})` : ''}`,
            value: d.id,
          }))}
        />
        <ProFormDigit name="port" label="起始端口（留空自动分配）" colProps={{ span: 12 }} min={1024} max={65535} />
        <ProFormSelect name="networkPolicy" label="手机出网策略" colProps={{ span: 12 }} options={NETWORK_POLICY_OPTIONS} />
        <ProFormText name="username" label="独立认证用户名（留空自动生成）" colProps={{ span: 12 }} />
        <ProFormText.Password name="password" label="独立认证密码（留空自动生成）" colProps={{ span: 12 }} />
        <ProFormText name="ipWhitelist" label="来源 IP 白名单（逗号分隔，可选）" colProps={{ span: 12 }} />
        <ProFormSwitch name="authRequired" label="启用账密认证" colProps={{ span: 6 }} />
        <ProFormSwitch name="enabled" label="立即启动监听" colProps={{ span: 6 }} />
      </ModalForm>

      <ModalForm
        title={`编辑专属端口 — ${editingPort?.deviceName || ''}`}
        open={editPortOpen}
        onOpenChange={setEditPortOpen}
        initialValues={editingPort || undefined}
        grid
        rowProps={{ gutter: 16 }}
        width="min(620px, 94vw)"
        modalProps={{ destroyOnClose: true }}
        onFinish={async (values) => {
          if (!editingPort) return false;
          await updateProxyPort(editingPort.deviceId, values as any);
          message.success('专属端口配置已更新');
          setEditPortOpen(false);
          actionRef.current?.reload();
          return true;
        }}
      >
        <ProFormDigit name="port" label="监听端口" colProps={{ span: 12 }} rules={[{ required: true }]} min={1024} max={65535} />
        <ProFormSelect name="networkPolicy" label="出网策略" colProps={{ span: 12 }} options={NETWORK_POLICY_OPTIONS} />
        <ProFormText name="username" label="认证用户名" colProps={{ span: 12 }} />
        <ProFormText.Password name="password" label="认证密码" colProps={{ span: 12 }} />
        <ProFormText name="ipWhitelist" label="IP 白名单" colProps={{ span: 12 }} />
        <ProFormSwitch name="authRequired" label="要求账密" colProps={{ span: 6 }} />
        <ProFormSwitch name="enabled" label="启用端口" colProps={{ span: 6 }} />
      </ModalForm>

      {workspaceModals}
    </PageContainer>
  );
};

export default ProxyEndpointsPage;
