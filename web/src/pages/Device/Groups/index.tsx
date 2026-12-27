import { DeleteOutlined, EditOutlined, PlusOutlined } from '@ant-design/icons';
import {
  ModalForm,
  PageContainer,
  ProFormText,
  ProFormTextArea,
  ProTable,
} from '@ant-design/pro-components';
import type { ActionType, ProColumns } from '@ant-design/pro-components';
import { Button, Popconfirm, Space, Tag, message } from 'antd';
import React, { useRef, useState } from 'react';
import {
  createDeviceGroup,
  deleteDeviceGroup,
  listDeviceGroups,
  updateDeviceGroup,
} from '@/services/deviceGroup';
import { formatTime } from '@/utils/format';

const DeviceGroupsPage: React.FC = () => {
  const actionRef = useRef<ActionType>();
  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<API.DeviceGroup | null>(null);

  const openCreate = () => {
    setEditing(null);
    setModalOpen(true);
  };

  const openEdit = async (record: API.DeviceGroup) => {
    try {
      const all = await listDeviceGroups();
      const fresh = (Array.isArray(all) ? all : []).find((g) => g.id === record.id);
      setEditing(fresh || record);
    } catch {
      setEditing(record);
    }
    setModalOpen(true);
  };

  const columns: ProColumns<API.DeviceGroup>[] = [
    { title: 'ID', dataIndex: 'id', width: 54 },
    { title: '分组名称', dataIndex: 'name', width: 136, ellipsis: true },
    {
      title: '路由编码 (code)',
      dataIndex: 'code',
      width: 136,
      render: (_, r) => (
        <Tag
          color="blue"
          className="pm-mono pm-tag-ellipsis"
          style={{ maxWidth: 116, marginInlineEnd: 0 }}
        >
          {r.code || '-'}
        </Tag>
      ),
    },
    {
      title: '纳管设备数',
      width: 94,
      render: (_, r) => (
        <span style={{ whiteSpace: 'nowrap' }}>
          <b>{r.deviceCount ?? 0}</b> 台
        </span>
      ),
    },
    { title: '说明', dataIndex: 'description', width: 150, ellipsis: true },
    {
      title: '创建时间',
      dataIndex: 'createdAt',
      width: 146,
      render: (_, r) => (
        <span style={{ whiteSpace: 'nowrap' }}>
          {formatTime(r.createdAt, 'YYYY-MM-DD HH:mm')}
        </span>
      ),
    },
    {
      title: '操作',
      valueType: 'option',
      width: 138,
      render: (_, r) => [
        <Space key="ops" size={2}>
          <Button
            type="link"
            size="small"
            style={{ paddingInline: 2 }}
            icon={<EditOutlined />}
            onClick={() => openEdit(r)}
          >
            编辑
          </Button>
          <Popconfirm
            title="确认删除该设备分组？分组下设备将变为未分组。"
            onConfirm={async () => {
              await deleteDeviceGroup(r.id);
              message.success('已删除分组');
              actionRef.current?.reload();
            }}
          >
            <Button
              type="link"
              size="small"
              danger
              style={{ paddingInline: 2 }}
              icon={<DeleteOutlined />}
            >
              删除
            </Button>
          </Popconfirm>
        </Space>,
      ],
    },
  ];

  return (
    <PageContainer
      title="设备分组管理"
      subTitle="分组编码 (code) 同时用于 RBAC 行级数据权限隔离、远程配置作用域及 SOCKS5 分组粘性路由 (__grp-<code>)"
    >
      <ProTable<API.DeviceGroup>
        actionRef={actionRef}
        rowKey="id"
        search={false}
        tableLayout="fixed"
        scroll={{ x: 860 }}
        toolBarRender={() => [
          <Button key="add" type="primary" icon={<PlusOutlined />} onClick={openCreate}>
            新建分组
          </Button>,
        ]}
        request={async () => {
          const list = await listDeviceGroups();
          return { data: Array.isArray(list) ? list : [], success: true };
        }}
        columns={columns}
        pagination={false}
      />

      <ModalForm
        title={editing ? `编辑设备分组 (#${editing.id})` : '新建设备分组'}
        open={modalOpen}
        onOpenChange={setModalOpen}
        initialValues={editing || undefined}
        width="min(480px, 94vw)"
        modalProps={{ destroyOnClose: true, centered: true }}
        onFinish={async (values) => {
          if (editing) {
            await updateDeviceGroup(editing.id, values);
            message.success('分组已更新');
          } else {
            await createDeviceGroup(values);
            message.success('分组已创建');
          }
          setModalOpen(false);
          actionRef.current?.reload();
          return true;
        }}
      >
        <ProFormText name="name" label="分组名称" rules={[{ required: true, message: '请输入分组名称' }]} />
        <ProFormText
          name="code"
          label="分组编码 (英文/数字/下划线)"
          rules={[{ required: true, message: '请输入唯一编码，如 live_ops' }]}
          placeholder="例如: live_ops（用于 SOCKS5 路由 __grp-live_ops）"
        />
        <ProFormTextArea name="description" label="描述说明" />
      </ModalForm>
    </PageContainer>
  );
};

export default DeviceGroupsPage;
