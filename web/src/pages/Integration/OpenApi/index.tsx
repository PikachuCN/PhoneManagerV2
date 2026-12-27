import { CopyOutlined, KeyOutlined, PlusOutlined } from '@ant-design/icons';
import {
  PageContainer,
  ProFormCheckbox,
  ProFormSwitch,
  ProFormText,
  ProFormTextArea,
  ProTable,
} from '@ant-design/pro-components';
import type { ActionType, ProColumns } from '@ant-design/pro-components';
import { Alert, Button, Modal, Popconfirm, Space, Tabs, Tag, Tooltip, Typography, message } from 'antd';
import React, { useEffect, useRef, useState } from 'react';
import { WorkspaceModalForm } from '@/components/Layout/WorkspaceModal';
import {
  createOpenApiKey,
  deleteOpenApiKey,
  getOpenApiKeyById,
  listOpenApiKeys,
  listOpenApiLogs,
  listOpenApiPermissions,
  refreshOpenApiKeySecret,
  updateOpenApiKey,
} from '@/services/integration';
import { copyText, formatTime } from '@/utils/format';

const DEFAULT_OPENAPI_PERMS: API.OpenApiPermissionDef[] = [
  { code: 'openapi:device:list', name: '查询设备列表', module: '设备接口', description: '分页查询托管设备状态' },
  { code: 'openapi:device:detail', name: '查询设备详情', module: '设备接口', description: '按 ID/UUID/资产编号查单台详情' },
  { code: 'openapi:proxy:list', name: '查询可用代理池', module: '代理接口', description: '查询在线蜂窝就绪代理节点' },
];

