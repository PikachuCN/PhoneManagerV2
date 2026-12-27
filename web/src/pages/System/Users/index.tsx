import { PlusOutlined } from '@ant-design/icons';
import {
  PageContainer,
  ProFormSelect,
  ProFormText,
  ProTable,
} from '@ant-design/pro-components';
import type { ActionType, ProColumns } from '@ant-design/pro-components';
import { Button, Input, Modal, Popconfirm, Space, Tag, Tooltip, message } from 'antd';
import React, { useEffect, useRef, useState } from 'react';
import { WorkspaceModalForm } from '@/components/Layout/WorkspaceModal';
import {
  createUser,
  deleteUser,
  getUserById,
  listRoles,
  listUsers,
  resetUserPassword,
  updateUser,
} from '@/services/system';
import { formatTime } from '@/utils/format';

const UsersPage: React.FC = () => {
  const actionRef = useRef<ActionType>();
  const [roles, setRoles] = useState<API.SysRole[]>([]);
  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<API.CurrentUser | null>(null);
  const [resetTarget, setResetTarget] = useState<API.CurrentUser | null>(null);
  const [newPwd, setNewPwd] = useState('');

  useEffect(() => {
    listRoles()
      .then((r) => setRoles(Array.isArray(r) ? r : []))
      .catch(() => {});
  }, []);

  const openEdit = async (record: API.CurrentUser) => {
    let fresh = record;
    try {
      fresh = await getUserById(record.id);
    } catch {}
    setEditing(fresh);
    setModalOpen(true);
  };

  const columns: ProColumns<API.CurrentUser>[] = [
    { title: 'ID', dataIndex: 'id', width: 48 },
    { title: '用户名', dataIndex: 'username', width: 100, ellipsis: true },
    { title: '姓名 / 昵称', dataIndex: 'displayName', width: 102, ellipsis: true },
    {
      title: '分配角色',
      dataIndex: 'roles',
      width: 120,
      render: (_, r) => (
        <Space size={[4, 4]} wrap>
          {(r.roles || []).map((role: any) => {
            const code = typeof role === 'string' ? role : role.code;
            const name = typeof role === 'string' ? role : role.name || role.code;
            return (
              <Tag
                key={code}
                color={code === 'superadmin' || code === 'admin' ? 'purple' : 'blue'}
                style={{ marginInlineEnd: 0 }}
              >
                {name}
              </Tag>
            );
          })}
        </Space>
      ),
    },
    {
      title: '状态',
      dataIndex: 'status',
      width: 66,
      render: (_, r) =>
        r.status === 1 ? (
          <Tag color="green" style={{ marginInlineEnd: 0 }}>
            正常
          </Tag>
        ) : (
          <Tag style={{ marginInlineEnd: 0 }}>已禁用</Tag>
        ),
    },
    {
      title: '邮箱 / 手机',
      width: 146,
      ellipsis: true,
      render: (_, r) => {
        const contact = [r.email, r.phone].filter(Boolean).join(' / ') || '-';
        return (
          <Tooltip title={contact === '-' ? undefined : contact}>
            <span
              style={{
                display: 'inline-block',
                maxWidth: '100%',
                overflow: 'hidden',
                textOverflow: 'ellipsis',
                whiteSpace: 'nowrap',
                verticalAlign: 'bottom',
              }}
            >
              {contact}
            </span>
          </Tooltip>
        );
      },
    },
    {
      title: '最近登录',
      dataIndex: 'lastLoginAt',
      width: 150,
      render: (_, r) => (
        <span style={{ fontSize: 12, whiteSpace: 'nowrap' }}>{formatTime(r.lastLoginAt)}</span>
      ),
    },
    {
      title: '操作',
      valueType: 'option',
      width: 164,
      render: (_, r) => [
        <Space key="actions" size={4} style={{ whiteSpace: 'nowrap' }}>
          <Button type="link" size="small" style={{ paddingInline: 3 }} onClick={() => openEdit(r)}>
            编辑
          </Button>
          <Button
            type="link"
            size="small"
            style={{ paddingInline: 3 }}
            onClick={() => {
              setResetTarget(r);
              setNewPwd('');
            }}
          >
            重置密码
          </Button>
          {!r.isSuperAdmin && (
            <Popconfirm
              title={`确认删除用户 ${r.username}？`}
              onConfirm={async () => {
                await deleteUser(r.id);
                message.success('用户已删除');
                actionRef.current?.reload();
              }}
            >
              <Button type="link" size="small" danger style={{ paddingInline: 3 }}>
                删除
              </Button>
            </Popconfirm>
          )}
        </Space>,
      ],
    },
  ];

  return (
    <PageContainer title="用户账号管理" subTitle="管理系统登录用户、角色绑定与启停状态">
      <ProTable<API.CurrentUser>
        actionRef={actionRef}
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
            新建用户
          </Button>,
        ]}
        request={async () => {
          const res = await listUsers();
          const items = Array.isArray(res) ? res : [];
          return { data: items, total: items.length, success: true };
        }}
        columns={columns}
        pagination={{ defaultPageSize: 20 }}
      />

      <WorkspaceModalForm
        title={editing ? `编辑用户 — ${editing.username}` : '新建系统用户'}
        open={modalOpen}
        onOpenChange={setModalOpen}
        initialValues={editing || { status: 1 }}
        grid
        rowProps={{ gutter: 16 }}
        defaultWidth="min(720px, 94vw)"
        allowFullscreen
        onFinish={async (values) => {
          if (editing) {
            await updateUser(editing.id, values);
            message.success('用户信息已保存');
          } else {
            await createUser(values);
            message.success('用户已创建');
          }
          setModalOpen(false);
          actionRef.current?.reload();
          return true;
        }}
      >
        <ProFormText
          name="username"
          label="登录用户名"
          colProps={{ xs: 24, sm: 12 }}
          rules={[{ required: true }]}
          disabled={!!editing}
        />
        {!editing && (
          <ProFormText.Password
            name="password"
            label="初始密码"
            colProps={{ xs: 24, sm: 12 }}
            rules={[{ required: true }, { min: 6, message: '至少 6 位' }]}
          />
        )}
        <ProFormText name="displayName" label="姓名 / 显示名称" colProps={{ xs: 24, sm: 12 }} />
        <ProFormSelect
          name="status"
          label="账号状态"
          colProps={{ xs: 24, sm: 12 }}
          options={[
            { label: '正常启用', value: 1 },
            { label: '禁用', value: 0 },
          ]}
        />
        <ProFormText name="email" label="邮箱" colProps={{ xs: 24, sm: 12 }} />
        <ProFormText name="phone" label="手机号" colProps={{ xs: 24, sm: 12 }} />
        <ProFormSelect
          name="roleIds"
          label="分配角色（多选）"
          colProps={{ span: 24 }}
          mode="multiple"
          rules={[{ required: true, message: '请至少选择一个角色' }]}
          options={roles.map((r) => ({ label: `${r.name} (${r.code})`, value: r.id }))}
        />
      </WorkspaceModalForm>

      <Modal
        title={`重置密码 — ${resetTarget?.username || ''}`}
        open={!!resetTarget}
        width="min(480px, 94vw)"
        centered
        onCancel={() => setResetTarget(null)}
        destroyOnClose
        onOk={async () => {
          if (!resetTarget || newPwd.length < 6) {
            message.warning('新密码至少需要 6 位');
            return;
          }
          await resetUserPassword(resetTarget.id, newPwd);
          message.success('密码已重置');
          setResetTarget(null);
        }}
      >
        <Input.Password
          style={{ marginTop: 8 }}
          placeholder="请输入新的登录密码（至少 6 位）"
          value={newPwd}
          onChange={(e) => setNewPwd(e.target.value)}
        />
      </Modal>
    </PageContainer>
  );
};

export default UsersPage;
