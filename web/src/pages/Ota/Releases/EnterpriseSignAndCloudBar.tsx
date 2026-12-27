import {
  ApiOutlined,
  CheckCircleOutlined,
  CloudServerOutlined,
  CopyOutlined,
  DownloadOutlined,
  KeyOutlined,
  LockOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
  SettingOutlined,
  SyncOutlined,
  UploadOutlined,
  WarningOutlined,
} from '@ant-design/icons';
import {
  ProCard,
  ProFormDigit,
  ProFormRadio,
  ProFormSelect,
  ProFormSwitch,
  ProFormText,
} from '@ant-design/pro-components';
import type { ProFormInstance } from '@ant-design/pro-components';
import { useAccess } from '@umijs/max';
import {
  Alert,
  Badge,
  Button,
  Checkbox,
  Col,
  Divider,
  Form,
  Input,
  InputNumber,
  Popconfirm,
  Row,
  Space,
  Tabs,
  Tag,
  Tooltip,
  Typography,
  Upload,
  message,
} from 'antd';
import React, { useEffect, useRef, useState } from 'react';
import AdaptiveDescriptions from '@/components/Layout/AdaptiveDescriptions';
import WorkspaceModal, { WorkspaceModalForm } from '@/components/Layout/WorkspaceModal';
import {
  batchResignApkReleases,
  exportKeystoreBackup,
  generateKeystore,
  getKeystoreInfo,
  getOtaStorageConfig,
  testOtaStorageConfig,
  updateOtaStorageConfig,
  uploadKeystore,
} from '@/services/ota';
import { copyText, formatBytes, formatRelativeTime, formatTime } from '@/utils/format';

export interface EnterpriseSignAndCloudBarProps {
  keystore: API.KeystoreInfo | null;
  storageCfg: API.OtaStorageConfig | null;
  loading?: boolean;
  onRefresh: () => void | Promise<void>;
  onAfterResign?: () => void | Promise<void>;
  externalKeystoreOpen?: boolean;
  onExternalKeystoreOpenChange?: (open: boolean) => void;
  /** 同排追加的其余紧凑状态看板列（如 GitHub 策略、生效版本与分布） */
  children?: React.ReactNode;
}

export const DEFAULT_STORAGE_CFG: API.OtaStorageConfig = {
  enabled: false,
  provider: 'r2',
  endpoint: '',
  region: 'auto',
  bucket: '',
  accessKeyId: '',
  secretAccessKey: '',
  hasSecretAccessKey: false,
  clearSecretKey: false,
  keyPrefix: 'phonemanager/apks',
  forcePathStyle: true,
  accessMode: 'public_cdn',
  publicBaseUrl: '',
  presignExpireSeconds: 3600,
  autoUploadOnImport: true,
  deleteRemoteOnReleaseDelete: true,
};

const PROVIDER_LABELS: Record<string, string> = {
  r2: 'Cloudflare R2',
  oss: '阿里云 OSS',
  cos: '腾讯云 COS',
  s3: 'MinIO / 通用 S3',
};

interface StoragePreset {
  key: 'r2' | 'oss' | 'cos' | 's3';
  label: string;
  tip: string;
  values: Partial<API.OtaStorageConfig>;
}

const STORAGE_PRESETS: StoragePreset[] = [
  {
    key: 'r2',
    label: 'Cloudflare R2',
    tip: 'Endpoint 格式：https://<AccountID>.r2.cloudflarestorage.com，Region 固定填 auto，推荐绑定自定义公网域名加速（免流出流量费）。',
    values: {
      provider: 'r2',
      region: 'auto',
      endpoint: 'https://<account_id>.r2.cloudflarestorage.com',
      forcePathStyle: true,
      accessMode: 'public_cdn',
      keyPrefix: 'phonemanager/apks',
      presignExpireSeconds: 3600,
      autoUploadOnImport: true,
      deleteRemoteOnReleaseDelete: true,
    },
  },
  {
    key: 'oss',
    label: '阿里云 OSS',
    tip: 'Endpoint 格式：https://oss-cn-hangzhou.aliyuncs.com（按实际地域替换），建议关闭 Path-Style 使用 Virtual-Hosted 访问。',
    values: {
      provider: 'oss',
      region: 'cn-hangzhou',
      endpoint: 'https://oss-cn-hangzhou.aliyuncs.com',
      forcePathStyle: false,
      accessMode: 'public_cdn',
      keyPrefix: 'phonemanager/apks',
      presignExpireSeconds: 3600,
      autoUploadOnImport: true,
      deleteRemoteOnReleaseDelete: true,
    },
  },
  {
    key: 'cos',
    label: '腾讯云 COS',
    tip: 'Endpoint 格式：https://cos.ap-guangzhou.myqcloud.com（按实际地域替换），Bucket 名称通常包含 APPID 后缀。',
    values: {
      provider: 'cos',
      region: 'ap-guangzhou',
      endpoint: 'https://cos.ap-guangzhou.myqcloud.com',
      forcePathStyle: false,
      accessMode: 'public_cdn',
      keyPrefix: 'phonemanager/apks',
      presignExpireSeconds: 3600,
      autoUploadOnImport: true,
      deleteRemoteOnReleaseDelete: true,
    },
  },
  {
    key: 's3',
    label: 'MinIO / 通用 S3',
    tip: '自建 MinIO 或 S3 兼容网关推荐开启 Path-Style；内网私有桶可直接选择「私有桶预签名 URL」模式。',
    values: {
      provider: 's3',
      region: 'us-east-1',
      endpoint: 'http://127.0.0.1:9000',
      forcePathStyle: true,
      accessMode: 'presigned',
      keyPrefix: 'phonemanager/apks',
      presignExpireSeconds: 3600,
      autoUploadOnImport: true,
      deleteRemoteOnReleaseDelete: true,
    },
  },
];

