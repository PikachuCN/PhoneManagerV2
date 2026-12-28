import {
  AndroidOutlined,
  ArrowUpOutlined,
  CheckCircleOutlined,
  ClearOutlined,
  CloudDownloadOutlined,
  CloudOutlined,
  CloudUploadOutlined,
  CodeOutlined,
  CopyOutlined,
  DeleteOutlined,
  DownOutlined,
  DownloadOutlined,
  EditOutlined,
  GithubOutlined,
  LinkOutlined,
  QrcodeOutlined,
  RocketOutlined,
  SafetyCertificateOutlined,
  SettingOutlined,
  SyncOutlined,
  ThunderboltOutlined,
  UploadOutlined,
  WarningOutlined,
} from '@ant-design/icons';
import {
  ModalForm,
  PageContainer,
  ProCard,
  ProFormCheckbox,
  ProFormDigit,
  ProFormRadio,
  ProFormSelect,
  ProFormSwitch,
  ProFormText,
  ProFormTextArea,
  ProTable,
} from '@ant-design/pro-components';
import type { ActionType, ProColumns } from '@ant-design/pro-components';
import { useAccess } from '@umijs/max';
import {
  Alert,
  Badge,
  Button,
  Checkbox,
  Col,
  Divider,
  Dropdown,
  Form,
  Input,
  Modal,
  Popconfirm,
  Row,
  Segmented,
  Select,
  Space,
  Tabs,
  Tag,
  Tooltip,
  Typography,
  Upload,
  message,
} from 'antd';
import type { MenuProps } from 'antd';
import React, { useCallback, useEffect, useRef, useState } from 'react';
import WorkspaceModal, { WorkspaceModalForm } from '@/components/Layout/WorkspaceModal';
import BootstrapApkPanel from '@/components/Ota/BootstrapApkPanel';
import { useResponsiveLayout } from '@/hooks/useResponsiveLayout';
import { listDevices } from '@/services/device';
import { listDeviceGroups } from '@/services/deviceGroup';
import {
  activateApkRelease,
  approveOtaInstall,
  cleanupOldApkReleases,
  deleteApkRelease,
  getKeystoreInfo,
  getOtaAutomationConfig,
  getOtaDashboard,
  getOtaStorageConfig,
  listApkReleases,
  listOtaTasks,
  promoteApkRelease,
  pushOtaUpgrade,
  resignApkRelease,
  syncApkReleaseToCloud,
  syncGithubRelease,
  updateApkRelease,
  updateOtaAutomationConfig,
  uploadApkRelease,
} from '@/services/ota';
import { copyText, formatBytes, formatRelativeTime, formatTime } from '@/utils/format';
import EnterpriseSignAndCloudBar, { DEFAULT_STORAGE_CFG } from './EnterpriseSignAndCloudBar';
import GitHubReleasePickerModal from './GitHubReleasePickerModal';
import SourceBuildTab from './SourceBuildTab';

const PHASE_MAP: Record<string, { text: string; color: string }> = {
  PENDING: { text: '待下发', color: 'default' },
  WAITING_WIFI: { text: '等待 WiFi', color: 'warning' },
  DOWNLOADING: { text: '下载中', color: 'processing' },
  DOWNLOADED: { text: '已下载待确认', color: 'cyan' },
  INSTALLING: { text: '安装中', color: 'blue' },
  INSTALLED: { text: '升级成功', color: 'green' },
  FAILED: { text: '升级失败', color: 'red' },
};

const SYNC_STATUS_COLOR: Record<string, string> = {
  ok: 'success',
  success: 'success',
  no_release: 'default',
  up_to_date: 'processing',
  error: 'error',
  failed: 'error',
};

const DEFAULT_AUTO_CFG: API.OtaAutomationConfig = {
  githubRepo: 'PikachuCN/PhoneManagerV2',
  githubApiBase: 'https://api.github.com',
  autoSyncEnabled: true,
  syncIntervalMinutes: 30,
  syncIncludePrerelease: true,
  autoActivateOnSync: true,
  autoUpgradeEnabled: true,
  autoUpgradeChannels: ['stable', 'beta'],
  autoUpgradeGroupIds: [],
  autoUpgradeMode: 'silent',
  autoUpgradeAllowMetered: false,
  maxConsecutiveFailures: 3,
};

type PackageScopeFilter = 'all' | 'agent' | 'third_party';

