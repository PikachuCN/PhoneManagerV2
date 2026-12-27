import {
  AlertOutlined,
  CheckOutlined,
  CloudServerOutlined,
  DatabaseOutlined,
  GlobalOutlined,
  MobileOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
  WifiOutlined,
} from '@ant-design/icons';
import { PageContainer, ProCard } from '@ant-design/pro-components';
import { history, useAccess } from '@umijs/max';
import {
  Badge,
  Button,
  Col,
  Empty,
  List,
  Progress,
  Row,
  Space,
  Statistic,
  Tag,
  Typography,
  message,
} from 'antd';
import React, { useEffect, useState } from 'react';
import {
  Area,
  AreaChart,
  CartesianGrid,
  Cell,
  Legend,
  Pie,
  PieChart,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts';
import { useDeviceWorkspace } from '@/components/Device/DeviceWorkspaceModals';
import { getDashboardOverview } from '@/services/dashboard';
import { ackAlertHistory } from '@/services/system';
import { formatBytes, formatRelativeTime, MCMS_STATUS_MAP } from '@/utils/format';

const PIE_COLORS = ['#1677ff', '#10b981', '#8b5cf6', '#f59e0b', '#ef4444', '#06b6d4', '#ec4899'];

const DashboardPage: React.FC = () => {
  const access = useAccess();
  const [loading, setLoading] = useState(false);
  const [ackingId, setAckingId] = useState<number | null>(null);
  const [data, setData] = useState<API.DashboardOverview | null>(null);

  const load = async () => {
    setLoading(true);
    try {
      const res = await getDashboardOverview();
      setData(res);
    } finally {
      setLoading(false);
    }
  };

  const { openDetail, workspaceModals } = useDeviceWorkspace(load);

  const handleAckAlert = async (alertId: number) => {
    setAckingId(alertId);
    try {
      await ackAlertHistory(alertId);
      message.success('告警已确认');
      await load();
    } finally {
      setAckingId(null);
    }
  };

  useEffect(() => {
    load();
  }, []);

  const total = data?.totalDevices ?? 0;
  const online = data?.onlineDevices ?? 0;
  const onlineRate = total > 0 ? Math.round((online / total) * 100) : 0;
  const cellularReady = data?.cellularReady ?? 0;
  const enterprise = data?.enterpriseDevices ?? 0;
  const mcmsBound = data?.mcmsBoundDevices ?? 0;
  const mcmsUnbound = Math.max(0, total - mcmsBound);
  const mcmsRate = total > 0 ? Math.round((mcmsBound / total) * 100) : 0;

  const trafficChartData = (data?.trafficTrend || []).map((d) => ({
    date: d.date?.slice(5) || d.date,
    proxyMB: Number(((d.proxyBytes || 0) / 1024 / 1024).toFixed(2)),
    systemMB: Number(((d.systemBytes || 0) / 1024 / 1024).toFixed(2)),
  }));

  const versionData = (data?.versionDistribution || []).map((item) => ({
    ...item,
    version: item.version || '未知',
  }));
  const versionTotal = versionData.reduce((sum, item) => sum + (item.count || 0), 0);
  const mcmsDist = data?.mcmsDistribution || [];

  return (
    <PageContainer
      title="运营总览大盘"
      subTitle="实时掌握全网业务手机在线率、4G SOCKS5 代理流量、MCMS 资产状态与异常告警"
      extra={[
        <Button key="refresh" icon={<ReloadOutlined />} loading={loading} onClick={load}>
          刷新大盘
        </Button>,
        <Button key="wall" onClick={() => history.push('/devices/wall')}>
          仿真设备墙
        </Button>,
        <Button key="provision" type="primary" onClick={() => history.push('/devices/provision')}>
          新机入库配机
        </Button>,
      ]}
    >
      <Row gutter={[16, 16]} style={{ marginBottom: 16 }}>
        <Col xs={24} sm={12} md={8} xxl={4}>
          <ProCard className="pm-stat-card" bordered style={{ height: '100%' }}>
            <Statistic
              title="纳管总设备"
              value={total}
              prefix={<MobileOutlined style={{ color: '#1677ff' }} />}
              suffix={<Typography.Text type="secondary" style={{ fontSize: 12 }}>台</Typography.Text>}
            />
            <div style={{ marginTop: 8, fontSize: 12, color: '#64748b' }}>
              当前离线: {data?.offlineDevices ?? Math.max(0, total - online)} 台
            </div>
          </ProCard>
        </Col>
        <Col xs={24} sm={12} md={8} xxl={4}>
          <ProCard className="pm-stat-card" bordered style={{ height: '100%' }}>
            <Statistic
              title="当前在线"
              value={online}
              valueStyle={{ color: '#16a34a' }}
              prefix={<WifiOutlined />}
              suffix={<Tag color="green" style={{ marginLeft: 4 }}>{onlineRate}%</Tag>}
            />
            <Progress percent={onlineRate} size="small" showInfo={false} strokeColor="#16a34a" style={{ marginTop: 8 }} />
          </ProCard>
        </Col>
        <Col xs={24} sm={12} md={8} xxl={4}>
          <ProCard className="pm-stat-card" bordered style={{ height: '100%' }}>
            <Statistic
              title="4G/5G 代理就绪"
              value={cellularReady}
              valueStyle={{ color: '#0284c7' }}
              prefix={<GlobalOutlined />}
              suffix={<Typography.Text type="secondary" style={{ fontSize: 12 }}>路</Typography.Text>}
            />
            <div style={{ marginTop: 8, fontSize: 12, color: '#64748b' }}>
              活跃专属端口: {data?.activeProxyPorts ?? 0} 个
            </div>
          </ProCard>
        </Col>
        <Col xs={24} sm={12} md={8} xxl={4}>
          <ProCard className="pm-stat-card" bordered style={{ height: '100%' }}>
            <Statistic
              title="企业专机 (DO)"
              value={enterprise}
              valueStyle={{ color: '#7c3aed' }}
              prefix={<SafetyCertificateOutlined />}
              suffix={<Typography.Text type="secondary" style={{ fontSize: 12 }}>台</Typography.Text>}
            />
            <div style={{ marginTop: 8, fontSize: 12, color: '#64748b' }}>
              防卸载与真静默 OTA
            </div>
          </ProCard>
        </Col>
        <Col xs={24} sm={12} md={8} xxl={4}>
          <ProCard className="pm-stat-card" bordered style={{ height: '100%' }}>
            <Statistic
              title="今日代理流量"
              value={formatBytes(data?.todayProxyBytes ?? 0)}
              prefix={<CloudServerOutlined style={{ color: '#0ea5e9' }} />}
            />
            <div style={{ marginTop: 8, fontSize: 12, color: '#64748b' }}>
              强制 4G/5G 蜂窝出网
            </div>
          </ProCard>
        </Col>
        <Col xs={24} sm={12} md={8} xxl={4}>
          <ProCard
            className="pm-stat-card"
            bordered
            hoverable
            style={{ height: '100%' }}
            onClick={() => history.push('/system/alerts')}
          >
            <Statistic
              title="未确认告警"
              value={data?.unacknowledgedAlert ?? 0}
              valueStyle={{ color: (data?.unacknowledgedAlert ?? 0) > 0 ? '#ef4444' : '#0f172a' }}
              prefix={<AlertOutlined />}
            />
            <div style={{ marginTop: 8, fontSize: 12, color: '#64748b' }}>
              点击进入告警规则与历史
            </div>
          </ProCard>
        </Col>
      </Row>

      <Row gutter={[16, 16]} style={{ marginBottom: 16 }}>
        <Col xs={24} lg={16}>
          <ProCard
            title={
              <div style={{ lineHeight: 1.4 }}>
                <div style={{ fontWeight: 600 }}>近 30 天全网流量趋势</div>
                <div style={{ fontSize: 12, fontWeight: 400, color: '#64748b', marginTop: 2 }}>
                  代理业务流量（4G/5G 出口）与系统管控开销（单位：MB）
                </div>
              </div>
            }
            bordered
            loading={loading}
            style={{ height: '100%' }}
            headStyle={{ flexWrap: 'wrap', gap: 8 }}
          >
            {trafficChartData.length > 0 ? (
              <div style={{ width: '100%', height: 300 }}>
                <ResponsiveContainer>
                  <AreaChart data={trafficChartData} margin={{ top: 10, right: 16, left: 0, bottom: 0 }}>
                    <defs>
                      <linearGradient id="proxyGrad" x1="0" y1="0" x2="0" y2="1">
                        <stop offset="5%" stopColor="#1677ff" stopOpacity={0.35} />
                        <stop offset="95%" stopColor="#1677ff" stopOpacity={0.02} />
                      </linearGradient>
                      <linearGradient id="sysGrad" x1="0" y1="0" x2="0" y2="1">
                        <stop offset="5%" stopColor="#10b981" stopOpacity={0.3} />
                        <stop offset="95%" stopColor="#10b981" stopOpacity={0.02} />
                      </linearGradient>
                    </defs>
                    <CartesianGrid strokeDasharray="3 3" stroke="#e2e8f0" />
                    <XAxis dataKey="date" tick={{ fontSize: 12 }} />
                    <YAxis tick={{ fontSize: 12 }} />
                    <Tooltip />
                    <Legend />
                    <Area
                      type="monotone"
                      dataKey="proxyMB"
                      name="代理业务流量 (MB)"
                      stroke="#1677ff"
                      fill="url(#proxyGrad)"
                      strokeWidth={2}
                    />
                    <Area
                      type="monotone"
                      dataKey="systemMB"
                      name="系统开销流量 (MB)"
                      stroke="#10b981"
                      fill="url(#sysGrad)"
                      strokeWidth={2}
                    />
                  </AreaChart>
                </ResponsiveContainer>
              </div>
            ) : (
              <Empty description="暂无近 30 天流量记录" style={{ padding: '48px 0' }} />
            )}
          </ProCard>
        </Col>

        <Col xs={24} lg={8}>
          <ProCard
            title="Agent 客户端版本分布"
            bordered
            loading={loading}
            style={{ height: '100%' }}
            headStyle={{ flexWrap: 'wrap', gap: 8 }}
            extra={<a onClick={() => history.push('/ota/releases')}>OTA 升级管理</a>}
          >
            {versionData.length > 0 ? (
              <div style={{ display: 'flex', flexDirection: 'column', height: 300 }}>
                <div style={{ position: 'relative', width: '100%', height: 208, flexShrink: 0 }}>
                  <ResponsiveContainer>
                    <PieChart margin={{ top: 6, right: 6, bottom: 6, left: 6 }}>
                      <Pie
                        data={versionData}
                        dataKey="count"
                        nameKey="version"
                        cx="50%"
                        cy="50%"
                        innerRadius="52%"
                        outerRadius="82%"
                        paddingAngle={versionData.length > 1 ? 3 : 0}
                        label={false}
                        labelLine={false}
                      >
                        {versionData.map((_, idx) => (
                          <Cell key={idx} fill={PIE_COLORS[idx % PIE_COLORS.length]} />
                        ))}
                      </Pie>
                      <Tooltip formatter={(value: any, name: any) => [`${value} 台`, String(name || '未知')]} />
                    </PieChart>
                  </ResponsiveContainer>
                  <div
                    style={{
                      position: 'absolute',
                      inset: 0,
                      display: 'flex',
                      flexDirection: 'column',
                      alignItems: 'center',
                      justifyContent: 'center',
                      pointerEvents: 'none',
                    }}
                  >
                    <div style={{ fontSize: 22, fontWeight: 600, color: '#0f172a', lineHeight: 1.2 }}>
                      {versionTotal}
                    </div>
                    <div style={{ fontSize: 12, color: '#64748b', marginTop: 2 }}>台在线/登记</div>
                  </div>
                </div>
                <div
                  style={{
                    flex: 1,
                    minHeight: 0,
                    overflowY: 'auto',
                    display: 'flex',
                    flexWrap: 'wrap',
                    alignContent: 'flex-start',
                    justifyContent: 'center',
                    gap: '6px 14px',
                    paddingTop: 8,
                  }}
                >
                  {versionData.map((item, idx) => (
                    <div
                      key={`${item.version}-${idx}`}
                      style={{
                        display: 'inline-flex',
                        alignItems: 'center',
                        gap: 6,
                        fontSize: 12,
                        color: '#334155',
                        maxWidth: '100%',
                      }}
                    >
                      <span
                        style={{
                          width: 8,
                          height: 8,
                          borderRadius: '50%',
                          backgroundColor: PIE_COLORS[idx % PIE_COLORS.length],
                          flexShrink: 0,
                        }}
                      />
                      <span
                        style={{
                          overflow: 'hidden',
                          textOverflow: 'ellipsis',
                          whiteSpace: 'nowrap',
                          maxWidth: 140,
                        }}
                        title={item.version}
                      >
                        {item.version}
                      </span>
                      <Typography.Text strong style={{ fontSize: 12, whiteSpace: 'nowrap', flexShrink: 0 }}>
                        {item.count ?? 0} 台
                      </Typography.Text>
                    </div>
                  ))}
                </div>
              </div>
            ) : (
              <Empty description="暂无已上线 Agent 版本数据" style={{ padding: '48px 0' }} />
            )}
          </ProCard>
        </Col>
      </Row>

      <Row gutter={[16, 16]}>
        <Col xs={24} lg={10}>
          <ProCard
            title={
              <Space size={6} wrap>
                <DatabaseOutlined style={{ color: '#1677ff' }} />
                <span>MCMS V5 资产台账关联概览</span>
              </Space>
            }
            bordered
            loading={loading}
            style={{ height: '100%' }}
            headStyle={{ flexWrap: 'wrap', gap: 8 }}
            extra={<a onClick={() => history.push('/integration/mcms')}>同步设置</a>}
          >
            <Row gutter={[16, 12]} style={{ marginBottom: 16 }}>
              <Col xs={24} sm={12}>
                <Statistic title="已绑定资产台账" value={mcmsBound} suffix="台" valueStyle={{ color: '#1677ff' }} />
              </Col>
              <Col xs={24} sm={12}>
                <Statistic title="未关联设备" value={mcmsUnbound} suffix="台" valueStyle={{ color: '#f59e0b' }} />
              </Col>
            </Row>
            <Progress percent={mcmsRate} status="active" format={(p) => `台账匹配率 ${p}%`} />
            <div style={{ marginTop: 16 }}>
              <Space wrap>
                {mcmsDist.map((item) => {
                  const meta = MCMS_STATUS_MAP[item.status] || {
                    text: item.status === 'unbound' ? '未关联' : item.status || '未知',
                    color: 'default',
                  };
                  return (
                    <Tag key={item.status} color={meta.color} style={{ padding: '4px 10px' }}>
                      {meta.text}: <b>{item.count}</b>
                    </Tag>
                  );
                })}
              </Space>
            </div>
          </ProCard>
        </Col>

        <Col xs={24} lg={14}>
          <ProCard
            title="最近告警动态"
            bordered
            loading={loading}
            style={{ height: '100%' }}
            headStyle={{ flexWrap: 'wrap', gap: 8 }}
            extra={<a onClick={() => history.push('/system/alerts')}>查看全部</a>}
          >
            <List
              size="small"
              dataSource={data?.recentAlerts || []}
              locale={{ emptyText: '运行平稳，近期无告警记录' }}
              renderItem={(item) => (
                <List.Item
                  style={{ alignItems: 'flex-start', gap: 12, flexWrap: 'wrap' }}
                  extra={
                    <Space size={8} style={{ flexShrink: 0, whiteSpace: 'nowrap' }}>
                      {item.acknowledged ? (
                        <Tag color="green" style={{ marginInlineEnd: 0 }}>
                          已确认
                        </Tag>
                      ) : access.canManageAlert ? (
                        <Button
                          size="small"
                          type="link"
                          icon={<CheckOutlined />}
                          loading={ackingId === item.id}
                          onClick={() => handleAckAlert(item.id)}
                        >
                          确认
                        </Button>
                      ) : null}
                      <Typography.Text type="secondary" style={{ fontSize: 12, whiteSpace: 'nowrap' }}>
                        {formatRelativeTime(item.createdAt)}
                      </Typography.Text>
                    </Space>
                  }
                >
                  <List.Item.Meta
                    style={{ minWidth: 0, flex: '1 1 240px' }}
                    title={
                      <Space size={6} wrap>
                        <Badge status={item.level === 'critical' ? 'error' : 'warning'} />
                        <Tag style={{ marginInlineEnd: 0 }}>{item.ruleType}</Tag>
                        {item.deviceName && (
                          <a
                            style={{ overflowWrap: 'anywhere' }}
                            onClick={() => item.deviceId && openDetail(item.deviceId)}
                          >
                            {item.deviceName}
                          </a>
                        )}
                      </Space>
                    }
                    description={
                      <div style={{ overflowWrap: 'anywhere', wordBreak: 'break-word' }}>
                        {item.message}
                      </div>
                    }
                  />
                </List.Item>
              )}
            />
          </ProCard>
        </Col>
      </Row>

      {workspaceModals}
    </PageContainer>
  );
};

export default DashboardPage;
