import {
  AndroidOutlined,
  ArrowUpOutlined,
  CheckCircleOutlined,
  CloudDownloadOutlined,
  CodeOutlined,
  DeleteOutlined,
  GithubOutlined,
  QrcodeOutlined,
  RocketOutlined,
  SettingOutlined,
  SyncOutlined,
  ThunderboltOutlined,
  UploadOutlined,
} from '@ant-design/icons';
import {
  DrawerForm,
  ModalForm,
  PageContainer,
  ProCard,
  ProFormCheckbox,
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
  Col,
  Divider,
  Form,
  Modal,
  Popconfirm,
  Row,
  Select,
  Space,
  Tabs,
  Tag,
  Tooltip,
  Typography,
  Upload,
  message,
} from 'antd';
import React, { useEffect, useRef, useState } from 'react';
import { listDevices } from '@/services/device';
import { listDeviceGroups } from '@/services/deviceGroup';
import {
  activateApkRelease,
  approveOtaInstall,
  deleteApkRelease,
  getOtaAutomationConfig,
  getOtaDashboard,
  listApkReleases,
  listOtaTasks,
  promoteApkRelease,
  pushOtaUpgrade,
  syncGithubRelease,
  updateOtaAutomationConfig,
  uploadApkRelease,
} from '@/services/ota';
import { formatBytes, formatRelativeTime, formatTime } from '@/utils/format';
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

