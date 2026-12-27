import {
  DeleteOutlined,
  KeyOutlined,
  PlusOutlined,
  SafetyCertificateOutlined,
} from '@ant-design/icons';
import {
  Alert,
  Button,
  Input,
  List,
  Modal,
  Popconfirm,
  Space,
  Tag,
  Typography,
  message,
} from 'antd';
import React, { useEffect, useState } from 'react';
import {
  beginPasskeyRegister,
  deletePasskey,
  finishPasskeyRegister,
  listPasskeys,
} from '@/services/auth';
import { formatTime } from '@/utils/format';
import {
  isWebAuthnSupported,
  prepareCreationOptions,
  serializeAttestationCredential,
} from '@/utils/webauthn';

interface Props {
  open: boolean;
  onClose: () => void;
}

const PasskeyModal: React.FC<Props> = ({ open, onClose }) => {
  const [items, setItems] = useState<API.PasskeyItem[]>([]);
  const [loading, setLoading] = useState(false);
  const [registering, setRegistering] = useState(false);
  const [keyName, setKeyName] = useState('');

  const load = async () => {
    setLoading(true);
    try {
      const list = await listPasskeys();
      setItems(Array.isArray(list) ? list : []);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    if (open) load();
  }, [open]);

  const handleRegister = async () => {
    if (!isWebAuthnSupported()) {
      message.error('当前浏览器或环境不支持 Passkey (WebAuthn)，需 HTTPS 或 localhost');
      return;
    }
    const label = keyName.trim() || `通行密钥 ${new Date().toLocaleDateString()}`;
    setRegistering(true);
    try {
      const beginRes = await beginPasskeyRegister();
      const creationOptions = prepareCreationOptions(beginRes.options ?? beginRes);
      const cred = (await navigator.credentials.create(creationOptions)) as PublicKeyCredential | null;
      if (!cred) {
        message.warning('已取消注册 Passkey');
        return;
      }
      await finishPasskeyRegister(beginRes.sessionId, label, serializeAttestationCredential(cred));
      message.success('Passkey 绑定成功，下次可直接免密一键登录');
      setKeyName('');
      load();
    } catch (e: any) {
      if (e?.name !== 'NotAllowedError') {
        message.error(e?.message || '注册 Passkey 失败');
      }
    } finally {
      setRegistering(false);
    }
  };

  const handleDelete = async (id: number) => {
    await deletePasskey(id);
    message.success('已移除 Passkey');
    load();
  };

  return (
    <Modal
      title={
        <Space>
          <SafetyCertificateOutlined style={{ color: '#1677ff' }} />
          <span>我的 Passkey 通行密钥管理</span>
        </Space>
      }
      open={open}
      onCancel={onClose}
      footer={null}
      centered
      destroyOnClose
      className="pm-workspace-modal"
      width="min(620px, 94vw)"
    >
      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 16 }}
        message="支持 Windows Hello / Touch ID / 硬件安全密钥免密登录管理后台"
      />

      <Space.Compact style={{ width: '100%', marginBottom: 16 }}>
        <Input
          style={{ minWidth: 0 }}
          placeholder="输入新 Passkey 备注名（如：公司办公电脑 Windows Hello）"
          value={keyName}
          onChange={(e) => setKeyName(e.target.value)}
        />
        <Button
          type="primary"
          icon={<PlusOutlined />}
          loading={registering}
          onClick={handleRegister}
        >
          绑定新 Passkey
        </Button>
      </Space.Compact>

      <div style={{ maxHeight: 'min(48dvh, 380px)', overflowY: 'auto', paddingRight: 2 }}>
        <List
          loading={loading}
          bordered
          dataSource={items}
          locale={{ emptyText: '暂未绑定任何 Passkey' }}
          renderItem={(item) => (
            <List.Item
              actions={[
                <Popconfirm
                  key="del"
                  title="确认移除该 Passkey？"
                  onConfirm={() => handleDelete(item.id)}
                >
                  <Button type="link" danger size="small" icon={<DeleteOutlined />}>
                    移除
                  </Button>
                </Popconfirm>,
              ]}
            >
              <List.Item.Meta
                avatar={<KeyOutlined style={{ fontSize: 20, color: '#1677ff', marginTop: 4 }} />}
                title={
                  <Space wrap size={6}>
                    <span style={{ overflowWrap: 'anywhere' }}>{item.name}</span>
                    <Tag color="blue" style={{ marginInlineEnd: 0 }}>
                      WebAuthn
                    </Tag>
                  </Space>
                }
                description={
                  <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                    绑定于 {formatTime(item.createdAt)}
                    {item.lastUsedAt ? ` · 最近使用 ${formatTime(item.lastUsedAt)}` : ''}
                  </Typography.Text>
                }
              />
            </List.Item>
          )}
        />
      </div>
    </Modal>
  );
};

export default PasskeyModal;
