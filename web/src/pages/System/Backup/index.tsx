import {
  CloudDownloadOutlined,
  DatabaseOutlined,
  DeleteOutlined,
  PlusOutlined,
  WarningOutlined,
} from '@ant-design/icons';
import { PageContainer, ProCard, ProTable } from '@ant-design/pro-components';
import type { ActionType, ProColumns } from '@ant-design/pro-components';
import {
  Alert,
  Button,
  Checkbox,
  Col,
  Input,
  InputNumber,
  Popconfirm,
  Row,
  Space,
  Tag,
  Tooltip,
  message,
} from 'antd';
import React, { useRef, useState } from 'react';
import {
  createBackup,
  deleteBackup,
  downloadBackup,
  listBackups,
  purgeSystemData,
} from '@/services/system';
import { formatBytes, formatTime } from '@/utils/format';

const BackupPage: React.FC = () => {
  const actionRef = useRef<ActionType>();
  const [creating, setCreating] = useState(false);

  // 全局数据清理
  const [retentionDays, setRetentionDays] = useState(30);
  const [targets, setTargets] = useState<string[]>(['logs', 'snapshots', 'audit_logs', 'alert_history']);
  const [purgeText, setPurgeText] = useState('');
  const [purging, setPurging] = useState(false);

  const handleCreateBackup = async () => {
    setCreating(true);
    try {
      await createBackup();
      message.success('在线快照备份创建成功');
      actionRef.current?.reload();
    } finally {
      setCreating(false);
    }
  };

  const handlePurge = async () => {
    if (purgeText.trim() !== 'PURGE') {
      message.error('请完整输入 PURGE 确认执行全局历史数据清理');
      return;
    }
    setPurging(true);
    try {
      await purgeSystemData({ confirm: 'PURGE', retentionDays });
      message.success('历史数据清理完成');
      setPurgeText('');
    } finally {
      setPurging(false);
    }
  };

  const columns: ProColumns<API.BackupItem>[] = [
    {
      title: '备份文件名',
      dataIndex: 'fileName',
      width: 260,
      ellipsis: true,
      render: (_, r) => (
        <Tooltip title={r.fileName || ''}>
          <b
            className="pm-mono pm-nowrap-code"
            style={{
              display: 'inline-block',
              maxWidth: '100%',
              overflow: 'hidden',
              textOverflow: 'ellipsis',
              whiteSpace: 'nowrap',
              verticalAlign: 'bottom',
            }}
          >
            {r.fileName}
          </b>
        </Tooltip>
      ),
    },
    {
      title: '格式',
      dataIndex: 'format',
      width: 100,
      render: (_, r) => (
        <Tag color="blue" style={{ marginInlineEnd: 0 }}>
          {r.format || 'snapshot'}
        </Tag>
      ),
    },
    { title: '大小', dataIndex: 'size', width: 105, render: (_, r) => formatBytes(r.size) },
    {
      title: '创建时间',
      dataIndex: 'createdAt',
      width: 155,
      render: (_, r) => (
        <span style={{ whiteSpace: 'nowrap' }}>{formatTime(r.createdAt)}</span>
      ),
    },
    {
      title: '操作',
      valueType: 'option',
      width: 145,
      render: (_, r) => [
        <Space key="actions" size={4} style={{ whiteSpace: 'nowrap' }}>
          <Button
            type="link"
            size="small"
            style={{ paddingInline: 4 }}
            icon={<CloudDownloadOutlined />}
            onClick={() => downloadBackup(r.fileName)}
          >
            下载
          </Button>
          <Popconfirm
            title={`确认删除备份文件 ${r.fileName}？`}
            onConfirm={async () => {
              await deleteBackup(r.fileName);
              message.success('已删除');
              actionRef.current?.reload();
            }}
          >
            <Button type="link" size="small" danger style={{ paddingInline: 4 }} icon={<DeleteOutlined />}>
              删除
            </Button>
          </Popconfirm>
        </Space>,
      ],
    },
  ];

  return (
    <PageContainer
      title="数据库在线备份与历史数据清理"
      subTitle="SQLite 模式下采用原子 VACUUM INTO 热备份；PostgreSQL / MySQL 模式导出跨库逻辑快照"
    >
      <Row gutter={[16, 16]}>
        <Col span={24}>
          <ProTable<API.BackupItem>
            headerTitle={
              <Space>
                <DatabaseOutlined style={{ color: '#1677ff' }} />
                <span>备份快照列表</span>
              </Space>
            }
            actionRef={actionRef}
            rowKey="fileName"
            search={false}
            tableLayout="fixed"
            scroll={{ x: 780 }}
            toolBarRender={() => [
              <Button
                key="create"
                type="primary"
                icon={<PlusOutlined />}
                loading={creating}
                onClick={handleCreateBackup}
              >
                立即创建在线备份
              </Button>,
            ]}
            request={async () => {
              const list = await listBackups();
              return { data: Array.isArray(list) ? list : [], success: true };
            }}
            columns={columns}
            pagination={false}
          />
        </Col>

        <Col span={24}>
          <ProCard
            title={
              <Space style={{ color: '#ef4444' }}>
                <WarningOutlined />
                <span>全局历史数据清理（高危操作）</span>
              </Space>
            }
            bordered
          >
            <Alert
              type="warning"
              showIcon
              style={{ marginBottom: 16 }}
              message="清理操作不可逆，将按保留天数批量清除选中的历史时序/日志数据（不影响设备主档、代理账号与角色配置）。"
            />
            <Space direction="vertical" size={14} style={{ width: '100%' }}>
              <Space wrap>
                <span>保留最近天数:</span>
                <InputNumber min={0} max={365} value={retentionDays} onChange={(v) => setRetentionDays(v ?? 30)} />
                <span style={{ color: '#64748b', fontSize: 12 }}>（0 表示清除选中类型的全部历史记录）</span>
              </Space>

              <Checkbox.Group
                value={targets}
                onChange={(vals) => setTargets(vals as string[])}
                style={{ display: 'flex', flexWrap: 'wrap', gap: '8px 16px' }}
                options={[
                  { label: '设备客户端日志 (DeviceLog)', value: 'logs' },
                  { label: '时序状态快照 (DeviceStatusSnapshot)', value: 'snapshots' },
                  { label: '告警历史记录 (AlertHistory)', value: 'alert_history' },
                  { label: '管理操作审计日志 (SysAuditLog)', value: 'audit_logs' },
                  { label: 'OpenAPI 调用日志 (OpenApiLog)', value: 'openapi_logs' },
                ]}
              />

              <Space.Compact style={{ maxWidth: 420, width: '100%' }}>
                <Input
                  placeholder="请输入 PURGE 确认执行"
                  value={purgeText}
                  onChange={(e) => setPurgeText(e.target.value)}
                />
                <Button danger type="primary" loading={purging} onClick={handlePurge}>
                  执行全局清理
                </Button>
              </Space.Compact>
            </Space>
          </ProCard>
        </Col>
      </Row>
    </PageContainer>
  );
};

export default BackupPage;