const EnterpriseSignAndCloudBar: React.FC<EnterpriseSignAndCloudBarProps> = ({
  keystore,
  storageCfg,
  loading,
  onRefresh,
  onAfterResign,
  externalKeystoreOpen,
  onExternalKeystoreOpenChange,
  children,
}) => {
  const access = useAccess();

  // Keystore 管理弹窗状态
  const [ksModalOpen, setKsModalOpen] = useState(false);
  const [ksActiveTab, setKsActiveTab] = useState<'backup' | 'upload' | 'generate'>('backup');
  const [freshKeystore, setFreshKeystore] = useState<API.KeystoreInfo | null>(null);
  const [ksBackupForm] = Form.useForm();
  const [ksUploadForm] = Form.useForm();
  const [ksGenForm] = Form.useForm();
  const [ksFile, setKsFile] = useState<File | null>(null);
  const [ksSubmitting, setKsSubmitting] = useState(false);
  const [batchResigning, setBatchResigning] = useState(false);

  // 云存储配置弹窗状态
  const [storageModalOpen, setStorageModalOpen] = useState(false);
  const [storageInit, setStorageInit] = useState<API.OtaStorageConfig>(DEFAULT_STORAGE_CFG);
  const [activePresetTip, setActivePresetTip] = useState<string>('');
  const [testingStorage, setTestingStorage] = useState(false);
  const [quickTestingStorage, setQuickTestingStorage] = useState(false);
  const [testResult, setTestResult] = useState<API.OtaStorageTestResult | null>(null);
  const storageFormRef = useRef<ProFormInstance<API.OtaStorageConfig>>();

  const effectiveKeystore = freshKeystore || keystore;
  const effectiveStorage = storageCfg || DEFAULT_STORAGE_CFG;

  const setKeystoreOpen = (open: boolean) => {
    setKsModalOpen(open);
    onExternalKeystoreOpenChange?.(open);
  };

  const openKeystoreModal = async (defaultTab: 'backup' | 'upload' | 'generate' = 'backup') => {
    let latest = keystore;
    try {
      const res = await getKeystoreInfo();
      if (res) {
        latest = res;
        setFreshKeystore(res);
      }
    } catch {
      // fallback to prop
    }
    setKsActiveTab(latest?.configured ? defaultTab : 'generate');
    setKsFile(null);
    ksBackupForm.resetFields();
    ksUploadForm.resetFields();
    ksGenForm.setFieldsValue({
      alias: latest?.alias || 'phonemanager_v2',
      commonName: 'PhoneManager Enterprise',
      organization: 'MCMS',
      orgUnit: 'IT Operations',
      country: 'CN',
      validityDays: 36500,
      force: false,
    });
    setKeystoreOpen(true);
  };

  useEffect(() => {
    if (externalKeystoreOpen && !ksModalOpen) {
      openKeystoreModal('backup');
    } else if (externalKeystoreOpen === false && ksModalOpen) {
      setKsModalOpen(false);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [externalKeystoreOpen]);

  const handleExportBackup = async () => {
    const values = await ksBackupForm.validateFields();
    setKsSubmitting(true);
    try {
      const { filename } = await exportKeystoreBackup(values.confirmPassword);
      message.success(`企业签名密钥备份包已导出下载：${filename}`);
      ksBackupForm.resetFields();
      const updated = await getKeystoreInfo().catch(() => null);
      if (updated) setFreshKeystore(updated);
      await onRefresh();
    } finally {
      setKsSubmitting(false);
    }
  };

  const handleUploadKeystore = async () => {
    const values = await ksUploadForm.validateFields();
    if (!ksFile) {
      message.warning('请先选择 .keystore / .jks / .p12 密钥文件');
      return;
    }
    setKsSubmitting(true);
    try {
      const fd = new FormData();
      fd.append('file', ksFile);
      fd.append('storePassword', values.storePassword);
      fd.append('alias', values.alias);
      if (values.keyPassword) {
        fd.append('keyPassword', values.keyPassword);
      }
      if (values.signatureChecksum) {
        fd.append('signatureChecksum', String(values.signatureChecksum).trim());
      }
      const info = await uploadKeystore(fd);
      setFreshKeystore(info);
      setKsFile(null);
      ksUploadForm.resetFields();
      message.success('企业签名密钥上传校验成功，已自动提取 SIGNATURE_CHECKSUM');
      await onRefresh();
      await onAfterResign?.();
    } finally {
      setKsSubmitting(false);
    }
  };

  const handleGenerateKeystore = async () => {
    const values = await ksGenForm.validateFields();
    setKsSubmitting(true);
    try {
      const info = await generateKeystore(values);
      setFreshKeystore(info);
      message.success('纯 Go 企业签名 Keystore 已生成并持久化，请及时导出备份包留存');
      setKsActiveTab('backup');
      await onRefresh();
      await onAfterResign?.();
    } finally {
      setKsSubmitting(false);
    }
  };

  const handleBatchResign = async () => {
    setBatchResigning(true);
    try {
      const res = await batchResignApkReleases(false);
      const count = res?.resignedCount ?? res?.resigned ?? 0;
      const failed = res?.failed ?? 0;
      if (failed > 0) {
        message.warning(`批量重签完成：成功 ${count} 个，失败 ${failed} 个`);
      } else {
        message.success(
          count > 0
            ? `已完成 ${count} 个旧版 Agent APK 的企业统一重签名（并自动同步云端）`
            : '所有 Agent 安装包均已与当前企业密钥签名一致',
        );
      }
      await onRefresh();
      await onAfterResign?.();
    } finally {
      setBatchResigning(false);
    }
  };

  const openStorageModal = async () => {
    setTestResult(null);
    setActivePresetTip('');
    let latest = effectiveStorage;
    try {
      const fresh = await getOtaStorageConfig();
      if (fresh) {
        latest = { ...DEFAULT_STORAGE_CFG, ...fresh, secretAccessKey: '', clearSecretKey: false };
      }
    } catch {
      // fallback to prop
    }
    setStorageInit(latest);
    setStorageModalOpen(true);
  };

  const applyStoragePreset = (preset: StoragePreset) => {
    const current = storageFormRef.current?.getFieldsValue(true) || storageInit;
    const nextVals: Partial<API.OtaStorageConfig> = {
      ...preset.values,
      // 仅在用户尚未填写真实 endpoint 或仍为占位符时覆盖 endpoint
      endpoint:
        !current.endpoint ||
        current.endpoint.includes('<account_id>') ||
        STORAGE_PRESETS.some((p) => p.values.endpoint === current.endpoint)
          ? preset.values.endpoint
          : current.endpoint,
    };
    storageFormRef.current?.setFieldsValue(nextVals);
    setActivePresetTip(preset.tip);
    message.info(`已应用 ${preset.label} 推荐参数模板`);
  };

  const handleTestStorageInModal = async () => {
    const values = storageFormRef.current?.getFieldsValue(true);
    setTestingStorage(true);
    setTestResult(null);
    try {
      const res = await testOtaStorageConfig(values);
      setTestResult(res);
      const ok = res?.success ?? res?.ok ?? !res?.error;
      if (ok) {
        message.success(
          `云存储连通性与上传自检通过${res?.latencyMs ? ` (${res.latencyMs}ms)` : ''}`,
        );
      } else {
        message.error(res?.error || res?.message || '云存储连通性测试失败');
      }
      await onRefresh();
    } catch (e: any) {
      setTestResult({ success: false, error: e?.message || '测试请求失败' });
    } finally {
      setTestingStorage(false);
    }
  };

  const handleQuickTestStorage = async () => {
    setQuickTestingStorage(true);
    try {
      const res = await testOtaStorageConfig();
      const ok = res?.success ?? res?.ok ?? !res?.error;
      if (ok) {
        message.success(
          `OSS/R2 连通性正常${res?.latencyMs ? ` (${res.latencyMs}ms)` : ''}`,
        );
      } else {
        message.error(res?.error || res?.message || '连通性测试失败');
      }
      await onRefresh();
    } finally {
      setQuickTestingStorage(false);
    }
  };

  const mismatchedCount = keystore?.mismatchedReleaseCount || 0;
  const unbackedUp = Boolean(keystore?.configured && !keystore?.backupExportedAt);
  const testStatusOk =
    effectiveStorage.lastTestStatus === 'ok' || effectiveStorage.lastTestStatus === 'success';
  const testStatusFailed =
    effectiveStorage.lastTestStatus === 'failed' || effectiveStorage.lastTestStatus === 'error';

  return (
    <>
      <Row gutter={[12, 12]} style={{ marginBottom: 14 }}>
        {/* 卡 ①：企业统一签名与备份状态 */}
        <Col xs={24} sm={12} xl={6}>
          <ProCard
            bordered
            loading={loading && !keystore}
            style={{
              height: '100%',
              background: 'linear-gradient(135deg, #ffffff 0%, #faf5ff 100%)',
              borderColor: mismatchedCount > 0 ? '#f59e0b' : '#e9d5ff',
            }}
            bodyStyle={{
              padding: '10px 12px',
              height: '100%',
              display: 'flex',
              flexDirection: 'column',
              justifyContent: 'space-between',
              gap: 8,
            }}
          >
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6, minWidth: 0 }}>
              <div
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  gap: 6,
                  flexWrap: 'wrap',
                }}
              >
                <Space size={6} style={{ minWidth: 0 }}>
                  <SafetyCertificateOutlined style={{ color: '#7c3aed', fontSize: 15 }} />
                  <span style={{ fontWeight: 600, fontSize: 13 }}>企业统一签名</span>
                </Space>
                {keystore?.configured ? (
                  <Tag
                    color={mismatchedCount > 0 ? 'error' : unbackedUp ? 'orange' : 'purple'}
                    style={{ marginInlineEnd: 0, fontSize: 11 }}
                  >
                    {mismatchedCount > 0
                      ? `${mismatchedCount}包待重签`
                      : unbackedUp
                      ? '未备份'
                      : '已托管'}
                  </Tag>
                ) : (
                  <Tag color="warning" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                    未初始化
                  </Tag>
                )}
              </div>

              {keystore?.configured ? (
                <>
                  <div
                    style={{
                      display: 'flex',
                      alignItems: 'center',
                      gap: 4,
                      background: 'rgba(255,255,255,0.85)',
                      border: '1px solid #ede9fe',
                      borderRadius: 6,
                      padding: '3px 7px',
                      minWidth: 0,
                    }}
                  >
                    <Tooltip
                      title={
                        <div>
                          <div>企业扫码 SIGNATURE_CHECKSUM</div>
                          <div className="pm-mono" style={{ fontSize: 11, marginTop: 2 }}>
                            {keystore.signatureChecksum || '-'}
                          </div>
                          <div style={{ fontSize: 11, marginTop: 4 }}>
                            别名：{keystore.alias || 'default'} · 体积：{formatBytes(keystore.fileSize)}
                            {keystore.updatedAt
                              ? ` · 更新：${formatTime(keystore.updatedAt, 'MM-DD HH:mm')}`
                              : ''}
                          </div>
                        </div>
                      }
                    >
                      <Typography.Text
                        code
                        className="pm-mono"
                        ellipsis
                        style={{ fontSize: 11, flex: 1, minWidth: 0 }}
                      >
                        {keystore.signatureChecksum || '-'}
                      </Typography.Text>
                    </Tooltip>
                    {keystore.signatureChecksum && (
                      <Tooltip title="复制企业 SIGNATURE_CHECKSUM">
                        <Button
                          type="text"
                          size="small"
                          style={{ paddingInline: 4, height: 20, flexShrink: 0 }}
                          icon={<CopyOutlined />}
                          onClick={() =>
                            copyText(keystore.signatureChecksum!, '已复制企业 SIGNATURE_CHECKSUM')
                          }
                        />
                      </Tooltip>
                    )}
                  </div>

                  <div
                    style={{
                      fontSize: 11.5,
                      color: '#475569',
                      display: 'flex',
                      alignItems: 'center',
                      flexWrap: 'wrap',
                      gap: '2px 8px',
                    }}
                  >
                    <span>
                      别名 <b>{keystore.alias || 'default'}</b> · {formatBytes(keystore.fileSize)}
                    </span>
                    {keystore.backupExportedAt ? (
                      <span style={{ color: '#15803d' }}>
                        已备份({formatRelativeTime(keystore.backupExportedAt)})
                      </span>
                    ) : (
                      <Tooltip title="当前企业密钥尚未导出备份，请点击下方「导出备份」安全留存，防止迁移服务器后丢失签名">
                        <span style={{ color: '#d97706', fontWeight: 500 }}>
                          <WarningOutlined />{' '}
                          {keystore.autoGenerated ? '自动生成·未备份' : '尚未导出备份'}
                        </span>
                      </Tooltip>
                    )}
                  </div>

                  {mismatchedCount > 0 ? (
                    <div style={{ fontSize: 11.5, color: '#cf1322', lineHeight: 1.35 }}>
                      <WarningOutlined /> <b>{mismatchedCount}</b> 个库存 Agent 包签名不一致，覆盖安装将冲突
                    </div>
                  ) : (
                    <div style={{ fontSize: 11.5, color: '#15803d', lineHeight: 1.35 }}>
                      <CheckCircleOutlined /> 库存 Agent 包签名全部一致
                    </div>
                  )}
                </>
              ) : (
                <div style={{ fontSize: 11.5, color: '#b45309', lineHeight: 1.45 }}>
                  尚未检测到托管企业签名密钥，点击「密钥管理」即可零 JDK 一键初始化或上传自有密钥。
                </div>
              )}
            </div>

            {access.canPushOta && (
              <div
                style={{
                  display: 'flex',
                  flexWrap: 'wrap',
                  alignItems: 'center',
                  gap: 4,
                  paddingTop: 6,
                  borderTop: '1px solid rgba(124, 58, 237, 0.12)',
                }}
              >
                {mismatchedCount > 0 && (
                  <Popconfirm
                    title={`确认使用当前企业密钥一键重签全部 ${mismatchedCount} 个不一致的 Agent 包？`}
                    description="重签后将更新本地 APK、SHA-256 与 SIGNATURE_CHECKSUM；已同步云端的版本将自动重新上传覆盖。"
                    onConfirm={handleBatchResign}
                  >
                    <Button
                      size="small"
                      type="primary"
                      danger
                      style={{ paddingInline: 6, fontSize: 12 }}
                      icon={<SyncOutlined />}
                      loading={batchResigning}
                    >
                      一键重签
                    </Button>
                  </Popconfirm>
                )}
                {keystore?.configured && (
                  <Button
                    size="small"
                    type={unbackedUp && mismatchedCount === 0 ? 'primary' : 'default'}
                    ghost={unbackedUp && mismatchedCount === 0}
                    style={{ paddingInline: 6, fontSize: 12 }}
                    icon={<DownloadOutlined />}
                    onClick={() => openKeystoreModal('backup')}
                  >
                    导出备份
                  </Button>
                )}
                <Button
                  size="small"
                  style={{ paddingInline: 6, fontSize: 12 }}
                  icon={<KeyOutlined />}
                  onClick={() => openKeystoreModal(keystore?.configured ? 'backup' : 'generate')}
                >
                  密钥管理
                </Button>
              </div>
            )}
          </ProCard>
        </Col>

        {/* 卡 ②：OSS / Cloudflare R2 云存储加速 */}
        <Col xs={24} sm={12} xl={6}>
          <ProCard
            bordered
            loading={loading && !storageCfg}
            style={{
              height: '100%',
              background: 'linear-gradient(135deg, #ffffff 0%, #f0f9ff 100%)',
              borderColor: effectiveStorage.enabled ? '#bae6fd' : '#e2e8f0',
            }}
            bodyStyle={{
              padding: '10px 12px',
              height: '100%',
              display: 'flex',
              flexDirection: 'column',
              justifyContent: 'space-between',
              gap: 8,
            }}
          >
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6, minWidth: 0 }}>
              <div
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  gap: 6,
                  flexWrap: 'wrap',
                }}
              >
                <Space size={6} style={{ minWidth: 0 }}>
                  <CloudServerOutlined style={{ color: '#0284c7', fontSize: 15 }} />
                  <span style={{ fontWeight: 600, fontSize: 13 }}>OSS / R2 云加速</span>
                </Space>
                {effectiveStorage.enabled ? (
                  <Tag color="blue" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                    {PROVIDER_LABELS[effectiveStorage.provider] || effectiveStorage.provider}
                  </Tag>
                ) : (
                  <Tag style={{ marginInlineEnd: 0, fontSize: 11 }}>本地直连</Tag>
                )}
              </div>

              {effectiveStorage.enabled ? (
                <>
                  <div
                    style={{
                      display: 'flex',
                      alignItems: 'center',
                      justifyContent: 'space-between',
                      gap: 6,
                      background: 'rgba(255,255,255,0.85)',
                      border: '1px solid #e0f2fe',
                      borderRadius: 6,
                      padding: '3px 7px',
                      minWidth: 0,
                    }}
                  >
                    <Typography.Text
                      code
                      className="pm-mono"
                      ellipsis={{ tooltip: effectiveStorage.bucket || '-' }}
                      style={{ fontSize: 11, flex: 1, minWidth: 0 }}
                    >
                      {effectiveStorage.bucket || '-'}
                    </Typography.Text>
                    <Tooltip
                      title={
                        effectiveStorage.accessMode === 'presigned'
                          ? `私有桶预签名 URL（有效期 ${effectiveStorage.presignExpireSeconds || 3600}s）`
                          : effectiveStorage.publicBaseUrl || 'CDN 公网域名直链'
                      }
                    >
                      <Tag
                        color={effectiveStorage.accessMode === 'presigned' ? 'cyan' : 'green'}
                        style={{ marginInlineEnd: 0, fontSize: 11, flexShrink: 0 }}
                      >
                        {effectiveStorage.accessMode === 'presigned' ? '预签名' : 'CDN直链'}
                      </Tag>
                    </Tooltip>
                  </div>

                  <div style={{ fontSize: 11.5, color: '#475569', lineHeight: 1.35 }}>
                    {effectiveStorage.autoUploadOnImport ? '自动推云' : '手动推云'} ·{' '}
                    {effectiveStorage.deleteRemoteOnReleaseDelete ? '删版清云' : '删版留云'} · 本地兜底
                  </div>

                  <div style={{ fontSize: 11.5, color: '#475569' }}>
                    {effectiveStorage.lastTestAt ? (
                      <Tooltip title={effectiveStorage.lastTestMessage || undefined}>
                        <Badge
                          status={testStatusOk ? 'success' : testStatusFailed ? 'error' : 'default'}
                          text={
                            <span style={{ fontSize: 11.5 }}>
                              {testStatusOk
                                ? '连通正常'
                                : testStatusFailed
                                ? '连通失败'
                                : effectiveStorage.lastTestStatus || '已测试'}{' '}
                              ({formatRelativeTime(effectiveStorage.lastTestAt)})
                            </span>
                          }
                        />
                      </Tooltip>
                    ) : (
                      <Typography.Text type="secondary" style={{ fontSize: 11.5 }}>
                        尚未自检，建议点击「测通」验证权限
                      </Typography.Text>
                    )}
                  </div>
                </>
              ) : (
                <div style={{ fontSize: 11.5, color: '#475569', lineHeight: 1.45 }}>
                  当前由管理端本地直出 APK。接入 R2 / OSS / COS / MinIO 后重签包自动推云，零占用业务带宽，云端故障自动回退本地。
                </div>
              )}
            </div>

            {access.canPushOta && (
              <div
                style={{
                  display: 'flex',
                  flexWrap: 'wrap',
                  alignItems: 'center',
                  gap: 4,
                  paddingTop: 6,
                  borderTop: '1px solid rgba(2, 132, 199, 0.12)',
                }}
              >
                {effectiveStorage.enabled && (
                  <Button
                    size="small"
                    style={{ paddingInline: 6, fontSize: 12 }}
                    icon={<ApiOutlined />}
                    loading={quickTestingStorage}
                    onClick={handleQuickTestStorage}
                  >
                    测通
                  </Button>
                )}
                <Button
                  size="small"
                  type="primary"
                  ghost
                  style={{ paddingInline: 6, fontSize: 12 }}
                  icon={<SettingOutlined />}
                  onClick={openStorageModal}
                >
                  配置云存储
                </Button>
              </div>
            )}
          </ProCard>
        </Col>

        {/* 卡 ③ & 卡 ④ 由父页面同排传入 */}
        {children}
      </Row>

      {/* 企业统一签名密钥管理与备份 WorkspaceModal */}
      <WorkspaceModal
        title={
          <Space>
            <KeyOutlined style={{ color: '#7c3aed' }} />
            <span>企业统一签名密钥 (Keystore) 托管与安全备份</span>
          </Space>
        }
        open={ksModalOpen}
        onCancel={() => setKeystoreOpen(false)}
        footer={null}
        defaultWidth="min(820px, 94vw)"
        allowFullscreen
      >
        <Alert
          type={effectiveKeystore?.configured ? 'success' : 'warning'}
          showIcon
          style={{ marginBottom: 14 }}
          message={
            effectiveKeystore?.configured
              ? '纯 Go 统一重签名引擎已就绪：无需安装 JDK，从 GitHub 拉取或本地上传的 Agent APK 均自动按此密钥重签 v1+v2+v3 签名。'
              : '尚未托管企业签名密钥，可直接纯 Go 一键生成 100 年 RSA-2048 密钥或上传已有 .keystore/.jks/.p12 文件。'
          }
        />

        {effectiveKeystore?.configured && (
          <AdaptiveDescriptions
            maxColumns={2}
            twoColMinWidth={560}
            size="small"
            bordered
            style={{ marginBottom: 16 }}
          >
            <AdaptiveDescriptions.Item label="密钥别名 (Alias)">
              <Space size={6}>
                <Typography.Text code>{effectiveKeystore.alias || '-'}</Typography.Text>
                {effectiveKeystore.autoGenerated && <Tag color="blue">自动初始化</Tag>}
              </Space>
            </AdaptiveDescriptions.Item>
            <AdaptiveDescriptions.Item label="体积 / 备份状态">
              {formatBytes(effectiveKeystore.fileSize)} ·{' '}
              {effectiveKeystore.backupExportedAt
                ? `已备份 (${formatTime(effectiveKeystore.backupExportedAt, 'MM-DD HH:mm')})`
                : '尚未导出备份'}
            </AdaptiveDescriptions.Item>
            {effectiveKeystore.subject && (
              <AdaptiveDescriptions.Item label="证书主体 (Subject)" span={2}>
                <Typography.Text style={{ fontSize: 12, overflowWrap: 'anywhere' }}>
                  {effectiveKeystore.subject}
                </Typography.Text>
              </AdaptiveDescriptions.Item>
            )}
            <AdaptiveDescriptions.Item label="SIGNATURE_CHECKSUM" span={2}>
              {effectiveKeystore.signatureChecksum ? (
                <Typography.Text
                  copyable
                  code
                  style={{ wordBreak: 'break-all', overflowWrap: 'anywhere' }}
                >
                  {effectiveKeystore.signatureChecksum}
                </Typography.Text>
              ) : (
                '-'
              )}
            </AdaptiveDescriptions.Item>
            {effectiveKeystore.certSha256Hex && (
              <AdaptiveDescriptions.Item label="证书 SHA-256" span={2}>
                <Typography.Text
                  copyable
                  code
                  style={{ fontSize: 11, wordBreak: 'break-all', overflowWrap: 'anywhere' }}
                >
                  {effectiveKeystore.certSha256Hex}
                </Typography.Text>
              </AdaptiveDescriptions.Item>
            )}
          </AdaptiveDescriptions>
        )}

        <Tabs
          activeKey={ksActiveTab}
          onChange={(k) => setKsActiveTab(k as 'backup' | 'upload' | 'generate')}
          items={[
            {
              key: 'backup',
              label: (
                <Space size={4}>
                  <DownloadOutlined />
                  <span>导出密钥备份包</span>
                </Space>
              ),
              disabled: !effectiveKeystore?.configured,
              children: (
                <Form form={ksBackupForm} layout="vertical" onFinish={handleExportBackup}>
                  <Alert
                    type="info"
                    showIcon
                    style={{ marginBottom: 14 }}
                    message="高危安全导出：须校验当前登录管理员密码，并将记录高危审计日志"
                    description="导出的 ZIP 备份包内含：agent-release.keystore（标准 PKCS#12 密钥库）、certificate.pem（签名公钥证书）以及 keystore-recovery-info.txt（别名、密码与 SIGNATURE_CHECKSUM 恢复说明）。请下载后离线加密妥善保管。"
                  />
                  <Form.Item
                    name="confirmPassword"
                    label="当前登录管理员密码"
                    rules={[{ required: true, message: '请输入当前管理员登录密码以确认身份' }]}
                  >
                    <Input.Password
                      prefix={<LockOutlined />}
                      placeholder="输入您当前登录后台的账号密码"
                      autoComplete="current-password"
                    />
                  </Form.Item>
                  <Button
                    type="primary"
                    htmlType="submit"
                    icon={<DownloadOutlined />}
                    loading={ksSubmitting}
                    block
                  >
                    校验管理员密码并下载密钥备份 ZIP
                  </Button>
                </Form>
              ),
            },
            {
              key: 'upload',
              label: (
                <Space size={4}>
                  <UploadOutlined />
                  <span>上传自有密钥 (.keystore / .jks / .p12)</span>
                </Space>
              ),
              children: (
                <Form form={ksUploadForm} layout="vertical" onFinish={handleUploadKeystore}>
                  <Alert
                    type="warning"
                    showIcon
                    style={{ marginBottom: 14 }}
                    message="兼容标准 PKCS#12 (.p12/.keystore) 与 JKS (.jks) 格式，纯 Go 自动验证并提取证书签名指纹。"
                  />
                  <Form.Item label="选择密钥文件" required>
                    <Upload.Dragger
                      accept=".keystore,.jks,.p12"
                      maxCount={1}
                      fileList={
                        ksFile
                          ? [
                              {
                                uid: '-1',
                                name: ksFile.name,
                                status: 'done',
                              },
                            ]
                          : []
                      }
                      beforeUpload={(f) => {
                        setKsFile(f);
                        return false;
                      }}
                      onRemove={() => setKsFile(null)}
                    >
                      <p className="ant-upload-drag-icon">
                        <UploadOutlined />
                      </p>
                      <p className="ant-upload-text">
                        点击或拖拽已有 .keystore / .jks / .p12 签名密钥库文件
                      </p>
                    </Upload.Dragger>
                  </Form.Item>
                  <Row gutter={12}>
                    <Col xs={24} md={8}>
                      <Form.Item
                        name="alias"
                        label="密钥别名 (Key Alias)"
                        rules={[{ required: true, message: '请输入 Key Alias' }]}
                      >
                        <Input placeholder="phonemanager_v2" />
                      </Form.Item>
                    </Col>
                    <Col xs={24} md={8}>
                      <Form.Item
                        name="storePassword"
                        label="Store Password"
                        rules={[{ required: true, message: '请输入 Store Password' }]}
                      >
                        <Input.Password />
                      </Form.Item>
                    </Col>
                    <Col xs={24} md={8}>
                      <Form.Item name="keyPassword" label="Key Password (同上可留空)">
                        <Input.Password />
                      </Form.Item>
                    </Col>
                    <Col span={24}>
                      <Form.Item
                        name="signatureChecksum"
                        label="可选 SIGNATURE_CHECKSUM 兜底值"
                        tooltip="纯 Go 引擎默认会自动从证书提取真实 SIGNATURE_CHECKSUM，通常留空即可"
                      >
                        <Input placeholder="通常留空，由服务端自动解析证书计算" />
                      </Form.Item>
                    </Col>
                  </Row>
                  <Button
                    type="primary"
                    htmlType="submit"
                    icon={<UploadOutlined />}
                    loading={ksSubmitting}
                    block
                  >
                    校验并上传替换托管 Keystore
                  </Button>
                </Form>
              ),
            },
            {
              key: 'generate',
              label: (
                <Space size={4}>
                  <ReloadOutlined />
                  <span>{effectiveKeystore?.configured ? '重新生成密钥' : '一键生成企业密钥'}</span>
                </Space>
              ),
              children: (
                <Form
                  form={ksGenForm}
                  layout="vertical"
                  initialValues={{
                    alias: effectiveKeystore?.alias || 'phonemanager_v2',
                    commonName: 'PhoneManager Enterprise',
                    organization: 'MCMS',
                    orgUnit: 'IT Operations',
                    country: 'CN',
                    validityDays: 36500,
                    force: false,
                  }}
                  onFinish={handleGenerateKeystore}
                >
                  <Row gutter={12}>
                    <Col xs={24} md={12}>
                      <Form.Item
                        name="alias"
                        label="密钥别名 (Alias)"
                        rules={[{ required: true, message: '请输入别名' }]}
                      >
                        <Input placeholder="phonemanager_v2" />
                      </Form.Item>
                    </Col>
                    <Col xs={24} md={12}>
                      <Form.Item name="validityDays" label="证书有效期 (天，默认 100 年)">
                        <InputNumber min={365} max={36500} style={{ width: '100%' }} />
                      </Form.Item>
                    </Col>
                    <Col xs={24} md={12}>
                      <Form.Item name="storePassword" label="Keystore 密码（留空安全随机生成）">
                        <Input.Password placeholder="至少 6 位，留空自动强随机生成" />
                      </Form.Item>
                    </Col>
                    <Col xs={24} md={12}>
                      <Form.Item name="keyPassword" label="私钥密码（留空与上相同）">
                        <Input.Password placeholder="留空自动与 Store 密码一致" />
                      </Form.Item>
                    </Col>
                    <Col xs={24} md={12}>
                      <Form.Item name="commonName" label="证书主体名称 (CN)">
                        <Input placeholder="PhoneManager Enterprise" />
                      </Form.Item>
                    </Col>
                    <Col xs={24} md={12}>
                      <Form.Item name="organization" label="组织名称 (O)">
                        <Input placeholder="MCMS" />
                      </Form.Item>
                    </Col>
                  </Row>
                  {effectiveKeystore?.configured && (
                    <Form.Item
                      name="force"
                      valuePropName="checked"
                      rules={[
                        {
                          validator: (_, val) =>
                            val
                              ? Promise.resolve()
                              : Promise.reject(
                                  new Error('更换已有企业签名须先勾选高危确认，以免存量手机无法直接覆盖升级'),
                                ),
                        },
                      ]}
                    >
                      <Checkbox>
                        <span style={{ color: '#cf1322' }}>
                          强制覆盖当前已有企业签名密钥（已知晓更换签名将导致存量已装旧签名手机无法直接覆盖升级）
                        </span>
                      </Checkbox>
                    </Form.Item>
                  )}
                  <Button
                    type="primary"
                    danger={Boolean(effectiveKeystore?.configured)}
                    htmlType="submit"
                    icon={<KeyOutlined />}
                    loading={ksSubmitting}
                    block
                  >
                    {effectiveKeystore?.configured
                      ? '强制重新生成并替换企业密钥'
                      : '纯 Go 一键生成 100 年企业签名密钥'}
                  </Button>
                </Form>
              ),
            },
          ]}
        />
      </WorkspaceModal>

      {/* OSS / Cloudflare R2 云存储加速配置 WorkspaceModalForm */}
      <WorkspaceModalForm<API.OtaStorageConfig>
        title="配置 OSS / Cloudflare R2 对象存储加速分发"
        open={storageModalOpen}
        onOpenChange={setStorageModalOpen}
        formRef={storageFormRef}
        initialValues={storageInit}
        grid
        rowProps={{ gutter: [16, 4] }}
        defaultWidth="min(900px, 94vw)"
        allowFullscreen
        submitter={{
          render: (_, defaultDoms) => [
            <Button
              key="test"
              icon={<ApiOutlined />}
              loading={testingStorage}
              onClick={handleTestStorageInModal}
            >
              测试连通性并校验上传
            </Button>,
            ...defaultDoms,
          ],
        }}
        onFinish={async (values) => {
          await updateOtaStorageConfig(values);
          message.success('OSS / R2 云存储加速配置已保存并生效');
          setStorageModalOpen(false);
          await onRefresh();
          return true;
        }}
      >
        <Col span={24}>
          <div
            style={{
              background: '#f8fafc',
              border: '1px solid #e2e8f0',
              borderRadius: 8,
              padding: '10px 12px',
              marginBottom: 14,
            }}
          >
            <div style={{ fontSize: 12, fontWeight: 600, color: '#334155', marginBottom: 8 }}>
              一键填入常见云厂商推荐模板：
            </div>
            <Space wrap size={8}>
              {STORAGE_PRESETS.map((p) => (
                <Button
                  key={p.key}
                  size="small"
                  onClick={() => applyStoragePreset(p)}
                >
                  {p.label}
                </Button>
              ))}
            </Space>
            {activePresetTip && (
              <div style={{ fontSize: 12, color: '#475569', marginTop: 8 }}>{activePresetTip}</div>
            )}
          </div>
        </Col>

        {testResult && (
          <Col span={24}>
            <Alert
              type={testResult.success ?? testResult.ok ?? !testResult.error ? 'success' : 'error'}
              showIcon
              style={{ marginBottom: 14 }}
              message={
                testResult.success ?? testResult.ok ?? !testResult.error
                  ? `连通性与探针上传校验成功${testResult.latencyMs ? ` · 耗时 ${testResult.latencyMs}ms` : ''}`
                  : `连通性测试失败：${testResult.error || testResult.message || '请检查 Endpoint、Bucket 与密钥权限'}`
              }
              description={
                testResult.previewUrl ? (
                  <Space size={6} wrap>
                    <span>预览下载 URL：</span>
                    <Typography.Text code style={{ wordBreak: 'break-all' }}>
                      {testResult.previewUrl}
                    </Typography.Text>
                  </Space>
                ) : testResult.message && (testResult.success ?? testResult.ok) ? (
                  testResult.message
                ) : undefined
              }
            />
          </Col>
        )}

        <Col span={24}>
          <Divider orientation="left" style={{ marginTop: 0 }}>
            一、基础连接与 S3 SigV4 凭证
          </Divider>
        </Col>

        <ProFormSwitch
          name="enabled"
          label="启用云存储加速分发"
          colProps={{ xs: 24, sm: 12, md: 8 }}
        />
        <ProFormSelect
          name="provider"
          label="对象存储厂商"
          colProps={{ xs: 24, sm: 12, md: 8 }}
          options={[
            { label: 'Cloudflare R2', value: 'r2' },
            { label: '阿里云 OSS', value: 'oss' },
            { label: '腾讯云 COS', value: 'cos' },
            { label: 'MinIO / 通用 S3', value: 's3' },
          ]}
        />
        <ProFormSwitch
          name="forcePathStyle"
          label="强制 Path-Style 路径模式"
          tooltip="Cloudflare R2 与自建 MinIO 建议开启；阿里云 OSS / 腾讯云 COS 建议关闭（Virtual-Hosted）"
          colProps={{ xs: 24, sm: 12, md: 8 }}
        />

        <ProFormText
          name="endpoint"
          label="S3 Endpoint 地址"
          colProps={{ xs: 24, sm: 24, md: 16 }}
          placeholder="https://<account_id>.r2.cloudflarestorage.com 或 https://oss-cn-hangzhou.aliyuncs.com"
          rules={[
            ({ getFieldValue }) => ({
              validator(_, val) {
                if (!getFieldValue('enabled') || (val && String(val).trim())) {
                  return Promise.resolve();
                }
                return Promise.reject(new Error('启用云存储时必须填写 Endpoint'));
              },
            }),
          ]}
        />
        <ProFormText
          name="region"
          label="Region 区域"
          colProps={{ xs: 24, sm: 12, md: 8 }}
          placeholder="auto / cn-hangzhou / us-east-1"
        />

        <ProFormText
          name="bucket"
          label="Bucket 存储桶名称"
          colProps={{ xs: 24, sm: 12, md: 12 }}
          placeholder="例如：phonemanager-ota"
          rules={[
            ({ getFieldValue }) => ({
              validator(_, val) {
                if (!getFieldValue('enabled') || (val && String(val).trim())) {
                  return Promise.resolve();
                }
                return Promise.reject(new Error('启用云存储时必须填写 Bucket'));
              },
            }),
          ]}
        />
        <ProFormText
          name="keyPrefix"
          label="对象路径前缀 (Key Prefix)"
          colProps={{ xs: 24, sm: 12, md: 12 }}
          placeholder="phonemanager/apks"
        />

        <ProFormText
          name="accessKeyId"
          label="Access Key ID"
          colProps={{ xs: 24, sm: 12, md: 12 }}
          placeholder="S3 API Access Key ID"
          rules={[
            ({ getFieldValue }) => ({
              validator(_, val) {
                if (!getFieldValue('enabled') || (val && String(val).trim())) {
                  return Promise.resolve();
                }
                return Promise.reject(new Error('启用云存储时必须填写 Access Key ID'));
              },
            }),
          ]}
        />
        <ProFormText.Password
          name="secretAccessKey"
          label={
            storageInit.hasSecretAccessKey
              ? 'Secret Access Key（已保存，留空保持不变）'
              : 'Secret Access Key'
          }
          colProps={{ xs: 24, sm: 12, md: 12 }}
          placeholder={
            storageInit.hasSecretAccessKey
              ? '留空则继续使用已加密保存的密钥'
              : 'S3 API Secret Access Key'
          }
        />
        <ProFormSwitch
          name="clearSecretKey"
          label="清除已存密钥"
          colProps={{ xs: 24, sm: 12, md: 8 }}
        />

        <Col span={24}>
          <Divider orientation="left">二、公网分发模式与自动同步策略</Divider>
        </Col>

        <ProFormRadio.Group
          name="accessMode"
          label="客户端下载访问模式"
          colProps={{ xs: 24, sm: 24, md: 16 }}
          options={[
            { label: 'CDN 公网域名直链（推荐：永久链接适配二维码）', value: 'public_cdn' },
            { label: '私有桶临时预签名 URL（适合内网/安全隔离）', value: 'presigned' },
          ]}
        />
        <ProFormDigit
          name="presignExpireSeconds"
          label="预签名链接有效期 (秒)"
          tooltip="私有桶预签名模式下单个临时下载链接的有效时长（推荐 3600~86400 秒）"
          colProps={{ xs: 24, sm: 12, md: 8 }}
          min={60}
          max={604800}
        />

        <ProFormText
          name="publicBaseUrl"
          label="自定义公网 CDN / R2 域名 (publicBaseUrl)"
          tooltip="CDN 公网域名模式下必填，例如 https://ota-cdn.yourcompany.com（不含对象 Key 后缀）"
          colProps={{ xs: 24 }}
          placeholder="https://ota-cdn.yourcompany.com"
          rules={[
            ({ getFieldValue }) => ({
              validator(_, val) {
                if (
                  !getFieldValue('enabled') ||
                  getFieldValue('accessMode') !== 'public_cdn' ||
                  (val && String(val).trim())
                ) {
                  return Promise.resolve();
                }
                return Promise.reject(new Error('CDN 公网域名模式下必须填写公网域名'));
              },
            }),
          ]}
        />

        <ProFormSwitch
          name="autoUploadOnImport"
          label="拉取或上传重签后自动同步至云存储"
          tooltip="开启后，从 GitHub 拉取或本地上传 APK 完成重签名后立即推云，推送升级自动优先下发云端链接"
          colProps={{ xs: 24, sm: 12, md: 12 }}
        />
        <ProFormSwitch
          name="deleteRemoteOnReleaseDelete"
          label="删除或清理旧版本时同步清理云端对象"
          tooltip="开启后，在后台删除版本或执行保留最近 N 版清理时将同步删除云桶中的对应 APK 文件"
          colProps={{ xs: 24, sm: 12, md: 12 }}
        />
      </WorkspaceModalForm>
    </>
  );
};

export default EnterpriseSignAndCloudBar;
