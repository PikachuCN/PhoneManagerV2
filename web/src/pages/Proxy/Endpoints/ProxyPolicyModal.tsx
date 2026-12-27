import { CopyOutlined, RetweetOutlined } from '@ant-design/icons';
import type { ProFormInstance } from '@ant-design/pro-components';
import {
  ProFormCheckbox,
  ProFormDependency,
  ProFormSelect,
  ProFormSwitch,
  ProFormText,
} from '@ant-design/pro-components';
import { Alert, Button, Col, Space, Tooltip, message } from 'antd';
import React, { useRef } from 'react';
import { WorkspaceModalForm } from '@/components/Layout/WorkspaceModal';
import { getProxyPolicy, updateProxyPolicy } from '@/services/proxy';
import { copyText } from '@/utils/format';
import {
  generateReadablePassword,
  getAuthModeMeta,
  GLOBAL_AUTH_MODE_OPTIONS,
  NETWORK_POLICY_OPTIONS,
} from './proxyHelpers';

export interface ProxyPolicyModalProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  initialPolicy?: API.DedicatedProxyPolicy | null;
  onSaved: () => void;
}

const ProxyPolicyModal: React.FC<ProxyPolicyModalProps> = ({
  open,
  onOpenChange,
  initialPolicy,
  onSaved,
}) => {
  const formRef = useRef<ProFormInstance>();

  return (
    <WorkspaceModalForm
      title="全局专属端口接入与自动分配策略"
      open={open}
      onOpenChange={onOpenChange}
      formRef={formRef}
      grid
      rowProps={{ gutter: 16 }}
      defaultWidth="min(820px, 94vw)"
      allowFullscreen
      request={async () => {
        const remote = await getProxyPolicy().catch(() => initialPolicy || null);
        return {
          autoAssignOnConnect: remote?.autoAssignOnConnect ?? true,
          defaultEnabled: remote?.defaultEnabled ?? true,
          authMode: remote?.authMode || 'lan_no_auth',
          defaultNetPolicy: remote?.defaultNetPolicy || 'cellular_strict',
          unifiedUsername: remote?.unifiedUsername || 'pmproxy',
          unifiedPassword: remote?.unifiedPassword || generateReadablePassword(8),
          defaultIpWhitelist: remote?.defaultIpWhitelist || '',
          applyToExisting: true,
        };
      }}
      onFinish={async (values) => {
        const res = await updateProxyPolicy(values);
        const countTip =
          typeof res?.updatedCount === 'number'
            ? `（已同步应用至 ${res.updatedCount} 台手机专属端口）`
            : '';
        message.success(`全局接入策略已保存${countTip}`);
        onOpenChange(false);
        onSaved();
        return true;
      }}
    >
      <ProFormSwitch
        name="autoAssignOnConnect"
        label="新机注册 / 隧道上线自动生成固定端口"
        tooltip="开启后按 10000 + 设备ID（如 :10001、:10002）自动分配固定专属端口，断线重连永久保持不变"
        colProps={{ xs: 24, sm: 12 }}
      />
      <ProFormSwitch
        name="defaultEnabled"
        label="自动分配后立即启动监听"
        colProps={{ xs: 24, sm: 12 }}
      />

      <ProFormSelect
        name="authMode"
        label="默认接入鉴权模式"
        colProps={{ xs: 24, sm: 12 }}
        options={GLOBAL_AUTH_MODE_OPTIONS}
        rules={[{ required: true, message: '请选择默认接入鉴权模式' }]}
      />
      <ProFormSelect
        name="defaultNetPolicy"
        label="默认手机蜂窝出网策略"
        colProps={{ xs: 24, sm: 12 }}
        options={NETWORK_POLICY_OPTIONS}
        rules={[{ required: true, message: '请选择默认出网策略' }]}
      />

      <ProFormDependency name={['authMode']}>
        {({ authMode }) => {
          const meta = getAuthModeMeta(authMode);
          const needsUnifiedCred = authMode === 'lan_no_auth' || authMode === 'unified_auth';
          return (
            <>
              <Col span={24} style={{ marginBottom: 14 }}>
                <Alert
                  type={authMode === 'no_auth' ? 'warning' : 'info'}
                  showIcon
                  message={`当前策略说明：${meta.label}`}
                  description={meta.description}
                />
              </Col>
              <ProFormText
                name="unifiedUsername"
                label="全局统一代理账号"
                colProps={{ xs: 24, sm: 12 }}
                placeholder="如 pmproxy"
                rules={
                  needsUnifiedCred
                    ? [{ required: true, message: '请填写全局统一代理账号' }]
                    : []
                }
                fieldProps={{
                  addonAfter: (
                    <Tooltip title="复制统一账号">
                      <CopyOutlined
                        style={{ cursor: 'pointer' }}
                        onClick={() => {
                          const u = formRef.current?.getFieldValue('unifiedUsername');
                          if (u) copyText(String(u), '已复制统一代理账号');
                        }}
                      />
                    </Tooltip>
                  ),
                }}
              />
              <ProFormText
                name="unifiedPassword"
                label="全局统一代理密码"
                tooltip="明文展示便于外部软件直接复制配置"
                colProps={{ xs: 24, sm: 12 }}
                placeholder="8位以上字母数字密码"
                rules={
                  needsUnifiedCred
                    ? [{ required: true, message: '请填写全局统一代理密码' }]
                    : []
                }
                fieldProps={{
                  className: 'pm-mono',
                  addonAfter: (
                    <Space size={8}>
                      <Tooltip title="随机生成 8 位易读密码">
                        <RetweetOutlined
                          style={{ cursor: 'pointer' }}
                          onClick={() => {
                            const nextPwd = generateReadablePassword(8);
                            formRef.current?.setFieldsValue({ unifiedPassword: nextPwd });
                            message.info('已生成新密码，点击确定保存后生效');
                          }}
                        />
                      </Tooltip>
                      <Tooltip title="复制统一密码">
                        <CopyOutlined
                          style={{ cursor: 'pointer' }}
                          onClick={() => {
                            const p = formRef.current?.getFieldValue('unifiedPassword');
                            if (p) copyText(String(p), '已复制统一代理密码');
                          }}
                        />
                      </Tooltip>
                    </Space>
                  ),
                }}
              />
            </>
          );
        }}
      </ProFormDependency>

      <ProFormText
        name="defaultIpWhitelist"
        label="全局附加 IP 白名单（可选，逗号分隔 IP 或 CIDR）"
        colProps={{ span: 24 }}
        placeholder="例如：203.0.113.10, 198.51.100.0/24（命中白名单的公网固定 IP 在「内网免密」模式下同样可免密直连）"
      />

      <ProFormCheckbox
        name="applyToExisting"
        colProps={{ span: 24 }}
      >
        <b>保存并同步应用到现有全部手机端口</b>（将现有端口切换为跟随本次全局策略，并为尚未分配端口的在役手机一并补齐专属端口）
      </ProFormCheckbox>

      <Col span={24}>
        <Button
          size="small"
          type="dashed"
          icon={<CopyOutlined />}
          onClick={() => {
            const u = formRef.current?.getFieldValue('unifiedUsername') || '';
            const p = formRef.current?.getFieldValue('unifiedPassword') || '';
            copyText(`账号: ${u}  密码: ${p}`, '已复制全局统一账号与密码');
          }}
        >
          一键复制当前统一账号密码
        </Button>
      </Col>
    </WorkspaceModalForm>
  );
};

export default ProxyPolicyModal;
