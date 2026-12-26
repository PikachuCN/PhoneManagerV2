import {
  CloudServerOutlined,
  DashboardOutlined,
  DatabaseOutlined,
  ReloadOutlined,
  ThunderboltOutlined,
} from '@ant-design/icons';
import { PageContainer, ProCard } from '@ant-design/pro-components';
import { Button, Col, Descriptions, Row, Space, Statistic, Tag } from 'antd';
import React, { useEffect, useState } from 'react';
import { getServerInfo } from '@/services/system';
import { formatBytes, formatTime, formatUptime } from '@/utils/format';

const ServerStatusPage: React.FC = () => {
  const [loading, setLoading] = useState(false);
  const [info, setInfo] = useState<API.ServerInfo | null>(null);

  const load = async () => {
    setLoading(true);
    try {
      const data = await getServerInfo();
      setInfo(data);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    load();
  }, []);

  return (
    <PageContainer
      title="Go 服务端运行态监控"
      subTitle="实时查看单二进制服务端内存占用、协程数量、反向隧道会话、代理端口与数据库方言状态"
      extra={[
        <Button key="refresh" icon={<ReloadOutlined />} loading={loading} onClick={load}>
          刷新状态
        </Button>,
      ]}
    >
      <Row gutter={[16, 16]} style={{ marginBottom: 16 }}>
        <Col xs={12} md={6}>
          <ProCard bordered loading={loading}>
            <Statistic
              title="Go 堆内存占用 (Alloc)"
              value={info ? `${info.memAllocMB.toFixed(1)} MB` : '-'}
              prefix={<DashboardOutlined style={{ color: '#1677ff' }} />}
            />
            <div style={{ fontSize: 12, color: '#64748b', marginTop: 6 }}>
              系统申请总量 (Sys): {info ? `${info.memSysMB.toFixed(1)} MB` : '-'} · GC: {info?.numGC ?? 0}
            </div>
          </ProCard>
        </Col>
        <Col xs={12} md={6}>
          <ProCard bordered loading={loading}>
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
        <Col xs={12} md={6}>
          <ProCard bordered loading={loading}>
            <Statistic
              title="活跃 Smux 反向隧道"
              value={info?.onlineTunnels ?? 0}
              suffix="条"
              prefix={<CloudServerOutlined style={{ color: '#0284c7' }} />}
            />
            <div style={{ fontSize: 12, color: '#64748b', marginTop: 6 }}>
              Smux 流: {info?.totalSmuxStreams ?? 0} · 代理端口: {info?.socks5ActivePorts ?? 0} (并发 {info?.socks5ActiveConns ?? 0})
            </div>
          </ProCard>
        </Col>
        <Col xs={12} md={6}>
          <ProCard bordered loading={loading}>
            <Statistic
              title="服务持续运行时间"
              value={formatUptime(info?.uptimeSec)}
              prefix={<DatabaseOutlined style={{ color: '#7c3aed' }} />}
              valueStyle={{ fontSize: 20 }}
            />
            <div style={{ fontSize: 12, color: '#64748b', marginTop: 6 }}>
              数据库方言: <Tag color="blue">{info?.dbDriver || 'sqlite'}</Tag>
            </div>
          </ProCard>
        </Col>
      </Row>

      <ProCard title="服务端构建与环境明细" bordered loading={loading}>
        <Descriptions column={{ xs: 1, sm: 2, md: 3 }} bordered size="small">
          <Descriptions.Item label="系统版本">
            <Tag color="blue">{info?.version || '-'}</Tag>
          </Descriptions.Item>
          <Descriptions.Item label="Git Commit">
            <span className="pm-mono">{info?.commit || '-'}</span>
          </Descriptions.Item>
          <Descriptions.Item label="编译时间">{info?.buildTime || '-'}</Descriptions.Item>
          <Descriptions.Item label="Go Runtime">{info?.goVersion || '-'}</Descriptions.Item>
          <Descriptions.Item label="操作系统 / 架构">
            {info ? `${info.os} / ${info.arch}` : '-'}
          </Descriptions.Item>
          <Descriptions.Item label="启动时间">{formatTime(info?.startedAt)}</Descriptions.Item>
          <Descriptions.Item label="数据库驱动">
            <Tag color="purple">{info?.dbDriver || '-'}</Tag>
          </Descriptions.Item>
          <Descriptions.Item label="统一 SOCKS5 监听">
            <span className="pm-mono">{info?.socks5UnifiedAddr || ':1080'}</span>
          </Descriptions.Item>
          <Descriptions.Item label="SOCKS5 累计转发">
            <Space size={6}>
              <span>上传 {formatBytes(info?.socks5TotalTxBytes)}</span>
              <span>/</span>
              <span>下载 {formatBytes(info?.socks5TotalRxBytes)}</span>
            </Space>
          </Descriptions.Item>
        </Descriptions>
      </ProCard>
    </PageContainer>
  );
};

export default ServerStatusPage;