const OtaReleasesPage: React.FC = () => {
  const access = useAccess();
  const relActionRef = useRef<ActionType>();
  const taskActionRef = useRef<ActionType>();

  const [dashboard, setDashboard] = useState<API.OtaDashboard | null>(null);
  const [autoCfg, setAutoCfg] = useState<API.OtaAutomationConfig>(DEFAULT_AUTO_CFG);
  const [autoDrawerOpen, setAutoDrawerOpen] = useState(false);
  const [quickSyncing, setQuickSyncing] = useState(false);

  const [groups, setGroups] = useState<API.DeviceGroup[]>([]);
  const [devices, setDevices] = useState<API.Device[]>([]);
  const [selectedTaskIds, setSelectedTaskIds] = useState<number[]>([]);

  const [uploadOpen, setUploadOpen] = useState(false);
  const [uploadFile, setUploadFile] = useState<File | null>(null);
  const [uploadChannel, setUploadChannel] = useState('stable');
  const [uploadNotes, setUploadNotes] = useState('');
  const [uploading, setUploading] = useState(false);

  const [githubOpen, setGithubOpen] = useState(false);

  const [pushOpen, setPushOpen] = useState(false);
  const [pushForm] = Form.useForm();
  const [pushTargetRelease, setPushTargetRelease] = useState<API.ApkRelease | null>(null);
  const [dryRunResult, setDryRunResult] = useState<any>(null);
  const [pushing, setPushing] = useState(false);

  const loadMeta = async () => {
    const [dash, cfg, grps, devs] = await Promise.all([
      getOtaDashboard().catch(() => null),
      getOtaAutomationConfig().catch(() => null),
      listDeviceGroups().catch(() => []),
      listDevices({ page: 1, pageSize: 200 }).catch(() => ({ list: [], total: 0 })),
    ]);
    setDashboard(dash);
    if (cfg) {
      setAutoCfg({ ...DEFAULT_AUTO_CFG, ...cfg });
    }
    setGroups(Array.isArray(grps) ? grps : []);
    setDevices(Array.isArray(devs) ? devs : devs?.list || []);
  };

  useEffect(() => {
    loadMeta();
  }, []);

  const activeStable = (dashboard?.activeReleases || []).find((r) => r.channel === 'stable');
  const activeBeta = (dashboard?.activeReleases || []).find((r) => r.channel === 'beta');

  const handleQuickSyncGitHub = async () => {
    setQuickSyncing(true);
    try {
      const res = await syncGithubRelease({
        repo: autoCfg.githubRepo || 'PikachuCN/PhoneManagerV2',
      });
      if (res?.status === 'no_release') {
        message.info(res.message || 'GitHub 仓库当前暂无已发布的 Release');
      } else {
        message.success('已检查并同步 GitHub Release 最新版本！');
      }
      relActionRef.current?.reload();
      taskActionRef.current?.reload();
      loadMeta();
    } finally {
      setQuickSyncing(false);
    }
  };

  const handleOpenAutoDrawer = async () => {
    try {
      const fresh = await getOtaAutomationConfig();
      if (fresh) setAutoCfg({ ...DEFAULT_AUTO_CFG, ...fresh, githubToken: '' });
    } catch {}
    setAutoDrawerOpen(true);
  };

  const handleUploadSubmit = async () => {
    if (!uploadFile) {
      message.warning('请先选择 APK 安装包');
      return;
    }
    setUploading(true);
    try {
      await uploadApkRelease(uploadFile, uploadChannel, uploadNotes);
      message.success('APK 版本上传并解析成功');
      setUploadOpen(false);
      setUploadFile(null);
      setUploadNotes('');
      relActionRef.current?.reload();
      loadMeta();
    } finally {
      setUploading(false);
    }
  };

  const openPushModal = (rel: API.ApkRelease) => {
    setPushTargetRelease(rel);
    setDryRunResult(null);
    pushForm.resetFields();
    pushForm.setFieldsValue({
      releaseId: rel.id,
      targetType: 'group',
      installMode: 'confirm',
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
        loadMeta();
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
      title: '版本号',
      dataIndex: 'versionName',
      width: 155,
      fixed: 'left',
      render: (_, r) => (
        <Space size={4} wrap>
          <b>v{r.versionName}</b>
          <Tag className="pm-mono pm-nowrap-code" style={{ marginInlineEnd: 0 }}>
            ({r.versionCode})
          </Tag>
        </Space>
      ),
    },
    {
      title: '通道 / 生效态',
      width: 155,
      render: (_, r) => (
        <Space size={4}>
          <Tag color={r.channel === 'stable' ? 'blue' : 'orange'}>{r.channel}</Tag>
          {r.isActive && (
            <Tag color="green" icon={<CheckCircleOutlined />}>
              当前生效
            </Tag>
          )}
        </Space>
      ),
    },
    {
      title: '来源',
      dataIndex: 'source',
      width: 145,
      render: (_, r) =>
        r.source === 'source_build' ? (
          <Tooltip
            title={
              r.sourceCommit
                ? `源码编译: ${r.sourceBranch || 'main'}@${r.sourceCommit}`
                : '后台源码自动构建'
            }
          >
            <Space size={4} wrap>
              <Tag icon={<CodeOutlined />} color="purple" style={{ marginInlineEnd: 0 }}>
                源码构建
              </Tag>
              {r.sourceCommit && (
                <Typography.Text code className="pm-mono pm-nowrap-code" style={{ fontSize: 11 }}>
                  {r.sourceCommit.slice(0, 7)}
                </Typography.Text>
              )}
            </Space>
          </Tooltip>
        ) : r.source === 'github' ? (
          <Tag icon={<GithubOutlined />} color="geekblue">
            GitHub
          </Tag>
        ) : (
          <Tag>上传</Tag>
        ),
    },
    {
      title: '企业扫码签名',
      dataIndex: 'signatureChecksum',
      width: 135,
      render: (_, r) =>
        r.signatureChecksum ? (
          <Tooltip title={`SIGNATURE_CHECKSUM: ${r.signatureChecksum}`}>
            <Typography.Text copyable={{ text: r.signatureChecksum }}>
              <Tag color="purple" icon={<QrcodeOutlined />}>
                扫码就绪
              </Tag>
            </Typography.Text>
          </Tooltip>
        ) : (
          <Tag>未附带</Tag>
        ),
    },
    { title: '体积', dataIndex: 'fileSize', width: 95, render: (_, r) => formatBytes(r.fileSize) },
    {
      title: 'SHA-256',
      dataIndex: 'sha256',
      width: 165,
      render: (_, r) => (
        <Typography.Text copyable={{ text: r.sha256 }} code className="pm-nowrap-code">
          {(r.sha256 || '').slice(0, 12)}...
        </Typography.Text>
      ),
    },
    { title: '更新说明', dataIndex: 'releaseNotes', width: 200, ellipsis: true },
    { title: '发布时间', dataIndex: 'createdAt', width: 165, render: (_, r) => formatTime(r.createdAt) },
    {
      title: '操作',
      valueType: 'option',
      width: 285,
      fixed: 'right',
      render: (_, r) => [
        access.canPushOta && (
          <Button key="push" type="link" size="small" icon={<RocketOutlined />} onClick={() => openPushModal(r)}>
            推送升级
          </Button>
        ),
        access.canPushOta && r.channel === 'beta' && r.isAgentPackage !== false && (
          <Popconfirm
            key="promote"
            title={`确认将 v${r.versionName} 晋升为 stable 正式生效版？`}
            description="晋升后将在 stable 通道激活并按自动升级策略推广全网设备。"
            onConfirm={async () => {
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
              loadMeta();
            }}
          >
            <Button type="link" size="small" icon={<ArrowUpOutlined />}>
              晋升正式版
            </Button>
          </Popconfirm>
        ),
        access.canPushOta && !r.isActive && (
          <Button
            key="act"
            type="link"
            size="small"
            onClick={async () => {
              await activateApkRelease(r.id);
              message.success(`已将 v${r.versionName} 设为 ${r.channel} 通道生效版本`);
              relActionRef.current?.reload();
              taskActionRef.current?.reload();
              loadMeta();
            }}
          >
            设为生效
          </Button>
        ),
        access.canPushOta && (
          <Popconfirm
            key="del"
            title="确认删除该 APK 版本？"
            onConfirm={async () => {
              await deleteApkRelease(r.id);
              message.success('已删除');
              relActionRef.current?.reload();
              loadMeta();
            }}
          >
            <Button type="link" size="small" danger icon={<DeleteOutlined />}>
              删除
            </Button>
          </Popconfirm>
        ),
      ],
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
      width: 140,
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
    { title: '错误信息', dataIndex: 'errorMessage', width: 220, ellipsis: true },
    { title: '创建时间', dataIndex: 'createdAt', width: 165, render: (_, r) => formatTime(r.createdAt) },
  ];

  return (
    <PageContainer
      title="OTA 版本库与 GitHub 全自动升级中心"
      subTitle="开箱直连 GitHub Releases 自动同步 APK 与 SIGNATURE_CHECKSUM，支持已配手机全自动免流 OTA 升级及 3 次失败自动熔断保护"
      extra={[
        <Button
          key="dl-latest"
          icon={<AndroidOutlined />}
          href="/api/v1/agent/download-latest"
          target="_blank"
        >
          直接下载最新生效 APK
        </Button>,
      ]}
    >
      {/* 顶部：GitHub 自动同步与全网自动升级策略总控栏 */}
      <ProCard
        bordered
        style={{
          marginBottom: 16,
          background: 'linear-gradient(90deg, #f8fafc 0%, #eff6ff 100%)',
          borderColor: '#bfdbfe',
        }}
        headStyle={{ flexWrap: 'wrap', gap: 8 }}
        title={
          <Space wrap size={8}>
            <GithubOutlined style={{ fontSize: 18 }} />
            <span style={{ fontWeight: 600 }}>GitHub 自动同步与全网自动升级策略</span>
            <Tag color="geekblue" className="pm-mono">
              {autoCfg.githubRepo || 'PikachuCN/PhoneManagerV2'}
            </Tag>
          </Space>
        }
        extra={
          <Space wrap>
            {access.canPushOta && (
              <Button
                icon={<SyncOutlined />}
                loading={quickSyncing}
                onClick={handleQuickSyncGitHub}
              >
                立即检查并同步 GitHub
              </Button>
            )}
            {access.canPushOta && (
              <Button
                type="primary"
                icon={<SettingOutlined />}
                onClick={handleOpenAutoDrawer}
              >
                配置自动同步与升级策略
              </Button>
            )}
          </Space>
        }
      >
        <Row gutter={[16, 12]} align="middle">
          <Col xs={24} md={8}>
            <Space size={8} wrap>
              <Badge status={autoCfg.autoSyncEnabled ? 'processing' : 'default'} />
              <span>
                定时轮询同步:{' '}
                <b>
                  {autoCfg.autoSyncEnabled
                    ? `已开启 (每 ${autoCfg.syncIntervalMinutes || 30} 分钟)`
                    : '已关闭'}
                </b>
              </span>
              {autoCfg.autoActivateOnSync && <Tag color="green">新包自动激活</Tag>}
            </Space>
          </Col>
          <Col xs={24} md={9}>
            <Space size={8} wrap>
              <Badge status={autoCfg.autoUpgradeEnabled ? 'success' : 'default'} />
              <span>
                已配手机自动升级:{' '}
                <b>{autoCfg.autoUpgradeEnabled ? '已开启' : '仅手动推送'}</b>
              </span>
              {autoCfg.autoUpgradeEnabled && (
                <>
                  <Tag color="purple">
                    {autoCfg.autoUpgradeMode === 'silent' ? '静默模式' : '两段确认'}
                  </Tag>
                  <Tag color={autoCfg.autoUpgradeAllowMetered ? 'orange' : 'cyan'}>
                    {autoCfg.autoUpgradeAllowMetered ? '含4G流量' : '仅WiFi免流'}
                  </Tag>
                  <Tag>连败 {autoCfg.maxConsecutiveFailures || 3} 次熔断切 manual</Tag>
                </>
              )}
            </Space>
          </Col>
          <Col xs={24} md={7}>
            <div style={{ fontSize: 12, color: '#475569' }}>
              最近同步:{' '}
              {autoCfg.lastSyncAt ? (
                <>
                  <Tag color={SYNC_STATUS_COLOR[autoCfg.lastSyncStatus || ''] || 'default'}>
                    {autoCfg.lastSyncTag || autoCfg.lastSyncStatus || '已检查'}
                  </Tag>
                  <span>{formatRelativeTime(autoCfg.lastSyncAt)}</span>
                </>
              ) : (
                <Typography.Text type="secondary">等待首次自动检查</Typography.Text>
              )}
              {autoCfg.lastSyncMessage && (
                <div style={{ color: '#64748b', marginTop: 2 }}>{autoCfg.lastSyncMessage}</div>
              )}
            </div>
          </Col>
        </Row>
      </ProCard>

      <Row gutter={[16, 16]} style={{ marginBottom: 16 }}>
        <Col xs={24} md={8}>
          <ProCard bordered title="Stable 稳定通道生效版" style={{ height: '100%' }}>
            {activeStable ? (
              <div>
                <Space wrap>
                  <Typography.Title level={4} style={{ margin: 0 }}>
                    v{activeStable.versionName}
                  </Typography.Title>
                  <Tag color="green">Code {activeStable.versionCode}</Tag>
                  {activeStable.signatureChecksum && <Tag color="purple">企业扫码就绪</Tag>}
                </Space>
                <div style={{ marginTop: 6, fontSize: 12, color: '#64748b' }}>
                  体积: {formatBytes(activeStable.fileSize)} · 待升级设备: {dashboard?.outdatedDevices ?? 0} 台
                </div>
              </div>
            ) : (
              <Typography.Text type="secondary">尚未设置生效版本</Typography.Text>
            )}
          </ProCard>
        </Col>
        <Col xs={24} md={8}>
          <ProCard bordered title="Beta 灰度通道生效版" style={{ height: '100%' }}>
            {activeBeta ? (
              <div>
                <Space wrap>
                  <Typography.Title level={4} style={{ margin: 0 }}>
                    v{activeBeta.versionName}
                  </Typography.Title>
                  <Tag color="orange">Code {activeBeta.versionCode}</Tag>
                </Space>
                <div style={{ marginTop: 6, fontSize: 12, color: '#64748b' }}>
                  体积: {formatBytes(activeBeta.fileSize)} · 已下载待确认: {dashboard?.downloadedTasks ?? 0} 台
                </div>
              </div>
            ) : (
              <Typography.Text type="secondary">尚未设置 Beta 版本</Typography.Text>
            )}
          </ProCard>
        </Col>
        <Col xs={24} md={8}>
          <ProCard bordered title="全网设备版本分布" style={{ height: '100%' }}>
            <Space wrap>
              {(dashboard?.versionDistribution || []).length > 0 ? (
                dashboard!.versionDistribution.map((v) => (
                  <Tag key={v.version} color="blue" style={{ padding: '4px 10px' }}>
                    v{v.version || '未知'}: <b>{v.count}</b> 台
                  </Tag>
                ))
              ) : (
                <Typography.Text type="secondary">暂无在线版本分布</Typography.Text>
              )}
            </Space>
          </ProCard>
        </Col>
      </Row>

      <Tabs
        type="card"
        items={[
          {
            key: 'releases',
            label: 'APK 版本库',
            children: (
              <ProTable<API.ApkRelease>
                actionRef={relActionRef}
                rowKey="id"
                search={false}
                scroll={{ x: 1520 }}
                toolBarRender={() => [
                  access.canPushOta && (
                    <Button key="github" icon={<GithubOutlined />} onClick={() => setGithubOpen(true)}>
                      指定仓库手动同步
                    </Button>
                  ),
                  access.canPushOta && (
                    <Button key="upload" type="primary" icon={<UploadOutlined />} onClick={() => setUploadOpen(true)}>
                      上传本地 APK
                    </Button>
                  ),
                ]}
                request={async () => {
                  const list = await listApkReleases();
                  return { data: Array.isArray(list) ? list : [], success: true };
                }}
                columns={releaseColumns}
                pagination={false}
              />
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
                scroll={{ x: 1100 }}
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
                  const res = await listOtaTasks({ page: params.current || 1, pageSize: params.pageSize || 20 });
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
                <span>源码自动构建（极速迭代）</span>
              </Space>
            ),
            children: (
              <SourceBuildTab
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

      {/* GitHub 自动同步与全自动升级策略 DrawerForm (>=6 字段采用 grid={true} 两列布局 + destroyOnClose) */}
      <DrawerForm
        title="GitHub 自动同步与已配手机全自动 OTA 升级策略"
        open={autoDrawerOpen}
        onOpenChange={setAutoDrawerOpen}
        initialValues={autoCfg}
        grid
        rowProps={{ gutter: 16 }}
        width="min(680px, 92vw)"
        drawerProps={{ destroyOnClose: true }}
        onFinish={async (values) => {
          const saved = await updateOtaAutomationConfig(values);
          if (saved) setAutoCfg({ ...DEFAULT_AUTO_CFG, ...saved });
          message.success('GitHub 自动同步与自动升级策略已保存并生效');
          setAutoDrawerOpen(false);
          loadMeta();
          return true;
        }}
      >
        <Col span={24}>
          <Divider orientation="left" style={{ marginTop: 0 }}>
            一、GitHub Releases 自动下载与版本激活
          </Divider>
        </Col>
        <ProFormText
          name="githubRepo"
          label="绑定 GitHub 仓库 (owner/repo)"
          colProps={{ span: 14 }}
          rules={[{ required: true, message: '请输入 GitHub 仓库' }]}
          placeholder="PikachuCN/PhoneManagerV2"
        />
        <ProFormDigit
          name="syncIntervalMinutes"
          label="定时轮询周期 (分钟)"
          colProps={{ span: 10 }}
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
          colProps={{ span: 16 }}
          placeholder="提高 API 速率配额或访问私有仓库时填写"
        />
        <ProFormSwitch
          name="clearToken"
          label="清除已保存 Token"
          colProps={{ span: 8 }}
        />
        <ProFormSwitch
          name="autoSyncEnabled"
          label="开启后台定时自动拉取"
          colProps={{ span: 8 }}
        />
        <ProFormSwitch
          name="syncIncludePrerelease"
          label="同步 Pre-release 至 Beta"
          colProps={{ span: 8 }}
        />
        <ProFormSwitch
          name="autoActivateOnSync"
          label="同步新包后自动设为生效"
          colProps={{ span: 8 }}
        />

        <Col span={24}>
          <Divider orientation="left">二、已配置手机全自动 OTA 升级与熔断风控</Divider>
          <Alert
            type="info"
            showIcon
            style={{ marginBottom: 14 }}
            message="防失联保障：Android Agent v2 升级覆盖安装通用空地址 APK 时 100% 保留手机原有服务器地址与一机一密密钥；单机连续升级失败达阈值将自动切入 manual 通道熔断。"
          />
        </Col>
        <ProFormSwitch
          name="autoUpgradeEnabled"
          label="启用已配手机全自动升级"
          colProps={{ span: 12 }}
        />
        <ProFormCheckbox.Group
          name="autoUpgradeChannels"
          label="自动升级目标通道"
          colProps={{ span: 12 }}
          options={[
            { label: 'stable 正式通道', value: 'stable' },
            { label: 'beta 灰度通道', value: 'beta' },
          ]}
        />
        <ProFormSelect
          name="autoUpgradeGroupIds"
          label="限定自动升级设备分组（留空表示全部授权分组）"
          colProps={{ span: 24 }}
          mode="multiple"
          options={groups.map((g) => ({ label: g.name, value: g.id }))}
        />
        <ProFormRadio.Group
          name="autoUpgradeMode"
          label="自动升级安装方式"
          colProps={{ span: 12 }}
          options={[
            { label: '静默自动安装 (DO/无障碍)', value: 'silent' },
            { label: '仅预下载待后台批准', value: 'confirm' },
          ]}
        />
        <ProFormSwitch
          name="autoUpgradeAllowMetered"
          label="允许使用 4G 移动数据下载"
          tooltip="默认关闭，手机仅在连接办公 WiFi 时自动免流下载升级包"
          colProps={{ span: 6 }}
        />
        <ProFormDigit
          name="maxConsecutiveFailures"
          label="连败熔断次数"
          tooltip="连续失败达该次数自动将设备通道切为 manual"
          colProps={{ span: 6 }}
          min={1}
          max={10}
        />
      </DrawerForm>

      {/* 上传本地 APK 弹窗 */}
      <Modal
        title="上传新版 Agent APK"
        open={uploadOpen}
        onCancel={() => setUploadOpen(false)}
        onOk={handleUploadSubmit}
        confirmLoading={uploading}
        width="min(520px, 94vw)"
        destroyOnClose
      >
        <Space direction="vertical" style={{ width: '100%', marginTop: 8 }} size={14}>
          <Upload.Dragger
            accept=".apk"
            maxCount={1}
            beforeUpload={(f) => {
              setUploadFile(f);
              return false;
            }}
            onRemove={() => setUploadFile(null)}
          >
            <p className="ant-upload-drag-icon">
              <CloudDownloadOutlined />
            </p>
            <p className="ant-upload-text">点击或拖拽 APK 文件（后端自动解析 Manifest 版本号与 SHA-256）</p>
          </Upload.Dragger>
          <div>
            <div style={{ marginBottom: 4 }}>发布通道</div>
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
          <div>
            <div style={{ marginBottom: 4 }}>版本更新说明</div>
            <textarea
              rows={3}
              style={{ width: '100%', padding: 8, borderRadius: 6, border: '1px solid #d9d9d9' }}
              value={uploadNotes}
              onChange={(e) => setUploadNotes(e.target.value)}
              placeholder="填写本次更新内容..."
            />
          </div>
        </Space>
      </Modal>

      {/* 指定仓库手动同步 GitHub Releases 弹窗 */}
      <ModalForm
        title="从 GitHub Releases 手动拉取新版 APK"
        open={githubOpen}
        onOpenChange={setGithubOpen}
        width="min(500px, 94vw)"
        modalProps={{ destroyOnClose: true }}
        initialValues={{ repo: autoCfg.githubRepo || 'PikachuCN/PhoneManagerV2', channel: 'stable' }}
        onFinish={async (values) => {
          const res = await syncGithubRelease(values);
          if (res?.status === 'no_release') {
            message.info(res.message || '该仓库暂无已发布的 Release');
          } else {
            message.success('已从 GitHub Release 拉取并同步最新 APK 版本！');
          }
          setGithubOpen(false);
          relActionRef.current?.reload();
          loadMeta();
          return true;
        }}
      >
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 14 }}
          message="同步时将自动扫描附件中的 APK 与 android-signature-info.txt，提取 SIGNATURE_CHECKSUM 供企业扫码配机直接使用。"
        />
        <ProFormText name="repo" label="GitHub 仓库 (owner/repo)" placeholder="PikachuCN/PhoneManagerV2" />
        <ProFormSelect
          name="channel"
          label="入库通道"
          options={[
            { label: 'stable', value: 'stable' },
            { label: 'beta', value: 'beta' },
          ]}
        />
        <ProFormText.Password name="token" label="临时 GitHub PAT Token（可选）" />
      </ModalForm>

      {/* 手动推送升级弹窗 */}
      <Modal
        title={`推送 OTA 升级 — v${pushTargetRelease?.versionName || ''}`}
        open={pushOpen}
        onCancel={() => setPushOpen(false)}
        width="min(640px, 94vw)"
        destroyOnClose
        footer={[
          <Button key="cancel" onClick={() => setPushOpen(false)}>
            取消
          </Button>,
          <Button key="dryrun" loading={pushing} onClick={() => runPush(true)}>
            试算预览 (Dry-Run)
          </Button>,
          <Button key="submit" type="primary" icon={<RocketOutlined />} loading={pushing} onClick={() => runPush(false)}>
            确认下发升级任务
          </Button>,
        ]}
      >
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
                  <Form.Item name="groupId" label="目标分组" rules={[{ required: true, message: '请选择分组' }]}>
                    <Select
                      placeholder="选择一个设备分组"
                      options={groups.map((g) => ({ label: g.name, value: g.id }))}
                    />
                  </Form.Item>
                );
              }
              if (tt === 'devices') {
                return (
                  <Form.Item name="deviceIds" label="目标设备" rules={[{ required: true, message: '请选择设备' }]}>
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

          <Row gutter={16}>
            <Col span={14}>
              <ProFormRadio.Group
                name="installMode"
                label="安装模式"
                options={[
                  { label: '两段式 (先静默下载，后台确认再装)', value: 'confirm' },
                  { label: '全自动静默升级 (DO真静默/无障碍辅助)', value: 'silent' },
                ]}
              />
            </Col>
            <Col span={10}>
              <ProFormSwitch
                name="allowMetered"
                label="允许使用 4G 移动网络下载"
                tooltip="关闭时手机会在 WAITING_WIFI 状态等待连接办公 WiFi 后再免流下载"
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
    </PageContainer>
  );
};

export default OtaReleasesPage;
