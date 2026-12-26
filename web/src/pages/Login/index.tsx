import {
  KeyOutlined,
  LockOutlined,
  MobileOutlined,
  SafetyCertificateOutlined,
  UserOutlined,
} from '@ant-design/icons';
import { history, useModel } from '@umijs/max';
import { Button, Card, Divider, Form, Input, Space, Tag, Typography, message } from 'antd';
import React, { useState } from 'react';
import { setToken } from '@/services/api';
import {
  beginPasskeyLogin,
  finishPasskeyLogin,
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
          width: 420,
          maxWidth: '100%',
          borderRadius: 16,
          boxShadow: '0 20px 50px rgba(15, 23, 42, 0.10)',
          border: '1px solid rgba(148, 163, 184, 0.2)',
        }}
        styles={{ body: { padding: '36px 32px 28px' } }}
      >
        <div style={{ textAlign: 'center', marginBottom: 28 }}>
          <div
            style={{
              width: 56,
              height: 56,
              borderRadius: 14,
              background: 'linear-gradient(135deg, #1677ff 0%, #0ea5e9 100%)',
              display: 'inline-flex',
              alignItems: 'center',
              justifyContent: 'center',
              color: '#fff',
              fontSize: 28,
              boxShadow: '0 8px 20px rgba(22, 119, 255, 0.30)',
              marginBottom: 14,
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

        <Form form={form} layout="vertical" size="large" onFinish={handleSubmit}>
          <Form.Item
            name="username"
            rules={[{ required: true, message: '请输入管理员账号' }]}
          >
            <Input
              prefix={<UserOutlined style={{ color: '#94a3b8' }} />}
              placeholder="用户名（默认 admin）"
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

        <Divider plain style={{ margin: '14px 0' }}>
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

        <div
          style={{
            marginTop: 22,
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
