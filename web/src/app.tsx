import { history } from '@umijs/max';
import type { RunTimeLayoutConfig } from '@umijs/max';
import { Alert, ConfigProvider } from 'antd';
import zhCN from 'antd/locale/zh_CN';
import React, { useEffect, useRef, useState } from 'react';
import RightContent from './components/RightContent';
import { useResponsiveLayout } from './hooks/useResponsiveLayout';
import { clearToken, getToken } from './services/api';
import { getBootstrapStatus, getCurrentUser } from './services/auth';
import { getSystemVersion } from './services/system';

const LOGIN_PATH = '/login';
const SETUP_PATH = '/setup';
const DEFAULT_SITE_NAME = 'PhoneManager v2';
const DEFAULT_SITE_FOOTER = 'PhoneManager v2 企业级业务手机管理平台';

export interface InitialState {
  currentUser?: API.CurrentUser;
  versionInfo?: API.VersionInfo;
  bootstrapStatus?: API.BootstrapStatus;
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

  const [versionRes, bootstrapRes] = await Promise.allSettled([
    getSystemVersion(true),
    getBootstrapStatus(),
  ]);

  const versionInfo: API.VersionInfo =
    versionRes.status === 'fulfilled' && versionRes.value
      ? versionRes.value
      : { version: 'v2.0.0' };

  const bootstrapStatus: API.BootstrapStatus | undefined =
    bootstrapRes.status === 'fulfilled' ? bootstrapRes.value : undefined;

  const setupRequired = Boolean(bootstrapStatus?.setupRequired || versionInfo?.setupRequired);

  if (setupRequired) {
    clearToken();
    if (window.location.pathname !== SETUP_PATH) {
      history.replace(SETUP_PATH);
    }
    return {
      versionInfo,
      bootstrapStatus: bootstrapStatus ?? { initialized: false, setupRequired: true },
      fetchUserInfo,
    };
  }

  const token = getToken();
  if (!token) {
    if (window.location.pathname !== LOGIN_PATH) {
      history.replace(LOGIN_PATH);
    }
    return { versionInfo, bootstrapStatus, fetchUserInfo };
  }

  const currentUser = await fetchUserInfo();
  if (!currentUser) {
    clearToken();
    if (window.location.pathname !== LOGIN_PATH) {
      history.replace(LOGIN_PATH);
    }
    return { versionInfo, bootstrapStatus, fetchUserInfo };
  }

  if (window.location.pathname === SETUP_PATH) {
    history.replace('/dashboard');
  }

  return {
    currentUser,
    versionInfo,
    bootstrapStatus,
    fetchUserInfo,
  };
}

export const layout: RunTimeLayoutConfig = ({ initialState }) => {
  const { viewportWidth, isCompactDesktop } = useResponsiveLayout();
  const [siderCollapsed, setSiderCollapsed] = useState<boolean>(isCompactDesktop);
  const prevCompactRef = useRef<boolean>(isCompactDesktop);

  useEffect(() => {
    if (prevCompactRef.current !== isCompactDesktop) {
      prevCompactRef.current = isCompactDesktop;
      setSiderCollapsed(isCompactDesktop);
    }
  }, [isCompactDesktop]);

  const isCompactPadding = viewportWidth <= 1280;
  const siteName =
    initialState?.bootstrapStatus?.siteName?.trim() ||
    initialState?.versionInfo?.siteName?.trim() ||
    DEFAULT_SITE_NAME;
  const siteFooter =
    initialState?.bootstrapStatus?.siteFooter?.trim() ||
    initialState?.versionInfo?.siteFooter?.trim() ||
    DEFAULT_SITE_FOOTER;

  useEffect(() => {
    const parts = document.title.split(' - ');
    if (parts.length > 1 && parts[0]) {
      document.title = `${parts[0]} - ${siteName}`;
    } else {
      document.title = siteName;
    }
  }, [siteName]);

  return {
    title: siteName,
    pageTitleRender: (_props, _defaultPageTitle, info) => {
      const pageName = info?.pageName?.trim();
      return pageName ? `${pageName} - ${siteName}` : siteName;
    },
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
    siderWidth: 216,
    breakpoint: false,
    collapsed: siderCollapsed,
    onCollapse: (nextCollapsed) => {
      setSiderCollapsed(nextCollapsed);
    },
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
        paddingBlockPageContainerContent: isCompactPadding ? 12 : 16,
        paddingInlinePageContainerContent: isCompactPadding ? 14 : 20,
      },
    },
    onPageChange: () => {
      const pathname = window.location.pathname;
      if (initialState?.bootstrapStatus?.setupRequired) {
        if (pathname !== SETUP_PATH) {
          history.replace(SETUP_PATH);
        }
        return;
      }
      if (initialState?.bootstrapStatus?.initialized && pathname === SETUP_PATH) {
        history.replace(getToken() ? '/dashboard' : LOGIN_PATH);
        return;
      }
      if (!getToken() && pathname !== LOGIN_PATH) {
        history.replace(LOGIN_PATH);
      }
    },
    childrenRender: (children) => {
      const pathname = window.location.pathname;
      const showDefaultPwdWarning =
        pathname !== LOGIN_PATH &&
        pathname !== SETUP_PATH &&
        Boolean(initialState?.currentUser?.mustChangePassword);
      return (
        <>
          {showDefaultPwdWarning && (
            <Alert
              banner
              closable
              type="warning"
              showIcon
              message="安全提醒：当前管理员账号仍在使用旧版初始默认密码，存在安全风险，请点击右上角头像菜单「修改登录密码」及时更换为高强度密码。"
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
        {siteFooter}
        {initialState?.versionInfo?.version ? ` · ${initialState.versionInfo.version}` : ''}
      </div>
    ),
  };
};

export function rootContainer(container: React.ReactElement) {
  return <ConfigProvider locale={zhCN}>{container}</ConfigProvider>;
}
