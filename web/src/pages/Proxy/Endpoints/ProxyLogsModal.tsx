import { DeleteOutlined, ReloadOutlined } from '@ant-design/icons';
import {
  Alert,
  Button,
  Col,
  Input,
  Popconfirm,
  Row,
  Select,
  Space,
  Table,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import React, { useCallback, useEffect, useState } from 'react';
import WorkspaceModal from '@/components/Layout/WorkspaceModal';
import { clearProxyLogs, listProxyLogs } from '@/services/proxy';
import { formatBytes, formatTime } from '@/utils/format';

export interface ProxyLogsModalProps {
  open: boolean;
  onClose: () => void;
  ports: API.DeviceProxyPort[];
  canManage?: boolean;
  initialDeviceId?: number;
}

const STATUS_META: Record<string, { label: string; color: string }> = {
  ok: { label: '转发成功', color: 'success' },
  auth_failed: { label: '鉴权失败', color: 'error' },
  dial_failed: { label: '蜂窝拨号失败', color: 'warning' },
  rejected: { label: '策略拒绝', color: 'volcano' },
};

const PROTOCOL_META: Record<string, { label: string; color: string }> = {
  socks5: { label: 'SOCKS5', color: 'blue' },
  http: { label: 'HTTP', color: 'cyan' },
  https_connect: { label: 'HTTPS 隧道', color: 'geekblue' },
};

const ProxyLogsModal: React.FC<ProxyLogsModalProps> = ({
  open,
  onClose,
  ports,
  canManage = false,
  initialDeviceId,
}) => {
  const [loading, setLoading] = useState(false);
  const [list, setList] = useState<API.ProxyAccessLog[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);

  const [deviceId, setDeviceId] = useState<number | undefined>(initialDeviceId);
  const [protocol, setProtocol] = useState<string>('');
  const [status, setStatus] = useState<string>('');
  const [keyword, setKeyword] = useState<string>('');

  const fetchLogs = useCallback(
    async (
      nextPage = page,
      nextPageSize = pageSize,
      filters?: {
        deviceId?: number;
        protocol?: string;
        status?: string;
        keyword?: string;
      },
    ) => {
      setLoading(true);
      try {
        const effDeviceId = filters ? filters.deviceId : deviceId;
        const effProto = filters ? filters.protocol : protocol;
        const effStatus = filters ? filters.status : status;
        const effKeyword = filters ? filters.keyword : keyword;

        const res = await listProxyLogs({
          page: nextPage,
          pageSize: nextPageSize,
          deviceId: effDeviceId,
          protocol: effProto || undefined,
          status: effStatus || undefined,
          keyword: effKeyword?.trim() || undefined,
        });
        if (Array.isArray(res)) {
          setList(res);
          setTotal(res.length);
        } else {
          setList(res?.list || []);
          setTotal(res?.total ?? (res?.list?.length || 0));
        }
      } finally {
        setLoading(false);
      }
    },
    [page, pageSize, deviceId, protocol, status, keyword],
  );

  useEffect(() => {
    if (open) {
      setDeviceId(initialDeviceId);
      setPage(1);
      fetchLogs(1, pageSize, {
        deviceId: initialDeviceId,
        protocol,
        status,
        keyword,
      });
    }
  }, [open, initialDeviceId]); // eslint-disable-line react-hooks/exhaustive-deps

  const columns: ColumnsType<API.ProxyAccessLog> = [
    {
      title: '请求时间',
      dataIndex: 'createdAt',
      width: 138,
      render: (v) => (
        <span className="pm-mono" style={{ fontSize: 12, whiteSpace: 'nowrap' }}>
          {formatTime(v, 'MM-DD HH:mm:ss')}
        </span>
      ),
    },
    {
      title: '手机设备 / 端口',
      width: 180,
      render: (_, r) => (
        <div style={{ fontSize: 12 }}>
          <Space size={4} wrap>
            <b>{r.deviceName || (r.deviceId ? `设备 #${r.deviceId}` : '未路由')}</b>
            {r.port ? (
              <Tag color="blue" className="pm-mono" style={{ marginInlineEnd: 0 }}>
                :{r.port}
              </Tag>
            ) : null}
          </Space>
          {r.assetCode ? (
            <div style={{ color: '#64748b', fontSize: 11 }}>{r.assetCode}</div>
          ) : null}
        </div>
      ),
    },
    {
      title: '协议',
      dataIndex: 'protocol',
      width: 102,
      render: (v) => {
        const meta = PROTOCOL_META[v] || {
          label: (v || 'socks5').toUpperCase(),
          color: 'default',
        };
        return <Tag color={meta.color}>{meta.label}</Tag>;
      },
    },
    {
      title: '来源客户端',
      width: 150,
      render: (_, r) => (
        <div style={{ fontSize: 12 }}>
          <div className="pm-mono">{r.clientIp || '-'}</div>
          <div style={{ color: '#64748b', fontSize: 11 }}>
            {r.username ? `账号: ${r.username}` : '免密直连'}
          </div>
        </div>
      ),
    },
    {
      title: '目标地址',
      width: 220,
      ellipsis: true,
      render: (_, r) => {
        const target = r.targetHost
          ? `${r.targetHost}${r.targetPort ? `:${r.targetPort}` : ''}`
          : '-';
        return (
          <Tooltip title={target}>
            <span className="pm-mono" style={{ fontSize: 12 }}>
              {target}
            </span>
          </Tooltip>
        );
      },
    },
    {
      title: '状态与排障原因',
      dataIndex: 'status',
      width: 205,
      render: (_, r) => {
        const meta = STATUS_META[r.status] || { label: r.status || '-', color: 'default' };
        return (
          <div style={{ fontSize: 12 }}>
            <Tag color={meta.color}>{meta.label}</Tag>
            {r.errorMsg && (
              <Tooltip title={r.errorMsg}>
                <div
                  style={{
                    color: '#dc2626',
                    fontSize: 11,
                    marginTop: 2,
                    overflow: 'hidden',
                    textOverflow: 'ellipsis',
                    whiteSpace: 'nowrap',
                    maxWidth: 190,
                  }}
                >
                  {r.errorMsg}
                </div>
              </Tooltip>
            )}
          </div>
        );
      },
    },
    {
      title: '流量 / 耗时',
      width: 125,
      render: (_, r) => (
        <div style={{ fontSize: 12, whiteSpace: 'nowrap' }}>
          <div>{formatBytes((r.txBytes || 0) + (r.rxBytes || 0))}</div>
          <Typography.Text type="secondary" style={{ fontSize: 11 }} className="pm-mono">
            {r.durationMs ?? 0} ms
          </Typography.Text>
        </div>
      ),
    },
  ];

  return (
    <WorkspaceModal
      title="代理请求实时连接与排障日志"
      open={open}
      onCancel={onClose}
      defaultWidth="min(1280px, 94vw)"
      allowFullscreen
      footer={null}
      headerExtra={
        <Space size={8} wrap>
          <Button
            size="small"
            icon={<ReloadOutlined />}
            loading={loading}
            onClick={() => fetchLogs(page, pageSize)}
          >
            刷新
          </Button>
          {canManage && (
            <Popconfirm
              title={
                deviceId
                  ? '确认清空当前所选手机的代理访问日志？'
                  : '确认清空权限范围内全部代理访问日志？'
              }
              onConfirm={async () => {
                const res = await clearProxyLogs(deviceId);
                message.success(
                  `已清理代理日志${typeof res?.deleted === 'number' ? ` (${res.deleted} 条)` : ''}`,
                );
                setPage(1);
                fetchLogs(1, pageSize);
              }}
            >
              <Button size="small" danger icon={<DeleteOutlined />}>
                清空日志
              </Button>
            </Popconfirm>
          )}
        </Space>
      }
    >
      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 12 }}
        message="排障提示：当外部软件无法通过代理上网时，可在此查看请求是否到达服务端、使用的协议（SOCKS5/HTTP）、是否触发公网账密拦截（鉴权失败）或手机移动数据异常（蜂窝拨号失败）。"
      />

      <Row gutter={[10, 10]} style={{ marginBottom: 12 }}>
        <Col xs={24} sm={12} md={6}>
          <Select
            allowClear
            showSearch
            optionFilterProp="label"
            style={{ width: '100%' }}
            placeholder="按手机设备筛选"
            value={deviceId}
            onChange={(val) => {
              setDeviceId(val);
              setPage(1);
              fetchLogs(1, pageSize, { deviceId: val, protocol, status, keyword });
            }}
            options={ports.map((p) => ({
              label: `${p.deviceName || `设备 #${p.deviceId}`}${p.port ? ` (:${p.port})` : ''}`,
              value: p.deviceId,
            }))}
          />
        </Col>
        <Col xs={24} sm={12} md={4}>
          <Select
            allowClear
            style={{ width: '100%' }}
            placeholder="协议类型"
            value={protocol || undefined}
            onChange={(val) => {
              const next = val || '';
              setProtocol(next);
              setPage(1);
              fetchLogs(1, pageSize, { deviceId, protocol: next, status, keyword });
            }}
            options={[
              { label: 'SOCKS5', value: 'socks5' },
              { label: 'HTTP', value: 'http' },
              { label: 'HTTPS 隧道', value: 'https_connect' },
            ]}
          />
        </Col>
        <Col xs={24} sm={12} md={5}>
          <Select
            allowClear
            style={{ width: '100%' }}
            placeholder="连接状态"
            value={status || undefined}
            onChange={(val) => {
              const next = val || '';
              setStatus(next);
              setPage(1);
              fetchLogs(1, pageSize, { deviceId, protocol, status: next, keyword });
            }}
            options={[
              { label: '转发成功 (ok)', value: 'ok' },
              { label: '鉴权失败 (auth_failed)', value: 'auth_failed' },
              { label: '蜂窝拨号失败 (dial_failed)', value: 'dial_failed' },
              { label: '策略拒绝 (rejected)', value: 'rejected' },
            ]}
          />
        </Col>
        <Col xs={24} sm={12} md={9}>
          <Input.Search
            allowClear
            value={keyword}
            onChange={(e) => setKeyword(e.target.value)}
            onSearch={(val) => {
              setPage(1);
              fetchLogs(1, pageSize, { deviceId, protocol, status, keyword: val });
            }}
            placeholder="搜索目标域名 / 来源客户端 IP / 账号 / 错误原因"
          />
        </Col>
      </Row>

      <Table<API.ProxyAccessLog>
        rowKey="id"
        size="small"
        loading={loading}
        dataSource={list}
        columns={columns}
        scroll={{ x: 'max-content' }}
        pagination={{
          current: page,
          pageSize,
          total,
          showSizeChanger: true,
          showTotal: (t) => `共 ${t} 条代理请求记录`,
          onChange: (nextP, nextPs) => {
            setPage(nextP);
            setPageSize(nextPs);
            fetchLogs(nextP, nextPs);
          },
        }}
      />
    </WorkspaceModal>
  );
};

export default ProxyLogsModal;
