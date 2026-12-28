import {
  AndroidOutlined,
  DownloadOutlined,
  KeyOutlined,
  LockOutlined,
  SafetyCertificateOutlined,
  UserOutlined,
} from '@ant-design/icons';
import { history, useModel } from '@umijs/max';
import type { InputRef } from 'antd';
import { Button, Divider, Form, Input, Spin, message } from 'antd';
import React, { useEffect, useRef, useState } from 'react';
import { setToken } from '@/services/api';
import {
  beginPasskeyLogin,
  finishPasskeyLogin,
  getBootstrapStatus,
  getCurrentUser,
  loginByPassword,
} from '@/services/auth';
import {
  isWebAuthnSupported,
  prepareRequestOptions,
  serializeAssertionCredential,
} from '@/utils/webauthn';
import './index.less';

const BrandEmblem: React.FC<{ size?: number }> = ({ size = 48 }) => (
  <svg viewBox="0 0 36 36" width={size} height={size} fill="none" aria-hidden="true">
    <defs>
      <linearGradient id="pmLoginLogoGrad" x1="0" y1="0" x2="36" y2="36">
        <stop offset="0%" stopColor="#1677ff" />
        <stop offset="100%" stopColor="#0ea5e9" />
      </linearGradient>
    </defs>
    <rect width="36" height="36" rx="9" fill="url(#pmLoginLogoGrad)" />
    <rect x="11" y="6" width="14" height="24" rx="3" stroke="#fff" strokeWidth="2.2" />
    <circle cx="18" cy="25.5" r="1.4" fill="#fff" />
    <line x1="15" y1="10" x2="21" y2="10" stroke="#fff" strokeWidth="1.8" strokeLinecap="round" />
  </svg>
);

