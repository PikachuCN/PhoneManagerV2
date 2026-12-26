import { PageContainer, ProTable } from '@ant-design/pro-components';
import type { ProColumns } from '@ant-design/pro-components';
import { Tag } from 'antd';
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
    { title: '时间', dataIndex: 'createdAt', width: 170, search: false, render: (_, r) => formatTime(r.createdAt) },
    { title: '操作人', dataIndex: 'username', width: 130 },
    { title: '动作', dataIndex: 'action', width: 160, render: (v) => <Tag color="blue">{String(v || '-')}</Tag> },
    {
      title: '方法 / 路径',
      width: 260,
      search: false,
      render: (_, r) => (
        <span className="pm-mono" style={{ fontSize: 12 }}>
          <Tag>{r.method || 'API'}</Tag>
          {r.path || r.resource || '-'}
        </span>
      ),
    },
    {
      title: '状态码',
      dataIndex: 'statusCode',
      width: 85,
      search: false,
      render: (_, r) =>
        r.statusCode ? <Tag color={r.statusCode < 400 ? 'green' : 'red'}>{r.statusCode}</Tag> : '-',
    },
    { title: '来源 IP', dataIndex: 'clientIp', width: 130, search: false },
    { title: '详情', dataIndex: 'detail', ellipsis: true, search: false },
  ];

  return (
    <PageContainer title="操作审计日志" subTitle="全量记录管理员登录、远程 WebADB/无障碍接入、设备指令、权限变更与代理配置修改">
      <ProTable<API.AuditLog>
        rowKey="id"
        search={{ labelWidth: 'auto' }}
        scroll={{ x: 1100 }}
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
