import { DeleteOutlined, EditOutlined, PlusOutlined } from '@ant-design/icons';
import {
  PageContainer,
  ProFormDigit,
  ProFormSelect,
  ProFormSwitch,
  ProFormText,
  ProFormTextArea,
  ProTable,
} from '@ant-design/pro-components';
import type { ActionType, ProColumns } from '@ant-design/pro-components';
import { Button, Popconfirm, Space, Tag, Tooltip, message } from 'antd';
import React, { useEffect, useRef, useState } from 'react';
import { WorkspaceModalForm } from '@/components/Layout/WorkspaceModal';
import { listDeviceGroups } from '@/services/deviceGroup';
import {
  createProxyAccount,
  deleteProxyAccount,
  getProxyAccountById,
  listProxyAccounts,
  updateProxyAccount,
} from '@/services/proxy';
import { formatBytes, formatTime } from '@/utils/format';

const NETWORK_POLICY_META: Record<string, { label: string; color: string }> = {
  cellular_strict: { label: '严格 4G/5G', color: 'purple' },
  cellular_preferred: { label: '优先 4G/5G', color: 'blue' },
  system_default: { label: '跟随系统', color: 'default' },
};

function parseGroupIds(raw: string | number[] | undefined): number[] {
  if (!raw) return [];
  if (Array.isArray(raw)) return raw;
  try {
    const parsed = JSON.parse(raw);
    return Array.isArray(parsed) ? parsed : [];
  } catch {
    return [];
  }
}

