import { PageContainer, ProTable } from '@ant-design/pro-components';
import type { ProColumns } from '@ant-design/pro-components';
import { Tag, Tooltip } from 'antd';
import React from 'react';
import { listAuditLogs } from '@/services/system';
import { formatTime } from '@/utils/format';

const AuditLogsPage: React.FC = () => {
  const columns: ProColumns<API.AuditLog>[] = [
    {
      title: '关键词',
      dataIndex: 'keyword',
      hideInTable: true,
      fieldProps: { placeholder: '用户名 / 动作 / 路径 / 详情' },
    },
    {
      title: '时间',
      dataIndex: 'createdAt',
      width: 142,
      search: false,
      render: (_, r) => (
        <span style={{ fontSize: 12, whiteSpace: 'nowrap' }}>{formatTime(r.createdAt)}</span>
      ),
    },
    { title: '操作人', dataIndex: 'username', width: 92, ellipsis: true },
    {
      title: '动作',
      dataIndex: 'action',
      width: 168,
      render: (_, r) => (
        <Tooltip title={r.action || '-'}>
          <Tag color="blue" className="pm-tag-ellipsis" style={{ maxWidth: 152, marginInlineEnd: 0 }}>
            {r.action || '-'}
          </Tag>
        </Tooltip>
      ),
    },
    {
      title: '方法 / 路径',
      width: 178,
      search: false,
      render: (_, r) => {
        const method = r.method || 'API';
        const target = r.path || r.resource || '-';
        return (
          <Tooltip title={`${method} ${target}`}>
            <div
              style={{
                display: 'flex',
                alignItems: 'center',
                gap: 6,
                minWidth: 0,
                maxWidth: '100%',
              }}
            >
              <Tag style={{ flexShrink: 0, marginInlineEnd: 0 }}>{method}</Tag>
              <span
                className="pm-mono"
                style={{
                  fontSize: 12,
                  overflow: 'hidden',
                  textOverflow: 'ellipsis',
                  whiteSpace: 'nowrap',
                  minWidth: 0,
                  flex: 1,
                }}
              >
                {target}
              </span>
            </div>
          </Tooltip>
        );
      },
    },
    {
      title: '状态码',
      dataIndex: 'statusCode',
      width: 68,
      search: false,
      render: (_, r) =>
        r.statusCode ? (
          <Tag color={r.statusCode < 400 ? 'green' : 'red'} style={{ marginInlineEnd: 0 }}>
            {r.statusCode}
          </Tag>
        ) : (
          '-'
        ),
    },
    { title: '来源 IP', dataIndex: 'clientIp', width: 100, ellipsis: true, search: false },
    { title: '详情', dataIndex: 'detail', width: 172, ellipsis: true, search: false },
  ];

  return (
    <PageContainer title="操作审计日志" subTitle="全量记录管理员登录、远程 WebADB/无障碍接入、设备指令、权限变更与代理配置修改">
      <ProTable<API.AuditLog>
        rowKey="id"
        search={{ labelWidth: 'auto' }}
        tableLayout="fixed"
        scroll={{ x: 920 }}
        request={async (params) => {
          const res = await listAuditLogs({
            page: params.current || 1,
            pageSize: params.pageSize || 20,
            keyword: params.keyword,
            username: params.username,
            action: params.action,
          });
          const items = Array.isArray(res) ? res : res?.list || [];
          const total = Array.isArray(res) ? res.length : res?.total ?? items.length;
          return { data: items, total, success: true };
        }}
        columns={columns}
        pagination={{ defaultPageSize: 20, showSizeChanger: true }}
      />
    </PageContainer>
  );
};

export default AuditLogsPage;
