import { DeleteOutlined, EditOutlined, PlusOutlined } from '@ant-design/icons';
import {
  ModalForm,
  PageContainer,
  ProFormDigit,
  ProFormSelect,
  ProFormSwitch,
  ProFormText,
  ProFormTextArea,
  ProTable,
} from '@ant-design/pro-components';
import type { ActionType, ProColumns } from '@ant-design/pro-components';
import { Button, Popconfirm, Space, Tag, message } from 'antd';
import React, { useEffect, useRef, useState } from 'react';
import { listDeviceGroups } from '@/services/deviceGroup';
import {
  createProxyAccount,
  deleteProxyAccount,
  getProxyAccountById,
  listProxyAccounts,
  updateProxyAccount,
} from '@/services/proxy';
import { formatBytes, formatTime } from '@/utils/format';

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
      width: 150,
      fixed: 'left',
      render: (v) => <b className="pm-mono pm-nowrap-code">{String(v)}</b>,
    },
    {
      title: '状态',
      dataIndex: 'enabled',
      width: 85,
      render: (_, r) => (r.enabled ? <Tag color="green">启用</Tag> : <Tag>禁用</Tag>),
    },
    {
      title: '授权设备分组',
      dataIndex: 'groupIds',
      width: 200,
      render: (_, r) => {
        const gids = parseGroupIds(r.groupIds);
        return gids.length === 0 ? (
          <Tag color="blue">全部设备</Tag>
        ) : (
          <Space size={4} wrap>
            {gids.map((gid) => (
              <Tag key={gid}>{groupNameMap.get(gid) || `分组 #${gid}`}</Tag>
            ))}
          </Space>
        );
      },
    },
    {
      title: '出网策略',
      dataIndex: 'networkPolicy',
      width: 150,
      render: (v) => <Tag color="purple">{String(v || 'cellular_strict')}</Tag>,
    },
    {
      title: 'IP 白名单',
      dataIndex: 'ipWhitelist',
      width: 150,
      ellipsis: true,
      render: (_, r) => r.ipWhitelist || <Tag>不限制</Tag>,
    },
    {
      title: '并发 / 日配额',
      width: 150,
      render: (_, r) => (
        <span style={{ fontSize: 12 }}>
          并发 {r.maxConcurrency || '不限'} / 日限{' '}
          {r.dailyTrafficQuotaMb ? `${r.dailyTrafficQuotaMb} MB` : '不限'}
        </span>
      ),
    },
    {
      title: '累计流量 / 活跃',
      width: 150,
      render: (_, r) => (
        <span style={{ fontSize: 12 }}>
          {formatBytes((r.totalTxBytes || 0) + (r.totalRxBytes || 0))} · 并发 {r.activeConns ?? 0}
        </span>
      ),
    },
    { title: '备注', dataIndex: 'remark', width: 160, ellipsis: true },
    { title: '创建时间', dataIndex: 'createdAt', width: 165, render: (_, r) => formatTime(r.createdAt) },
    {
      title: '操作',
      valueType: 'option',
      width: 140,
      fixed: 'right',
      render: (_, r) => [
        <Button key="edit" type="link" size="small" icon={<EditOutlined />} onClick={() => openEdit(r)}>
          编辑
        </Button>,
        <Popconfirm
          key="del"
          title={`确认删除代理账号 ${r.username}？`}
          onConfirm={async () => {
            await deleteProxyAccount(r.id);
            message.success('代理账号已删除');
            actionRef.current?.reload();
          }}
        >
          <Button type="link" size="small" danger icon={<DeleteOutlined />}>
            删除
          </Button>
        </Popconfirm>,
      ],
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
        search={false}
        scroll={{ x: 1520 }}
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

      <ModalForm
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
        width="min(680px, 94vw)"
        modalProps={{ destroyOnClose: true }}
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
          colProps={{ span: 12 }}
          rules={[{ required: true, message: '请输入用户名' }]}
          disabled={!!editing}
        />
        <ProFormText.Password
          name="password"
          label={editing ? '新密码（留空不修改）' : '密码'}
          colProps={{ span: 12 }}
          rules={editing ? [] : [{ required: true, message: '请输入密码' }]}
        />
        <ProFormSelect
          name="groupIds"
          label="授权可路由设备分组（留空表示全部）"
          colProps={{ span: 16 }}
          mode="multiple"
          options={groups.map((g) => ({ label: `${g.name} (${g.code})`, value: g.id }))}
        />
        <ProFormSelect
          name="networkPolicy"
          label="默认出网策略"
          colProps={{ span: 8 }}
          options={[
            { label: '严格 4G/5G', value: 'cellular_strict' },
            { label: '优先 4G/5G', value: 'cellular_preferred' },
            { label: '跟随系统', value: 'system_default' },
          ]}
        />
        <ProFormText
          name="ipWhitelist"
          label="来源 IP 白名单 (逗号分隔 CIDR/IP)"
          colProps={{ span: 12 }}
          placeholder="如: 192.168.1.10,10.0.0.0/24"
        />
        <ProFormDigit name="maxConcurrency" label="最大并发数" colProps={{ span: 6 }} min={1} />
        <ProFormDigit name="dailyTrafficQuotaMb" label="日流量配额 (MB)" colProps={{ span: 6 }} min={0} />
        <ProFormSwitch name="enabled" label="启用账号" colProps={{ span: 6 }} />
        <ProFormTextArea name="remark" label="备注说明" colProps={{ span: 18 }} />
      </ModalForm>
    </PageContainer>
  );
};

export default ProxyAccountsPage;