const ProxyAccountsPage: React.FC = () => {
  const actionRef = useRef<ActionType>();
  const [groups, setGroups] = useState<API.DeviceGroup[]>([]);
  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<API.ProxyAccount | null>(null);

  useEffect(() => {
    listDeviceGroups()
      .then((g) => setGroups(Array.isArray(g) ? g : []))
      .catch(() => {});
  }, []);

  const groupNameMap = new Map(groups.map((g) => [g.id, g.name]));

  const openEdit = async (record: API.ProxyAccount) => {
    let fresh = record;
    try {
      fresh = await getProxyAccountById(record.id);
    } catch {}
    setEditing({ ...fresh, groupIds: parseGroupIds(fresh.groupIds) });
    setModalOpen(true);
  };

  const columns: ProColumns<API.ProxyAccount>[] = [
    {
      title: '账号用户名',
      dataIndex: 'username',
      width: 94,
      ellipsis: { showTitle: false },
      render: (_, r) => (
        <Tooltip title={r.username}>
          <b
            className="pm-mono"
            style={{
              display: 'block',
              overflow: 'hidden',
              textOverflow: 'ellipsis',
              whiteSpace: 'nowrap',
            }}
          >
            {r.username}
          </b>
        </Tooltip>
      ),
    },
    {
      title: '状态',
      dataIndex: 'enabled',
      width: 60,
      render: (_, r) =>
        r.enabled ? (
          <Tag color="green" style={{ marginInlineEnd: 0 }}>
            启用
          </Tag>
        ) : (
          <Tag style={{ marginInlineEnd: 0 }}>禁用</Tag>
        ),
    },
    {
      title: '授权分组',
      dataIndex: 'groupIds',
      width: 90,
      render: (_, r) => {
        const gids = parseGroupIds(r.groupIds);
        return gids.length === 0 ? (
          <Tag color="blue" style={{ marginInlineEnd: 0 }}>
            全部设备
          </Tag>
        ) : (
          <Space size={4} wrap>
            {gids.map((gid) => (
              <Tag key={gid} style={{ marginInlineEnd: 0 }}>
                {groupNameMap.get(gid) || `分组 #${gid}`}
              </Tag>
            ))}
          </Space>
        );
      },
    },
    {
      title: '出网策略',
      dataIndex: 'networkPolicy',
      width: 98,
      render: (_, r) => {
        const key = String(r.networkPolicy || 'cellular_strict');
        const meta = NETWORK_POLICY_META[key] || { label: key, color: 'purple' };
        return (
          <Tooltip title={key}>
            <Tag color={meta.color} style={{ marginInlineEnd: 0 }}>
              {meta.label}
            </Tag>
          </Tooltip>
        );
      },
    },
    {
      title: 'IP 白名单',
      dataIndex: 'ipWhitelist',
      width: 86,
      ellipsis: { showTitle: false },
      render: (_, r) =>
        r.ipWhitelist ? (
          <Tooltip title={r.ipWhitelist}>
            <span
              className="pm-mono"
              style={{
                display: 'block',
                fontSize: 12,
                overflow: 'hidden',
                textOverflow: 'ellipsis',
                whiteSpace: 'nowrap',
              }}
            >
              {r.ipWhitelist}
            </span>
          </Tooltip>
        ) : (
          <Tag style={{ marginInlineEnd: 0 }}>不限制</Tag>
        ),
    },
    {
      title: '并发 / 日配额',
      width: 104,
      render: (_, r) => (
        <div style={{ fontSize: 12, whiteSpace: 'nowrap' }}>
          <div>并发: {r.maxConcurrency || '不限'}</div>
          <div style={{ color: '#64748b', fontSize: 11 }}>
            日限: {r.dailyTrafficQuotaMb ? `${r.dailyTrafficQuotaMb} MB` : '不限'}
          </div>
        </div>
      ),
    },
    {
      title: '流量 / 活跃',
      width: 92,
      render: (_, r) => (
        <div style={{ fontSize: 12, whiteSpace: 'nowrap' }}>
          <div>{formatBytes((r.totalTxBytes || 0) + (r.totalRxBytes || 0))}</div>
          <div style={{ color: '#64748b', fontSize: 11 }}>活跃: {r.activeConns ?? 0}</div>
        </div>
      ),
    },
    {
      title: '备注',
      dataIndex: 'remark',
      width: 68,
      ellipsis: { showTitle: false },
      render: (_, r) =>
        r.remark ? (
          <Tooltip title={r.remark}>
            <span
              style={{
                display: 'block',
                overflow: 'hidden',
                textOverflow: 'ellipsis',
                whiteSpace: 'nowrap',
              }}
            >
              {r.remark}
            </span>
          </Tooltip>
        ) : (
          '-'
        ),
    },
    {
      title: '创建时间',
      dataIndex: 'createdAt',
      width: 92,
      render: (_, r) => (
        <div className="pm-mono" style={{ fontSize: 12, lineHeight: 1.35, whiteSpace: 'nowrap' }}>
          <div>{formatTime(r.createdAt, 'YYYY-MM-DD')}</div>
          <div style={{ color: '#64748b', fontSize: 11 }}>
            {formatTime(r.createdAt, 'HH:mm:ss')}
          </div>
        </div>
      ),
    },
    {
      title: '操作',
      width: 136,
      render: (_, r) => (
        <Space size={2} wrap={false}>
          <Button
            type="link"
            size="small"
            style={{ padding: '0 2px', fontSize: 13 }}
            icon={<EditOutlined />}
            onClick={() => openEdit(r)}
          >
            编辑
          </Button>
          <Popconfirm
            title={`确认删除代理账号 ${r.username}？`}
            onConfirm={async () => {
              await deleteProxyAccount(r.id);
              message.success('代理账号已删除');
              actionRef.current?.reload();
            }}
          >
            <Button
              type="link"
              size="small"
              danger
              style={{ padding: '0 2px', fontSize: 13 }}
              icon={<DeleteOutlined />}
            >
              删除
            </Button>
          </Popconfirm>
        </Space>
      ),
    },
  ];

  return (
    <PageContainer
      title="SOCKS5 代理访问账号管理"
      subTitle="统一入口代理鉴权凭据，支持 IP 白名单、授权设备分组范围与并发/日流量配额管控"
    >
      <ProTable<API.ProxyAccount>
        actionRef={actionRef}
        rowKey="id"
        size="small"
        tableLayout="fixed"
        search={false}
        scroll={{ x: 920 }}
        toolBarRender={() => [
          <Button
            key="add"
            type="primary"
            icon={<PlusOutlined />}
            onClick={() => {
              setEditing(null);
              setModalOpen(true);
            }}
          >
            新建代理账号
          </Button>,
        ]}
        request={async () => {
          const list = await listProxyAccounts();
          return { data: Array.isArray(list) ? list : [], success: true };
        }}
        columns={columns}
        pagination={false}
      />

      <WorkspaceModalForm
        title={editing ? `编辑代理账号 — ${editing.username}` : '新建 SOCKS5 代理账号'}
        open={modalOpen}
        onOpenChange={setModalOpen}
        initialValues={
          editing || {
            enabled: true,
            networkPolicy: 'cellular_strict',
            maxConcurrency: 100,
            dailyTrafficQuotaMb: 0,
            groupIds: [],
          }
        }
        grid
        rowProps={{ gutter: 16 }}
        defaultWidth="min(780px, 94vw)"
        allowFullscreen
        onFinish={async (values) => {
          if (editing) {
            await updateProxyAccount(editing.id, values);
            message.success('代理账号已更新');
          } else {
            await createProxyAccount(values);
            message.success('代理账号已创建');
          }
          setModalOpen(false);
          actionRef.current?.reload();
          return true;
        }}
      >
        <ProFormText
          name="username"
          label="用户名"
          colProps={{ xs: 24, sm: 12 }}
          rules={[{ required: true, message: '请输入用户名' }]}
          disabled={!!editing}
        />
        <ProFormText.Password
          name="password"
          label={editing ? '新密码（留空不修改）' : '密码'}
          colProps={{ xs: 24, sm: 12 }}
          rules={editing ? [] : [{ required: true, message: '请输入密码' }]}
        />
        <ProFormSelect
          name="groupIds"
          label="授权可路由设备分组（留空表示全部）"
          colProps={{ xs: 24, sm: 12, md: 16 }}
          mode="multiple"
          options={groups.map((g) => ({ label: `${g.name} (${g.code})`, value: g.id }))}
        />
        <ProFormSelect
          name="networkPolicy"
          label="默认出网策略"
          colProps={{ xs: 24, sm: 12, md: 8 }}
          options={[
            { label: '严格 4G/5G', value: 'cellular_strict' },
            { label: '优先 4G/5G', value: 'cellular_preferred' },
            { label: '跟随系统', value: 'system_default' },
          ]}
        />
        <ProFormText
          name="ipWhitelist"
          label="来源 IP 白名单 (逗号分隔 CIDR/IP)"
          colProps={{ span: 24 }}
          placeholder="如: 192.168.1.10,10.0.0.0/24"
        />
        <ProFormDigit
          name="maxConcurrency"
          label="最大并发数"
          colProps={{ xs: 24, sm: 12, md: 8 }}
          min={1}
          fieldProps={{ style: { width: '100%' } }}
        />
        <ProFormDigit
          name="dailyTrafficQuotaMb"
          label="日流量配额 (MB)"
          colProps={{ xs: 24, sm: 12, md: 8 }}
          min={0}
          fieldProps={{ style: { width: '100%' } }}
        />
        <ProFormSwitch
          name="enabled"
          label="启用账号"
          colProps={{ xs: 24, sm: 12, md: 8 }}
        />
        <ProFormTextArea
          name="remark"
          label="备注说明"
          colProps={{ span: 24 }}
          fieldProps={{ rows: 3 }}
        />
      </WorkspaceModalForm>
    </PageContainer>
  );
};

export default ProxyAccountsPage;
