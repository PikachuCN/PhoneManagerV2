import {
  CheckCircleOutlined,
  CloudDownloadOutlined,
  CloudServerOutlined,
  DashboardOutlined,
  DatabaseOutlined,
  GlobalOutlined,
  ReloadOutlined,
  ThunderboltOutlined,
  UploadOutlined,
} from '@ant-design/icons';
import { PageContainer, ProCard } from '@ant-design/pro-components';
import { useAccess } from '@umijs/max';
import {
  Alert,
  Button,
  Col,
  Row,
  Space,
  Statistic,
  Tag,
  Typography,
  Upload,
  message,
} from 'antd';
import React, { useEffect, useState } from 'react';
import AdaptiveDescriptions from '@/components/Layout/AdaptiveDescriptions';
import NetworkDiagnosticsPanel from '@/components/Network/NetworkDiagnosticsPanel';
import {
  downloadGeoDb,
  getGeoStatus,
  getServerInfo,
  uploadGeoDb,
} from '@/services/system';
import { formatBytes, formatTime, formatUptime } from '@/utils/format';

type GeoKind = 'country' | 'asn' | 'qqwry';

const ServerStatusPage: React.FC = () => {
  const access = useAccess();
  const [loading, setLoading] = useState(false);
  const [info, setInfo] = useState<API.ServerInfo | null>(null);
  const [geo, setGeo] = useState<API.GeoDBStatus | null>(null);
  const [downloadingTarget, setDownloadingTarget] = useState<string>('');
  const [uploadingKind, setUploadingKind] = useState<string>('');
  const [netRefreshKey, setNetRefreshKey] = useState(0);

  const load = async () => {
    setLoading(true);
    try {
      const [sInfo, gStatus] = await Promise.all([
        getServerInfo(),
        getGeoStatus().catch(() => null),
      ]);
      setInfo(sInfo);
      setGeo(gStatus);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    load();
  }, []);

  const handleDownloadGeo = async (target: 'all' | GeoKind) => {
    setDownloadingTarget(target);
    try {
      const res = await downloadGeoDb(target);
      setGeo(res);
      message.success(
        target === 'all'
          ? '离线 GeoIP / ASN / 纯真 QQWry 数据库全部下载并热加载完成！'
          : `${target} 数据库镜像下载并热加载成功！`,
      );
      await load();
    } finally {
      setDownloadingTarget('');
    }
  };

  const handleUploadGeo = async (kind: GeoKind, file: File) => {
    setUploadingKind(kind);
    try {
      const res = await uploadGeoDb(kind, file);
      setGeo(res);
      message.success(`${file.name} 已上传并原子热加载`);
      await load();
    } finally {
      setUploadingKind('');
    }
  };

  const geoItems: {
    kind: GeoKind;
    title: string;
    fileLabel: string;
    loaded: boolean;
    size?: number;
    updatedAt?: string;
    extra?: string;
  }[] = [
    {
      kind: 'qqwry',
      title: '国内省市与运营商纯真库 (QQWry)',
      fileLabel: 'qqwry.dat',
      loaded: Boolean(geo?.qqwryLoaded ?? geo?.qqwry?.loaded),
      size: geo?.qqwrySize ?? geo?.qqwry?.size,
      updatedAt: geo?.qqwryUpdatedAt ?? geo?.qqwry?.updatedAt,
      extra: geo?.qqwryVersion
        ? `${geo.qqwryVersion}${geo.qqwryRecordCount ? ` (${geo.qqwryRecordCount} 条)` : ''}`
        : undefined,
    },
    {
      kind: 'country',
      title: '全球国家/地区库 (GeoIP2 Country)',
      fileLabel: 'country.mmdb',
      loaded: Boolean(geo?.countryLoaded ?? geo?.country?.loaded),
      size: geo?.countrySize ?? geo?.country?.size,
      updatedAt: geo?.countryUpdatedAt ?? geo?.country?.updatedAt,
    },
    {
      kind: 'asn',
      title: '全球自治系统与骨干运营商库 (GeoLite2 ASN)',
      fileLabel: 'GeoLite2-ASN.mmdb',
      loaded: Boolean(geo?.asnLoaded ?? geo?.asn?.loaded),
      size: geo?.asnSize ?? geo?.asn?.size,
      updatedAt: geo?.asnUpdatedAt ?? geo?.asn?.updatedAt,
    },
  ];

  return (
    <PageContainer
      title="Go 服务端运行态、网络诊断与离线 IP 库监控"
      subTitle="实时查看服务端内存、协程与 Smux 反向隧道，一站式排查全网卡监听、防火墙放行、全链路网络连通及离线 GeoIP 数据库"
      extra={[
        <Button
          key="refresh"
          icon={<ReloadOutlined />}
          loading={loading}
          onClick={() => {
            load();
            setNetRefreshKey((k) => k + 1);
          }}
        >
          刷新状态
        </Button>,
      ]}
    >
      <Row gutter={[16, 16]} style={{ marginBottom: 16 }}>
        <Col xs={24} sm={12} xl={6}>
          <ProCard bordered loading={loading} style={{ height: '100%' }}>
            <Statistic
              title="Go 堆内存占用 (Alloc)"
              value={info ? `${info.memAllocMB.toFixed(1)} MB` : '-'}
              prefix={<DashboardOutlined style={{ color: '#1677ff' }} />}
            />
            <Space wrap size={[10, 2]} style={{ fontSize: 12, color: '#64748b', marginTop: 6 }}>
              <span style={{ whiteSpace: 'nowrap' }}>
                系统申请 (Sys): {info ? `${info.memSysMB.toFixed(1)} MB` : '-'}
              </span>
              <span style={{ whiteSpace: 'nowrap' }}>GC: {info?.numGC ?? 0}</span>
            </Space>
          </ProCard>
        </Col>
        <Col xs={24} sm={12} xl={6}>
          <ProCard bordered loading={loading} style={{ height: '100%' }}>
            <Statistic
              title="活跃 Goroutines"
              value={info?.goroutines ?? 0}
              prefix={<ThunderboltOutlined style={{ color: '#16a34a' }} />}
            />
            <div style={{ fontSize: 12, color: '#64748b', marginTop: 6 }}>
              CPU 逻辑核心数: {info?.numCpu ?? '-'}
            </div>
          </ProCard>
        </Col>
        <Col xs={24} sm={12} xl={6}>
          <ProCard bordered loading={loading} style={{ height: '100%' }}>
            <Statistic
              title="活跃 Smux 反向隧道"
              value={info?.onlineTunnels ?? 0}
              suffix="条"
              prefix={<CloudServerOutlined style={{ color: '#0284c7' }} />}
            />
            <Space wrap size={[10, 2]} style={{ fontSize: 12, color: '#64748b', marginTop: 6 }}>
              <span style={{ whiteSpace: 'nowrap' }}>Smux 流: {info?.totalSmuxStreams ?? 0}</span>
              <span style={{ whiteSpace: 'nowrap' }}>
                代理端口: {info?.socks5ActivePorts ?? 0}（并发 {info?.socks5ActiveConns ?? 0}）
              </span>
            </Space>
          </ProCard>
        </Col>
        <Col xs={24} sm={12} xl={6}>
          <ProCard bordered loading={loading} style={{ height: '100%' }}>
            <Statistic
              title="服务持续运行时间"
              value={formatUptime(info?.uptimeSec)}
              prefix={<DatabaseOutlined style={{ color: '#7c3aed' }} />}
              valueStyle={{ fontSize: 'clamp(16px, 1.4vw, 20px)' }}
            />
            <div style={{ fontSize: 12, color: '#64748b', marginTop: 6 }}>
              数据库方言: <Tag color="blue" style={{ marginInlineEnd: 0 }}>{info?.dbDriver || 'sqlite'}</Tag>
            </div>
          </ProCard>
        </Col>
      </Row>

      {/* 全网卡监听、防火墙检查与全链路网络诊断面板 */}
      <NetworkDiagnosticsPanel refreshKey={netRefreshKey} />

      {/* OwnCore 离线 GeoIP / ASN / 纯真 QQWry 数据库热加载管理卡片 */}
      <ProCard
        title={
          <Space wrap>
            <GlobalOutlined style={{ color: '#1677ff' }} />
            <span>离线 IP 归属地与运营商数据库 (OwnCore GeoIP / ASN / 纯真 QQWry)</span>
          </Space>
        }
        bordered
        loading={loading}
        style={{ marginBottom: 16 }}
        headStyle={{ flexWrap: 'wrap', gap: 8 }}
        extra={
          access.canManageConfig && (
            <Button
              type="primary"
              icon={<CloudDownloadOutlined />}
              loading={downloadingTarget === 'all'}
              onClick={() => handleDownloadGeo('all')}
            >
              一键多镜像下载并热加载全部库
            </Button>
          )
        }
      >
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 14 }}
          message={
            geo?.message ||
            '采用离线微秒级 IP 归属地与移动/联通/电信/广电运营商识别引擎，零外部 API 速率限制，且支持公网 IP 防私网/CGNAT 降级保护。'
          }
        />

        <Row gutter={[16, 16]}>
          {geoItems.map((item) => (
            <Col key={item.kind} xs={24} lg={8}>
              <div
                style={{
                  border: '1px solid #e2e8f0',
                  borderRadius: 10,
                  padding: 14,
                  background: '#f8fafc',
                  height: '100%',
                  display: 'flex',
                  flexDirection: 'column',
                  justifyContent: 'space-between',
                }}
              >
                <div>
                  <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'flex-start', gap: 8 }}>
                    <Typography.Text strong style={{ minWidth: 0, flex: 1 }}>
                      {item.title}
                    </Typography.Text>
                    {item.loaded ? (
                      <Tag
                        color="green"
                        icon={<CheckCircleOutlined />}
                        style={{ flexShrink: 0, marginInlineEnd: 0 }}
                      >
                        已加载
                      </Tag>
                    ) : (
                      <Tag color="default" style={{ flexShrink: 0, marginInlineEnd: 0 }}>
                        启发式兜底
                      </Tag>
                    )}
                  </div>
                  <div className="pm-mono" style={{ fontSize: 12, color: '#475569', marginTop: 6 }}>
                    文件: {item.fileLabel} {item.size ? `(${formatBytes(item.size)})` : ''}
                  </div>
                  {item.extra && (
                    <div style={{ fontSize: 12, color: '#64748b', marginTop: 2 }}>版本: {item.extra}</div>
                  )}
                  <div style={{ fontSize: 12, color: '#94a3b8', marginTop: 2 }}>
                    更新: {item.updatedAt ? formatTime(item.updatedAt) : '尚未下载离线库'}
                  </div>
                </div>

                {access.canManageConfig && (
                  <Space style={{ marginTop: 12 }} wrap>
                    <Button
                      size="small"
                      icon={<CloudDownloadOutlined />}
                      loading={downloadingTarget === item.kind}
                      onClick={() => handleDownloadGeo(item.kind)}
                    >
                      在线更新
                    </Button>
                    <Upload
                      showUploadList={false}
                      beforeUpload={(f) => {
                        handleUploadGeo(item.kind, f);
                        return false;
                      }}
                    >
                      <Button
                        size="small"
                        icon={<UploadOutlined />}
                        loading={uploadingKind === item.kind}
                      >
                        手动上传
                      </Button>
                    </Upload>
                  </Space>
                )}
              </div>
            </Col>
          ))}
        </Row>
      </ProCard>

      <ProCard title="服务端构建与环境明细" bordered loading={loading}>
        <AdaptiveDescriptions
          maxColumns={3}
          twoColMinWidth={580}
          threeColMinWidth={940}
          bordered
          size="small"
        >
          <AdaptiveDescriptions.Item label="系统版本">
            <Tag color="blue">{info?.version || '-'}</Tag>
          </AdaptiveDescriptions.Item>
          <AdaptiveDescriptions.Item label="Git Commit">
            <span className="pm-mono" style={{ wordBreak: 'break-all' }}>
              {info?.commit || '-'}
            </span>
          </AdaptiveDescriptions.Item>
          <AdaptiveDescriptions.Item label="编译时间">{info?.buildTime || '-'}</AdaptiveDescriptions.Item>
          <AdaptiveDescriptions.Item label="Go Runtime">{info?.goVersion || '-'}</AdaptiveDescriptions.Item>
          <AdaptiveDescriptions.Item label="操作系统 / 架构">
            {info ? `${info.os} / ${info.arch}` : '-'}
          </AdaptiveDescriptions.Item>
          <AdaptiveDescriptions.Item label="启动时间">{formatTime(info?.startedAt)}</AdaptiveDescriptions.Item>
          <AdaptiveDescriptions.Item label="数据库驱动">
            <Tag color="purple">{info?.dbDriver || '-'}</Tag>
          </AdaptiveDescriptions.Item>
          <AdaptiveDescriptions.Item label="统一 SOCKS5 监听">
            <span className="pm-mono">{info?.socks5UnifiedAddr || ':1080'}</span>
          </AdaptiveDescriptions.Item>
          <AdaptiveDescriptions.Item label="SOCKS5 累计转发">
            <Space size={6} wrap>
              <span>上传 {formatBytes(info?.socks5TotalTxBytes)}</span>
              <span>/</span>
              <span>下载 {formatBytes(info?.socks5TotalRxBytes)}</span>
            </Space>
          </AdaptiveDescriptions.Item>
        </AdaptiveDescriptions>
      </ProCard>
    </PageContainer>
  );
};

export default ServerStatusPage;
