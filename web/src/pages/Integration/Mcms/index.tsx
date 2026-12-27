import {
  ApiOutlined,
  CheckCircleOutlined,
  DatabaseOutlined,
  SaveOutlined,
  SyncOutlined,
} from '@ant-design/icons';
import { PageContainer, ProCard, ProTable } from '@ant-design/pro-components';
import type { ActionType, ProColumns } from '@ant-design/pro-components';
import {
  Alert,
  Button,
  Col,
  Form,
  Input,
  InputNumber,
  Row,
  Space,
  Switch,
  Tag,
  message,
} from 'antd';
import React, { useEffect, useRef, useState } from 'react';
import {
  getMcmsConfig,
  listMcmsSyncLogs,
  testMcmsConnection,
  triggerMcmsSync,
  updateMcmsConfig,
} from '@/services/integration';
import { formatTime } from '@/utils/format';

const McmsIntegrationPage: React.FC = () => {
  const [form] = Form.useForm();
  const logActionRef = useRef<ActionType>();
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);
  const [syncing, setSyncing] = useState(false);
  const [hasSavedSecret, setHasSavedSecret] = useState(false);

  const loadConfig = async () => {
    setLoading(true);
    try {
      const cfg = await getMcmsConfig();
      setHasSavedSecret(Boolean(cfg.secretKey));
      form.setFieldsValue({
        enabled: cfg.enabled,
        baseUrl: cfg.baseUrl,
        accessKey: cfg.accessKey,
        secretKey: '',
        syncIntervalMinutes: cfg.syncIntervalMinutes || 30,
        pushBackHardware: cfg.pushBackHardware,
        autoBindAssetCode: cfg.autoBindAssetCode ?? true,
      });
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    loadConfig();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const handleSave = async (values: any) => {
    setSaving(true);
    try {
      const payload: Partial<API.McmsConfig> = {
        enabled: values.enabled,
        baseUrl: values.baseUrl?.trim(),
        accessKey: values.accessKey?.trim(),
        syncIntervalMinutes: values.syncIntervalMinutes,
        pushBackHardware: values.pushBackHardware,
        autoBindAssetCode: values.autoBindAssetCode,
        secretKey: values.secretKey?.trim() || '********',
      };
      await updateMcmsConfig(payload);
      message.success('MCMS V5 资产对接配置已保存');
      loadConfig();
    } finally {
      setSaving(false);
    }
  };

  const handleTest = async () => {
    const values = form.getFieldsValue();
    setTesting(true);
    try {
      const res = await testMcmsConnection({
        baseUrl: values.baseUrl?.trim(),
        accessKey: values.accessKey?.trim(),
        secretKey: values.secretKey?.trim() || undefined,
      });
      if (res?.connected) {
        message.success(`MCMS V5 连通性测试成功！远端手机台账共 ${res.remoteTotal ?? 0} 条`);
      }
    } finally {
      setTesting(false);
    }
  };

  const handleManualSync = async () => {
    setSyncing(true);
    try {
      const log = await triggerMcmsSync();
      message.success(
        log?.summary ||
          `对账同步完成：匹配 ${log?.matchedCount ?? 0} 台，更新 ${log?.updatedCount ?? 0} 台，未匹配 ${log?.unmatchedCount ?? 0} 台`,
      );
      logActionRef.current?.reload();
    } finally {
      setSyncing(false);
    }
  };

  const logColumns: ProColumns<API.McmsSyncLog>[] = [
    { title: 'ID', dataIndex: 'id', width: 52 },
    {
      title: '触发方式',
      dataIndex: 'triggerType',
      width: 86,
      render: (_, r) => (
        <Tag style={{ marginInlineEnd: 0 }}>{r.triggerType === 'manual' ? '手动' : '定时'}</Tag>
      ),
    },
    {
      title: '状态',
      dataIndex: 'status',
      width: 76,
      render: (_, r) =>
        r.status === 'success' ? (
          <Tag color="green" style={{ marginInlineEnd: 0 }}>成功</Tag>
        ) : r.status === 'partial' ? (
          <Tag color="orange" style={{ marginInlineEnd: 0 }}>部分成功</Tag>
        ) : (
          <Tag color="red" style={{ marginInlineEnd: 0 }}>{r.status || '失败'}</Tag>
        ),
    },
    { title: '远端', dataIndex: 'totalRemote', width: 60 },
    { title: '匹配', dataIndex: 'matchedCount', width: 56 },
    { title: '更新', dataIndex: 'updatedCount', width: 56 },
    { title: '回补', dataIndex: 'pushedBackCount', width: 56 },
    { title: '未匹配', dataIndex: 'unmatchedCount', width: 68 },
    { title: '耗时(ms)', dataIndex: 'durationMs', width: 84 },
    { title: '摘要', dataIndex: 'summary', width: 165, ellipsis: true },
    {
      title: '同步时间',
      dataIndex: 'createdAt',
      width: 145,
      render: (_, r) => (
        <span style={{ fontSize: 12, whiteSpace: 'nowrap' }}>{formatTime(r.createdAt)}</span>
      ),
    },
  ];

  return (
    <PageContainer
      title="MCMS V5 数字资产台账协同"
      subTitle="遵循 MCMS V5 X-Access-Key / X-Secret-Key 开放接口规范，按 IMEI1 / IMEI2 / SN 自动关联 SJ-xxxx 手机台账与保管人"
    >
      <ProCard
        title={
          <Space>
            <DatabaseOutlined style={{ color: '#1677ff' }} />
            <span>连接参数与同步开关</span>
          </Space>
        }
        bordered
        loading={loading}
        style={{ marginBottom: 16 }}
        headStyle={{ flexWrap: 'wrap', gap: 8 }}
        extra={
          <Space wrap>
            <Button icon={<ApiOutlined />} loading={testing} onClick={handleTest}>
              测试连通性
            </Button>
            <Button type="primary" icon={<SyncOutlined />} loading={syncing} onClick={handleManualSync}>
              立即执行资产对账同步
            </Button>
          </Space>
        }
      >
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 16 }}
          message="同步策略：调用 {BaseUrl}/api/open/phone 接口，按 IMEI → IMEI2 → SN → 资产编号匹配并同步保管人与台账状态；可按需开启硬件参数回补。"
        />

        <Form form={form} layout="vertical" onFinish={handleSave}>
          <Row gutter={16}>
            <Col xs={24} md={16}>
              <Form.Item
                name="baseUrl"
                label="MCMS V5 服务基础地址 (Base URL)"
                rules={[{ required: true, message: '请输入 MCMS V5 地址' }]}
              >
                <Input placeholder="https://mcms.yourcompany.com" />
              </Form.Item>
            </Col>
            <Col xs={24} md={8}>
              <Form.Item name="syncIntervalMinutes" label="自动同步周期 (分钟)">
                <InputNumber min={5} max={1440} style={{ width: '100%' }} />
              </Form.Item>
            </Col>
            <Col xs={24} sm={8}>
              <Form.Item name="enabled" label="启用自动同步" valuePropName="checked">
                <Switch checkedChildren="开" unCheckedChildren="关" />
              </Form.Item>
            </Col>
            <Col xs={24} sm={8}>
              <Form.Item name="autoBindAssetCode" label="自动回填资产号" valuePropName="checked">
                <Switch checkedChildren="开" unCheckedChildren="关" />
              </Form.Item>
            </Col>
            <Col xs={24} sm={8}>
              <Form.Item name="pushBackHardware" label="硬件回补 MCMS" valuePropName="checked">
                <Switch checkedChildren="开" unCheckedChildren="关" />
              </Form.Item>
            </Col>
            <Col xs={24} md={12}>
              <Form.Item name="accessKey" label="X-Access-Key">
                <Input className="pm-mono" placeholder="MCMS V5 后台颁发的 AccessKey" />
              </Form.Item>
            </Col>
            <Col xs={24} md={12}>
              <Form.Item
                name="secretKey"
                label={
                  <Space size={6} wrap>
                    <span>X-Secret-Key</span>
                    {hasSavedSecret && (
                      <Tag
                        color="green"
                        icon={<CheckCircleOutlined />}
                        style={{ marginInlineEnd: 0, lineHeight: '18px' }}
                      >
                        已保存
                      </Tag>
                    )}
                  </Space>
                }
              >
                <Input.Password
                  placeholder={hasSavedSecret ? '已保存（留空保持不变，输入新值以覆盖）' : '输入新的 SecretKey'}
                />
              </Form.Item>
            </Col>
          </Row>

          <Button type="primary" htmlType="submit" icon={<SaveOutlined />} loading={saving}>
            保存对接配置
          </Button>
        </Form>
      </ProCard>

      <ProTable<API.McmsSyncLog>
        headerTitle="资产对账同步历史流水"
        actionRef={logActionRef}
        rowKey="id"
        search={false}
        tableLayout="fixed"
        scroll={{ x: 920 }}
        request={async (params) => {
          const res = await listMcmsSyncLogs({ page: params.current || 1, pageSize: params.pageSize || 15 });
          const items = Array.isArray(res) ? res : res?.list || [];
          const total = Array.isArray(res) ? res.length : res?.total ?? items.length;
          return { data: items, total, success: true };
        }}
        columns={logColumns}
        pagination={{ defaultPageSize: 15 }}
      />
    </PageContainer>
  );
};

export default McmsIntegrationPage;