const OtaReleasesPage: React.FC = () => {
  const access = useAccess();
  const canGenerateBootstrapApk = access.canAny('ota:push', 'device:usb:provision');
  const { unpinTableFixed } = useResponsiveLayout();
  const relActionRef = useRef<ActionType>();
  const taskActionRef = useRef<ActionType>();

  const [metaLoading, setMetaLoading] = useState(false);
  const [dashboard, setDashboard] = useState<API.OtaDashboard | null>(null);
  const [autoCfg, setAutoCfg] = useState<API.OtaAutomationConfig>(DEFAULT_AUTO_CFG);
  const [keystore, setKeystore] = useState<API.KeystoreInfo | null>(null);
  const [storageCfg, setStorageCfg] = useState<API.OtaStorageConfig>(DEFAULT_STORAGE_CFG);
  const [externalKeystoreOpen, setExternalKeystoreOpen] = useState<boolean | undefined>(undefined);

  const [autoModalOpen, setAutoModalOpen] = useState(false);
  const [quickSyncing, setQuickSyncing] = useState(false);
  const [pickerOpen, setPickerOpen] = useState(false);

  const [groups, setGroups] = useState<API.DeviceGroup[]>([]);
  const [devices, setDevices] = useState<API.Device[]>([]);
  const [selectedTaskIds, setSelectedTaskIds] = useState<number[]>([]);

  // 版本筛选状态
  const [packageScope, setPackageScope] = useState<PackageScopeFilter>('all');
  const [channelFilter, setChannelFilter] = useState<string>('');
  const [keyword, setKeyword] = useState<string>('');

  // 行级操作 Loading
  const [resigningId, setResigningId] = useState<number | null>(null);
  const [cloudSyncingId, setCloudSyncingId] = useState<number | null>(null);

  // 上传本地 APK 弹窗
  const [uploadOpen, setUploadOpen] = useState(false);
  const [uploadFile, setUploadFile] = useState<File | null>(null);
  const [uploadChannel, setUploadChannel] = useState('stable');
  const [uploadAutoResign, setUploadAutoResign] = useState(true);
  const [uploadExternalUrl, setUploadExternalUrl] = useState('');
  const [uploadNotes, setUploadNotes] = useState('');
  const [uploading, setUploading] = useState(false);

  // 编辑版本元数据与外链弹窗
  const [editModalOpen, setEditModalOpen] = useState(false);
  const [editingRelease, setEditingRelease] = useState<API.ApkRelease | null>(null);
  const [editLoadingId, setEditLoadingId] = useState<number | null>(null);

  // 清理历史旧包弹窗
  const [cleanupOpen, setCleanupOpen] = useState(false);

  // 推送升级弹窗
  const [pushOpen, setPushOpen] = useState(false);
  const [pushForm] = Form.useForm();
  const [pushTargetRelease, setPushTargetRelease] = useState<API.ApkRelease | null>(null);
  const [dryRunResult, setDryRunResult] = useState<any>(null);
  const [pushing, setPushing] = useState(false);

  // 预配置专属 APK 生成弹窗
  const [bootstrapModalOpen, setBootstrapModalOpen] = useState(false);
  const [bootstrapInitialReleaseId, setBootstrapInitialReleaseId] = useState<number | undefined>(
    undefined,
  );

  const openBootstrapModal = (releaseId?: number) => {
    setBootstrapInitialReleaseId(releaseId);
    setBootstrapModalOpen(true);
  };

  const loadMeta = useCallback(async () => {
    setMetaLoading(true);
    try {
      const [dash, cfg, ks, stg, grps, devs] = await Promise.all([
        getOtaDashboard().catch(() => null),
        getOtaAutomationConfig().catch(() => null),
        getKeystoreInfo().catch(() => null),
        getOtaStorageConfig().catch(() => null),
        listDeviceGroups().catch(() => []),
        listDevices({ page: 1, pageSize: 200 }).catch(() => ({ list: [], total: 0 })),
      ]);
      setDashboard(dash);
      if (cfg) {
        setAutoCfg({ ...DEFAULT_AUTO_CFG, ...cfg });
      }
      if (ks) {
        setKeystore(ks);
      }
      if (stg) {
        setStorageCfg({ ...DEFAULT_STORAGE_CFG, ...stg });
      }
      setGroups(Array.isArray(grps) ? grps : []);
      setDevices(Array.isArray(devs) ? devs : devs?.list || []);
    } finally {
      setMetaLoading(false);
    }
  }, []);

  useEffect(() => {
    loadMeta();
  }, [loadMeta]);

  const activeStable = (dashboard?.activeReleases || []).find(
    (r) => r.channel === 'stable' && r.isAgentPackage !== false,
  );
  const activeBeta = (dashboard?.activeReleases || []).find(
    (r) => r.channel === 'beta' && r.isAgentPackage !== false,
  );

  const isSignatureMatched = (r: API.ApkRelease): boolean => {
    if (typeof r.signatureMatched === 'boolean') return r.signatureMatched;
    if (!keystore?.signatureChecksum || !r.signatureChecksum) return false;
    return r.signatureChecksum === keystore.signatureChecksum;
  };

  const handleQuickSyncGitHub = async () => {
    setQuickSyncing(true);
    try {
      const res = await syncGithubRelease({
        repo: autoCfg.githubRepo || 'PikachuCN/PhoneManagerV2',
      });
      if (res?.status === 'no_release') {
        message.info(res.message || 'GitHub 仓库当前暂无已发布的 Release');
      } else {
        message.success('已检查并同步 GitHub Release 最新版本（自动完成企业重签与云端加速同步）！');
      }
      relActionRef.current?.reload();
      taskActionRef.current?.reload();
      await loadMeta();
    } finally {
      setQuickSyncing(false);
    }
  };

  const handleOpenAutoModal = async () => {
    try {
      const fresh = await getOtaAutomationConfig();
      if (fresh) setAutoCfg({ ...DEFAULT_AUTO_CFG, ...fresh, githubToken: '' });
    } catch {
      // keep existing state
    }
    setAutoModalOpen(true);
  };

  const handleUploadSubmit = async () => {
    if (!uploadFile) {
      message.warning('请先选择 APK 安装包');
      return;
    }
    setUploading(true);
    try {
      await uploadApkRelease(uploadFile, uploadChannel, uploadNotes, {
        autoResign: uploadAutoResign,
        externalDownloadUrl: uploadExternalUrl.trim() || undefined,
      });
      message.success(
        uploadAutoResign
          ? 'APK 上传、解析并已完成企业统一重签名！'
          : 'APK 上传并解析成功（已保留原包签名）',
      );
      setUploadOpen(false);
      setUploadFile(null);
      setUploadNotes('');
      setUploadExternalUrl('');
      setUploadAutoResign(true);
      relActionRef.current?.reload();
      await loadMeta();
    } finally {
      setUploading(false);
    }
  };

  const handleOpenEditRelease = async (row: API.ApkRelease) => {
    setEditLoadingId(row.id);
    let latest = row;
    try {
      const freshList = await listApkReleases();
      if (Array.isArray(freshList)) {
        const hit = freshList.find((item) => item.id === row.id);
        if (hit) latest = hit;
      }
    } catch {
      // fallback to row
    } finally {
      setEditLoadingId(null);
    }
    setEditingRelease(latest);
    setEditModalOpen(true);
  };

  const handleResignSingle = async (r: API.ApkRelease) => {
    setResigningId(r.id);
    try {
      await resignApkRelease(r.id);
      message.success(`v${r.versionName} 已使用企业密钥完成 v1+v2+v3 统一重签名`);
      relActionRef.current?.reload();
      await loadMeta();
    } finally {
      setResigningId(null);
    }
  };

  const handleSyncToCloudSingle = async (r: API.ApkRelease) => {
    setCloudSyncingId(r.id);
    try {
      await syncApkReleaseToCloud(r.id);
      message.success(`v${r.versionName} 已上传并同步至云存储加速分发`);
      relActionRef.current?.reload();
      await loadMeta();
    } finally {
      setCloudSyncingId(null);
    }
  };

  const openPushModal = (rel: API.ApkRelease) => {
    setPushTargetRelease(rel);
    setDryRunResult(null);
    pushForm.resetFields();
    pushForm.setFieldsValue({
      releaseId: rel.id,
      targetType: 'group',
      installMode: 'silent',
      allowMetered: false,
    });
    setPushOpen(true);
  };

  const runPush = async (dryRun: boolean) => {
    const values = await pushForm.validateFields();
    setPushing(true);
    try {
      const payload = {
        releaseId: pushTargetRelease?.id || values.releaseId,
        groupId: values.targetType === 'group' ? values.groupId : undefined,
        deviceIds: values.targetType === 'devices' ? values.deviceIds : undefined,
        installMode: values.installMode,
        allowMetered: values.allowMetered,
        dryRun,
      };
      const res = await pushOtaUpgrade(payload);
      if (dryRun) {
        setDryRunResult(res);
      } else {
        message.success(
          `OTA 升级任务已创建 ${res?.targetCount ?? 0} 条（即时推送 ${res?.dispatchedNow ?? 0} 台在线设备）`,
        );
        setPushOpen(false);
        taskActionRef.current?.reload();
        await loadMeta();
      }
    } finally {
      setPushing(false);
    }
  };

  const handleBatchApprove = async () => {
    if (selectedTaskIds.length === 0) return;
    const res = await approveOtaInstall(selectedTaskIds);
    message.success(
      `已批准 ${res?.approved ?? selectedTaskIds.length} 条任务安装（即时通知 ${res?.pushedNow ?? 0} 台）`,
    );
    setSelectedTaskIds([]);
    taskActionRef.current?.reload();
  };

  const releaseColumns: ProColumns<API.ApkRelease>[] = [
    {
      title: '版本与包名',
      dataIndex: 'versionName',
      width: 220,
      fixed: unpinTableFixed ? undefined : 'left',
      render: (_, r) => {
        const isAgent = r.isAgentPackage !== false;
        return (
          <div>
            <Space size={4} wrap>
              <b>v{r.versionName}</b>
              <Tag className="pm-mono pm-nowrap-code" style={{ marginInlineEnd: 0 }}>
                ({r.versionCode})
              </Tag>
              <Tag color={isAgent ? 'blue' : 'cyan'} style={{ marginInlineEnd: 0 }}>
                {isAgent ? 'Agent 主包' : '业务 APK'}
              </Tag>
            </Space>
            <Typography.Text
              type="secondary"
              className="pm-mono pm-nowrap-code"
              style={{ fontSize: 11, display: 'block', marginTop: 2, maxWidth: 200 }}
              ellipsis={{ tooltip: r.packageName }}
            >
              {r.packageName}
            </Typography.Text>
          </div>
        );
      },
    },
    {
      title: '通道 / 生效态',
      width: 135,
      render: (_, r) => (
        <Space size={4} wrap>
          <Tag color={r.channel === 'stable' ? 'blue' : 'orange'} style={{ marginInlineEnd: 0 }}>
            {r.channel}
          </Tag>
          {r.isActive && (
            <Tag color="green" icon={<CheckCircleOutlined />} style={{ marginInlineEnd: 0 }}>
              当前生效
            </Tag>
          )}
        </Space>
      ),
    },
    {
      title: '企业签名状态',
      dataIndex: 'signatureChecksum',
      width: 195,
      render: (_, r) => {
        const matched = isSignatureMatched(r);
        const isAgent = r.isAgentPackage !== false;

        if (matched) {
          return (
            <Space size={4} wrap>
              <Tooltip
                title={
                  <div>
                    <div>企业统一签名校验一致</div>
                    <div className="pm-mono" style={{ fontSize: 11, marginTop: 2 }}>
                      SIGNATURE_CHECKSUM: {r.signatureChecksum || keystore?.signatureChecksum || '-'}
                    </div>
                  </div>
                }
              >
                <Tag color="success" icon={<SafetyCertificateOutlined />} style={{ marginInlineEnd: 0 }}>
                  签名一致
                </Tag>
              </Tooltip>
              {r.signedByServer && (
                <Tag color="purple" style={{ marginInlineEnd: 0 }}>
                  已重签
                </Tag>
              )}
              {r.signatureChecksum && (
                <Tooltip title="复制 SIGNATURE_CHECKSUM">
                  <Button
                    type="link"
                    size="small"
                    style={{ paddingInline: 2 }}
                    icon={<CopyOutlined />}
                    onClick={() => copyText(r.signatureChecksum!, '已复制 SIGNATURE_CHECKSUM')}
                  />
                </Tooltip>
              )}
            </Space>
          );
        }

        if (!isAgent) {
          return (
            <Space size={4} wrap>
              <Tooltip
                title={
                  r.signatureChecksum
                    ? `原包签名指纹: ${r.signatureChecksum}`
                    : '保留第三方业务 APK 原厂签名'
                }
              >
                <Tag style={{ marginInlineEnd: 0 }}>原厂签名</Tag>
              </Tooltip>
              {access.canPushOta && (
                <Popconfirm
                  title="确认使用企业密钥重签名该第三方业务 APK？"
                  description="仅当您确认该业务包不需要保留原厂签名校验时再执行重签。"
                  onConfirm={() => handleResignSingle(r)}
                >
                  <Button
                    type="link"
                    size="small"
                    style={{ paddingInline: 2 }}
                    loading={resigningId === r.id}
                  >
                    重签
                  </Button>
                </Popconfirm>
              )}
            </Space>
          );
        }

        return (
          <Space size={4} wrap>
            <Tooltip
              title={
                r.signatureChecksum
                  ? `包内指纹 (${r.signatureChecksum}) 与当前托管企业密钥不一致，覆盖安装会报签名冲突`
                  : '缺少企业签名指纹或与托管密钥不一致，建议立即重签'
              }
            >
              <Tag color="error" icon={<WarningOutlined />} style={{ marginInlineEnd: 0 }}>
                签名不一致
              </Tag>
            </Tooltip>
            {access.canPushOta && (
              <Button
                type="link"
                size="small"
                style={{ paddingInline: 2 }}
                icon={<SyncOutlined />}
                loading={resigningId === r.id}
                onClick={() => handleResignSingle(r)}
              >
                一键重签
              </Button>
            )}
          </Space>
        );
      },
    },
    {
      title: '云存储加速状态',
      dataIndex: 'cloudSyncStatus',
      width: 225,
      render: (_, r) => {
        const status = r.cloudSyncStatus || (r.externalDownloadUrl ? 'custom_url' : 'local');
        const effectiveUrl = r.effectiveDownloadUrl || r.externalDownloadUrl || r.localDownloadUrl;

        if (r.externalDownloadUrl || status === 'custom_url') {
          return (
            <Space size={4} wrap>
              <Tooltip title={`自定义外链: ${r.externalDownloadUrl || effectiveUrl}`}>
                <Tag color="purple" icon={<LinkOutlined />} style={{ marginInlineEnd: 0 }}>
                  自定义外链
                </Tag>
              </Tooltip>
              <Button
                type="link"
                size="small"
                style={{ paddingInline: 2 }}
                icon={<CopyOutlined />}
                onClick={() =>
                  copyText(r.externalDownloadUrl || effectiveUrl || '', '已复制外部下载链接')
                }
              >
                复制链接
              </Button>
            </Space>
          );
        }

        if (status === 'synced') {
          return (
            <Space size={4} wrap>
              <Tooltip
                title={
                  <div>
                    <div>已同步至 OSS/R2 云存储加速</div>
                    {r.cloudObjectKey && <div className="pm-mono">Key: {r.cloudObjectKey}</div>}
                    {r.cloudSyncedAt && <div>同步于: {formatTime(r.cloudSyncedAt)}</div>}
                  </div>
                }
              >
                <Tag color="green" icon={<CloudOutlined />} style={{ marginInlineEnd: 0 }}>
                  已同步 OSS/R2
                </Tag>
              </Tooltip>
              {effectiveUrl && (
                <Button
                  type="link"
                  size="small"
                  style={{ paddingInline: 2 }}
                  icon={<CopyOutlined />}
                  onClick={() => copyText(effectiveUrl, '已复制云端加速下载链接')}
                >
                  复制链接
                </Button>
              )}
            </Space>
          );
        }

        if (status === 'uploading') {
          return (
            <Tag color="processing" icon={<SyncOutlined spin />}>
              正在上传云端...
            </Tag>
          );
        }

        if (status === 'failed') {
          return (
            <Space size={4} wrap>
              <Tooltip title={r.cloudSyncError || '上传云存储失败'}>
                <Tag color="error" style={{ marginInlineEnd: 0 }}>
                  推云失败
                </Tag>
              </Tooltip>
              {access.canPushOta && (
                <Button
                  type="link"
                  size="small"
                  style={{ paddingInline: 2 }}
                  icon={<CloudUploadOutlined />}
                  loading={cloudSyncingId === r.id}
                  onClick={() => handleSyncToCloudSingle(r)}
                >
                  重试推云
                </Button>
              )}
            </Space>
          );
        }

        return (
          <Space size={4} wrap>
            <Tag style={{ marginInlineEnd: 0 }}>本地直连</Tag>
            {access.canPushOta && storageCfg.enabled && (
              <Button
                type="link"
                size="small"
                style={{ paddingInline: 2 }}
                icon={<CloudUploadOutlined />}
                loading={cloudSyncingId === r.id}
                onClick={() => handleSyncToCloudSingle(r)}
              >
                一键推云
              </Button>
            )}
          </Space>
        );
      },
    },
    {
      title: '来源',
      dataIndex: 'source',
      width: 120,
      render: (_, r) =>
        r.source === 'source_build' ? (
          <Tooltip
            title={
              r.sourceCommit
                ? `源码编译: ${r.sourceBranch || 'main'}@${r.sourceCommit}`
                : '后台源码自动构建'
            }
          >
            <Tag icon={<CodeOutlined />} color="purple" style={{ marginInlineEnd: 0 }}>
              源码构建
            </Tag>
          </Tooltip>
        ) : r.source === 'github' ? (
          <Tag icon={<GithubOutlined />} color="geekblue" style={{ marginInlineEnd: 0 }}>
            GitHub
          </Tag>
        ) : (
          <Tag style={{ marginInlineEnd: 0 }}>本地上传</Tag>
        ),
    },
    {
      title: '体积 / SHA-256',
      dataIndex: 'sha256',
      width: 160,
      render: (_, r) => (
        <div style={{ fontSize: 12 }}>
          <div>{formatBytes(r.fileSize)}</div>
          <Tooltip
            title={
              <div>
                <div>当前 SHA-256: {r.sha256 || '-'}</div>
                {r.upstreamSha256 && (
                  <div style={{ marginTop: 4 }}>上游原始 SHA-256: {r.upstreamSha256}</div>
                )}
              </div>
            }
          >
            <Typography.Text
              copyable={{ text: r.sha256 }}
              code
              className="pm-nowrap-code"
              style={{ fontSize: 11 }}
            >
              {(r.sha256 || '').slice(0, 10)}...
            </Typography.Text>
          </Tooltip>
        </div>
      ),
    },
    { title: '更新说明', dataIndex: 'releaseNotes', width: 170, ellipsis: true },
    { title: '发布时间', dataIndex: 'createdAt', width: 150, render: (_, r) => formatTime(r.createdAt) },
    {
      title: '操作',
      valueType: 'option',
      width: 215,
      fixed: unpinTableFixed ? undefined : 'right',
      render: (_, r) => {
        const downloadUrl = r.localDownloadUrl || `/api/v1/agent/apk-download/${r.id}`;
        const isAgent = r.isAgentPackage !== false;
        const canGenerateBootstrap = isAgent && canGenerateBootstrapApk;

        if (!access.canPushOta) {
          return (
            <Space size={4} wrap={false}>
              {canGenerateBootstrap && (
                <Button
                  type="link"
                  size="small"
                  style={{ paddingInline: 2 }}
                  icon={<QrcodeOutlined />}
                  onClick={() => openBootstrapModal(r.id)}
                >
                  预配置包
                </Button>
              )}
              <Tooltip title="下载当前重签名后的 APK 文件">
                <Button
                  type="link"
                  size="small"
                  style={{ paddingInline: 2 }}
                  icon={<DownloadOutlined />}
                  href={downloadUrl}
                  target="_blank"
                >
                  下载
                </Button>
              </Tooltip>
            </Space>
          );
        }

        const moreItems: MenuProps['items'] = [];

        if (storageCfg.enabled && !r.externalDownloadUrl && r.cloudSyncStatus !== 'synced') {
          moreItems.push({
            key: 'cloud-sync',
            icon: <CloudUploadOutlined />,
            label: cloudSyncingId === r.id ? '正在同步云端...' : '同步云端',
            disabled: cloudSyncingId === r.id,
            onClick: () => handleSyncToCloudSingle(r),
          });
        }

        moreItems.push({
          key: 'resign',
          icon: <SyncOutlined />,
          label: resigningId === r.id ? '正在重签...' : '企业重签',
          disabled: resigningId === r.id,
          onClick: () => {
            Modal.confirm({
              title: `确认使用当前企业密钥重新签名 v${r.versionName}？`,
              content:
                '重签将重新生成 v1+v2+v3 签名并刷新 SHA-256；若已同步云存储将自动重新上传。',
              onOk: () => handleResignSingle(r),
            });
          },
        });

        if (r.channel === 'beta' && r.isAgentPackage !== false) {
          moreItems.push({
            key: 'promote',
            icon: <ArrowUpOutlined />,
            label: '晋升正式版',
            onClick: () => {
              Modal.confirm({
                title: `确认将 v${r.versionName} 晋升为 stable 正式生效版？`,
                content: '晋升后将在 stable 通道激活并按自动升级策略推广全网设备。',
                onOk: async () => {
                  const res = await promoteApkRelease(r.id, {
                    targetChannel: 'stable',
                    triggerAutoUpgrade: true,
                  });
                  const created = res?.autoUpgradeCreated ?? 0;
                  const dispatched = res?.autoUpgradeDispatched ?? 0;
                  message.success(
                    `v${r.versionName} 已晋升为 stable 正式生效版${
                      created > 0
                        ? `，已自动创建 ${created} 条升级任务（即时推送 ${dispatched} 台）`
                        : ''
                    }`,
                  );
                  relActionRef.current?.reload();
                  taskActionRef.current?.reload();
                  await loadMeta();
                },
              });
            },
          });
        }

        moreItems.push(
          {
            key: 'edit',
            icon: <EditOutlined />,
            label: editLoadingId === r.id ? '加载中...' : '编辑说明/外链',
            disabled: editLoadingId === r.id,
            onClick: () => handleOpenEditRelease(r),
          },
          {
            key: 'download',
            icon: <DownloadOutlined />,
            label: '下载 APK',
            onClick: () => {
              window.open(downloadUrl, '_blank', 'noopener,noreferrer');
            },
          },
          { type: 'divider' },
          {
            key: 'delete',
            icon: <DeleteOutlined />,
            label: '删除版本',
            danger: true,
            onClick: () => {
              Modal.confirm({
                title: '确认删除该 APK 版本？',
                content:
                  storageCfg.deleteRemoteOnReleaseDelete && r.cloudSyncStatus === 'synced'
                    ? '将同步删除本地文件及云存储中的对应对象。'
                    : '将从版本库移除该记录并清理本地磁盘文件。',
                okType: 'danger',
                onOk: async () => {
                  await deleteApkRelease(r.id);
                  message.success('已删除 APK 版本');
                  relActionRef.current?.reload();
                  await loadMeta();
                },
              });
            },
          },
        );

        return (
          <Space size={2} wrap={false}>
            <Button
              type="link"
              size="small"
              style={{ paddingInline: 2 }}
              onClick={() => openPushModal(r)}
            >
              推送
            </Button>
            {canGenerateBootstrap && (
              <Tooltip title="基于此版本生成内置多服务器、注册口令与管理员密码哈希的预配置 APK / 扫码直装">
                <Button
                  type="link"
                  size="small"
                  style={{ paddingInline: 2 }}
                  onClick={() => openBootstrapModal(r.id)}
                >
                  预配置包
                </Button>
              </Tooltip>
            )}
            {r.isActive ? (
              <Button type="link" size="small" disabled style={{ paddingInline: 2 }}>
                已生效
              </Button>
            ) : (
              <Button
                type="link"
                size="small"
                style={{ paddingInline: 2 }}
                onClick={async () => {
                  await activateApkRelease(r.id);
                  message.success(`已将 v${r.versionName} 设为 ${r.channel} 通道生效版本`);
                  relActionRef.current?.reload();
                  taskActionRef.current?.reload();
                  await loadMeta();
                }}
              >
                生效
              </Button>
            )}
            <Dropdown menu={{ items: moreItems }} trigger={['click']}>
              <Button type="link" size="small" style={{ paddingInline: 2 }}>
                更多
                <DownOutlined style={{ fontSize: 10, marginInlineStart: 2 }} />
              </Button>
            </Dropdown>
          </Space>
        );
      },
    },
  ];

  const taskColumns: ProColumns<API.OtaTask>[] = [
    { title: '任务 ID', dataIndex: 'id', width: 80 },
    { title: '设备', dataIndex: 'deviceName', width: 170, ellipsis: true },
    {
      title: '目标版本',
      width: 150,
      render: (_, r) => (
        <Tag color="blue">
          v{r.targetVersionName || '-'} ({r.targetVersionCode || '-'})
        </Tag>
      ),
    },
    {
      title: '安装模式',
      dataIndex: 'installMode',
      width: 115,
      render: (_, r) =>
        r.installMode === 'silent' ? <Tag color="purple">静默自动装</Tag> : <Tag color="cyan">下载待确认</Tag>,
    },
    {
      title: '当前阶段',
      dataIndex: 'phase',
      width: 145,
      render: (_, r) => {
        const st = PHASE_MAP[r.phase] || { text: r.phase || '-', color: 'default' };
        return (
          <Space size={4}>
            <Tag color={st.color}>{st.text}</Tag>
            {r.progress ? <span style={{ fontSize: 12 }}>{r.progress}%</span> : null}
          </Space>
        );
      },
    },
    { title: '错误信息', dataIndex: 'errorMessage', width: 240, ellipsis: true },
    { title: '创建时间', dataIndex: 'createdAt', width: 165, render: (_, r) => formatTime(r.createdAt) },
  ];

  return (
    <PageContainer
      title="APK 版本管理与企业统一分发工作台"
      subTitle="内置纯 Go 企业统一重签名引擎与 OSS/Cloudflare R2 云存储加速，支持 GitHub 历史选版拉取、多通道灰度推送与云端故障本地自动兜底"
      extra={[
        canGenerateBootstrapApk ? (
          <Button
            key="bootstrap-apk"
            type="primary"
            icon={<QrcodeOutlined />}
            onClick={() => openBootstrapModal(0)}
          >
            生成预配置 APK
          </Button>
        ) : null,
        <Button
          key="dl-local"
          icon={<DownloadOutlined />}
          href="/api/v1/agent/download-latest?source=local"
          target="_blank"
        >
          内网直下最新 APK
        </Button>,
        <Button
          key="dl-latest"
          type="primary"
          ghost
          icon={<AndroidOutlined />}
          href="/api/v1/agent/download-latest"
          target="_blank"
        >
          下载最新生效 APK
        </Button>,
      ].filter(Boolean)}
    >
      {/* 一、紧凑统一的 4 卡单排「OTA 全局状态看板」 */}
      <EnterpriseSignAndCloudBar
        keystore={keystore}
        storageCfg={storageCfg}
        loading={metaLoading}
        onRefresh={loadMeta}
        onAfterResign={() => {
          relActionRef.current?.reload();
        }}
        externalKeystoreOpen={externalKeystoreOpen}
        onExternalKeystoreOpenChange={setExternalKeystoreOpen}
      >
        {/* 卡 ③：GitHub 自动同步与全自动升级策略 */}
        <Col xs={24} sm={12} xl={6}>
          <ProCard
            bordered
            style={{
              height: '100%',
              background: 'linear-gradient(135deg, #ffffff 0%, #eff6ff 100%)',
              borderColor: '#bfdbfe',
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
                  <GithubOutlined style={{ color: '#1d4ed8', fontSize: 15 }} />
                  <span style={{ fontWeight: 600, fontSize: 13 }}>GitHub 自动同步</span>
                </Space>
                <Badge
                  status={autoCfg.autoSyncEnabled ? 'processing' : 'default'}
                  text={
                    <span style={{ fontSize: 11 }}>
                      {autoCfg.autoSyncEnabled ? `每${autoCfg.syncIntervalMinutes || 30}分` : '手动'}
                    </span>
                  }
                />
              </div>

              <div
                style={{
                  background: 'rgba(255,255,255,0.85)',
                  border: '1px solid #dbeafe',
                  borderRadius: 6,
                  padding: '3px 7px',
                  minWidth: 0,
                }}
              >
                <Typography.Text
                  code
                  className="pm-mono"
                  ellipsis={{
                    tooltip: `${autoCfg.githubRepo || 'PikachuCN/PhoneManagerV2'} · 拉取自动企业重签${
                      storageCfg.enabled && storageCfg.autoUploadOnImport ? ' + 自动推云' : ''
                    }`,
                  }}
                  style={{ fontSize: 11, display: 'block' }}
                >
                  {autoCfg.githubRepo || 'PikachuCN/PhoneManagerV2'}
                </Typography.Text>
              </div>

              <div style={{ display: 'flex', flexWrap: 'wrap', gap: 4 }}>
                <Tag
                  color={autoCfg.autoUpgradeEnabled ? 'green' : 'default'}
                  style={{ marginInlineEnd: 0, fontSize: 11 }}
                >
                  {autoCfg.autoUpgradeEnabled
                    ? autoCfg.autoUpgradeMode === 'silent'
                      ? '自动静默升'
                      : '预下待审'
                    : '仅手动推送'}
                </Tag>
                {autoCfg.autoUpgradeEnabled ? (
                  <>
                    <Tag
                      color={autoCfg.autoUpgradeAllowMetered ? 'orange' : 'cyan'}
                      style={{ marginInlineEnd: 0, fontSize: 11 }}
                    >
                      {autoCfg.autoUpgradeAllowMetered ? '含4G' : '仅WiFi'}
                    </Tag>
                    <Tag style={{ marginInlineEnd: 0, fontSize: 11 }}>
                      连败{autoCfg.maxConsecutiveFailures || 3}熔断
                    </Tag>
                  </>
                ) : (
                  autoCfg.autoActivateOnSync && (
                    <Tag color="purple" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                      同步自动激活
                    </Tag>
                  )
                )}
              </div>

              <div style={{ fontSize: 11.5, color: '#475569' }}>
                {autoCfg.lastSyncAt ? (
                  <Tooltip title={autoCfg.lastSyncMessage || undefined}>
                    <Space size={4} wrap>
                      <Tag
                        color={SYNC_STATUS_COLOR[autoCfg.lastSyncStatus || ''] || 'default'}
                        style={{ marginInlineEnd: 0, fontSize: 11 }}
                      >
                        {autoCfg.lastSyncTag || autoCfg.lastSyncStatus || '已检查'}
                      </Tag>
                      <span>{formatRelativeTime(autoCfg.lastSyncAt)}</span>
                    </Space>
                  </Tooltip>
                ) : (
                  <Typography.Text type="secondary" style={{ fontSize: 11.5 }}>
                    等待首次检查同步
                  </Typography.Text>
                )}
              </div>
            </div>

            {access.canPushOta && (
              <div
                style={{
                  display: 'flex',
                  flexWrap: 'wrap',
                  alignItems: 'center',
                  gap: 4,
                  paddingTop: 6,
                  borderTop: '1px solid rgba(37, 99, 235, 0.12)',
                }}
              >
                <Button
                  size="small"
                  style={{ paddingInline: 6, fontSize: 12 }}
                  icon={<SyncOutlined />}
                  loading={quickSyncing}
                  onClick={handleQuickSyncGitHub}
                >
                  立即同步
                </Button>
                <Button
                  size="small"
                  type="primary"
                  ghost
                  style={{ paddingInline: 6, fontSize: 12 }}
                  icon={<SettingOutlined />}
                  onClick={handleOpenAutoModal}
                >
                  策略配置
                </Button>
                <Tooltip title="从 GitHub Releases 浏览历史选版拉取并重签">
                  <Button
                    size="small"
                    style={{ paddingInline: 6, fontSize: 12 }}
                    icon={<CloudDownloadOutlined />}
                    onClick={() => setPickerOpen(true)}
                  />
                </Tooltip>
              </div>
            )}
          </ProCard>
        </Col>

        {/* 卡 ④：Stable / Beta 当前生效版本与设备分布 */}
        <Col xs={24} sm={12} xl={6}>
          <ProCard
            bordered
            style={{
              height: '100%',
              background: 'linear-gradient(135deg, #ffffff 0%, #f0fdf4 100%)',
              borderColor: '#bbf7d0',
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
                  <AndroidOutlined style={{ color: '#15803d', fontSize: 15 }} />
                  <span style={{ fontWeight: 600, fontSize: 13 }}>生效版本与分布</span>
                </Space>
                <Tooltip
                  title={`待升级设备 ${dashboard?.outdatedDevices ?? 0} 台 · 已下载待确认 ${
                    dashboard?.downloadedTasks ?? 0
                  } 台`}
                >
                  <Tag
                    color={(dashboard?.outdatedDevices ?? 0) > 0 ? 'orange' : 'green'}
                    style={{ marginInlineEnd: 0, fontSize: 11 }}
                  >
                    {(dashboard?.outdatedDevices ?? 0) > 0
                      ? `待升 ${dashboard?.outdatedDevices} 台`
                      : '全网最新'}
                  </Tag>
                </Tooltip>
              </div>

              <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                <div
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    gap: 4,
                    fontSize: 12,
                  }}
                >
                  <Space size={4} style={{ minWidth: 0 }}>
                    <Tag color="blue" style={{ marginInlineEnd: 0, fontSize: 11, paddingInline: 4 }}>
                      Stable
                    </Tag>
                    {activeStable ? (
                      <Tooltip
                        title={`v${activeStable.versionName} (Code ${activeStable.versionCode}) · 体积 ${formatBytes(
                          activeStable.fileSize,
                        )}`}
                      >
                        <span className="pm-mono" style={{ fontWeight: 600, fontSize: 12 }}>
                          v{activeStable.versionName}
                        </span>
                      </Tooltip>
                    ) : (
                      <Typography.Text type="secondary" style={{ fontSize: 11.5 }}>
                        未设置
                      </Typography.Text>
                    )}
                  </Space>
                  {activeStable && (
                    <Space size={4}>
                      {isSignatureMatched(activeStable) ? (
                        <Tooltip title="企业签名一致">
                          <SafetyCertificateOutlined style={{ color: '#7c3aed', fontSize: 12 }} />
                        </Tooltip>
                      ) : (
                        <Tooltip title="签名待重签">
                          <WarningOutlined style={{ color: '#f59e0b', fontSize: 12 }} />
                        </Tooltip>
                      )}
                      {activeStable.cloudSyncStatus === 'synced' && (
                        <Tooltip title="已同步云加速">
                          <CloudOutlined style={{ color: '#0891b2', fontSize: 12 }} />
                        </Tooltip>
                      )}
                    </Space>
                  )}
                </div>

                <div
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    gap: 4,
                    fontSize: 12,
                  }}
                >
                  <Space size={4} style={{ minWidth: 0 }}>
                    <Tag color="orange" style={{ marginInlineEnd: 0, fontSize: 11, paddingInline: 4 }}>
                      Beta
                    </Tag>
                    {activeBeta ? (
                      <Tooltip
                        title={`v${activeBeta.versionName} (Code ${activeBeta.versionCode}) · 体积 ${formatBytes(
                          activeBeta.fileSize,
                        )}`}
                      >
                        <span className="pm-mono" style={{ fontWeight: 600, fontSize: 12 }}>
                          v{activeBeta.versionName}
                        </span>
                      </Tooltip>
                    ) : (
                      <Typography.Text type="secondary" style={{ fontSize: 11.5 }}>
                        未设置
                      </Typography.Text>
                    )}
                  </Space>
                  {(dashboard?.downloadedTasks ?? 0) > 0 && (
                    <Tag color="cyan" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                      待审 {dashboard?.downloadedTasks}
                    </Tag>
                  )}
                </div>
              </div>

              <div style={{ display: 'flex', flexWrap: 'wrap', gap: 4, alignItems: 'center' }}>
                {(dashboard?.versionDistribution || []).length > 0 ? (
                  <>
                    {dashboard!.versionDistribution.slice(0, 3).map((v) => (
                      <Tag
                        key={v.version}
                        color="geekblue"
                        style={{ marginInlineEnd: 0, fontSize: 11, paddingInline: 5 }}
                      >
                        v{v.version || '?'}: <b>{v.count}</b>
                      </Tag>
                    ))}
                    {dashboard!.versionDistribution.length > 3 && (
                      <Tooltip
                        title={dashboard!.versionDistribution
                          .map((v) => `v${v.version || '未知'}: ${v.count} 台`)
                          .join(' / ')}
                      >
                        <Tag style={{ marginInlineEnd: 0, fontSize: 11 }}>
                          +{dashboard!.versionDistribution.length - 3}
                        </Tag>
                      </Tooltip>
                    )}
                  </>
                ) : (
                  <Typography.Text type="secondary" style={{ fontSize: 11.5 }}>
                    暂无在线设备版本分布
                  </Typography.Text>
                )}
              </div>
            </div>

            <div
              style={{
                display: 'flex',
                flexWrap: 'wrap',
                alignItems: 'center',
                gap: 4,
                paddingTop: 6,
                borderTop: '1px solid rgba(21, 128, 61, 0.12)',
              }}
            >
              <Button
                size="small"
                type="primary"
                ghost
                style={{ paddingInline: 6, fontSize: 12 }}
                icon={<DownloadOutlined />}
                href="/api/v1/agent/download-latest"
                target="_blank"
              >
                下载最新
              </Button>
              <Tooltip title="从管理服务端本地直下（绕过云端 CDN）">
                <Button
                  size="small"
                  style={{ paddingInline: 6, fontSize: 12 }}
                  icon={<CloudDownloadOutlined />}
                  href="/api/v1/agent/download-latest?source=local"
                  target="_blank"
                >
                  内网直下
                </Button>
              </Tooltip>
            </div>
          </ProCard>
        </Col>
      </EnterpriseSignAndCloudBar>

      {/* 二、主工作区 Tabs：APK 版本管理 / 升级推送任务记录 / 高级：源码自动编译 */}
      <Tabs
        type="card"
        items={[
          {
            key: 'releases',
            label: 'APK 版本管理',
            children: (
              <div>
                <div
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    flexWrap: 'wrap',
                    gap: '8px 12px',
                    background: '#ffffff',
                    border: '1px solid #f0f0f0',
                    borderRadius: 8,
                    padding: '8px 12px',
                    marginBottom: 10,
                  }}
                >
                  <Space wrap size={8} style={{ maxWidth: '100%' }}>
                    <Segmented
                      size="small"
                      value={packageScope}
                      onChange={(val) => setPackageScope(val as PackageScopeFilter)}
                      options={[
                        { label: '全部安装包', value: 'all' },
                        { label: 'Agent 主包', value: 'agent' },
                        { label: '第三方 APK', value: 'third_party' },
                      ]}
                    />
                    <Select
                      allowClear
                      size="small"
                      placeholder="全部通道"
                      style={{ width: 120 }}
                      value={channelFilter || undefined}
                      onChange={(v) => setChannelFilter(v || '')}
                      options={[
                        { label: 'stable 正式', value: 'stable' },
                        { label: 'beta 灰度', value: 'beta' },
                      ]}
                    />
                    <Input.Search
                      allowClear
                      size="small"
                      placeholder="搜索包名 / 版本号 / 说明"
                      style={{ width: 'min(220px, 100%)' }}
                      onSearch={(val) => setKeyword(val.trim())}
                      onChange={(e) => {
                        if (!e.target.value) setKeyword('');
                      }}
                    />
                  </Space>

                  <Space wrap size={8}>
                    {canGenerateBootstrapApk && (
                      <Button
                        size="small"
                        type="primary"
                        ghost
                        icon={<QrcodeOutlined />}
                        onClick={() => openBootstrapModal(0)}
                      >
                        生成预配置 APK
                      </Button>
                    )}
                    {access.canPushOta && (
                      <Button
                        size="small"
                        icon={<GithubOutlined />}
                        onClick={() => setPickerOpen(true)}
                      >
                        GitHub 选版拉取
                      </Button>
                    )}
                    {access.canPushOta && (
                      <Button
                        size="small"
                        icon={<ClearOutlined />}
                        onClick={() => setCleanupOpen(true)}
                      >
                        清理旧包
                      </Button>
                    )}
                    {access.canPushOta && (
                      <Button
                        size="small"
                        type="primary"
                        icon={<UploadOutlined />}
                        onClick={() => {
                          setUploadFile(null);
                          setUploadChannel('stable');
                          setUploadAutoResign(true);
                          setUploadExternalUrl('');
                          setUploadNotes('');
                          setUploadOpen(true);
                        }}
                      >
                        上传本地 APK
                      </Button>
                    )}
                    <Tooltip title="刷新版本列表">
                      <Button
                        size="small"
                        icon={<SyncOutlined />}
                        onClick={() => {
                          relActionRef.current?.reload();
                          loadMeta();
                        }}
                      />
                    </Tooltip>
                  </Space>
                </div>

                <ProTable<API.ApkRelease>
                  actionRef={relActionRef}
                  rowKey="id"
                  search={false}
                  toolBarRender={false}
                  scroll={{ x: 1520 }}
                  params={{ packageScope, channel: channelFilter, keyword }}
                  request={async (params) => {
                    const query: Record<string, any> = {};
                    if (params.packageScope && params.packageScope !== 'all') {
                      query.packageScope = params.packageScope;
                    }
                    if (params.channel) {
                      query.channel = params.channel;
                    }
                    if (params.keyword) {
                      query.keyword = params.keyword;
                    }
                    const list = await listApkReleases(query);
                    let arr = Array.isArray(list) ? [...list] : [];
                    // 客户端二次兜底筛选与按 ID 倒序（最新在前）
                    if (params.packageScope === 'agent') {
                      arr = arr.filter((r) => r.isAgentPackage !== false);
                    } else if (params.packageScope === 'third_party') {
                      arr = arr.filter((r) => r.isAgentPackage === false);
                    }
                    if (params.channel) {
                      arr = arr.filter((r) => r.channel === params.channel);
                    }
                    if (params.keyword) {
                      const kw = String(params.keyword).toLowerCase();
                      arr = arr.filter(
                        (r) =>
                          (r.versionName || '').toLowerCase().includes(kw) ||
                          (r.packageName || '').toLowerCase().includes(kw) ||
                          (r.releaseNotes || '').toLowerCase().includes(kw),
                      );
                    }
                    arr.sort((a, b) => b.id - a.id);
                    return { data: arr, success: true };
                  }}
                  columns={releaseColumns}
                  pagination={{ defaultPageSize: 20, showSizeChanger: true }}
                />
              </div>
            ),
          },
          {
            key: 'tasks',
            label: '升级推送任务记录',
            children: (
              <ProTable<API.OtaTask>
                actionRef={taskActionRef}
                rowKey="id"
                search={false}
                scroll={{ x: 1120 }}
                rowSelection={{
                  selectedRowKeys: selectedTaskIds,
                  onChange: (keys) => setSelectedTaskIds(keys as number[]),
                }}
                toolBarRender={() => [
                  access.canPushOta && (
                    <Button
                      key="approve"
                      type="primary"
                      disabled={selectedTaskIds.length === 0}
                      onClick={handleBatchApprove}
                    >
                      批量确认安装 ({selectedTaskIds.length})
                    </Button>
                  ),
                ]}
                request={async (params) => {
                  const res = await listOtaTasks({
                    page: params.current || 1,
                    pageSize: params.pageSize || 20,
                  });
                  const items = Array.isArray(res) ? res : res?.list || [];
                  const total = Array.isArray(res) ? res.length : res?.total ?? items.length;
                  return { data: items, total, success: true };
                }}
                columns={taskColumns}
                pagination={{ defaultPageSize: 20 }}
              />
            ),
          },
          {
            key: 'source-build',
            label: (
              <Space size={4}>
                <ThunderboltOutlined />
                <span>高级：源码自动编译</span>
              </Space>
            ),
            children: (
              <SourceBuildTab
                onOpenKeystore={() => setExternalKeystoreOpen(true)}
                onReleaseCreated={() => {
                  relActionRef.current?.reload();
                  taskActionRef.current?.reload();
                  loadMeta();
                }}
              />
            ),
          },
        ]}
      />

      {/* GitHub 历史与最新 Release 选版拉取重签 Modal */}
      <GitHubReleasePickerModal
        open={pickerOpen}
        onOpenChange={setPickerOpen}
        defaultRepo={autoCfg.githubRepo || 'PikachuCN/PhoneManagerV2'}
        onImported={async () => {
          relActionRef.current?.reload();
          taskActionRef.current?.reload();
          await loadMeta();
        }}
      />

      {/* GitHub 自动同步与全自动升级策略 WorkspaceModalForm */}
      <WorkspaceModalForm<API.OtaAutomationConfig>
        title="GitHub 自动同步与已配手机全自动 OTA 升级策略"
        open={autoModalOpen}
        onOpenChange={setAutoModalOpen}
        initialValues={autoCfg}
        grid
        rowProps={{ gutter: [16, 4] }}
        defaultWidth="min(880px, 94vw)"
        allowFullscreen
        onFinish={async (values) => {
          const saved = await updateOtaAutomationConfig(values);
          if (saved) setAutoCfg({ ...DEFAULT_AUTO_CFG, ...saved });
          message.success('GitHub 自动同步与自动升级策略已保存并生效');
          setAutoModalOpen(false);
          await loadMeta();
          return true;
        }}
      >
        <Col span={24}>
          <Divider orientation="left" style={{ marginTop: 0 }}>
            一、GitHub Releases 自动下载、重签与激活
          </Divider>
        </Col>
        <ProFormText
          name="githubRepo"
          label="绑定 GitHub 仓库 (owner/repo)"
          colProps={{ xs: 24, sm: 14, md: 16 }}
          rules={[{ required: true, message: '请输入 GitHub 仓库' }]}
          placeholder="PikachuCN/PhoneManagerV2"
        />
        <ProFormDigit
          name="syncIntervalMinutes"
          label="定时轮询周期 (分钟)"
          colProps={{ xs: 24, sm: 10, md: 8 }}
          min={5}
          max={1440}
        />
        <ProFormText.Password
          name="githubToken"
          label={
            autoCfg.hasGithubToken
              ? 'GitHub PAT Token（已保存，留空保持不变）'
              : 'GitHub PAT Token（公开库可留空）'
          }
          colProps={{ xs: 24, sm: 16, md: 16 }}
          placeholder="提高 API 速率配额或访问私有仓库时填写"
        />
        <ProFormSwitch
          name="clearToken"
          label="清除已保存 Token"
          colProps={{ xs: 24, sm: 8, md: 8 }}
        />
        <ProFormSwitch
          name="autoSyncEnabled"
          label="开启后台定时自动拉取"
          colProps={{ xs: 24, sm: 12, md: 8 }}
        />
        <ProFormSwitch
          name="syncIncludePrerelease"
          label="同步 Pre-release 至 Beta"
          colProps={{ xs: 24, sm: 12, md: 8 }}
        />
        <ProFormSwitch
          name="autoActivateOnSync"
          label="同步重签后自动设为生效"
          colProps={{ xs: 24, sm: 12, md: 8 }}
        />

        <Col span={24}>
          <Divider orientation="left">二、已配置手机全自动 OTA 升级与熔断风控</Divider>
          <Alert
            type="info"
            showIcon
            style={{ marginBottom: 14 }}
            message="全链路企业重签保障：GitHub 拉取的 Agent APK 会自动使用本地托管企业密钥重签并同步云存储；覆盖升级 100% 保留手机原有服务器地址与一机一密密钥。"
          />
        </Col>
        <ProFormSwitch
          name="autoUpgradeEnabled"
          label="启用已配手机全自动升级"
          colProps={{ xs: 24, sm: 12, md: 12 }}
        />
        <ProFormCheckbox.Group
          name="autoUpgradeChannels"
          label="自动升级目标通道"
          colProps={{ xs: 24, sm: 12, md: 12 }}
          options={[
            { label: 'stable 正式通道', value: 'stable' },
            { label: 'beta 灰度通道', value: 'beta' },
          ]}
        />
        <ProFormSelect
          name="autoUpgradeGroupIds"
          label="限定自动升级设备分组（留空表示全部授权分组）"
          colProps={{ xs: 24 }}
          mode="multiple"
          options={groups.map((g) => ({ label: g.name, value: g.id }))}
        />
        <ProFormRadio.Group
          name="autoUpgradeMode"
          label="自动升级安装方式"
          colProps={{ xs: 24, sm: 24, md: 24 }}
          options={[
            { label: '静默自动安装 (DO/无障碍)', value: 'silent' },
            { label: '仅预下载待后台批准', value: 'confirm' },
          ]}
        />
        <ProFormSwitch
          name="autoUpgradeAllowMetered"
          label="允许使用 4G 移动数据下载"
          tooltip="默认关闭，手机仅在连接办公 WiFi 时自动免流下载升级包"
          colProps={{ xs: 24, sm: 12, md: 12 }}
        />
        <ProFormDigit
          name="maxConsecutiveFailures"
          label="连败熔断次数"
          tooltip="连续失败达该次数自动将设备通道切为 manual"
          colProps={{ xs: 24, sm: 12, md: 12 }}
          min={1}
          max={10}
        />
      </WorkspaceModalForm>

      {/* 上传本地 APK 弹窗 */}
      <Modal
        title="上传本地 APK 安装包"
        open={uploadOpen}
        onCancel={() => setUploadOpen(false)}
        onOk={handleUploadSubmit}
        confirmLoading={uploading}
        width="min(560px, 94vw)"
        centered
        destroyOnClose
      >
        <Space direction="vertical" style={{ width: '100%', marginTop: 8 }} size={14}>
          <Upload.Dragger
            accept=".apk"
            maxCount={1}
            fileList={
              uploadFile
                ? [{ uid: '-1', name: uploadFile.name, status: 'done' }]
                : []
            }
            beforeUpload={(f) => {
              setUploadFile(f);
              return false;
            }}
            onRemove={() => setUploadFile(null)}
          >
            <p className="ant-upload-drag-icon">
              <CloudDownloadOutlined />
            </p>
            <p className="ant-upload-text">
              点击或拖拽 APK 文件（后端自动解析 Manifest 包名/版本号、SHA-256 与签名指纹）
            </p>
          </Upload.Dragger>

          <div>
            <div style={{ marginBottom: 4, fontWeight: 500 }}>发布通道</div>
            <Select
              style={{ width: '100%' }}
              value={uploadChannel}
              onChange={setUploadChannel}
              options={[
                { label: 'stable (正式稳定版)', value: 'stable' },
                { label: 'beta (灰度测试版)', value: 'beta' },
              ]}
            />
          </div>

          <div
            style={{
              background: '#f8fafc',
              border: '1px solid #e2e8f0',
              borderRadius: 8,
              padding: '10px 12px',
            }}
          >
            <Checkbox
              checked={uploadAutoResign}
              onChange={(e) => setUploadAutoResign(e.target.checked)}
            >
              <b>使用当前企业统一签名密钥自动重签名 (v1+v2+v3)</b>
            </Checkbox>
            <div style={{ fontSize: 12, color: '#64748b', marginTop: 4, marginLeft: 24 }}>
              Agent 客户端主包强烈建议保持勾选以确保无缝覆盖升级与企业扫码校验一致；若上传第三方业务 APK 需要保留原厂签名，可取消勾选。
            </div>
          </div>

          <div>
            <div style={{ marginBottom: 4, fontWeight: 500 }}>
              可选：自定义外部 CDN / OSS 下载链接
            </div>
            <Input
              value={uploadExternalUrl}
              onChange={(e) => setUploadExternalUrl(e.target.value)}
              placeholder="留空则按云存储配置自动推云或使用本地直连（https://cdn.example.com/app.apk）"
            />
          </div>

          <div>
            <div style={{ marginBottom: 4, fontWeight: 500 }}>版本更新说明</div>
            <Input.TextArea
              rows={3}
              value={uploadNotes}
              onChange={(e) => setUploadNotes(e.target.value)}
              placeholder="填写本次更新内容..."
            />
          </div>
        </Space>
      </Modal>

      {/* 编辑版本说明与外链 ModalForm (destroyOnClose + 打开前拉取最新服务端记录) */}
      <ModalForm
        key={editingRelease?.id || 'edit-release'}
        title={`编辑版本信息 — v${editingRelease?.versionName || ''}`}
        open={editModalOpen}
        onOpenChange={setEditModalOpen}
        width="min(580px, 94vw)"
        modalProps={{ destroyOnClose: true, centered: true }}
        initialValues={
          editingRelease
            ? {
                channel: editingRelease.channel,
                externalDownloadUrl: editingRelease.externalDownloadUrl || '',
                releaseNotes: editingRelease.releaseNotes || '',
              }
            : undefined
        }
        onFinish={async (values) => {
          if (!editingRelease) return false;
          await updateApkRelease(editingRelease.id, {
            channel: values.channel,
            externalDownloadUrl: (values.externalDownloadUrl || '').trim(),
            releaseNotes: values.releaseNotes || '',
          });
          message.success(`v${editingRelease.versionName} 版本信息与外部下载链接已更新`);
          setEditModalOpen(false);
          relActionRef.current?.reload();
          await loadMeta();
          return true;
        }}
      >
        <ProFormSelect
          name="channel"
          label="发布通道"
          rules={[{ required: true, message: '请选择发布通道' }]}
          options={[
            { label: 'stable (正式稳定版)', value: 'stable' },
            { label: 'beta (灰度测试版)', value: 'beta' },
          ]}
        />
        <ProFormText
          name="externalDownloadUrl"
          label="自定义外部下载链接 (CDN / 直链，留空清除并恢复 OSS/R2 或本地)"
          placeholder="https://cdn.yourcompany.com/phonemanager-agent.apk"
          tooltip="填写后，推送升级与企业扫码将优先下发此 URL，失败时仍自动回退至本地服务端兜底"
        />
        <ProFormTextArea
          name="releaseNotes"
          label="版本更新说明"
          fieldProps={{ rows: 4, placeholder: '记录本次版本变更详情...' }}
        />
      </ModalForm>

      {/* 清理历史旧包 ModalForm (destroyOnClose) */}
      <ModalForm
        title="清理历史旧版 APK（释放本地磁盘与云存储空间）"
        open={cleanupOpen}
        onOpenChange={setCleanupOpen}
        width="min(540px, 94vw)"
        modalProps={{ destroyOnClose: true, centered: true }}
        initialValues={{
          keepCount: 5,
          packageScope: 'all',
          deleteCloud: true,
        }}
        onFinish={async (values) => {
          const res = await cleanupOldApkReleases({
            keepCount: values.keepCount,
            packageScope: values.packageScope,
            deleteCloud: values.deleteCloud,
          });
          const deleted = res?.deletedCount ?? res?.deleted ?? 0;
          const freed = res?.freedBytes ? `，释放 ${formatBytes(res.freedBytes)}` : '';
          message.success(
            deleted > 0
              ? `已清理 ${deleted} 个历史旧版本${freed}`
              : '暂无超出保留数量的可清理历史旧版本',
          );
          setCleanupOpen(false);
          relActionRef.current?.reload();
          await loadMeta();
          return true;
        }}
      >
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 14 }}
          message="安全保护：按「包名 + 通道」分别保留最新 N 个版本，所有标记为「当前生效 (isActive)」的版本永久受保护绝不会被删除。"
        />
        <ProFormDigit
          name="keepCount"
          label="每个包 / 通道保留最近版本数 (N)"
          min={1}
          max={50}
          rules={[{ required: true, message: '请输入保留版本数量' }]}
        />
        <ProFormSelect
          name="packageScope"
          label="清理范围"
          options={[
            { label: '全部安装包（Agent 主包 + 第三方业务 APK）', value: 'all' },
            { label: '仅清理 Agent 客户端主包', value: 'agent' },
            { label: '仅清理第三方业务 APK', value: 'third_party' },
          ]}
        />
        <ProFormSwitch
          name="deleteCloud"
          label="同步清理云存储 OSS / R2 中的历史对象"
          tooltip="关闭时仅删除管理服务端本地磁盘文件与版本记录"
        />
      </ModalForm>

      {/* 手动推送升级弹窗 */}
      <Modal
        title={`推送 OTA 升级 — v${pushTargetRelease?.versionName || ''}`}
        open={pushOpen}
        onCancel={() => setPushOpen(false)}
        width="min(740px, 94vw)"
        centered
        destroyOnClose
        footer={[
          <Button key="cancel" onClick={() => setPushOpen(false)}>
            取消
          </Button>,
          <Button key="dryrun" loading={pushing} onClick={() => runPush(true)}>
            试算预览 (Dry-Run)
          </Button>,
          <Button
            key="submit"
            type="primary"
            icon={<RocketOutlined />}
            loading={pushing}
            onClick={() => runPush(false)}
          >
            确认下发升级任务
          </Button>,
        ]}
      >
        {pushTargetRelease &&
          pushTargetRelease.isAgentPackage !== false &&
          !isSignatureMatched(pushTargetRelease) && (
            <Alert
              type="warning"
              showIcon
              style={{ marginBottom: 12 }}
              message="注意：该版本与当前托管企业密钥签名不一致，若目标手机安装的是企业统一签名包，直接覆盖可能触发签名冲突，建议先点击「重签」。"
            />
          )}

        <Form form={pushForm} layout="vertical" style={{ marginTop: 10 }}>
          <Form.Item name="targetType" label="推送目标范围">
            <ProFormRadio.Group
              fieldProps={{ optionType: 'button', buttonStyle: 'solid' }}
              options={[
                { label: '按设备分组灰度', value: 'group' },
                { label: '指定具体设备', value: 'devices' },
                { label: '全网授权设备', value: 'all' },
              ]}
            />
          </Form.Item>

          <Form.Item noStyle shouldUpdate={(p, c) => p.targetType !== c.targetType}>
            {({ getFieldValue }) => {
              const tt = getFieldValue('targetType');
              if (tt === 'group') {
                return (
                  <Form.Item
                    name="groupId"
                    label="目标分组"
                    rules={[{ required: true, message: '请选择分组' }]}
                  >
                    <Select
                      placeholder="选择一个设备分组"
                      options={groups.map((g) => ({ label: g.name, value: g.id }))}
                    />
                  </Form.Item>
                );
              }
              if (tt === 'devices') {
                return (
                  <Form.Item
                    name="deviceIds"
                    label="目标设备"
                    rules={[{ required: true, message: '请选择设备' }]}
                  >
                    <Select
                      mode="multiple"
                      showSearch
                      placeholder="选择设备"
                      options={devices.map((d) => ({
                        label: `${d.name} (当前 v${d.agentVersionName || '?'})`,
                        value: d.id,
                      }))}
                    />
                  </Form.Item>
                );
              }
              return null;
            }}
          </Form.Item>

          <Row gutter={[16, 8]}>
            <Col xs={24} md={14}>
              <ProFormRadio.Group
                name="installMode"
                label="安装模式"
                options={[
                  { label: '全自动静默升级 (DO真静默 / 下载后立即拉起安装)', value: 'silent' },
                  { label: '两段式 (先静默下载，后台确认再装)', value: 'confirm' },
                ]}
              />
            </Col>
            <Col xs={24} md={10}>
              <ProFormSwitch
                name="allowMetered"
                label="允许使用 4G 移动网络下载"
                tooltip="关闭时手机会在 WAITING_WIFI 状态等待连接办公 WiFi 后再免流下载"
                extra="若目标手机未连 Wi-Fi 仅使用 4G/5G 流量，请开启此项，否则手机会停在「等待 WiFi」状态"
              />
            </Col>
          </Row>
        </Form>

        {dryRunResult && (
          <Alert
            type="success"
            showIcon
            message={`Dry-Run 试算完成：匹配待升级 ${dryRunResult.targetCount ?? 0} 台，跳过 ${dryRunResult.skippedCount ?? 0} 台（已是最新）`}
          />
        )}
      </Modal>

      {/* 生成预配置专属 APK 与扫码直装 WorkspaceModal */}
      <WorkspaceModal
        open={bootstrapModalOpen}
        onCancel={() => {
          setBootstrapModalOpen(false);
          setBootstrapInitialReleaseId(undefined);
        }}
        title={
          <Space size={8}>
            <QrcodeOutlined style={{ color: '#1677ff' }} />
            <span>生成预配置专属 APK 与扫码直装</span>
          </Space>
        }
        subtitle="基于纯净基座 Agent APK 毫秒级注入多服务器地址、注册口令与管理员密码哈希并执行企业重签名，不影响原 OTA 仓库包"
        defaultWidth="min(1180px, 95vw)"
        destroyOnClose
        footer={null}
      >
        <BootstrapApkPanel initialReleaseId={bootstrapInitialReleaseId} compact />
      </WorkspaceModal>
    </PageContainer>
  );
};

export default OtaReleasesPage;
