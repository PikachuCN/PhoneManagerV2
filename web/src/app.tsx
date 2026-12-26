import { history } from '@umijs/max';
import type { RunTimeLayoutConfig } from '@umijs/max';
import { Alert, ConfigProvider } from 'antd';
import zhCN from 'antd/locale/zh_CN';
import React from 'react';
import RightContent from './components/RightContent';
import { clearToken, getToken } from './services/api';
import { getCurrentUser } from './services/auth';
import { getSystemVersion } from './services/system';

const LOGIN_PATH = '/login';

export interface InitialState {
  currentUser?: API.CurrentUser;
  versionInfo?: API.VersionInfo;
  fetchUserInfo?: () => Promise<API.CurrentUser | undefined>;
}

export async function getInitialState(): Promise<InitialState> {
  const fetchUserInfo = async () => {
    try {
      return await getCurrentUser(true);
    } catch {
      return undefined;
    }
  };

  let versionInfo: API.VersionInfo | undefined;
  try {
    versionInfo = await getSystemVersion(true);
  } catch {
    versionInfo = { version: 'v2.0.0' };
  }

  const token = getToken();
  if (!token) {
    if (window.location.pathname !== LOGIN_PATH) {
      history.push(LOGIN_PATH);
    }
    return { versionInfo, fetchUserInfo };
  }

  const currentUser = await fetchUserInfo();
  if (!currentUser) {
    clearToken();
    if (window.location.pathname !== LOGIN_PATH) {
      history.push(LOGIN_PATH);
    }
    return { versionInfo, fetchUserInfo };
  }

  return {
    currentUser,
    versionInfo,
    fetchUserInfo,
  };
}

export const layout: RunTimeLayoutConfig = ({ initialState }) => {
  return {
    title: 'PhoneManager v2',
    logo: (
      <svg viewBox="0 0 36 36" width="28" height="28" fill="none">
        <defs>
          <linearGradient id="pmLogoGrad" x1="0" y1="0" x2="36" y2="36">
            <stop offset="0%" stopColor="#1677ff" />
            <stop offset="100%" stopColor="#0ea5e9" />
          </linearGradient>
        </defs>
        <rect width="36" height="36" rx="9" fill="url(#pmLogoGrad)" />
        <rect x="11" y="6" width="14" height="24" rx="3" stroke="#fff" strokeWidth="2.2" />
        <circle cx="18" cy="25.5" r="1.4" fill="#fff" />
        <line x1="15" y1="10" x2="21" y2="10" stroke="#fff" strokeWidth="1.8" strokeLinecap="round" />
      </svg>
    ),
    layout: 'mix',
    splitMenus: false,
    fixedHeader: true,
    fixSiderbar: true,
    siderWidth: 224,
    contentWidth: 'Fluid',
    colorPrimary: '#1677ff',
    rightContentRender: () => <RightContent />,
    token: {
      header: {
        colorBgHeader: '#ffffff',
        heightLayoutHeader: 52,
      },
      sider: {
        colorMenuBackground: '#ffffff',
        colorTextMenuSelected: '#1677ff',
        colorBgMenuItemSelected: '#e6f4ff',
      },
      pageContainer: {
        paddingBlockPageContainerContent: 16,
        paddingInlinePageContainerContent: 20,
      },
    },
    onPageChange: () => {
      if (!getToken() && window.location.pathname !== LOGIN_PATH) {
        history.push(LOGIN_PATH);
      }
    },
    childrenRender: (children) => {
      const showDefaultPwdWarning =
        window.location.pathname !== LOGIN_PATH &&
        Boolean(initialState?.currentUser?.mustChangePassword);
      return (
        <>
          {showDefaultPwdWarning && (
            <Alert
              banner
              closable
              type="warning"
              showIcon
              message="安全提醒：当前管理员账号仍在使用初始默认密码（admin123），请点击右上角头像菜单「修改登录密码」及时更新（修改后登录页默认密码提示将同步永久关闭）。"
            />
          )}
          {children}
        </>
      );
    },
    footerRender: () => (
      <div
        style={{
          textAlign: 'center',
          padding: '12px 0 16px',
          color: 'rgba(15, 23, 42, 0.45)',
          fontSize: 12,
        }}
      >
        PhoneManager v2 企业级业务手机管理平台
        {initialState?.versionInfo?.version ? ` · ${initialState.versionInfo.version}` : ''}
      </div>
    ),
  };
};

export function rootContainer(container: React.ReactElement) {
  return <ConfigProvider locale={zhCN}>{container}</ConfigProvider>;
}
