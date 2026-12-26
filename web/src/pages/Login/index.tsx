import {
  AndroidOutlined,
  InfoCircleOutlined,
  KeyOutlined,
  LockOutlined,
  MobileOutlined,
  SafetyCertificateOutlined,
  ThunderboltOutlined,
  UserOutlined,
} from '@ant-design/icons';
import { history, useModel } from '@umijs/max';
import { Alert, Button, Card, Divider, Form, Input, Space, Tag, Typography, message } from 'antd';
import React, { useEffect, useState } from 'react';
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

const LoginPage: React.FC = () => {
  const { initialState, setInitialState } = useModel('@@initialState');
  const [form] = Form.useForm();
  const [loading, setLoading] = useState(false);
  const [passkeyLoading, setPasskeyLoading] = useState(false);
  const [bootstrap, setBootstrap] = useState<API.BootstrapStatus | null>(null);

  useEffect(() => {
    getBootstrapStatus()
      .then((res) => setBootstrap(res))
      .catch(() => {});
  }, []);

  const completeLogin = async (res: API.LoginResult) => {
    setToken(res.token);
    let user = res.user;
    if (!user || !user.permissions) {
      user = await getCurrentUser();
    }
    setInitialState((s) => ({ ...s, currentUser: user }));
    message.success(`欢迎回来，${user.displayName || user.username}`);
    history.push('/dashboard');
  };

  const handleSubmit = async (values: { username: string; password: string }) => {
    setLoading(true);
    try {
      const res = await loginByPassword(values.username.trim(), values.password);
      await completeLogin(res);
    } finally {
      setLoading(false);
    }
  };

  const handleQuickFillDefault = () => {
    const u = bootstrap?.defaultUsername || 'admin';
    const p = bootstrap?.defaultPassword || 'admin123';
    form.setFieldsValue({ username: u, password: p });
    message.info('已填入初始管理员账号与密码，点击登录即可进入系统');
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

  return (
    <div
      style={{
        minHeight: '100vh',
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'center',
        background:
          'radial-gradient(circle at 20% 20%, #dbeafe 0%, #eff6ff 38%, #f8fafc 75%, #e2e8f0 100%)',
        padding: 24,
      }}
    >
      <Card
        style={{
          width: 440,
          maxWidth: '100%',
          borderRadius: 16,
          boxShadow: '0 20px 50px rgba(15, 23, 42, 0.10)',
          border: '1px solid rgba(148, 163, 184, 0.2)',
        }}
        styles={{ body: { padding: '32px 32px 26px' } }}
      >
        <div style={{ textAlign: 'center', marginBottom: 22 }}>
          <div
            style={{
              width: 54,
              height: 54,
              borderRadius: 14,
              background: 'linear-gradient(135deg, #1677ff 0%, #0ea5e9 100%)',
              display: 'inline-flex',
              alignItems: 'center',
              justifyContent: 'center',
              color: '#fff',
              fontSize: 27,
              boxShadow: '0 8px 20px rgba(22, 119, 255, 0.30)',
              marginBottom: 12,
            }}
          >
            <MobileOutlined />
          </div>
          <Typography.Title level={3} style={{ margin: '0 0 6px' }}>
            PhoneManager v2
          </Typography.Title>
          <Space size={6}>
            <Typography.Text type="secondary">企业级业务手机管控与 4G 代理平台</Typography.Text>
            {initialState?.versionInfo?.version && (
              <Tag color="blue" style={{ marginInlineEnd: 0 }}>
                {initialState.versionInfo.version}
              </Tag>
            )}
          </Space>
        </div>

        {/* 首次启动初始凭据引导卡片（一旦修改管理员密码，接口返回 false 自动永久隐藏） */}
        {bootstrap?.defaultAdminActive && (
          <Alert
            type="info"
            showIcon
            icon={<InfoCircleOutlined />}
            style={{
              marginBottom: 18,
              borderRadius: 10,
              border: '1px solid #91caff',
              background: '#f0f7ff',
            }}
            message={
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                <span style={{ fontWeight: 600 }}>首次启动初始管理员凭据</span>
                <Button
                  type="primary"
                  size="small"
                  icon={<ThunderboltOutlined />}
                  onClick={handleQuickFillDefault}
                >
                  一键填入测试
                </Button>
              </div>
            }
            description={
              <div style={{ fontSize: 12, marginTop: 4 }}>
                <div>
                  账号：<Typography.Text code>{bootstrap.defaultUsername || 'admin'}</Typography.Text>
                  <span style={{ margin: '0 6px' }}>·</span>
                  密码：<Typography.Text code>{bootstrap.defaultPassword || 'admin123'}</Typography.Text>
                </div>
                <div style={{ color: '#64748b', marginTop: 3 }}>
                  安全提示：登录后修改管理员密码，本引导卡片即永久消失。
                </div>
              </div>
            }
          />
        )}

        <Form form={form} layout="vertical" size="large" onFinish={handleSubmit}>
          <Form.Item
            name="username"
            rules={[{ required: true, message: '请输入管理员账号' }]}
          >
            <Input
              prefix={<UserOutlined style={{ color: '#94a3b8' }} />}
              placeholder="用户名"
              autoComplete="username"
            />
          </Form.Item>

          <Form.Item
            name="password"
            rules={[{ required: true, message: '请输入登录密码' }]}
          >
            <Input.Password
              prefix={<LockOutlined style={{ color: '#94a3b8' }} />}
              placeholder="登录密码"
              autoComplete="current-password"
            />
          </Form.Item>

          <Form.Item style={{ marginBottom: 12 }}>
            <Button type="primary" htmlType="submit" block loading={loading}>
              账号密码登录
            </Button>
          </Form.Item>
        </Form>

        {bootstrap?.passkeyEnabled !== false && (
          <>
            <Divider plain style={{ margin: '12px 0' }}>
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                无密码安全认证
              </Typography.Text>
            </Divider>

            <Button
              block
              size="large"
              icon={<KeyOutlined />}
              loading={passkeyLoading}
              onClick={handlePasskeyLogin}
            >
              Passkey 通行密钥一键登录
            </Button>
          </>
        )}

        <div style={{ marginTop: 14, textAlign: 'center' }}>
          <Button
            type="link"
            size="small"
            icon={<AndroidOutlined />}
            href={apkDownloadHref}
            target="_blank"
          >
            下载最新 Android 客户端 APK
            {bootstrap?.latestApkVersion ? ` (v${bootstrap.latestApkVersion})` : ''}
          </Button>
        </div>

        <div
          style={{
            marginTop: 10,
            textAlign: 'center',
            fontSize: 12,
            color: '#94a3b8',
          }}
        >
          <SafetyCertificateOutlined /> RBAC 细粒度鉴权 · 设备分组行级隔离 · 全量操作审计
        </div>
      </Card>
    </div>
  );
};

export default LoginPage;
