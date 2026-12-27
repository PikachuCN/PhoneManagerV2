import { useModel } from '@umijs/max';
import { Form, Input, Modal, message } from 'antd';
import React, { useState } from 'react';
import { changePassword } from '@/services/auth';

interface Props {
  open: boolean;
  onClose: () => void;
}

const ChangePasswordModal: React.FC<Props> = ({ open, onClose }) => {
  const { initialState, setInitialState } = useModel('@@initialState');
  const [form] = Form.useForm();
  const [loading, setLoading] = useState(false);

  const handleOk = async () => {
    const values = await form.validateFields();
    setLoading(true);
    try {
      await changePassword(values.oldPassword, values.newPassword);
      message.success('密码已更新');
      if (initialState?.fetchUserInfo) {
        const freshUser = await initialState.fetchUserInfo();
        if (freshUser) {
          setInitialState((s) => ({ ...s, currentUser: freshUser }));
        }
      } else {
        setInitialState((s) =>
          s?.currentUser
            ? { ...s, currentUser: { ...s.currentUser, mustChangePassword: false } }
            : s,
        );
      }
      form.resetFields();
      onClose();
    } finally {
      setLoading(false);
    }
  };

  return (
    <Modal
      title="修改登录密码"
      open={open}
      onOk={handleOk}
      onCancel={onClose}
      confirmLoading={loading}
      centered
      destroyOnClose
      className="pm-workspace-modal"
      width="min(460px, 94vw)"
    >
      <Form form={form} layout="vertical" style={{ marginTop: 12 }}>
        <Form.Item
          name="oldPassword"
          label="当前密码"
          rules={[{ required: true, message: '请输入当前密码' }]}
        >
          <Input.Password placeholder="请输入当前密码" />
        </Form.Item>
        <Form.Item
          name="newPassword"
          label="新密码"
          rules={[
            { required: true, message: '请输入新密码' },
            { min: 6, message: '密码至少 6 位' },
          ]}
        >
          <Input.Password placeholder="请输入新密码（至少 6 位）" />
        </Form.Item>
        <Form.Item
          name="confirmPassword"
          label="确认新密码"
          dependencies={['newPassword']}
          rules={[
            { required: true, message: '请再次输入新密码' },
            ({ getFieldValue }) => ({
              validator(_, value) {
                if (!value || getFieldValue('newPassword') === value) {
                  return Promise.resolve();
                }
                return Promise.reject(new Error('两次输入的新密码不一致'));
              },
            }),
          ]}
        >
          <Input.Password placeholder="请再次输入新密码" />
        </Form.Item>
      </Form>
    </Modal>
  );
};

export default ChangePasswordModal;
