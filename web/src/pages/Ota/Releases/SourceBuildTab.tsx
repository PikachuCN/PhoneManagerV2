import {
  BranchesOutlined,
  CheckCircleOutlined,
  CloseCircleOutlined,
  CloudOutlined,
  CodeOutlined,
  CopyOutlined,
  DesktopOutlined,
  ExclamationCircleOutlined,
  KeyOutlined,
  LinkOutlined,
  PlayCircleOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
  SettingOutlined,
  StopOutlined,
  SyncOutlined,
  ThunderboltOutlined,
  UploadOutlined,
} from '@ant-design/icons';
import {
  ProCard,
  ProFormDigit,
  ProFormRadio,
  ProFormSelect,
  ProFormSwitch,
  ProFormText,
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
import React, { useCallback, useEffect, useRef, useState } from 'react';
import AdaptiveDescriptions from '@/components/Layout/AdaptiveDescriptions';
import WorkspaceModal, { WorkspaceModalForm } from '@/components/Layout/WorkspaceModal';
import { useResponsiveLayout } from '@/hooks/useResponsiveLayout';
import {
  cancelSourceBuildTask,
  generateKeystore,
  getKeystoreInfo,
  getSourceBuildConfig,
  getSourceBuildEnv,
  getSourceBuildTask,
  listSourceBuildTasks,
  triggerSourceBuild,
  updateSourceBuildConfig,
  uploadKeystore,
} from '@/services/ota';
import { copyText, formatBytes, formatRelativeTime, formatTime } from '@/utils/format';

interface Props {
  onReleaseCreated?: () => void;
  onOpenKeystore?: () => void;
}

const RUNNING_STATUSES = new Set(['pending', 'syncing', 'building', 'importing']);

const DEFAULT_SB_CONFIG: API.SourceBuildConfig = {
  enabled: false,
  engine: 'auto',
  repo: 'PikachuCN/PhoneManagerV2',
  branch: 'main',
  watchPath: 'android',
  pollIntervalMinutes: 15,
  targetChannel: 'beta',
  autoActivate: true,
  autoPushUpgrade: true,
  embedServerUrlMode: 'empty',
  customServerUrl: '',
  embedEnrollmentToken: '',
};

const BUILD_STATUS_MAP: Record<string, { text: string; color: string }> = {
  pending: { text: '排队中', color: 'default' },
  syncing: { text: '同步源码', color: 'processing' },
  building: { text: '编译打包', color: 'processing' },
  importing: { text: '入库签名', color: 'cyan' },
  success: { text: '构建成功', color: 'success' },
  failed: { text: '构建失败', color: 'error' },
  cancelled: { text: '已中止', color: 'warning' },
};

const TRIGGER_TYPE_MAP: Record<string, { text: string; color: string }> = {
  manual: { text: '手动触发', color: 'blue' },
  scheduled: { text: '定时巡检', color: 'cyan' },
  webhook: { text: 'Webhook', color: 'purple' },
};

const ENGINE_LABEL_MAP: Record<string, string> = {
  auto: '自动适配 (优先本地)',
  local: '本地 / Builder 直编',
  github_actions: 'GitHub Actions 云编',
};

function formatDuration(ms?: number): string {
  if (!ms || ms <= 0) return '-';
  if (ms < 1000) return `${ms}ms`;
  const sec = Math.round(ms / 1000);
  if (sec < 60) return `${sec}s`;
  const min = Math.floor(sec / 60);
  const rem = sec % 60;
  return `${min}m ${rem}s`;
}

const SourceBuildTab: React.FC<Props> = ({ onReleaseCreated, onOpenKeystore }) => {
  const access = useAccess();
  const { unpinTableFixed } = useResponsiveLayout();
  const tableActionRef = useRef<ActionType>();
  const logContainerRef = useRef<HTMLDivElement>(null);

  const [envStatus, setEnvStatus] = useState<API.BuildEnvStatus | null>(null);
  const [sbCfg, setSbCfg] = useState<API.SourceBuildConfig>(DEFAULT_SB_CONFIG);
  const [keystore, setKeystore] = useState<API.KeystoreInfo | null>(null);
  const [envLoading, setEnvLoading] = useState(false);

  const [triggeringMode, setTriggeringMode] = useState<'check' | 'force' | ''>('');
  const [hasRunningTask, setHasRunningTask] = useState(false);
  const prevRunningRef = useRef(false);
  const onReleaseCreatedRef = useRef(onReleaseCreated);
  onReleaseCreatedRef.current = onReleaseCreated;

  // 配置弹窗
  const [cfgModalOpen, setCfgModalOpen] = useState(false);

  // Keystore 管理弹窗
  const [ksModalOpen, setKsModalOpen] = useState(false);
  const [ksGenForm] = Form.useForm();
  const [ksUploadForm] = Form.useForm();
  const [ksFile, setKsFile] = useState<File | null>(null);
  const [ksSubmitting, setKsSubmitting] = useState(false);

  // 实时日志终端工作台弹窗
  const [logTaskId, setLogTaskId] = useState<number | null>(null);
  const [logTask, setLogTask] = useState<API.AgentBuildTask | null>(null);
  const [logLoading, setLogLoading] = useState(false);

  const webhookUrl =
    typeof window !== 'undefined'
      ? `${window.location.origin}/api/v1/webhooks/agent-source-build`
      : '/api/v1/webhooks/agent-source-build';

  const loadHeaderMeta = useCallback(async () => {
    setEnvLoading(true);
    try {
      const [env, cfg, ks] = await Promise.all([
        getSourceBuildEnv().catch(() => null),
        getSourceBuildConfig().catch(() => null),
        getKeystoreInfo().catch(() => null),
      ]);
      if (env) setEnvStatus(env);
      if (cfg) setSbCfg({ ...DEFAULT_SB_CONFIG, ...cfg });
      if (ks) setKeystore(ks);
    } finally {
      setEnvLoading(false);
    }
  }, []);

  useEffect(() => {
    loadHeaderMeta();
  }, [loadHeaderMeta]);

  // 任务表存在运行中任务时每 3 秒自动轮询；从运行中切换为全部结束时刷新版本库与元信息
  useEffect(() => {
    if (!hasRunningTask) {
      if (prevRunningRef.current) {
        prevRunningRef.current = false;
        loadHeaderMeta();
        onReleaseCreatedRef.current?.();
      }
      return;
    }
    prevRunningRef.current = true;
    const timer = window.setInterval(() => {
      tableActionRef.current?.reload();
    }, 3000);
    return () => window.clearInterval(timer);
  }, [hasRunningTask, loadHeaderMeta]);

  // 实时日志抽屉每 2 秒轮询最新日志并自动滚动到底部
  const prevLogRunningRef = useRef(false);
  const fetchLogDetail = useCallback(async (id: number, silent = false) => {
    if (!silent) setLogLoading(true);
    try {
      const detail = await getSourceBuildTask(id, silent);
      setLogTask(detail);
      const isNowRunning = Boolean(detail && RUNNING_STATUSES.has(detail.status));
      if (prevLogRunningRef.current && !isNowRunning) {
        tableActionRef.current?.reload();
        loadHeaderMeta();
        onReleaseCreatedRef.current?.();
      }
      prevLogRunningRef.current = isNowRunning;
      window.setTimeout(() => {
        if (logContainerRef.current) {
          logContainerRef.current.scrollTop = logContainerRef.current.scrollHeight;
        }
      }, 40);
      return detail;
    } finally {
      if (!silent) setLogLoading(false);
    }
  }, [loadHeaderMeta]);

  useEffect(() => {
    if (!logTaskId) {
      prevLogRunningRef.current = false;
      setLogTask(null);
      return;
    }
    fetchLogDetail(logTaskId, false);
  }, [logTaskId, fetchLogDetail]);

  useEffect(() => {
    if (!logTaskId || !logTask || !RUNNING_STATUSES.has(logTask.status)) {
      return;
    }
    const timer = window.setInterval(() => {
      fetchLogDetail(logTaskId, true);
    }, 2000);
    return () => window.clearInterval(timer);
  }, [logTaskId, logTask?.status, fetchLogDetail]);

  const handleOpenCfgModal = async () => {
    try {
      const fresh = await getSourceBuildConfig();
      if (fresh) setSbCfg({ ...DEFAULT_SB_CONFIG, ...fresh, webhookSecret: '' });
    } catch {}
    setCfgModalOpen(true);
  };

  const handleOpenKeystoreModal = async () => {
    if (onOpenKeystore) {
      onOpenKeystore();
      return;
    }
    try {
      const fresh = await getKeystoreInfo();
      if (fresh) setKeystore(fresh);
    } catch {}
    setKsFile(null);
    ksGenForm.setFieldsValue({
      alias: 'phonemanager_v2',
      commonName: 'PhoneManager Enterprise',
      organization: 'MCMS',
      orgUnit: 'IT Operations',
      country: 'CN',
      validityDays: 36500,
      force: false,
    });
    ksUploadForm.resetFields();
    setKsModalOpen(true);
  };

  const handleTriggerBuild = async (force: boolean) => {
    setTriggeringMode(force ? 'force' : 'check');
    try {
      const res = await triggerSourceBuild({ force });
      if (res?.skipped) {
        message.info(res.reason || 'android/ 目录暂无新提交，如需重编请点击「强制立即重编」');
      } else {
        message.success(res?.reason || '已提交源码编译任务，正在同步并编译...');
        setHasRunningTask(true);
        tableActionRef.current?.reload();
        if (res?.task?.id) {
          setLogTaskId(res.task.id);
        }
      }
      loadHeaderMeta();
    } finally {
      setTriggeringMode('');
    }
  };

  const handleCancelTask = async (id: number) => {
    await cancelSourceBuildTask(id);
    message.success(`已发送中止指令给构建任务 #${id}`);
    tableActionRef.current?.reload();
    if (logTaskId === id) {
      fetchLogDetail(id, true);
    }
  };

  const handleGenerateKeystore = async () => {
    const values = await ksGenForm.validateFields();
    setKsSubmitting(true);
    try {
      const info = await generateKeystore(values);
      setKeystore(info);
      message.success('企业固定签名 Keystore 已生成并持久化，已自动计算 SIGNATURE_CHECKSUM');
      loadHeaderMeta();
    } finally {
      setKsSubmitting(false);
    }
  };

  const handleUploadKeystore = async () => {
    const values = await ksUploadForm.validateFields();
    if (!ksFile) {
      message.warning('请先选择 .keystore 或 .jks 密钥文件');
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
      setKeystore(info);
      setKsFile(null);
      ksUploadForm.resetFields();
      message.success('签名密钥上传校验成功，后续源码编译将自动使用该企业签名');
      loadHeaderMeta();
    } finally {
      setKsSubmitting(false);
    }
  };

  const columns: ProColumns<API.AgentBuildTask>[] = [
    {
      title: '任务 ID',
      dataIndex: 'id',
      width: 78,
      render: (_, r) => <b className="pm-mono pm-nowrap-code">#{r.id}</b>,
    },
    {
      title: '触发方式',
      dataIndex: 'triggerType',
      width: 105,
      render: (_, r) => {
        const meta = TRIGGER_TYPE_MAP[r.triggerType] || { text: r.triggerType || '-', color: 'default' };
        return (
          <Tooltip title={r.triggerBy ? `触发人: ${r.triggerBy}` : undefined}>
            <Tag color={meta.color}>{meta.text}</Tag>
          </Tooltip>
        );
      },
    },
    {
      title: '构建引擎',
      dataIndex: 'engine',
      width: 118,
      render: (_, r) =>
        r.engine === 'github_actions' ? (
          <Tag icon={<CloudOutlined />} color="geekblue">
            GitHub 云编
          </Tag>
        ) : (
          <Tag icon={<DesktopOutlined />} color="purple">
            本地直编
          </Tag>
        ),
    },
    {
      title: '源码分支与 Commit',
      width: 240,
      ellipsis: true,
      render: (_, r) => (
        <div style={{ fontSize: 12 }}>
          <Space size={4}>
            <Tag icon={<BranchesOutlined />} style={{ marginInlineEnd: 0 }}>
              {r.branch || 'main'}
            </Tag>
            {r.commitSha && (
              <Typography.Text code className="pm-mono pm-nowrap-code" style={{ fontSize: 11 }}>
                {r.commitSha.slice(0, 7)}
              </Typography.Text>
            )}
          </Space>
          {r.commitMessage && (
            <div
              style={{
                color: '#64748b',
                marginTop: 2,
                overflow: 'hidden',
                textOverflow: 'ellipsis',
                whiteSpace: 'nowrap',
              }}
              title={r.commitMessage}
            >
              {r.commitMessage}
            </div>
          )}
        </div>
      ),
    },
    {
      title: '产出版本',
      width: 175,
      render: (_, r) =>
        r.versionName ? (
          <Space size={4} wrap>
            <b className="pm-mono pm-nowrap-code" style={{ fontSize: 12 }}>
              v{r.versionName}
            </b>
            {r.versionCode ? (
              <Tag className="pm-mono pm-nowrap-code" style={{ marginInlineEnd: 0 }}>
                ({r.versionCode})
              </Tag>
            ) : null}
          </Space>
        ) : (
          '-'
        ),
    },
    {
      title: '目标通道',
      dataIndex: 'targetChannel',
      width: 95,
      render: (_, r) => (
        <Tag color={r.targetChannel === 'stable' ? 'blue' : 'orange'}>
          {r.targetChannel || 'beta'}
        </Tag>
      ),
    },
    {
      title: '状态与阶段',
      dataIndex: 'status',
      width: 210,
      render: (_, r) => {
        const meta = BUILD_STATUS_MAP[r.status] || { text: r.status || '-', color: 'default' };
        const isRunning = RUNNING_STATUSES.has(r.status);
        return (
          <div>
            <Tag color={meta.color} icon={isRunning ? <SyncOutlined spin /> : undefined}>
              {meta.text}
            </Tag>
            {(r.stageMessage || r.errorMessage) && (
              <div
                style={{
                  fontSize: 11,
                  color: r.status === 'failed' ? '#ef4444' : '#64748b',
                  marginTop: 2,
                  overflow: 'hidden',
                  textOverflow: 'ellipsis',
                  whiteSpace: 'nowrap',
                  maxWidth: 195,
                }}
                title={r.errorMessage || r.stageMessage}
              >
                {r.errorMessage || r.stageMessage}
              </div>
            )}
          </div>
        );
      },
    },
    {
      title: '自动下发',
      dataIndex: 'autoUpgradeCount',
      width: 95,
      render: (_, r) =>
        r.status === 'success' ? (
          <Space size={4}>
            {r.autoActivated && <Tag color="green">已激活</Tag>}
            {r.autoUpgradeCount ? <span>{r.autoUpgradeCount}台</span> : null}
          </Space>
        ) : (
          '-'
        ),
    },
    {
      title: '耗时',
      dataIndex: 'durationMs',
      width: 82,
      render: (_, r) => formatDuration(r.durationMs),
    },
    {
      title: '创建时间',
      dataIndex: 'createdAt',
      width: 165,
      render: (_, r) => formatTime(r.createdAt),
    },
    {
      title: '操作',
      valueType: 'option',
      width: 165,
      fixed: unpinTableFixed ? undefined : 'right',
      render: (_, r) => {
        const isRunning = RUNNING_STATUSES.has(r.status);
        return [
          <Button
            key="log"
            type="link"
            size="small"
            icon={<CodeOutlined />}
            onClick={() => setLogTaskId(r.id)}
          >
            查看日志
          </Button>,
          isRunning && access.canPushOta && (
            <Popconfirm
              key="cancel"
              title="确认中止该编译任务？"
              onConfirm={() => handleCancelTask(r.id)}
            >
              <Button type="link" size="small" danger icon={<StopOutlined />}>
                中止
              </Button>
            </Popconfirm>
          ),
          r.cloudRunUrl && (
            <Button
              key="run"
              type="link"
              size="small"
              icon={<LinkOutlined />}
              href={r.cloudRunUrl}
              target="_blank"
            >
              Actions
            </Button>
          ),
        ];
      },
    },
  ];

  const hasCloudToken = Boolean(envStatus?.hasGitHubToken);

  return (
    <div>
      {/* 1. 环境与企业签名就绪自检卡片 */}
      <ProCard
        bordered
        loading={envLoading && !envStatus}
        style={{ marginBottom: 16 }}
        headStyle={{ flexWrap: 'wrap', gap: 8 }}
        title={
          <Space size={8} wrap>
            <SafetyCertificateOutlined style={{ color: '#1677ff', fontSize: 16 }} />
            <span>编译环境与企业签名自检</span>
            {envStatus?.localReady ? (
              <Tag color="green" icon={<CheckCircleOutlined />}>
                本地直编就绪 (推荐)
              </Tag>
            ) : envStatus?.cloudReady ? (
              <Tag color="geekblue" icon={<CloudOutlined />}>
                GitHub Actions 云编兜底就绪
              </Tag>
            ) : (
              <Tag color="warning" icon={<ExclamationCircleOutlined />}>
                未检测到本地 SDK 或云端 PAT
              </Tag>
            )}
          </Space>
        }
        extra={
          <Button
            size="small"
            icon={<ReloadOutlined />}
            loading={envLoading}
            onClick={loadHeaderMeta}
          >
            重新检测环境
          </Button>
        }
      >
        <Space wrap size={[10, 10]} style={{ width: '100%' }}>
          <Tooltip title={envStatus?.javaPath || '未检测到 JDK 17+'}>
            <Tag
              color={envStatus?.javaPath ? 'success' : 'default'}
              icon={envStatus?.javaPath ? <CheckCircleOutlined /> : <CloseCircleOutlined />}
            >
              本地 JDK: {envStatus?.javaVersion || (envStatus?.javaPath ? '已就绪' : '未安装')}
            </Tag>
          </Tooltip>
          <Tooltip title={envStatus?.androidSdkDir || '未检测到 Android SDK'}>
            <Tag
              color={envStatus?.androidSdkDir ? 'success' : 'default'}
              icon={envStatus?.androidSdkDir ? <CheckCircleOutlined /> : <CloseCircleOutlined />}
            >
              Android SDK 35: {envStatus?.androidSdkDir ? '已就绪' : '未检测到'}
            </Tag>
          </Tooltip>
          <Tooltip title={envStatus?.gitPath || '无 Git 时将自动通过 GitHub Tarball 纯 Go 拉取源码'}>
            <Tag
              color={envStatus?.gitPath ? 'processing' : 'default'}
              icon={envStatus?.gitPath ? <CheckCircleOutlined /> : <ExclamationCircleOutlined />}
            >
              Git: {envStatus?.gitPath ? '已就绪 (浅克隆加速)' : 'Tarball 降级拉取'}
            </Tag>
          </Tooltip>
          <Tooltip
            title={
              keystore?.configured
                ? `别名: ${keystore.alias || '-'} | SIGNATURE_CHECKSUM: ${keystore.signatureChecksum || '-'}`
                : '未托管企业 Keystore，点击「签名密钥管理」一键生成或上传以保证覆盖升级签名一致'
            }
          >
            <Tag
              color={keystore?.configured ? 'purple' : 'warning'}
              icon={<KeyOutlined />}
              style={{ cursor: 'pointer' }}
              onClick={handleOpenKeystoreModal}
            >
              企业签名 Keystore: {keystore?.configured ? `已托管 (${keystore.alias || 'default'})` : '未配置 (点击配置)'}
            </Tag>
          </Tooltip>
          <Tooltip title="轻量容器无本地 Android SDK 时，配置 GitHub PAT 即可自动委派 build-agent-source.yml 云端编译">
            <Tag
              color={envStatus?.cloudReady || hasCloudToken ? 'geekblue' : 'default'}
              icon={<CloudOutlined />}
            >
              云端 Actions 兜底: {envStatus?.cloudReady || hasCloudToken ? '已就绪' : '需配置 GitHub PAT'}
            </Tag>
          </Tooltip>
        </Space>

        {envStatus?.notes && envStatus.notes.length > 0 && (
          <Alert
            type={envStatus.localReady || envStatus.cloudReady ? 'info' : 'warning'}
            showIcon
            style={{ marginTop: 12 }}
            message={envStatus.notes.join(' · ')}
          />
        )}
      </ProCard>

      {/* 2. 源码自动构建策略总控栏 */}
      <ProCard
        bordered
        style={{
          marginBottom: 16,
          background: 'linear-gradient(90deg, #faf5ff 0%, #eff6ff 100%)',
          borderColor: '#d8b4fe',
        }}
        headStyle={{ flexWrap: 'wrap', gap: 8 }}
        title={
          <Space wrap size={8}>
            <ThunderboltOutlined style={{ color: '#7c3aed', fontSize: 17 }} />
            <span style={{ fontWeight: 600 }}>Agent 源码自动同步与编译策略</span>
            <Tag color="purple" className="pm-mono">
              {sbCfg.repo || 'PikachuCN/PhoneManagerV2'} @ {sbCfg.branch || 'main'} / {sbCfg.watchPath || 'android'}
            </Tag>
          </Space>
        }
        extra={
          <Space wrap>
            {access.canPushOta && (
              <Button icon={<KeyOutlined />} onClick={handleOpenKeystoreModal}>
                签名密钥管理
              </Button>
            )}
            {access.canPushOta && (
              <Button icon={<SettingOutlined />} onClick={handleOpenCfgModal}>
                配置自动构建策略
              </Button>
            )}
            {access.canPushOta && (
              <Button
                icon={<PlayCircleOutlined />}
                loading={triggeringMode === 'check'}
                onClick={() => handleTriggerBuild(false)}
              >
                检查源码并编译
              </Button>
            )}
            {access.canPushOta && (
              <Button
                type="primary"
                icon={<ThunderboltOutlined />}
                loading={triggeringMode === 'force'}
                onClick={() => handleTriggerBuild(true)}
              >
                强制立即重编
              </Button>
            )}
          </Space>
        }
      >
        <Row gutter={[16, 10]} align="middle">
          <Col xs={24} md={8}>
            <Space size={8} wrap>
              <Badge status={sbCfg.enabled ? 'processing' : 'default'} />
              <span>
                定时监测:{' '}
                <b>
                  {sbCfg.enabled ? `已开启 (每 ${sbCfg.pollIntervalMinutes || 15} 分钟)` : '仅手动 / Webhook'}
                </b>
              </span>
              <Tag color="blue">{ENGINE_LABEL_MAP[sbCfg.engine] || sbCfg.engine}</Tag>
            </Space>
          </Col>
          <Col xs={24} md={9}>
            <Space size={6} wrap>
              <span>目标通道:</span>
              <Tag color={sbCfg.targetChannel === 'stable' ? 'blue' : 'orange'}>
                {sbCfg.targetChannel || 'beta'}
              </Tag>
              {sbCfg.autoActivate && <Tag color="green">编完自动激活</Tag>}
              {sbCfg.autoPushUpgrade && <Tag color="purple">自动下发升级</Tag>}
              <Tag>
                地址模式:{' '}
                {sbCfg.embedServerUrlMode === 'external_url'
                  ? '内嵌后台地址'
                  : sbCfg.embedServerUrlMode === 'custom'
                  ? '自定义地址'
                  : '空地址 (防失联)'}
              </Tag>
            </Space>
          </Col>
          <Col xs={24} md={7}>
            <div style={{ fontSize: 12, color: '#475569' }}>
              最近构建 Commit:{' '}
              {sbCfg.lastBuiltCommit ? (
                <Typography.Text code className="pm-mono">
                  {sbCfg.lastBuiltCommit.slice(0, 7)}
                </Typography.Text>
              ) : (
                <Typography.Text type="secondary">尚无源码构建记录</Typography.Text>
              )}
              {sbCfg.lastCheckedAt && (
                <span style={{ marginLeft: 6, color: '#64748b' }}>
                  ({formatRelativeTime(sbCfg.lastCheckedAt)})
                </span>
              )}
              {sbCfg.lastBuildMessage && (
                <div style={{ color: '#64748b', marginTop: 2 }}>{sbCfg.lastBuildMessage}</div>
              )}
            </div>
          </Col>
        </Row>
      </ProCard>

      {/* 3. 构建任务流水 ProTable */}
      <ProTable<API.AgentBuildTask>
        headerTitle="源码自动构建任务流水"
        actionRef={tableActionRef}
        rowKey="id"
        search={false}
        scroll={{ x: 1560 }}
        request={async (params) => {
          const res = await listSourceBuildTasks({
            page: params.current || 1,
            pageSize: params.pageSize || 15,
          });
          const items = Array.isArray(res) ? res : res?.list || [];
          const total = Array.isArray(res) ? res.length : res?.total ?? items.length;
          setHasRunningTask(items.some((t) => RUNNING_STATUSES.has(t.status)));
          return { data: items, total, success: true };
        }}
        columns={columns}
        pagination={{ defaultPageSize: 15 }}
      />

      {/* 4. 自动构建策略配置 WorkspaceModalForm */}
      <WorkspaceModalForm<API.SourceBuildConfig>
        title="配置 Agent 源码自动同步与编译策略"
        open={cfgModalOpen}
        onOpenChange={setCfgModalOpen}
        initialValues={sbCfg}
        grid
        rowProps={{ gutter: [16, 4] }}
        defaultWidth="min(880px, 94vw)"
        allowFullscreen
        onFinish={async (values) => {
          const saved = await updateSourceBuildConfig(values);
          if (saved) setSbCfg({ ...DEFAULT_SB_CONFIG, ...saved });
          message.success('源码自动构建策略已保存');
          setCfgModalOpen(false);
          loadHeaderMeta();
          return true;
        }}
      >
        <Col span={24}>
          <Divider orientation="left" style={{ marginTop: 0 }}>
            一、源码监听与编译引擎
          </Divider>
        </Col>
        <ProFormSwitch
          name="enabled"
          label="开启定时自动监测编译"
          colProps={{ xs: 24, sm: 12, md: 8 }}
        />
        <ProFormSelect
          name="engine"
          label="构建引擎模式"
          colProps={{ xs: 24, sm: 12, md: 16 }}
          options={[
            { label: '自动适配 (优先本地 SDK，无 SDK 走云端)', value: 'auto' },
            { label: '仅本地 / Builder 容器直编', value: 'local' },
            { label: '仅 GitHub Actions 云端编译', value: 'github_actions' },
          ]}
        />
        <ProFormDigit
          name="pollIntervalMinutes"
          label="轮询周期 (分钟)"
          colProps={{ xs: 24, sm: 12, md: 8 }}
          min={5}
          max={1440}
        />
        <ProFormText
          name="repo"
          label="GitHub 源码仓库 (owner/repo)"
          colProps={{ xs: 24, sm: 12, md: 16 }}
          rules={[{ required: true, message: '请输入仓库名' }]}
        />
        <ProFormText
          name="branch"
          label="监听分支"
          colProps={{ xs: 24, sm: 12, md: 12 }}
          rules={[{ required: true, message: '请输入分支名' }]}
        />
        <ProFormText
          name="watchPath"
          label="增量监听路径"
          tooltip="仅当该路径下有新 Commit 时才触发编译，修改前端或文档不触发"
          colProps={{ xs: 24, sm: 12, md: 12 }}
          rules={[{ required: true }]}
        />

        <Col span={24}>
          <Divider orientation="left">二、发布通道、版本升级与地址注入</Divider>
        </Col>
        <ProFormRadio.Group
          name="targetChannel"
          label="源码编译产物目标通道"
          colProps={{ xs: 24, sm: 24, md: 24 }}
          options={[
            { label: 'beta 灰度通道 (推荐先测试再晋升)', value: 'beta' },
            { label: 'stable 正式通道 (全网直推)', value: 'stable' },
          ]}
        />
        <ProFormSwitch
          name="autoActivate"
          label="编完自动激活通道"
          colProps={{ xs: 24, sm: 12, md: 12 }}
        />
        <ProFormSwitch
          name="autoPushUpgrade"
          label="激活后自动下发升级"
          colProps={{ xs: 24, sm: 12, md: 12 }}
        />

        <ProFormSelect
          name="embedServerUrlMode"
          label="APK 内嵌服务器地址策略"
          colProps={{ xs: 24, sm: 12, md: 12 }}
          options={[
            { label: '留空（推荐：覆盖升级 100% 保留手机原地址）', value: 'empty' },
            { label: '自动写入本后台外部访问地址', value: 'external_url' },
            { label: '写入下方自定义服务器地址', value: 'custom' },
          ]}
        />
        <ProFormText
          name="embedEnrollmentToken"
          label="可选内嵌注册口令 (新机零配置)"
          colProps={{ xs: 24, sm: 12, md: 12 }}
          placeholder="留空不内嵌"
        />
        <ProFormText
          name="customServerUrl"
          label="自定义内嵌服务器地址 (当模式选自定义时生效)"
          colProps={{ xs: 24 }}
          placeholder="https://pm.yourcompany.com"
        />

        <Col span={24}>
          <Divider orientation="left">三、GitHub Push Webhook 秒级触发（可选）</Divider>
          <Alert
            type="info"
            showIcon
            style={{ marginBottom: 14 }}
            message={
              <Space wrap>
                <span>Webhook Payload URL:</span>
                <Typography.Text code style={{ wordBreak: 'break-all', overflowWrap: 'anywhere' }}>
                  {webhookUrl}
                </Typography.Text>
                <Button
                  size="small"
                  icon={<CopyOutlined />}
                  onClick={() => copyText(webhookUrl, '已复制 Webhook 地址')}
                >
                  复制
                </Button>
              </Space>
            }
            description="在 GitHub 仓库 Settings → Webhooks 添加上述地址，Content type 选 application/json，事件勾选 Just the push event，并填入下方一致的 Secret（服务端强制校验 X-Hub-Signature-256）。"
          />
        </Col>
        <ProFormText.Password
          name="webhookSecret"
          label={
            sbCfg.hasWebhookSecret
              ? 'Webhook HMAC Secret（已配置，留空保持不变）'
              : 'Webhook HMAC Secret'
          }
          colProps={{ xs: 24, sm: 16, md: 16 }}
          placeholder="输入强随机字符串用于校验 X-Hub-Signature-256"
        />
        <ProFormSwitch
          name="clearWebhookSecret"
          label="清空已保存 Secret"
          colProps={{ xs: 24, sm: 8, md: 8 }}
        />
      </WorkspaceModalForm>

      {/* 5. 企业签名 Keystore 托管弹窗 */}
      <WorkspaceModal
        title={
          <Space>
            <KeyOutlined style={{ color: '#7c3aed' }} />
            <span>Android 企业固定签名密钥 (Keystore) 托管</span>
          </Space>
        }
        open={ksModalOpen}
        onCancel={() => setKsModalOpen(false)}
        footer={null}
        defaultWidth="min(780px, 94vw)"
        allowFullscreen
      >
        <Alert
          type={keystore?.configured ? 'success' : 'warning'}
          showIcon
          style={{ marginBottom: 16 }}
          message={
            keystore?.configured
              ? '已托管固定企业签名密钥，源码自动构建将自动签发一致签名并写入 SIGNATURE_CHECKSUM'
              : '尚未托管固定签名 Keystore！为保证 Android 覆盖升级不报签名冲突，强烈建议先生成或上传同一把企业签名密钥。'
          }
        />

        {keystore?.configured && (
          <AdaptiveDescriptions
            maxColumns={2}
            twoColMinWidth={560}
            size="small"
            bordered
            style={{ marginBottom: 16 }}
          >
            <AdaptiveDescriptions.Item label="密钥别名 (Alias)">
              <Typography.Text code>{keystore.alias || '-'}</Typography.Text>
            </AdaptiveDescriptions.Item>
            <AdaptiveDescriptions.Item label="文件体积 / 更新时间">
              {formatBytes(keystore.fileSize)} · {formatTime(keystore.updatedAt)}
            </AdaptiveDescriptions.Item>
            {keystore.subject && (
              <AdaptiveDescriptions.Item label="证书主体 (Subject)" span={2}>
                <Typography.Text style={{ fontSize: 12, overflowWrap: 'anywhere' }}>
                  {keystore.subject}
                </Typography.Text>
              </AdaptiveDescriptions.Item>
            )}
            <AdaptiveDescriptions.Item label="企业扫码 SIGNATURE_CHECKSUM" span={2}>
              {keystore.signatureChecksum ? (
                <Typography.Text
                  copyable
                  code
                  style={{ wordBreak: 'break-all', overflowWrap: 'anywhere' }}
                >
                  {keystore.signatureChecksum}
                </Typography.Text>
              ) : (
                '-'
              )}
            </AdaptiveDescriptions.Item>
            {keystore.certSha256Hex && (
              <AdaptiveDescriptions.Item label="证书 SHA-256" span={2}>
                <Typography.Text
                  copyable
                  code
                  style={{ fontSize: 11, wordBreak: 'break-all', overflowWrap: 'anywhere' }}
                >
                  {keystore.certSha256Hex}
                </Typography.Text>
              </AdaptiveDescriptions.Item>
            )}
          </AdaptiveDescriptions>
        )}

        <Tabs
          defaultActiveKey="generate"
          items={[
            {
              key: 'generate',
              label: '一键生成固定企业密钥',
              children: (
                <Form form={ksGenForm} layout="vertical" onFinish={handleGenerateKeystore}>
                  <Row gutter={12}>
                    <Col xs={24} sm={12}>
                      <Form.Item
                        name="alias"
                        label="密钥别名 (Alias)"
                        rules={[{ required: true, message: '请输入别名' }]}
                      >
                        <Input placeholder="phonemanager_v2" />
                      </Form.Item>
                    </Col>
                    <Col xs={24} sm={12}>
                      <Form.Item name="validityDays" label="有效期 (天)">
                        <InputNumber min={365} max={36500} style={{ width: '100%' }} />
                      </Form.Item>
                    </Col>
                    <Col xs={24} sm={12}>
                      <Form.Item
                        name="storePassword"
                        label="Keystore 密码（留空自动随机生成）"
                      >
                        <Input.Password placeholder="至少 6 位，留空自动安全随机生成" />
                      </Form.Item>
                    </Col>
                    <Col xs={24} sm={12}>
                      <Form.Item name="keyPassword" label="私钥密码（留空与上相同）">
                        <Input.Password placeholder="留空自动与 Keystore 密码一致" />
                      </Form.Item>
                    </Col>
                    <Col xs={24} sm={12}>
                      <Form.Item name="commonName" label="证书主体名称 (CN)">
                        <Input placeholder="PhoneManager Enterprise" />
                      </Form.Item>
                    </Col>
                    <Col xs={24} sm={12}>
                      <Form.Item name="organization" label="组织名称 (O)">
                        <Input placeholder="MCMS" />
                      </Form.Item>
                    </Col>
                  </Row>
                  {keystore?.configured && (
                    <Form.Item
                      name="force"
                      valuePropName="checked"
                      rules={[
                        {
                          validator: (_, val) =>
                            val
                              ? Promise.resolve()
                              : Promise.reject(
                                  new Error('更换已有企业签名须先勾选确认覆盖，以免影响旧设备覆盖升级'),
                                ),
                        },
                      ]}
                    >
                      <Checkbox>
                        <span style={{ color: '#cf1322' }}>
                          强制覆盖当前已有企业签名密钥（已知晓更换签名将导致存量手机无法直接覆盖升级）
                        </span>
                      </Checkbox>
                    </Form.Item>
                  )}
                  <Button
                    type="primary"
                    htmlType="submit"
                    icon={<KeyOutlined />}
                    loading={ksSubmitting}
                    block
                  >
                    {keystore?.configured ? '重新生成并覆盖托管 Keystore' : '一键生成并托管企业 Keystore'}
                  </Button>
                </Form>
              ),
            },
            {
              key: 'upload',
              label: '上传已有 Keystore (.keystore / .jks)',
              children: (
                <Form form={ksUploadForm} layout="vertical" onFinish={handleUploadKeystore}>
                  <Form.Item label="选择密钥文件">
                    <Upload.Dragger
                      accept=".keystore,.jks,.p12"
                      maxCount={1}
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
                        点击或拖拽已有 .keystore / .jks 文件（与 GitHub Secrets 保持同源签名）
                      </p>
                    </Upload.Dragger>
                  </Form.Item>
                  <Row gutter={12}>
                    <Col xs={24} sm={8}>
                      <Form.Item
                        name="alias"
                        label="Key Alias"
                        rules={[{ required: true, message: '请输入 Key Alias' }]}
                      >
                        <Input placeholder="phonemanager" />
                      </Form.Item>
                    </Col>
                    <Col xs={24} sm={8}>
                      <Form.Item
                        name="storePassword"
                        label="Store Password"
                        rules={[{ required: true, message: '请输入 Store Password' }]}
                      >
                        <Input.Password />
                      </Form.Item>
                    </Col>
                    <Col xs={24} sm={8}>
                      <Form.Item name="keyPassword" label="Key Password (同上可留空)">
                        <Input.Password />
                      </Form.Item>
                    </Col>
                    <Col span={24}>
                      <Form.Item
                        name="signatureChecksum"
                        label="可选 SIGNATURE_CHECKSUM 兜底值"
                        tooltip="若本机存在 JDK keytool 将自动从证书提取，留空即可；仅轻量无 JDK 容器需手动填写供企业扫码使用"
                      >
                        <Input placeholder="留空由服务端 keytool 自动提取" />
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
                    校验并上传托管 Keystore
                  </Button>
                </Form>
              ),
            },
          ]}
        />
      </WorkspaceModal>

      {/* 6. 实时构建终端日志 WorkspaceModal */}
      <WorkspaceModal
        title={
          <Space wrap size={8}>
            <CodeOutlined />
            <span>构建任务 #{logTaskId} 实时编译日志</span>
            {logTask && (
              <Tag
                color={BUILD_STATUS_MAP[logTask.status]?.color || 'default'}
                icon={RUNNING_STATUSES.has(logTask.status) ? <SyncOutlined spin /> : undefined}
                style={{ marginInlineEnd: 0 }}
              >
                {BUILD_STATUS_MAP[logTask.status]?.text || logTask.status}
              </Tag>
            )}
          </Space>
        }
        open={logTaskId !== null}
        onCancel={() => setLogTaskId(null)}
        defaultWidth="min(1280px, 94vw)"
        allowFullscreen
        footer={null}
        bodyStyle={{
          display: 'flex',
          flexDirection: 'column',
          gap: 12,
          minHeight: 'min(560px, 72dvh)',
        }}
        headerExtra={
          <Space wrap size={6}>
            {logTask?.cloudRunUrl && (
              <Button size="small" icon={<LinkOutlined />} href={logTask.cloudRunUrl} target="_blank">
                打开 GitHub Run
              </Button>
            )}
            {logTask && RUNNING_STATUSES.has(logTask.status) && access.canPushOta && (
              <Button size="small" danger icon={<StopOutlined />} onClick={() => handleCancelTask(logTask.id)}>
                中止构建
              </Button>
            )}
            <Button
              size="small"
              icon={<ReloadOutlined />}
              loading={logLoading}
              onClick={() => logTaskId && fetchLogDetail(logTaskId, false)}
            >
              刷新
            </Button>
          </Space>
        }
      >
        {logTask && (
          <div style={{ flexShrink: 0 }}>
            <AdaptiveDescriptions
              maxColumns={3}
              twoColMinWidth={560}
              threeColMinWidth={780}
              size="small"
              bordered
            >
              <AdaptiveDescriptions.Item label="引擎">
                {logTask.engine === 'github_actions' ? 'GitHub Actions 云编' : '本地 / Builder 直编'}
              </AdaptiveDescriptions.Item>
              <AdaptiveDescriptions.Item label="分支 / Commit">
                {logTask.branch || 'main'} @{' '}
                <span className="pm-mono">{logTask.commitSha?.slice(0, 7) || '-'}</span>
              </AdaptiveDescriptions.Item>
              <AdaptiveDescriptions.Item label="产出版本">
                {logTask.versionName ? `v${logTask.versionName} (${logTask.versionCode})` : '-'}
              </AdaptiveDescriptions.Item>
              <AdaptiveDescriptions.Item label="当前阶段" span={2}>
                {logTask.errorMessage || logTask.stageMessage || '-'}
              </AdaptiveDescriptions.Item>
              <AdaptiveDescriptions.Item label="耗时">{formatDuration(logTask.durationMs)}</AdaptiveDescriptions.Item>
            </AdaptiveDescriptions>
          </div>
        )}

        <div
          ref={logContainerRef}
          className="pm-terminal"
          style={{ flex: 1, minHeight: 320, overflowY: 'auto', fontSize: 12 }}
        >
          {logTask?.logText || (logLoading ? '正在加载编译日志...' : '等待构建进程输出日志...')}
        </div>
      </WorkspaceModal>
    </div>
  );
};

export default SourceBuildTab;