const OpenApiPage: React.FC = () => {
  const keyActionRef = useRef<ActionType>();
  const [permDefs, setPermDefs] = useState<API.OpenApiPermissionDef[]>(DEFAULT_OPENAPI_PERMS);
  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<API.OpenApiKey | null>(null);
  const [revealPair, setRevealPair] = useState<{ accessKey: string; secretKey: string } | null>(null);

  useEffect(() => {
    listOpenApiPermissions()
      .then((list) => {
        if (Array.isArray(list) && list.length > 0) setPermDefs(list);
      })
      .catch(() => {});
  }, []);

  const openEdit = async (record: API.OpenApiKey) => {
    let fresh = record;
    try {
      fresh = await getOpenApiKeyById(record.id);
    } catch {}
    setEditing(fresh);
    setModalOpen(true);
  };

  const keyColumns: ProColumns<API.OpenApiKey>[] = [
    { title: '应用名称', dataIndex: 'name', width: 100, ellipsis: true },
    {
      title: 'AccessKey ID',
      dataIndex: 'accessKeyId',
      width: 142,
      ellipsis: true,
      render: (_, r) => (
        <div style={{ display: 'flex', alignItems: 'center', gap: 4, minWidth: 0, maxWidth: '100%' }}>
          <Tooltip title={r.accessKeyId}>
            <Typography.Text
              code
              className="pm-nowrap-code"
              style={{
                minWidth: 0,
                overflow: 'hidden',
                textOverflow: 'ellipsis',
                whiteSpace: 'nowrap',
              }}
            >
              {r.accessKeyId}
            </Typography.Text>
          </Tooltip>
          <Button
            type="link"
            size="small"
            style={{ flexShrink: 0, paddingInline: 2 }}
            icon={<CopyOutlined />}
            onClick={() => copyText(r.accessKeyId)}
          />
        </div>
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
          <Tag style={{ marginInlineEnd: 0 }}>停用</Tag>
        ),
    },
    {
      title: '授权范围',
      dataIndex: 'permissionList',
      width: 128,
      render: (_, r) => (
        <Space size={[4, 4]} wrap>
          {(r.permissionList || []).map((p) => (
            <Tooltip key={p} title={p}>
              <Tag color="blue" className="pm-tag-ellipsis" style={{ maxWidth: 112, marginInlineEnd: 0 }}>
                {p}
              </Tag>
            </Tooltip>
          ))}
        </Space>
      ),
    },
    { title: '调用次数', dataIndex: 'callCount', width: 86 },
    {
      title: '来源 IP',
      dataIndex: 'lastUsedIp',
      width: 96,
      ellipsis: true,
      render: (_, r) => r.lastUsedIp || '-',
    },
    {
      title: '最近调用',
      dataIndex: 'lastUsedAt',
      width: 134,
      render: (_, r) => (
        <span style={{ fontSize: 12, whiteSpace: 'nowrap' }}>{formatTime(r.lastUsedAt)}</span>
      ),
    },
    {
      title: '操作',
      valueType: 'option',
      width: 154,
      render: (_, r) => [
        <Space key="actions" size={2} style={{ whiteSpace: 'nowrap' }}>
          <Button type="link" size="small" style={{ paddingInline: 2 }} onClick={() => openEdit(r)}>
            编辑
          </Button>
          <Popconfirm
            title="轮换后旧 SecretKey 立即失效，是否继续？"
            onConfirm={async () => {
              const rotated = await refreshOpenApiKeySecret(r.id);
              setRevealPair(rotated);
              keyActionRef.current?.reload();
            }}
          >
            <Button type="link" size="small" style={{ paddingInline: 2 }}>
              重置密钥
            </Button>
          </Popconfirm>
          <Popconfirm
            title="确认删除该 OpenAPI 访问密钥？"
            onConfirm={async () => {
              await deleteOpenApiKey(r.id);
              message.success('已删除');
              keyActionRef.current?.reload();
            }}
          >
            <Button type="link" size="small" danger style={{ paddingInline: 2 }}>
              删除
            </Button>
          </Popconfirm>
        </Space>,
      ],
    },
  ];

  const logColumns: ProColumns<API.OpenApiLog>[] = [
    {
      title: '时间',
      dataIndex: 'createdAt',
      width: 146,
      render: (_, r) => (
        <span style={{ fontSize: 12, whiteSpace: 'nowrap' }}>{formatTime(r.createdAt)}</span>
      ),
    },
    {
      title: 'AccessKey',
      dataIndex: 'accessKeyId',
      width: 175,
      ellipsis: true,
      render: (_, r) => (
        <Tooltip title={r.accessKeyId || ''}>
          <span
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
            {r.accessKeyId || '-'}
          </span>
        </Tooltip>
      ),
    },
    {
      title: '方法',
      dataIndex: 'method',
      width: 68,
      render: (_, r) => (
        <Tag color="blue" style={{ marginInlineEnd: 0 }}>
          {r.method || '-'}
        </Tag>
      ),
    },
    {
      title: '接口路径',
      dataIndex: 'endpoint',
      width: 205,
      ellipsis: true,
      render: (_, r) => (
        <Tooltip title={r.endpoint || ''}>
          <span
            className="pm-mono"
            style={{
              display: 'inline-block',
              maxWidth: '100%',
              overflow: 'hidden',
              textOverflow: 'ellipsis',
              whiteSpace: 'nowrap',
              verticalAlign: 'bottom',
            }}
          >
            {r.endpoint || '-'}
          </span>
        </Tooltip>
      ),
    },
    {
      title: '状态码',
      dataIndex: 'statusCode',
      width: 74,
      render: (_, r) => (
        <Tag color={r.statusCode < 400 ? 'green' : 'red'} style={{ marginInlineEnd: 0 }}>
          {r.statusCode}
        </Tag>
      ),
    },
    { title: '来源 IP', dataIndex: 'clientIp', width: 115, ellipsis: true },
    { title: '耗时 (ms)', dataIndex: 'durationMs', width: 88 },
  ];

  return (
    <PageContainer
      title="OpenAPI 对外开放密钥管理"
      subTitle="供 MCMS V5 及内部业务系统通过 X-Access-Key / X-Secret-Key 请求头访问 /api/open/v1/{devices,proxies}"
    >
      <Tabs
        type="card"
        items={[
          {
            key: 'keys',
            label: 'AccessKey 凭据管理',
            children: (
              <ProTable<API.OpenApiKey>
                actionRef={keyActionRef}
                rowKey="id"
                search={false}
                tableLayout="fixed"
                scroll={{ x: 900 }}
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
                    颁发新 AccessKey
                  </Button>,
                ]}
                request={async () => {
                  const list = await listOpenApiKeys();
                  return { data: Array.isArray(list) ? list : [], success: true };
                }}
                columns={keyColumns}
                pagination={false}
              />
            ),
          },
          {
            key: 'logs',
            label: 'OpenAPI 调用审计日志',
            children: (
              <ProTable<API.OpenApiLog>
                rowKey="id"
                search={false}
                tableLayout="fixed"
                scroll={{ x: 880 }}
                request={async (params) => {
                  const res = await listOpenApiLogs({ page: params.current || 1, pageSize: params.pageSize || 20 });
                  const items = Array.isArray(res) ? res : res?.list || [];
                  const total = Array.isArray(res) ? res.length : res?.total ?? items.length;
                  return { data: items, total, success: true };
                }}
                columns={logColumns}
                pagination={{ defaultPageSize: 20 }}
              />
            ),
          },
        ]}
      />

      <WorkspaceModalForm
        title={editing ? `编辑 OpenAPI 密钥 — ${editing.name}` : '颁发新的 OpenAPI AccessKey'}
        open={modalOpen}
        onOpenChange={setModalOpen}
        initialValues={
          editing
            ? {
                name: editing.name,
                permissions: editing.permissionList || [],
                enabled: editing.enabled,
                remark: editing.remark,
              }
            : { enabled: true, permissions: permDefs.map((p) => p.code) }
        }
        defaultWidth="min(640px, 94vw)"
        allowFullscreen
        onFinish={async (values) => {
          if (editing) {
            await updateOpenApiKey(editing.id, values as any);
            message.success('密钥配置已更新');
          } else {
            const created = await createOpenApiKey(values as any);
            setRevealPair({ accessKey: created.accessKey, secretKey: created.secretKey });
          }
          setModalOpen(false);
          keyActionRef.current?.reload();
          return true;
        }}
      >
        <ProFormText name="name" label="调用方应用名称" rules={[{ required: true }]} placeholder="如：MCMS V5 资产系统" />
        <ProFormCheckbox.Group
          name="permissions"
          label="OpenAPI 接口权限"
          options={permDefs.map((p) => ({
            label: `${p.name} (${p.code})`,
            value: p.code,
          }))}
          rules={[{ required: true, message: '至少勾选一项权限' }]}
        />
        <ProFormSwitch name="enabled" label="立即启用" />
        <ProFormTextArea name="remark" label="备注说明" />
      </WorkspaceModalForm>

      <Modal
        title={
          <Space>
            <KeyOutlined style={{ color: '#1677ff' }} />
            <span>请立即保存您的 SecretKey（仅展示这一次）</span>
          </Space>
        }
        open={!!revealPair}
        width="min(560px, 94vw)"
        centered
        onOk={() => setRevealPair(null)}
        onCancel={() => setRevealPair(null)}
        cancelButtonProps={{ style: { display: 'none' } }}
        okText="我已妥善保存"
        destroyOnClose
      >
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          message="出于安全规范，服务端仅保存 SecretKey 哈希，关闭本窗口后将无法再次查看明文。"
        />
        <Space direction="vertical" style={{ width: '100%' }} size={12}>
          <div>
            <div style={{ fontSize: 12, color: '#64748b' }}>X-Access-Key</div>
            <Space wrap>
              <Typography.Text code style={{ wordBreak: 'break-all' }}>
                {revealPair?.accessKey}
              </Typography.Text>
              <Button size="small" onClick={() => revealPair?.accessKey && copyText(revealPair.accessKey)}>
                复制
              </Button>
            </Space>
          </div>
          <div>
            <div style={{ fontSize: 12, color: '#64748b' }}>X-Secret-Key</div>
            <Space wrap>
              <Typography.Text code style={{ wordBreak: 'break-all' }}>
                {revealPair?.secretKey}
              </Typography.Text>
              <Button
                size="small"
                type="primary"
                onClick={() => revealPair?.secretKey && copyText(revealPair.secretKey)}
              >
                复制 SecretKey
              </Button>
            </Space>
          </div>
        </Space>
      </Modal>
    </PageContainer>
  );
};

export default OpenApiPage;
