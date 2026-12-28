import {
  KeyOutlined,
  LockOutlined,
  LogoutOutlined,
  SafetyCertificateOutlined,
  SearchOutlined,
  UserOutlined,
} from '@ant-design/icons';
import { history, useAccess, useModel } from '@umijs/max';
import { Avatar, Button, Dropdown, Space, Tag, Tooltip, Typography } from 'antd';
import type { MenuProps } from 'antd';
import React, { useMemo, useState } from 'react';
import DeviceQuickJumpModal, { openDeviceQuickJump } from '@/components/Device/DeviceQuickJumpModal';
import { useDeviceWorkspace } from '@/components/Device/DeviceWorkspaceModals';
import { clearToken } from '@/services/api';
import ChangePasswordModal from './ChangePasswordModal';
import PasskeyModal from './PasskeyModal';

const RightContent: React.FC = () => {
  const access = useAccess();
  const { initialState, setInitialState } = useModel('@@initialState');
  const [pwdOpen, setPwdOpen] = useState(false);
  const [passkeyOpen, setPasskeyOpen] = useState(false);
  const { openDetail, openRemote, workspaceModals } = useDeviceWorkspace();

  const isMac = useMemo(
    () =>
      typeof navigator !== 'undefined' &&
      /Mac|iPhone|iPad|iPod/i.test(navigator.platform || navigator.userAgent),
    [],
  );

  const user = initialState?.currentUser;
  const versionInfo = initialState?.versionInfo;
  const displayName = user?.displayName || user?.username || '管理员';

  const handleLogout = () => {
    clearToken();
    setInitialState((s) => ({ ...s, currentUser: undefined }));
    history.push('/login');
  };

  const menuItems: MenuProps['items'] = [
    {
      key: 'info',
      label: (
        <div style={{ padding: '4px 0', minWidth: 160, maxWidth: 240 }}>
          <div style={{ fontWeight: 600, overflowWrap: 'anywhere' }}>{displayName}</div>
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            角色:{' '}
            {(user?.roles || [])
              .map((r: any) => (typeof r === 'string' ? r : r?.name || r?.code))
              .join(', ') || '成员'}
          </Typography.Text>
        </div>
      ),
      disabled: true,
    },
    { type: 'divider' },
    {
      key: 'password',
      icon: <LockOutlined />,
      label: '修改登录密码',
      onClick: () => setPwdOpen(true),
    },
    {
      key: 'passkey',
      icon: <KeyOutlined />,
      label: '我的 Passkey 管理',
      onClick: () => setPasskeyOpen(true),
    },
    { type: 'divider' },
    {
      key: 'logout',
      icon: <LogoutOutlined />,
      label: '退出登录',
      danger: true,
      onClick: handleLogout,
    },
  ];

  return (
    <Space size={10} style={{ paddingRight: 4, maxWidth: '100%' }}>
      {access.canViewDevice && (
        <Tooltip title="全局极速找机：按名称、#ID、编号、:端口、归属人、微信号或公网IP直达（Ctrl+K 或 /）">
          <Button
            size="small"
            icon={<SearchOutlined />}
            aria-label="快速找机 (Ctrl+K)"
            onClick={() => openDeviceQuickJump()}
            style={{
              borderRadius: 999,
              display: 'inline-flex',
              alignItems: 'center',
              gap: 6,
              paddingInline: 10,
              height: 28,
              background: '#f8fafc',
              borderColor: '#cbd5e1',
              color: '#334155',
            }}
          >
            <span style={{ fontSize: 12, fontWeight: 500 }}>快速找机</span>
            <kbd
              style={{
                fontSize: 11,
                lineHeight: '16px',
                padding: '0 5px',
                borderRadius: 4,
                background: '#ffffff',
                border: '1px solid #cbd5e1',
                color: '#64748b',
                fontFamily: 'inherit',
              }}
            >
              {isMac ? '⌘K' : 'Ctrl+K'}
            </kbd>
          </Button>
        </Tooltip>
      )}

      <Tooltip
        title={
          <div>
            <div>Server / Web 同源版本: {versionInfo?.version || 'v2.0.0'}</div>
            {versionInfo?.commit && <div>Commit: {versionInfo.commit}</div>}
            {versionInfo?.buildTime && <div>Build: {versionInfo.buildTime}</div>}
            {versionInfo?.dbDriver && <div>DB: {versionInfo.dbDriver}</div>}
          </div>
        }
      >
        <Tag
          color="processing"
          icon={<SafetyCertificateOutlined />}
          style={{
            marginInlineEnd: 0,
            cursor: 'default',
            borderRadius: 999,
            maxWidth: 120,
            overflow: 'hidden',
            textOverflow: 'ellipsis',
            whiteSpace: 'nowrap',
            verticalAlign: 'middle',
          }}
        >
          {versionInfo?.version || 'v2.0.0'}
        </Tag>
      </Tooltip>

      <Dropdown menu={{ items: menuItems }} placement="bottomRight" trigger={['click']}>
        <Space size={6} style={{ cursor: 'pointer', padding: '0 6px', maxWidth: 184 }}>
          <Avatar
            size={28}
            icon={<UserOutlined />}
            style={{ backgroundColor: '#1677ff', flexShrink: 0 }}
          />
          <Tooltip title={displayName}>
            <span
              style={{
                display: 'inline-block',
                maxWidth: 128,
                overflow: 'hidden',
                textOverflow: 'ellipsis',
                whiteSpace: 'nowrap',
                verticalAlign: 'middle',
                fontWeight: 500,
                fontSize: 13,
              }}
            >
              {displayName}
            </span>
          </Tooltip>
        </Space>
      </Dropdown>

      <ChangePasswordModal open={pwdOpen} onClose={() => setPwdOpen(false)} />
      <PasskeyModal open={passkeyOpen} onClose={() => setPasskeyOpen(false)} />
      {access.canViewDevice && (
        <>
          <DeviceQuickJumpModal
            onOpenDetail={(id, tab) => openDetail(id, tab)}
            onOpenRemote={access.canRemoteControl ? (id) => openRemote(id) : undefined}
          />
          {workspaceModals}
        </>
      )}
    </Space>
  );
};

export default RightContent;
