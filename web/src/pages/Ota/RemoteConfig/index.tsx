import { CheckCircleOutlined, DeleteOutlined, PlusOutlined } from '@ant-design/icons';
import {
  ModalForm,
  PageContainer,
  ProFormSelect,
  ProFormText,
  ProFormTextArea,
  ProTable,
} from '@ant-design/pro-components';
import type { ActionType, ProColumns } from '@ant-design/pro-components';
import { Alert, Button, Popconfirm, Select, Space, Tag, Tooltip, message } from 'antd';
import React, { useEffect, useRef, useState } from 'react';
import { listDeviceGroups } from '@/services/deviceGroup';
import {
  deleteRemoteConfig,
  getRemoteConfigCatalog,
  listRemoteConfigs,
  saveRemoteConfig,
} from '@/services/remoteConfig';
import { formatTime } from '@/utils/format';

const RemoteConfigPage: React.FC = () => {
  const actionRef = useRef<ActionType>();
  const [groups, setGroups] = useState<API.DeviceGroup[]>([]);
  const [catalog, setCatalog] = useState<API.RemoteConfigCatalogItem[]>([]);
  const [scopeGroupId, setScopeGroupId] = useState<number>(0);
  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<Partial<API.RemoteConfigItem> | null>(null);

  useEffect(() => {
    Promise.all([
      listDeviceGroups().catch(() => []),
      getRemoteConfigCatalog().catch(() => []),
    ]).then(([g, c]) => {
      setGroups(Array.isArray(g) ? g : []);
      setCatalog(Array.isArray(c) ? c : []);
    });
  }, []);

  const catalogMap = new Map(catalog.map((c) => [c.key, c]));
  const groupNameMap = new Map(groups.map((g) => [g.id, g.name]));

  const columns: ProColumns<API.RemoteConfigItem>[] = [
    {
      title: '配置键 (cfgKey)',
      dataIndex: 'cfgKey',
      width: 280,
      render: (_, r) => {
        const meta = catalogMap.get(r.cfgKey);
        return (
          <Space direction="vertical" size={2}>
            <Space size={6} wrap>
              <b className="pm-mono pm-nowrap-code">{r.cfgKey}</b>
              {meta?.wiredSince ? (
                <Tag color="green" icon={<CheckCircleOutlined />} style={{ marginInlineEnd: 0 }}>
                  已接通 v{meta.wiredSince}
                </Tag>
              ) : (
                <Tag style={{ marginInlineEnd: 0 }}>自定义键</Tag>
              )}
            </Space>
          </Space>
        );
      },
    },
    {
      title: '作用域',
      width: 135,
      render: (_, r) =>
        r.groupId > 0 ? (
          <Tag color="blue">{groupNameMap.get(r.groupId) || `分组 #${r.groupId}`}</Tag>
        ) : (
          <Tag color="purple">全局默认</Tag>
        ),
    },
    {
      title: '配置值',
      dataIndex: 'value',
      width: 230,
      render: (v) => {
        const text = String(v ?? '');
        return (
          <Tooltip title={text}>
            <span style={{ display: 'inline-block', maxWidth: 196, verticalAlign: 'middle' }}>
              <Tag className="pm-mono pm-tag-ellipsis" style={{ maxWidth: 196, marginInlineEnd: 0 }}>
                {text}
              </Tag>
            </span>
          </Tooltip>
        );
      },
    },
    {
      title: '类型',
      dataIndex: 'valueType',
      width: 85,
      render: (v) => <Tag>{String(v || 'string')}</Tag>,
    },
    {
      title: '说明',
      dataIndex: 'description',
      width: 220,
      ellipsis: true,
      render: (_, r) => r.description || catalogMap.get(r.cfgKey)?.description || '-',
    },
    {
      title: '更新时间',
      dataIndex: 'updatedAt',
      width: 165,
      render: (_, r) => formatTime(r.updatedAt),
    },
    {
      title: '操作',
      valueType: 'option',
      width: 130,
      fixed: 'right',
      render: (_, r) => [
        <Button
          key="edit"
          type="link"
          size="small"
          onClick={() => {
            setEditing(r);
            setModalOpen(true);
          }}
        >
          修改
        </Button>,
        <Popconfirm
          key="del"
          title="确认删除该配置项？"
          onConfirm={async () => {
            await deleteRemoteConfig(r.id);
            message.success('配置已删除');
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
      title="Agent 远程配置热下发"
      subTitle="支持全局默认与按设备分组差异覆盖（蜂窝出网策略、动态心跳节拍、保活静音兜底、日志级别等），下一次心跳即刻生效"
    >
      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 16 }}
        message="目录校验：带有「已接通」绿色徽章的配置键已被 Android Agent v2 原生解析并实时生效。"
      />

      <ProTable<API.RemoteConfigItem>
        actionRef={actionRef}
        rowKey="id"
        search={false}
        scroll={{ x: 1260 }}
        params={{ groupId: scopeGroupId }}
        toolBarRender={() => [
          <Select
            key="scope"
            style={{ width: 210 }}
            value={scopeGroupId}
            onChange={setScopeGroupId}
            options={[
              { label: '全局默认配置 (Group 0)', value: 0 },
              ...groups.map((g) => ({ label: `分组覆盖: ${g.name}`, value: g.id })),
            ]}
          />,
          <Button
            key="add"
            type="primary"
            icon={<PlusOutlined />}
            onClick={() => {
              setEditing({ groupId: scopeGroupId, valueType: 'string' });
              setModalOpen(true);
            }}
          >
            新增 / 覆盖配置项
          </Button>,
        ]}
        request={async () => {
          const list = await listRemoteConfigs({ groupId: scopeGroupId });
          return { data: Array.isArray(list) ? list : [], success: true };
        }}
        columns={columns}
        pagination={false}
      />

      <ModalForm
        title={editing?.id ? `编辑配置项 — ${editing.cfgKey}` : '新增 / 覆盖远程配置'}
        open={modalOpen}
        onOpenChange={setModalOpen}
        initialValues={editing || undefined}
        width="min(580px, 94vw)"
        modalProps={{ destroyOnClose: true }}
        onFinish={async (values) => {
          const meta = catalogMap.get(values.cfgKey);
          await saveRemoteConfig({
            id: editing?.id,
            groupId: values.groupId || 0,
            cfgKey: values.cfgKey,
            value: values.value,
            valueType: values.valueType || meta?.valueType || 'string',
            description: values.description || meta?.description,
          });
          message.success('远程配置已保存，将随下一次心跳热下发至设备');
          setModalOpen(false);
          actionRef.current?.reload();
          return true;
        }}
      >
        <ProFormSelect
          name="groupId"
          label="作用域"
          disabled={!!editing?.id}
          options={[
            { label: '全局默认 (Group 0)', value: 0 },
            ...groups.map((g) => ({ label: `${g.name} (${g.code})`, value: g.id })),
          ]}
        />
        {catalog.length > 0 && !editing?.id ? (
          <ProFormSelect
            name="cfgKey"
            label="选择内置配置目录键"
            showSearch
            rules={[{ required: true }]}
            options={catalog.map((c) => ({
              label: `${c.key} — ${c.description} [已接通 v${c.wiredSince}]`,
              value: c.key,
            }))}
          />
        ) : (
          <ProFormText name="cfgKey" label="配置键 (cfgKey)" rules={[{ required: true }]} disabled={!!editing?.id} />
        )}
        <ProFormText name="value" label="配置值" rules={[{ required: true }]} />
        <ProFormSelect
          name="valueType"
          label="值类型"
          options={[
            { label: 'string', value: 'string' },
            { label: 'int', value: 'int' },
            { label: 'bool', value: 'bool' },
            { label: 'json', value: 'json' },
          ]}
        />
        <ProFormTextArea name="description" label="说明" />
      </ModalForm>
    </PageContainer>
  );
};

export default RemoteConfigPage;
