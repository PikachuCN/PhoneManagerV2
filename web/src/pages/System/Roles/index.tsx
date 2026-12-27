import { DeleteOutlined, EditOutlined, PlusOutlined } from '@ant-design/icons';
import { PageContainer, ProTable } from '@ant-design/pro-components';
import type { ActionType, ProColumns } from '@ant-design/pro-components';
import {
  Button,
  Col,
  Form,
  Input,
  Popconfirm,
  Radio,
  Row,
  Select,
  Space,
  Tag,
  Tooltip,
  Tree,
  message,
} from 'antd';
import type { DataNode } from 'antd/es/tree';
import React, { useEffect, useMemo, useRef, useState } from 'react';
import WorkspaceModal from '@/components/Layout/WorkspaceModal';
import { listDeviceGroups } from '@/services/deviceGroup';
import {
  createRole,
  deleteRole,
  getRoleById,
  listPermissions,
  listRoles,
  updateRole,
} from '@/services/system';

const RolesPage: React.FC = () => {
  const actionRef = useRef<ActionType>();
  const [form] = Form.useForm();
  const [permissions, setPermissions] = useState<API.PermissionItem[]>([]);
  const [groups, setGroups] = useState<API.DeviceGroup[]>([]);
  const [modalOpen, setModalOpen] = useState(false);
  const [isModalFullscreen, setIsModalFullscreen] = useState(false);
  const [editing, setEditing] = useState<API.SysRole | null>(null);
  const [checkedPerms, setCheckedPerms] = useState<string[]>([]);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    Promise.all([
      listPermissions().catch(() => []),
      listDeviceGroups().catch(() => []),
    ]).then(([p, g]) => {
      setPermissions(Array.isArray(p) ? p : []);
      setGroups(Array.isArray(g) ? g : []);
    });
  }, []);

  const permTreeData: DataNode[] = useMemo(() => {
    const byModule = new Map<string, API.PermissionItem[]>();
    permissions.forEach((p) => {
      const m = p.module || '通用';
      if (!byModule.has(m)) byModule.set(m, []);
      byModule.get(m)!.push(p);
    });
    return Array.from(byModule.entries()).map(([mod, list]) => ({
      key: `mod:${mod}`,
      title: <b>{mod}</b>,
      children: list.map((item) => ({
        key: item.code,
        title: (
          <Space size={[6, 4]} wrap style={{ maxWidth: '100%' }}>
            <span style={{ wordBreak: 'break-word' }}>{item.name}</span>
            <Tooltip title={item.code}>
              <Tag
                className="pm-mono pm-tag-ellipsis"
                style={{ fontSize: 11, maxWidth: 260, marginInlineEnd: 0 }}
              >
                {item.code}
              </Tag>
            </Tooltip>
          </Space>
        ),
      })),
    }));
  }, [permissions]);

  const allPermCodes = useMemo(() => new Set(permissions.map((p) => p.code)), [permissions]);

  const openCreate = () => {
    setEditing(null);
    setCheckedPerms([]);
    form.resetFields();
    form.setFieldsValue({ dataScope: 'all', groupIds: [] });
    setModalOpen(true);
  };

  const openEdit = async (record: API.SysRole) => {
    let fresh = record;
    try {
      fresh = await getRoleById(record.id);
    } catch {}
    setEditing(fresh);
    setCheckedPerms(fresh.permissionCodes || []);
    form.setFieldsValue({
      name: fresh.name,
      code: fresh.code,
      description: fresh.description,
      dataScope: fresh.dataScope || 'all',
      groupIds: fresh.groupIds || [],
    });
    setModalOpen(true);
  };

  const handleSave = async () => {
    const values = await form.validateFields();
    setSaving(true);
    try {
      const cleanPerms = checkedPerms.filter((k) => allPermCodes.has(k));
      const payload: Partial<API.SysRole> = {
        ...values,
        permissionCodes: cleanPerms,
        groupIds: values.dataScope === 'custom_groups' ? values.groupIds || [] : [],
      };
      if (editing) {
        await updateRole(editing.id, payload);
        message.success('角色权限与数据范围已更新');
      } else {
        await createRole(payload);
        message.success('角色已创建');
      }
      setModalOpen(false);
      actionRef.current?.reload();
    } finally {
      setSaving(false);
    }
  };

  const columns: ProColumns<API.SysRole>[] = [
    { title: '角色名称', dataIndex: 'name', width: 130, ellipsis: true },
    {
      title: '角色编码',
      dataIndex: 'code',
      width: 125,
      ellipsis: true,
      render: (_, r) => (
        <Tooltip title={r.code}>
          <Tag className="pm-mono pm-tag-ellipsis" style={{ maxWidth: 110, marginInlineEnd: 0 }}>
            {r.code}
          </Tag>
        </Tooltip>
      ),
    },
    {
      title: '数据范围',
      dataIndex: 'dataScope',
      width: 148,
      render: (_, r) =>
        r.dataScope === 'custom_groups' ? (
          <Tag color="orange" style={{ marginInlineEnd: 0 }}>
            指定设备分组 ({(r.groupIds || []).length}组)
          </Tag>
        ) : (
          <Tag color="green" style={{ marginInlineEnd: 0 }}>
            全部设备
          </Tag>
        ),
    },
    {
      title: '已授权限',
      width: 105,
      render: (_, r) => (
        <Tag color="blue" style={{ marginInlineEnd: 0 }}>
          {(r.permissionCodes || []).length} 项权限
        </Tag>
      ),
    },
    { title: '说明', dataIndex: 'description', width: 190, ellipsis: true },
    {
      title: '操作',
      valueType: 'option',
      width: 172,
      render: (_, r) => [
        <Space key="actions" size={4} style={{ whiteSpace: 'nowrap' }}>
          <Button
            type="link"
            size="small"
            style={{ paddingInline: 4 }}
            icon={<EditOutlined />}
            onClick={() => openEdit(r)}
          >
            配置权限
          </Button>
          {!r.isSystem && (
            <Popconfirm
              title={`确认删除角色 ${r.name}？`}
              onConfirm={async () => {
                await deleteRole(r.id);
                message.success('角色已删除');
                actionRef.current?.reload();
              }}
            >
              <Button type="link" size="small" danger style={{ paddingInline: 4 }} icon={<DeleteOutlined />}>
                删除
              </Button>
            </Popconfirm>
          )}
        </Space>,
      ],
    },
  ];

  return (
    <PageContainer
      title="角色、功能权限树与设备分组数据隔离"
      subTitle="支持三级权限码（菜单/按钮/API）精确勾选，以及按设备分组的 RBAC 行级数据权限控制"
    >
      <ProTable<API.SysRole>
        actionRef={actionRef}
        rowKey="id"
        search={false}
        tableLayout="fixed"
        scroll={{ x: 880 }}
        toolBarRender={() => [
          <Button key="add" type="primary" icon={<PlusOutlined />} onClick={openCreate}>
            新建自定义角色
          </Button>,
        ]}
        request={async () => {
          const list = await listRoles();
          return { data: Array.isArray(list) ? list : [], success: true };
        }}
        columns={columns}
        pagination={false}
      />

      <WorkspaceModal
        title={editing ? `配置角色权限 — ${editing.name}` : '新建自定义角色'}
        subtitle="支持三级功能权限码精确勾选，以及按设备分组的 RBAC 行级数据权限控制"
        open={modalOpen}
        onCancel={() => setModalOpen(false)}
        onOk={handleSave}
        confirmLoading={saving}
        defaultWidth="min(920px, 94vw)"
        allowFullscreen
        onFullscreenChange={setIsModalFullscreen}
      >
        <Form form={form} layout="vertical" style={{ marginTop: 4 }}>
          <Row gutter={16}>
            <Col xs={24} sm={12}>
              <Form.Item name="name" label="角色名称" rules={[{ required: true }]}>
                <Input placeholder="例如：直播组运营专员" />
              </Form.Item>
            </Col>
            <Col xs={24} sm={12}>
              <Form.Item name="code" label="角色编码" rules={[{ required: true }]}>
                <Input placeholder="例如：live_operator" disabled={editing?.isSystem} />
              </Form.Item>
            </Col>
            <Col span={24}>
              <Form.Item name="description" label="描述说明">
                <Input placeholder="该角色适用的岗位职责说明" />
              </Form.Item>
            </Col>
            <Col xs={24} sm={12}>
              <Form.Item name="dataScope" label="设备数据访问范围 (DataScope)">
                <Radio.Group>
                  <Radio value="all">全部设备</Radio>
                  <Radio value="custom_groups">仅指定设备分组</Radio>
                </Radio.Group>
              </Form.Item>
            </Col>
            <Col xs={24} sm={12}>
              <Form.Item noStyle shouldUpdate={(p, c) => p.dataScope !== c.dataScope}>
                {({ getFieldValue }) =>
                  getFieldValue('dataScope') === 'custom_groups' ? (
                    <Form.Item
                      name="groupIds"
                      label="授权可访问设备分组"
                      rules={[{ required: true, message: '请至少勾选一个设备分组' }]}
                    >
                      <Select
                        mode="multiple"
                        placeholder="选择授权分组"
                        options={groups.map((g) => ({ label: g.name, value: g.id }))}
                      />
                    </Form.Item>
                  ) : null
                }
              </Form.Item>
            </Col>
          </Row>

          <Form.Item
            label={`功能权限树（已选 ${checkedPerms.filter((k) => allPermCodes.has(k)).length} 项）`}
            style={{ marginBottom: 0 }}
          >
            <div
              style={{
                border: '1px solid #e2e8f0',
                borderRadius: 8,
                padding: 12,
                minHeight: isModalFullscreen ? 'max(320px, calc(100dvh - 380px))' : 280,
                overflowX: 'auto',
                background: '#fafafa',
              }}
            >
              <Tree
                checkable
                defaultExpandAll
                treeData={permTreeData}
                checkedKeys={checkedPerms}
                onCheck={(keys) => {
                  const arr = Array.isArray(keys) ? keys : keys.checked;
                  setCheckedPerms(arr.map(String));
                }}
              />
            </div>
          </Form.Item>
        </Form>
      </WorkspaceModal>
    </PageContainer>
  );
};

export default RolesPage;