const LoginPage: React.FC = () => {
  const { initialState, setInitialState } = useModel('@@initialState');
  const [form] = Form.useForm<{ username: string; password: string }>();
  const passwordInputRef = useRef<InputRef>(null);

  const knownBootstrap = initialState?.bootstrapStatus;
  const [bootstrap, setBootstrap] = useState<API.BootstrapStatus | null>(knownBootstrap ?? null);
  const [checkingBootstrap, setCheckingBootstrap] = useState<boolean>(
    knownBootstrap === undefined || Boolean(knownBootstrap?.setupRequired),
  );
  const [loading, setLoading] = useState(false);
  const [passkeyLoading, setPasskeyLoading] = useState(false);

  useEffect(() => {
    let active = true;

    if (initialState?.bootstrapStatus?.setupRequired) {
      history.replace('/setup');
      return () => {
        active = false;
      };
    }

    getBootstrapStatus()
      .then((res) => {
        if (!active) return;
        setBootstrap(res);
        setInitialState((s) => ({ ...s, bootstrapStatus: res }));
        if (res?.setupRequired) {
          history.replace('/setup');
          return;
        }
        setCheckingBootstrap(false);
      })
      .catch(() => {
        if (!active) return;
        setCheckingBootstrap(false);
      });

    return () => {
      active = false;
    };
  }, [initialState?.bootstrapStatus?.setupRequired, setInitialState]);

  const completeLogin = async (res: API.LoginResult) => {
    setToken(res.token);
    let user = res.user;
    if (!user || !user.permissions) {
      user = await getCurrentUser();
    }
    await setInitialState((s) => ({
      ...s,
      currentUser: user,
      bootstrapStatus: bootstrap ?? s?.bootstrapStatus ?? { initialized: true, setupRequired: false },
    }));
    message.success(`欢迎回来，${user.displayName || user.username}`);
    setTimeout(() => {
      history.replace('/dashboard');
    }, 0);
  };

  const handleSubmit = async (values: { username: string; password: string }) => {
    setLoading(true);
    try {
      const res = await loginByPassword(values.username.trim(), values.password);
      await completeLogin(res);
    } catch {
      // apiPost displays error message
    } finally {
      setLoading(false);
    }
  };

  const handlePasskeyLogin = async () => {
    if (!isWebAuthnSupported()) {
      message.warning('当前浏览器不支持 Passkey (WebAuthn)，需 HTTPS 或 localhost 环境');
      return;
    }
    setPasskeyLoading(true);
    try {
      const username = (form.getFieldValue('username') || '').trim() || undefined;
      const beginRes = await beginPasskeyLogin(username);
      const reqOptions = prepareRequestOptions(beginRes.options ?? beginRes);
      const cred = (await navigator.credentials.get(reqOptions)) as PublicKeyCredential | null;
      if (!cred) {
        message.info('已取消 Passkey 验证');
        return;
      }
      const res = await finishPasskeyLogin(
        beginRes.sessionId || '',
        serializeAssertionCredential(cred),
      );
      await completeLogin(res);
    } catch (e: any) {
      if (e?.name !== 'NotAllowedError') {
        message.error(e?.message || 'Passkey 登录失败');
      }
    } finally {
      setPasskeyLoading(false);
    }
  };

  const apkDownloadHref = bootstrap?.latestApkDownloadUrl || '/api/v1/agent/download-latest';
  const siteName =
    bootstrap?.siteName?.trim() ||
    initialState?.bootstrapStatus?.siteName?.trim() ||
    initialState?.versionInfo?.siteName?.trim() ||
    'PhoneManager v2';
  const siteSubtitle =
    bootstrap?.siteSubtitle?.trim() ||
    initialState?.bootstrapStatus?.siteSubtitle?.trim() ||
    initialState?.versionInfo?.siteSubtitle?.trim() ||
    '企业级业务手机管控与 4G 代理平台';
  const showApkDownload =
    (bootstrap?.loginShowApkDownload ?? initialState?.bootstrapStatus?.loginShowApkDownload) !== false;
  const showRedirectLoading =
    checkingBootstrap ||
    Boolean(bootstrap?.setupRequired) ||
    Boolean(initialState?.bootstrapStatus?.setupRequired);

  useEffect(() => {
    document.title = `登录 - ${siteName}`;
  }, [siteName]);

  return (
    <main className="pm-login-shell">
      <div className="pm-login-container">
        <section className="pm-login-card" aria-label="控制台登录">
          <div className="pm-login-card-accent" />

          {showRedirectLoading ? (
            <div className="pm-login-loading" role="status" aria-live="polite">
              <div className="pm-login-emblem" style={{ marginBottom: 0 }}>
                <BrandEmblem size={44} />
              </div>
              <Spin size="default" />
              <div className="pm-login-loading-text">
                {bootstrap?.setupRequired || initialState?.bootstrapStatus?.setupRequired
                  ? '检测到首次部署，正在进入初始化向导...'
                  : '正在检查系统初始化状态...'}
              </div>
            </div>
          ) : (
            <div className="pm-login-card-body">
              <header className="pm-login-header">
                <div className="pm-login-emblem">
                  <BrandEmblem size={48} />
                </div>
                <h1 className="pm-login-title">{siteName}</h1>
                <div className="pm-login-subtitle-row">
                  <span className="pm-login-subtitle">{siteSubtitle}</span>
                  {initialState?.versionInfo?.version && (
                    <span className="pm-login-version">{initialState.versionInfo.version}</span>
                  )}
                </div>
              </header>

              <Form
                form={form}
                className="pm-login-form"
                layout="vertical"
                size="large"
                requiredMark={false}
                validateTrigger={['onBlur', 'onSubmit']}
                onFinish={handleSubmit}
              >
                <Form.Item
                  name="username"
                  label="管理员账号"
                  rules={[{ required: true, message: '请输入管理员账号' }]}
                >
                  <Input
                    prefix={<UserOutlined />}
                    placeholder="请输入管理员账号"
                    autoComplete="username"
                    spellCheck={false}
                    autoCapitalize="none"
                    autoCorrect="off"
                    enterKeyHint="next"
                    allowClear
                    onPressEnter={(e) => {
                      const pwd = form.getFieldValue('password');
                      if (!pwd) {
                        e.preventDefault();
                        passwordInputRef.current?.focus();
                      }
                    }}
                  />
                </Form.Item>

                <Form.Item
                  name="password"
                  label="登录密码"
                  rules={[{ required: true, message: '请输入登录密码' }]}
                >
                  <Input.Password
                    ref={passwordInputRef}
                    prefix={<LockOutlined />}
                    placeholder="请输入登录密码"
                    autoComplete="current-password"
                    spellCheck={false}
                    autoCapitalize="none"
                    autoCorrect="off"
                    enterKeyHint="done"
                    visibilityToggle
                  />
                </Form.Item>

                <Form.Item className="pm-login-submit-item">
                  <Button
                    type="primary"
                    htmlType="submit"
                    block
                    loading={loading}
                    className="pm-login-submit-btn"
                  >
                    登录控制台
                  </Button>
                </Form.Item>
              </Form>

              {bootstrap?.passkeyEnabled !== false && (
                <>
                  <Divider plain className="pm-login-divider">
                    或使用无密码安全认证
                  </Divider>

                  <Button
                    block
                    size="large"
                    icon={<KeyOutlined />}
                    loading={passkeyLoading}
                    onClick={handlePasskeyLogin}
                    className="pm-login-passkey-btn"
                  >
                    Passkey 通行密钥登录
                  </Button>
                </>
              )}

              {showApkDownload && (
                <a
                  className="pm-login-apk-bar"
                  href={apkDownloadHref}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  <span className="pm-login-apk-left">
                    <span className="pm-login-apk-icon" aria-hidden="true">
                      <AndroidOutlined />
                    </span>
                    <span className="pm-login-apk-text">下载最新 Android 客户端 APK</span>
                  </span>
                  <span className="pm-login-apk-right">
                    {bootstrap?.latestApkVersion ? (
                      <span className="pm-login-apk-ver">v{bootstrap.latestApkVersion}</span>
                    ) : (
                      <span className="pm-login-apk-ver">APK</span>
                    )}
                    <DownloadOutlined aria-hidden="true" />
                  </span>
                </a>
              )}
            </div>
          )}
        </section>

        <footer className="pm-login-footer">
          <SafetyCertificateOutlined aria-hidden="true" />
          <span className="pm-login-footer-item">RBAC 细粒度鉴权</span>
          <span className="pm-login-footer-sep" aria-hidden="true">·</span>
          <span className="pm-login-footer-item">设备分组行级隔离</span>
          <span className="pm-login-footer-sep" aria-hidden="true">·</span>
          <span className="pm-login-footer-item">全量操作审计</span>
        </footer>
      </div>
    </main>
  );
};

export default LoginPage;
