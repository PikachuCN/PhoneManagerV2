import {
  CheckCircleOutlined,
  CloudUploadOutlined,
  CopyOutlined,
  DeleteOutlined,
  ExportOutlined,
  LockOutlined,
  PictureOutlined,
  PlayCircleOutlined,
  RocketOutlined,
  SafetyCertificateOutlined,
  ThunderboltOutlined,
  UploadOutlined,
} from '@ant-design/icons';
import {
  Alert,
  Badge,
  Button,
  Checkbox,
  Col,
  Empty,
  Form,
  Input,
  InputNumber,
  Popconfirm,
  Radio,
  Row,
  Segmented,
  Select,
  Space,
  Spin,
  Switch,
  Table,
  Tag,
  Typography,
  Upload,
  message,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { useAccess } from '@umijs/max';
import React, { useEffect, useMemo, useState } from 'react';
import WorkspaceModal, { WorkspaceModalForm } from '@/components/Layout/WorkspaceModal';
import {
  batchDeviceLifecycle,
  batchUpdateDevices,
  batchUpdateEnterprisePolicy,
  pushBatchDeviceClipboard,
  pushDeviceClipboard,
  sendBatchDeviceCommand,
} from '@/services/device';
import { listApkReleases, pushOtaUpgrade } from '@/services/ota';
import { testBatchDeviceProxy } from '@/services/proxy';
import { dispatchWallpaper, listWallpapers, uploadWallpaper } from '@/services/remoteConfig';
import { formatBytes, formatTime } from '@/utils/format';

// ======================== 1. 批量修改档案 / 配额 / 限流 / 标签 ========================

type EditableFieldKey =
  | 'groupId'
  | 'ownerName'
  | 'agentChannel'
  | 'dailyQuotaMb'
  | 'monthlyQuotaMb'
  | 'quotaBypassMode'
  | 'adbdPort'
  | 'heartbeatIntervalMs'
  | 'tags'
  | 'remark';

export interface BatchEditProfileModalProps {
  open: boolean;
  deviceIds: number[];
  groups: API.DeviceGroup[];
  onClose: () => void;
  onSuccess: () => void;
}

export const BatchEditProfileModal: React.FC<BatchEditProfileModalProps> = ({
  open,
  deviceIds,
  groups,
  onClose,
  onSuccess,
}) => {
  const [form] = Form.useForm();
  const [enabledFields, setEnabledFields] = useState<Record<EditableFieldKey, boolean>>({
    groupId: false,
    ownerName: false,
    agentChannel: false,
    dailyQuotaMb: false,
    monthlyQuotaMb: false,
    quotaBypassMode: false,
    adbdPort: false,
    heartbeatIntervalMs: false,
    tags: false,
    remark: false,
  });

  useEffect(() => {
    if (open) {
      setEnabledFields({
        groupId: false,
        ownerName: false,
        agentChannel: false,
        dailyQuotaMb: false,
        monthlyQuotaMb: false,
        quotaBypassMode: false,
        adbdPort: false,
        heartbeatIntervalMs: false,
        tags: false,
        remark: false,
      });
      form.resetFields();
      form.setFieldsValue({
        groupId: 0,
        agentChannel: 'stable',
        dailyQuotaMb: 0,
        monthlyQuotaMb: 0,
        quotaBypassMode: 'today',
        adbdPort: 5555,
        heartbeatIntervalMs: 0,
        tagsMode: 'append',
        tags: '',
        ownerName: '',
        remark: '',
      });
    }
  }, [open, form]);

  const toggleField = (key: EditableFieldKey, checked: boolean) => {
    setEnabledFields((prev) => ({ ...prev, [key]: checked }));
  };

  const checkedCount = useMemo(
    () => Object.values(enabledFields).filter(Boolean).length,
    [enabledFields],
  );

  const groupOptions = useMemo(
    () => [{ label: '未分组 (0)', value: 0 }, ...groups.map((g) => ({ label: g.name, value: g.id }))],
    [groups],
  );

  return (
    <WorkspaceModalForm
      form={form}
      title={`批量修改设备档案、配额与标签（已选 ${deviceIds.length} 台）`}
      subtitle="仅勾选复选框的字段才会提交更新，未勾选字段严格保留各设备原值"
      open={open}
      onOpenChange={(v) => {
        if (!v) onClose();
      }}
      grid
      rowProps={{ gutter: [16, 4] }}
      defaultWidth="min(880px, 94vw)"
      allowFullscreen
      modalProps={{ destroyOnClose: true }}
      submitter={{
        searchConfig: {
          submitText: `应用已勾选 ${checkedCount} 项至 ${deviceIds.length} 台设备`,
        },
      }}
      onFinish={async (values) => {
        if (checkedCount === 0) {
          message.warning('请至少勾选一个要批量修改的字段');
          return false;
        }
        const payload: API.BatchUpdateDevicesPayload = { deviceIds };
        if (enabledFields.groupId) {
          payload.groupId = Number(values.groupId ?? 0);
        }
        if (enabledFields.ownerName) {
          payload.ownerName = String(values.ownerName ?? '').trim();
        }
        if (enabledFields.agentChannel) {
          payload.agentChannel = values.agentChannel;
        }
        if (enabledFields.dailyQuotaMb) {
          payload.dailyQuotaMb = Number(values.dailyQuotaMb ?? 0);
        }
        if (enabledFields.monthlyQuotaMb) {
          payload.monthlyQuotaMb = Number(values.monthlyQuotaMb ?? 0);
        }
        if (enabledFields.quotaBypassMode) {
          payload.quotaBypassMode = values.quotaBypassMode;
        }
        if (enabledFields.adbdPort) {
          const portNum = Number(values.adbdPort);
          if (!Number.isInteger(portNum) || portNum < 1 || portNum > 65535) {
            message.warning('请输入有效的本机 ADB 端口（1 ~ 65535）');
            return false;
          }
          payload.adbdPort = portNum;
        }
        if (enabledFields.heartbeatIntervalMs) {
          const rawHb = values.heartbeatIntervalMs;
          const hbNum = Number(rawHb);
          if (
            rawHb === null ||
            rawHb === undefined ||
            rawHb === '' ||
            !Number.isInteger(hbNum) ||
            (hbNum !== 0 && (hbNum < 30000 || hbNum > 1800000))
          ) {
            message.warning('心跳间隔需为 0（跟随全局默认）或 30000 ~ 1800000 ms');
            return false;
          }
          payload.heartbeatIntervalMs = hbNum;
        }
        if (enabledFields.tags) {
          const mode = values.tagsMode || 'append';
          const tagText = String(values.tags ?? '').trim();
          if ((mode === 'append' || mode === 'remove') && !tagText) {
            message.warning('追加或移除标签模式下请填写目标标签内容');
            return false;
          }
          payload.tagsMode = mode;
          payload.tags = tagText;
        }
        if (enabledFields.remark) {
          payload.remark = String(values.remark ?? '').trim();
        }

        const res = await batchUpdateDevices(payload);
        message.success(
          `批量修改完成：已更新 ${res?.updated ?? deviceIds.length} / ${res?.requested ?? deviceIds.length} 台设备（即时热同步在线机 ${res?.syncedOnline ?? 0} 台）`,
        );
        onSuccess();
        onClose();
        return true;
      }}
    >
      <Col span={24} style={{ marginBottom: 12 }}>
        <Alert
          type="info"
          showIcon
          message="防误覆盖保护已开启"
          description="请先勾选需要统一修改的字段复选框，再填入目标值；未勾选字段不会被下发或清空。修改完成后服务端将自动刷新流量配额缓存并通知在线设备热同步。"
        />
      </Col>

      <Col xs={24} sm={12}>
        <Form.Item
          label={
            <Checkbox
              checked={enabledFields.groupId}
              onChange={(e) => toggleField('groupId', e.target.checked)}
            >
              <b>所属分组</b>
            </Checkbox>
          }
          name="groupId"
        >
          <Select
            disabled={!enabledFields.groupId}
            options={groupOptions}
            placeholder="选择目标分组"
            showSearch
            optionFilterProp="label"
          />
        </Form.Item>
      </Col>

      <Col xs={24} sm={12}>
        <Form.Item
          label={
            <Checkbox
              checked={enabledFields.ownerName}
              onChange={(e) => toggleField('ownerName', e.target.checked)}
            >
              <b>归属人</b>
            </Checkbox>
          }
          name="ownerName"
        >
          <Input
            disabled={!enabledFields.ownerName}
            placeholder="输入归属人姓名（留空并勾选则清空）"
            maxLength={64}
          />
        </Form.Item>
      </Col>

      <Col xs={24} sm={12}>
        <Form.Item
          label={
            <Checkbox
              checked={enabledFields.agentChannel}
              onChange={(e) => toggleField('agentChannel', e.target.checked)}
            >
              <b>OTA 升级通道</b>
            </Checkbox>
          }
          name="agentChannel"
        >
          <Select
            disabled={!enabledFields.agentChannel}
            options={[
              { label: 'stable（正式版自动跟进）', value: 'stable' },
              { label: 'beta（灰度测试通道）', value: 'beta' },
              { label: 'manual（仅手动/熔断暂停自动升级）', value: 'manual' },
            ]}
          />
        </Form.Item>
      </Col>

      <Col xs={24} sm={12}>
        <Form.Item
          label={
            <Checkbox
              checked={enabledFields.quotaBypassMode}
              onChange={(e) => toggleField('quotaBypassMode', e.target.checked)}
            >
              <b>流量限流解封模式</b>
            </Checkbox>
          }
          name="quotaBypassMode"
        >
          <Select
            disabled={!enabledFields.quotaBypassMode}
            options={[
              { label: '解除今日限流（当日内豁免熔断）', value: 'today' },
              { label: '解除本月限流（当月内豁免熔断）', value: 'month' },
              { label: '恢复自动限流（清除豁免）', value: 'clear' },
            ]}
          />
        </Form.Item>
      </Col>

      <Col xs={24} sm={12}>
        <Form.Item
          label={
            <Checkbox
              checked={enabledFields.dailyQuotaMb}
              onChange={(e) => toggleField('dailyQuotaMb', e.target.checked)}
            >
              <b>日流量上限 (MB)</b>
            </Checkbox>
          }
          name="dailyQuotaMb"
          extra="0 表示跟随全局/分组默认配置"
        >
          <InputNumber
            disabled={!enabledFields.dailyQuotaMb}
            min={0}
            precision={0}
            style={{ width: '100%' }}
            placeholder="例如 2048"
          />
        </Form.Item>
      </Col>

      <Col xs={24} sm={12}>
        <Form.Item
          label={
            <Checkbox
              checked={enabledFields.monthlyQuotaMb}
              onChange={(e) => toggleField('monthlyQuotaMb', e.target.checked)}
            >
              <b>月流量上限 (MB)</b>
            </Checkbox>
          }
          name="monthlyQuotaMb"
          extra="0 表示跟随全局/分组默认配置"
        >
          <InputNumber
            disabled={!enabledFields.monthlyQuotaMb}
            min={0}
            precision={0}
            style={{ width: '100%' }}
            placeholder="例如 30720"
          />
        </Form.Item>
      </Col>

      <Col xs={24} sm={12}>
        <Form.Item
          label={
            <Checkbox
              checked={enabledFields.adbdPort}
              onChange={(e) => toggleField('adbdPort', e.target.checked)}
            >
              <b>本机 ADB 端口</b>
            </Checkbox>
          }
          name="adbdPort"
        >
          <InputNumber
            disabled={!enabledFields.adbdPort}
            min={1}
            max={65535}
            precision={0}
            style={{ width: '100%' }}
          />
        </Form.Item>
      </Col>

      <Col xs={24} sm={12}>
        <Form.Item
          label={
            <Checkbox
              checked={enabledFields.heartbeatIntervalMs}
              onChange={(e) => toggleField('heartbeatIntervalMs', e.target.checked)}
            >
              <b>心跳上报间隔 (ms)</b>
            </Checkbox>
          }
          name="heartbeatIntervalMs"
          extra="0 表示跟随全局默认；自定义范围 30000 ~ 1800000 ms（30 秒 ~ 30 分钟）"
        >
          <InputNumber
            disabled={!enabledFields.heartbeatIntervalMs}
            min={0}
            max={1800000}
            step={5000}
            precision={0}
            placeholder="0（默认）或 30000~1800000"
            style={{ width: '100%' }}
          />
        </Form.Item>
      </Col>

      <Col xs={24} sm={12}>
        <Form.Item
          label={
            <Checkbox
              checked={enabledFields.tags}
              onChange={(e) => toggleField('tags', e.target.checked)}
            >
              <b>标签操作模式</b>
            </Checkbox>
          }
          name="tagsMode"
        >
          <Radio.Group disabled={!enabledFields.tags} optionType="button" buttonStyle="solid">
            <Radio.Button value="append">追加</Radio.Button>
            <Radio.Button value="remove">移除指定</Radio.Button>
            <Radio.Button value="replace">整体覆盖</Radio.Button>
          </Radio.Group>
        </Form.Item>
      </Col>

      <Col xs={24} sm={12}>
        <Form.Item
          label="标签内容（英文逗号分隔）"
          name="tags"
          extra="如：华东,直播,VIP（移除模式仅删除所填标签）"
        >
          <Input disabled={!enabledFields.tags} placeholder="输入标签，多个用逗号分隔" />
        </Form.Item>
      </Col>

      <Col span={24}>
        <Form.Item
          label={
            <Checkbox
              checked={enabledFields.remark}
              onChange={(e) => toggleField('remark', e.target.checked)}
            >
              <b>备注说明</b>
            </Checkbox>
          }
          name="remark"
          style={{ marginBottom: 0 }}
        >
          <Input.TextArea
            disabled={!enabledFields.remark}
            rows={2}
            placeholder="输入统一备注说明（留空并勾选则清空原备注）"
            maxLength={500}
          />
        </Form.Item>
      </Col>
    </WorkspaceModalForm>
  );
};

// ======================== 2. 批量推送 APK 安装 / Agent OTA 升级 ========================

interface OtaDryRunRow {
  deviceId: number;
  deviceName?: string;
  currentVersionCode?: number;
  currentVersionName?: string;
  isOnline?: boolean;
  willPush?: boolean;
  skipReason?: string;
}

export interface BatchOtaPushModalProps {
  open: boolean;
  deviceIds: number[];
  onClose: () => void;
  onSuccess?: () => void;
}

export const BatchOtaPushModal: React.FC<BatchOtaPushModalProps> = ({
  open,
  deviceIds,
  onClose,
  onSuccess,
}) => {
  const [releases, setReleases] = useState<API.ApkRelease[]>([]);
  const [loading, setLoading] = useState(false);
  const [pkgFilter, setPkgFilter] = useState<'all' | 'agent' | 'third_party'>('all');
  const [releaseId, setReleaseId] = useState<number | undefined>();
  const [installMode, setInstallMode] = useState<'silent' | 'confirm'>('silent');
  const [allowMetered, setAllowMetered] = useState<boolean>(false);
  const [dryRunning, setDryRunning] = useState(false);
  const [pushing, setPushing] = useState(false);
  const [dryRunResult, setDryRunResult] = useState<{
    targetCount: number;
    skippedCount: number;
    preview?: OtaDryRunRow[];
  } | null>(null);

  useEffect(() => {
    if (!open) return;
    setDryRunResult(null);
    setPkgFilter('all');
    setInstallMode('silent');
    setAllowMetered(false);
    setLoading(true);
    listApkReleases()
      .then((list) => {
        const arr = Array.isArray(list) ? list : [];
        setReleases(arr);
        const preferred =
          arr.find((r) => r.isAgentPackage !== false && r.isActive && r.channel === 'stable') ||
          arr.find((r) => r.isActive) ||
          arr[0];
        setReleaseId(preferred?.id);
      })
      .catch(() => setReleases([]))
      .finally(() => setLoading(false));
  }, [open]);

  const filteredReleases = useMemo(() => {
    return releases.filter((r) => {
      const isAgent = r.isAgentPackage !== false;
      if (pkgFilter === 'agent') return isAgent;
      if (pkgFilter === 'third_party') return !isAgent;
      return true;
    });
  }, [releases, pkgFilter]);

  const selectedRelease = useMemo(
    () => releases.find((r) => r.id === releaseId) || null,
    [releases, releaseId],
  );

  const handleRun = async (dryRun: boolean) => {
    if (!releaseId) {
      message.warning('请先选择要推送的 APK 版本包');
      return;
    }
    if (dryRun) {
      setDryRunning(true);
    } else {
      setPushing(true);
    }
    try {
      const res = await pushOtaUpgrade({
        releaseId,
        deviceIds,
        installMode,
        allowMetered,
        dryRun,
      });
      if (dryRun) {
        setDryRunResult({
          targetCount: res?.targetCount ?? 0,
          skippedCount: res?.skippedCount ?? 0,
          preview: Array.isArray(res?.preview) ? res.preview : [],
        });
      } else {
        message.success(
          `批量推送任务已创建 ${res?.targetCount ?? 0} 条（即时下发在线机 ${res?.dispatchedNow ?? 0} 台，跳过 ${res?.skippedCount ?? 0} 台）`,
        );
        onSuccess?.();
        onClose();
      }
    } finally {
      setDryRunning(false);
      setPushing(false);
    }
  };

  const previewColumns: ColumnsType<OtaDryRunRow> = [
    {
      title: '设备',
      dataIndex: 'deviceName',
      render: (_, r) => (
        <Space size={6}>
          <Badge status={r.isOnline ? 'success' : 'default'} />
          <span>
            #{r.deviceId} {r.deviceName || `设备 #${r.deviceId}`}
          </span>
        </Space>
      ),
    },
    {
      title: '当前 Agent 版本',
      dataIndex: 'currentVersionName',
      width: 150,
      render: (_, r) =>
        r.currentVersionName ? (
          <span className="pm-mono">
            v{r.currentVersionName} ({r.currentVersionCode ?? '-'})
          </span>
        ) : (
          '-'
        ),
    },
    {
      title: '预检结果',
      dataIndex: 'willPush',
      width: 100,
      render: (willPush) =>
        willPush ? <Tag color="green">将推送</Tag> : <Tag color="default">跳过</Tag>,
    },
    {
      title: '原因说明',
      dataIndex: 'skipReason',
      render: (reason, r) =>
        reason ? (
          <Typography.Text type="secondary">{reason}</Typography.Text>
        ) : r.isOnline ? (
          <Typography.Text type="success">在线，将立即下发</Typography.Text>
        ) : (
          <Typography.Text type="warning">离线，上线后自动触发</Typography.Text>
        ),
    },
  ];

  return (
    <WorkspaceModal
      title={
        <Space size={8}>
          <RocketOutlined style={{ color: '#1677ff' }} />
          <span>批量推送 APK 安装 / Agent OTA 升级（已选 {deviceIds.length} 台）</span>
        </Space>
      }
      open={open}
      onCancel={onClose}
      destroyOnClose
      defaultWidth="min(880px, 94vw)"
      allowFullscreen
      footer={[
        <Button key="cancel" onClick={onClose}>
          取消
        </Button>,
        <Button
          key="dryrun"
          loading={dryRunning}
          disabled={!releaseId || pushing}
          onClick={() => handleRun(true)}
        >
          DryRun 预检试算
        </Button>,
        <Button
          key="push"
          type="primary"
          icon={<RocketOutlined />}
          loading={pushing}
          disabled={!releaseId || dryRunning}
          onClick={() => handleRun(false)}
        >
          确认正式推送 ({deviceIds.length} 台)
        </Button>,
      ]}
    >
      <Spin spinning={loading}>
        <Row gutter={[16, 12]}>
          <Col span={24}>
            <Space style={{ marginBottom: 8, justifyContent: 'space-between', width: '100%' }} wrap>
              <Typography.Text strong>选择安装包（区分 Agent 客户端与第三方业务 APK）</Typography.Text>
              <Segmented
                size="small"
                value={pkgFilter}
                onChange={(v) => {
                  setPkgFilter(v as 'all' | 'agent' | 'third_party');
                  setDryRunResult(null);
                }}
                options={[
                  { label: `全部 (${releases.length})`, value: 'all' },
                  {
                    label: `Agent 主包 (${releases.filter((r) => r.isAgentPackage !== false).length})`,
                    value: 'agent',
                  },
                  {
                    label: `第三方业务 APK (${releases.filter((r) => r.isAgentPackage === false).length})`,
                    value: 'third_party',
                  },
                ]}
              />
            </Space>
            <Select
              style={{ width: '100%' }}
              placeholder="请选择要推送的 APK 版本包"
              value={releaseId}
              onChange={(val) => {
                setReleaseId(val);
                setDryRunResult(null);
              }}
              showSearch
              optionFilterProp="label"
              options={filteredReleases.map((r) => {
                const isAgent = r.isAgentPackage !== false;
                const typeTag = isAgent ? '[Agent 主包]' : '[第三方 APK]';
                const activeTag = r.isActive ? ' ★生效' : '';
                return {
                  value: r.id,
                  label: `${typeTag} v${r.versionName} (${r.versionCode}) · ${r.channel}${activeTag} · ${r.packageName} · ${formatBytes(r.fileSize)}`,
                };
              })}
            />
            {selectedRelease && (
              <Space size={6} wrap style={{ marginTop: 8 }}>
                <Tag color={selectedRelease.isAgentPackage !== false ? 'blue' : 'cyan'}>
                  {selectedRelease.isAgentPackage !== false ? 'Agent 客户端升级' : '第三方业务 APK 安装'}
                </Tag>
                <Tag className="pm-mono">{selectedRelease.packageName}</Tag>
                <Tag>{formatBytes(selectedRelease.fileSize)}</Tag>
                {selectedRelease.releaseNotes && (
                  <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                    说明：{selectedRelease.releaseNotes}
                  </Typography.Text>
                )}
              </Space>
            )}
          </Col>

          <Col xs={24} sm={14}>
            <div style={{ fontSize: 12.5, fontWeight: 500, marginBottom: 6 }}>安装模式</div>
            <Radio.Group
              value={installMode}
              onChange={(e) => setInstallMode(e.target.value)}
              optionType="button"
              buttonStyle="solid"
            >
              <Radio.Button value="silent">静默自动安装（DO/无障碍）</Radio.Button>
              <Radio.Button value="confirm">先下载待人工批准</Radio.Button>
            </Radio.Group>
          </Col>

          <Col xs={24} sm={10}>
            <div style={{ fontSize: 12.5, fontWeight: 500, marginBottom: 6 }}>计量移动网络策略</div>
            <Space>
              <Switch checked={allowMetered} onChange={setAllowMetered} />
              <Typography.Text style={{ fontSize: 12.5 }}>
                {allowMetered ? '允许使用 4G/5G 流量下载' : '仅 Wi-Fi 下载（省流保护）'}
              </Typography.Text>
            </Space>
          </Col>
        </Row>

        {dryRunResult && (
          <div style={{ marginTop: 16 }}>
            <Alert
              type={dryRunResult.targetCount > 0 ? 'success' : 'warning'}
              showIcon
              style={{ marginBottom: 10 }}
              message={`DryRun 预检完成：匹配待推送 ${dryRunResult.targetCount} 台，跳过 ${dryRunResult.skippedCount} 台`}
            />
            <Table<OtaDryRunRow>
              size="small"
              rowKey="deviceId"
              dataSource={dryRunResult.preview || []}
              columns={previewColumns}
              pagination={{ pageSize: 6, hideOnSinglePage: true }}
              scroll={{ y: 240 }}
            />
          </div>
        )}
      </Spin>
    </WorkspaceModal>
  );
};

// ======================== 3. 批量下发远程壁纸 ========================

export interface BatchWallpaperModalProps {
  open: boolean;
  deviceIds: number[];
  onClose: () => void;
  onSuccess?: () => void;
}

export const BatchWallpaperModal: React.FC<BatchWallpaperModalProps> = ({
  open,
  deviceIds,
  onClose,
  onSuccess,
}) => {
  const access = useAccess();
  const canUploadWallpaper = access.can('config:manage');
  const [wallpapers, setWallpapers] = useState<API.WallpaperItem[]>([]);
  const [loading, setLoading] = useState(false);
  const [selectedId, setSelectedId] = useState<number | undefined>();
  const [target, setTarget] = useState<'both' | 'home' | 'lock'>('both');
  const [dispatching, setDispatching] = useState(false);

  const [showUpload, setShowUpload] = useState(false);
  const [uploadName, setUploadName] = useState('');
  const [uploadFile, setUploadFile] = useState<File | null>(null);
  const [uploading, setUploading] = useState(false);

  const loadList = async (autoSelectId?: number) => {
    setLoading(true);
    try {
      const list = await listWallpapers().catch(() => []);
      const arr = Array.isArray(list) ? list : [];
      setWallpapers(arr);
      if (autoSelectId) {
        setSelectedId(autoSelectId);
      } else if (arr.length > 0 && !selectedId) {
        setSelectedId(arr[0].id);
      }
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    if (open) {
      setShowUpload(false);
      setUploadName('');
      setUploadFile(null);
      setTarget('both');
      setSelectedId(undefined);
      loadList();
    }
  }, [open]);

  const handleUploadNew = async () => {
    if (!uploadFile) {
      message.warning('请先选择壁纸图片');
      return;
    }
    setUploading(true);
    try {
      const created = await uploadWallpaper(uploadFile, uploadName.trim() || uploadFile.name);
      message.success('新壁纸已上传并自动选中');
      setShowUpload(false);
      setUploadFile(null);
      setUploadName('');
      await loadList(created?.id);
    } finally {
      setUploading(false);
    }
  };

  const handleDispatch = async () => {
    if (!selectedId) {
      message.warning('请选择一张壁纸');
      return;
    }
    setDispatching(true);
    try {
      await dispatchWallpaper({
        assetId: selectedId,
        deviceIds,
        target,
      });
      message.success(`已向 ${deviceIds.length} 台设备下发壁纸更新指令`);
      onSuccess?.();
      onClose();
    } finally {
      setDispatching(false);
    }
  };

  return (
    <WorkspaceModal
      title={
        <Space size={8}>
          <PictureOutlined style={{ color: '#1677ff' }} />
          <span>批量下发远程壁纸（已选 {deviceIds.length} 台）</span>
        </Space>
      }
      open={open}
      onCancel={onClose}
      destroyOnClose
      defaultWidth="min(860px, 94vw)"
      allowFullscreen
      footer={[
        <Button key="cancel" onClick={onClose}>
          取消
        </Button>,
        <Button
          key="dispatch"
          type="primary"
          loading={dispatching}
          disabled={!selectedId}
          onClick={handleDispatch}
        >
          确认批量下发 ({deviceIds.length} 台)
        </Button>,
      ]}
    >
      <Space
        style={{ width: '100%', justifyContent: 'space-between', marginBottom: 12 }}
        wrap
        size={12}
      >
        <Space size={8} wrap>
          <Typography.Text strong>应用位置：</Typography.Text>
          <Radio.Group
            value={target}
            onChange={(e) => setTarget(e.target.value)}
            optionType="button"
            buttonStyle="solid"
          >
            <Radio.Button value="both">桌面 + 锁屏</Radio.Button>
            <Radio.Button value="home">仅桌面</Radio.Button>
            <Radio.Button value="lock">仅锁屏</Radio.Button>
          </Radio.Group>
        </Space>
        {canUploadWallpaper && (
          <Button
            icon={<UploadOutlined />}
            onClick={() => setShowUpload((v) => !v)}
            type={showUpload ? 'default' : 'dashed'}
          >
            {showUpload ? '收起上传面板' : '上传新壁纸'}
          </Button>
        )}
      </Space>

      {canUploadWallpaper && showUpload && (
        <div
          style={{
            padding: 12,
            marginBottom: 14,
            borderRadius: 10,
            background: '#f8fafc',
            border: '1px dashed #cbd5e1',
          }}
        >
          <Space direction="vertical" style={{ width: '100%' }} size={10}>
            <Input
              placeholder="壁纸名称（如：华东直播组标识壁纸）"
              value={uploadName}
              onChange={(e) => setUploadName(e.target.value)}
            />
            <Upload.Dragger
              accept="image/png,image/jpeg,image/webp"
              maxCount={1}
              beforeUpload={(f) => {
                setUploadFile(f);
                if (!uploadName) setUploadName(f.name);
                return false;
              }}
              onRemove={() => setUploadFile(null)}
            >
              <p className="ant-upload-drag-icon" style={{ marginBottom: 6 }}>
                <CloudUploadOutlined />
              </p>
              <p className="ant-upload-text" style={{ fontSize: 13 }}>
                点击或拖拽 PNG / JPG / WebP 壁纸图片至此处
              </p>
            </Upload.Dragger>
            <Space style={{ justifyContent: 'flex-end', width: '100%' }}>
              <Button size="small" onClick={() => setShowUpload(false)}>
                取消
              </Button>
              <Button
                size="small"
                type="primary"
                loading={uploading}
                disabled={!uploadFile}
                onClick={handleUploadNew}
              >
                立即上传并选中
              </Button>
            </Space>
          </Space>
        </div>
      )}

      <Spin spinning={loading}>
        {wallpapers.length === 0 ? (
          <Empty
            description={
              canUploadWallpaper
                ? '暂无可用壁纸，请点击上方「上传新壁纸」添加素材'
                : '暂无可用壁纸，请联系管理员先在壁纸库上传素材'
            }
          />
        ) : (
          <Row gutter={[12, 12]}>
            {wallpapers.map((wp) => {
              const isSelected = selectedId === wp.id;
              return (
                <Col key={wp.id} xs={12} sm={8} md={6}>
                  <button
                    type="button"
                    className={`pm-wallpaper-card-btn ${isSelected ? 'is-selected' : ''}`}
                    aria-pressed={isSelected}
                    aria-label={`选择壁纸 ${wp.name}`}
                    onClick={() => setSelectedId(wp.id)}
                  >
                    <div
                      style={{
                        position: 'relative',
                        height: 150,
                        background: '#0f172a',
                        overflow: 'hidden',
                      }}
                    >
                      <img
                        src={wp.url}
                        alt={wp.name}
                        style={{
                          width: '100%',
                          height: '100%',
                          objectFit: 'cover',
                          display: 'block',
                        }}
                      />
                      {isSelected && (
                        <Tag
                          color="#1677ff"
                          icon={<CheckCircleOutlined />}
                          style={{
                            position: 'absolute',
                            top: 8,
                            right: 8,
                            marginInlineEnd: 0,
                          }}
                        >
                          已选
                        </Tag>
                      )}
                    </div>
                    <div style={{ padding: '8px 10px' }}>
                      <Typography.Text
                        strong
                        ellipsis
                        style={{ display: 'block', fontSize: 12.5 }}
                      >
                        {wp.name}
                      </Typography.Text>
                      <Typography.Text type="secondary" style={{ fontSize: 11 }}>
                        {formatBytes(wp.fileSize)} · {formatTime(wp.createdAt, 'MM-DD HH:mm')}
                      </Typography.Text>
                    </div>
                  </button>
                </Col>
              );
            })}
          </Row>
        )}
      </Spin>
    </WorkspaceModal>
  );
};

// ======================== 4. 批量配置企业专机策略 (Device Owner) ========================

type TriState = 'unchanged' | 'enable' | 'disable';

const ENTERPRISE_POLICY_ITEMS = [
  {
    key: 'uninstallBlocked',
    label: '禁止卸载 Agent 客户端',
    desc: '防止业务人员卸载或停用管控客户端',
  },
  {
    key: 'disallowFactoryReset',
    label: '禁止恢复出厂设置',
    desc: '系统设置中禁用清除数据与重置出厂',
  },
  {
    key: 'disallowInstallUnknownSources',
    label: '禁止安装未知来源应用',
    desc: '阻止私自侧载未授权第三方 APK',
  },
  {
    key: 'disallowAppsControl',
    label: '禁止强行停止 / 清除应用数据',
    desc: '防止手动强杀服务或清除客户端配置',
  },
  {
    key: 'stayOnWhilePluggedIn',
    label: '充电时保持屏幕常亮',
    desc: '机房插电常驻场景保持屏幕唤醒',
  },
] as const;

export interface BatchEnterprisePolicyModalProps {
  open: boolean;
  deviceIds: number[];
  onClose: () => void;
  onSuccess?: () => void;
}

export const BatchEnterprisePolicyModal: React.FC<BatchEnterprisePolicyModalProps> = ({
  open,
  deviceIds,
  onClose,
  onSuccess,
}) => {
  const access = useAccess();
  const canBatchLock = access.canAny('device:command', 'device:edit');
  const [policyState, setPolicyState] = useState<Record<string, TriState>>({});
  const [saving, setSaving] = useState(false);
  const [locking, setLocking] = useState(false);

  useEffect(() => {
    if (open) {
      const init: Record<string, TriState> = {};
      ENTERPRISE_POLICY_ITEMS.forEach((item) => {
        init[item.key] = 'unchanged';
      });
      setPolicyState(init);
    }
  }, [open]);

  const changedCount = useMemo(
    () => Object.values(policyState).filter((v) => v && v !== 'unchanged').length,
    [policyState],
  );

  const handleApply = async () => {
    const policyPatch: Record<string, boolean> = {};
    Object.entries(policyState).forEach(([k, v]) => {
      if (v === 'enable') policyPatch[k] = true;
      else if (v === 'disable') policyPatch[k] = false;
    });
    if (Object.keys(policyPatch).length === 0) {
      message.warning('请至少将一项企业策略设置为「开启」或「关闭」');
      return;
    }
    setSaving(true);
    try {
      const res = await batchUpdateEnterprisePolicy({ deviceIds, policyPatch });
      message.success(
        `策略批量下发完成：更新 ${res?.updated ?? 0} 台企业专机（即时下发 ${res?.sentNow ?? 0} 台，排队 ${res?.queued ?? 0} 台，跳过标准模式 ${res?.skippedStandardMode ?? 0} 台）`,
      );
      onSuccess?.();
      onClose();
    } finally {
      setSaving(false);
    }
  };

  const handleBatchLock = async () => {
    setLocking(true);
    try {
      await sendBatchDeviceCommand(deviceIds, 'lock_screen');
      message.success(`已向 ${deviceIds.length} 台所选设备下发「远程立即锁屏」指令`);
    } finally {
      setLocking(false);
    }
  };

  return (
    <WorkspaceModal
      title={
        <Space size={8}>
          <SafetyCertificateOutlined style={{ color: '#722ed1' }} />
          <span>批量配置企业专机策略 Device Owner（已选 {deviceIds.length} 台）</span>
        </Space>
      }
      open={open}
      onCancel={onClose}
      destroyOnClose
      defaultWidth="min(760px, 94vw)"
      allowFullscreen
      footer={[
        ...(canBatchLock
          ? [
              <Popconfirm
                key="lock"
                title={`确认为所选 ${deviceIds.length} 台设备立即远程锁屏？`}
                okText="立即锁屏"
                okButtonProps={{ danger: true }}
                onConfirm={handleBatchLock}
              >
                <Button danger icon={<LockOutlined />} loading={locking} style={{ float: 'left' }}>
                  批量立即锁屏
                </Button>
              </Popconfirm>,
            ]
          : []),
        <Button key="cancel" onClick={onClose}>
          取消
        </Button>,
        <Button
          key="apply"
          type="primary"
          loading={saving}
          disabled={changedCount === 0}
          onClick={handleApply}
        >
          下发已变更策略 ({changedCount} 项)
        </Button>,
      ]}
    >
      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 14 }}
        message="三态策略增量合并下发"
        description="仅对已激活企业专机模式 (Device Owner) 的设备生效，标准托管模式设备自动跳过；设为「保持不变」的策略项不会覆盖设备当前设置。"
      />

      <Space direction="vertical" style={{ width: '100%' }} size={10}>
        {ENTERPRISE_POLICY_ITEMS.map((item) => (
          <div
            key={item.key}
            style={{
              display: 'flex',
              justifyContent: 'space-between',
              alignItems: 'center',
              flexWrap: 'wrap',
              gap: 10,
              padding: '10px 12px',
              borderRadius: 8,
              border: '1px solid #e2e8f0',
              background:
                policyState[item.key] && policyState[item.key] !== 'unchanged'
                  ? '#f8fafc'
                  : '#ffffff',
            }}
          >
            <div style={{ minWidth: 0, flex: '1 1 260px' }}>
              <div style={{ fontWeight: 600, fontSize: 13.5, color: '#0f172a' }}>{item.label}</div>
              <div style={{ fontSize: 12, color: '#64748b', marginTop: 2 }}>{item.desc}</div>
            </div>
            <Segmented
              value={policyState[item.key] || 'unchanged'}
              onChange={(val) =>
                setPolicyState((prev) => ({ ...prev, [item.key]: val as TriState }))
              }
              options={[
                { label: '保持不变', value: 'unchanged' },
                { label: '开启', value: 'enable' },
                { label: '关闭', value: 'disable' },
              ]}
            />
          </div>
        ))}
      </Space>
    </WorkspaceModal>
  );
};

// ======================== 5. 批量 4G 代理连通性实测 ========================

export interface BatchProxyTestModalProps {
  open: boolean;
  deviceIds: number[];
  onClose: () => void;
  onSelectPassedOnly?: (passedDeviceIds: number[]) => void;
  onExportPassedProxies?: (passedDeviceIds: number[]) => void;
  onTested?: () => void;
}

export const BatchProxyTestModal: React.FC<BatchProxyTestModalProps> = ({
  open,
  deviceIds,
  onClose,
  onSelectPassedOnly,
  onExportPassedProxies,
  onTested,
}) => {
  const [protocol, setProtocol] = useState<'socks5' | 'http'>('socks5');
  const [targetUrl, setTargetUrl] = useState('');
  const [onlyOnline, setOnlyOnline] = useState(false);
  const [testing, setTesting] = useState(false);
  const [result, setResult] = useState<API.BatchProxyTestResult | null>(null);

  useEffect(() => {
    if (open) {
      setProtocol('socks5');
      setTargetUrl('');
      setOnlyOnline(false);
      setResult(null);
    }
  }, [open]);

  const passedDeviceIds = useMemo(() => {
    if (!result?.results) return [];
    return result.results
      .filter((item) => item.success && item.deviceId != null)
      .map((item) => item.deviceId as number);
  }, [result]);

  const handleRunTest = async () => {
    if (deviceIds.length === 0) return;
    setTesting(true);
    try {
      const res = await testBatchDeviceProxy({
        deviceIds,
        onlyOnline,
        protocol,
        targetUrl: targetUrl.trim() || undefined,
      });
      setResult(res);
      onTested?.();
      if (res.total === 0) {
        message.info('所选设备中没有可执行测速的设备');
      } else if (res.failed === 0) {
        message.success(
          `批量实测全部通过：${res.succeeded}/${res.total} 台（耗时 ${res.durationMs}ms）`,
        );
      } else {
        message.warning(
          `批量实测完成：通过 ${res.succeeded} 台，异常 ${res.failed} 台（共 ${res.total} 台）`,
        );
      }
    } finally {
      setTesting(false);
    }
  };

  const columns: ColumnsType<API.ProxyTestResult> = [
    {
      title: '设备 / 端口',
      dataIndex: 'deviceName',
      width: 185,
      render: (_, r) => (
        <div>
          <div style={{ fontWeight: 500 }}>
            #{r.deviceId ?? '-'} {r.deviceName || `设备 #${r.deviceId ?? '-'}`}
          </div>
          {r.port ? (
            <Tag className="pm-mono" style={{ marginTop: 2, marginInlineEnd: 0 }}>
              :{r.port}
            </Tag>
          ) : (
            <Typography.Text type="secondary" style={{ fontSize: 11 }}>
              未分配端口
            </Typography.Text>
          )}
        </div>
      ),
    },
    {
      title: '状态',
      dataIndex: 'success',
      width: 82,
      render: (ok) => (ok ? <Tag color="success">通过</Tag> : <Tag color="error">失败</Tag>),
    },
    {
      title: '出口 IP',
      dataIndex: 'exitIp',
      width: 136,
      render: (ip) => <span className="pm-mono">{ip || '-'}</span>,
    },
    {
      title: '运营商 / 归属地',
      width: 170,
      render: (_, r) => (
        <div style={{ fontSize: 12 }}>
          <div>{r.isp || '-'}</div>
          {r.location && (
            <div style={{ color: '#64748b', fontSize: 11 }}>{r.location}</div>
          )}
        </div>
      ),
    },
    {
      title: '延迟',
      dataIndex: 'latencyMs',
      width: 88,
      render: (ms) => {
        if (ms == null) return '-';
        const color = ms < 300 ? 'green' : ms < 800 ? 'orange' : 'red';
        return (
          <Tag color={color} className="pm-mono" style={{ marginInlineEnd: 0 }}>
            {ms}ms
          </Tag>
        );
      },
    },
    {
      title: '隔离校验',
      dataIndex: 'ipIsolated',
      width: 108,
      render: (isolated, r) => {
        if (!r.success) return '-';
        if (isolated === true) return <Tag color="cyan">已隔离</Tag>;
        if (isolated === false) return <Tag color="error">同宿主机IP</Tag>;
        return <Tag>未比对</Tag>;
      },
    },
    {
      title: '失败原因 / 业务探测',
      render: (_, r) => {
        if (!r.success) {
          return (
            <Typography.Text type="danger" style={{ fontSize: 12 }}>
              {r.error || r.targetError || '连接失败'}
            </Typography.Text>
          );
        }
        if (r.targetUrl) {
          if (r.targetError) {
            return (
              <Typography.Text type="warning" style={{ fontSize: 12 }}>
                目标异常: {r.targetError}
              </Typography.Text>
            );
          }
          return (
            <Typography.Text type="success" style={{ fontSize: 12 }}>
              HTTP {r.targetStatus ?? 200} ({r.targetLatencyMs ?? '-'}ms)
            </Typography.Text>
          );
        }
        return <Typography.Text type="secondary">蜂窝链路正常</Typography.Text>;
      },
    },
  ];

  return (
    <WorkspaceModal
      title={
        <Space size={8}>
          <ThunderboltOutlined style={{ color: '#16a34a' }} />
          <span>批量 4G 代理出口并发实测（已选 {deviceIds.length} 台）</span>
        </Space>
      }
      open={open}
      onCancel={onClose}
      destroyOnClose
      defaultWidth="min(1040px, 95vw)"
      allowFullscreen
      footer={[
        <Button key="close" onClick={onClose}>
          关闭
        </Button>,
        ...(passedDeviceIds.length > 0 && onSelectPassedOnly
          ? [
              <Button
                key="select-passed"
                icon={<CheckCircleOutlined />}
                onClick={() => {
                  onSelectPassedOnly(passedDeviceIds);
                  message.success(`已保留勾选 ${passedDeviceIds.length} 台测速通过的设备`);
                  onClose();
                }}
              >
                仅勾选测速通过设备 ({passedDeviceIds.length})
              </Button>,
            ]
          : []),
        ...(passedDeviceIds.length > 0 && onExportPassedProxies
          ? [
              <Button
                key="export-passed"
                type="primary"
                icon={<ExportOutlined />}
                onClick={() => {
                  onExportPassedProxies(passedDeviceIds);
                }}
              >
                导出通过设备代理 ({passedDeviceIds.length})
              </Button>,
            ]
          : []),
      ]}
    >
      <Row gutter={[12, 10]} align="middle" style={{ marginBottom: 14 }}>
        <Col xs={24} sm={7} md={5}>
          <Segmented
            block
            value={protocol}
            onChange={(v) => setProtocol(v as 'socks5' | 'http')}
            options={[
              { label: 'SOCKS5', value: 'socks5' },
              { label: 'HTTP', value: 'http' },
            ]}
          />
        </Col>
        <Col xs={24} sm={17} md={11}>
          <Input
            value={targetUrl}
            onChange={(e) => setTargetUrl(e.target.value)}
            placeholder="可选：业务连通性探测 URL（如 https://www.baidu.com）"
            allowClear
          />
        </Col>
        <Col xs={12} sm={12} md={4}>
          <Checkbox checked={onlyOnline} onChange={(e) => setOnlyOnline(e.target.checked)}>
            仅测在线机
          </Checkbox>
        </Col>
        <Col xs={12} sm={12} md={4} style={{ textAlign: 'right' }}>
          <Button
            type="primary"
            block
            icon={<PlayCircleOutlined />}
            loading={testing}
            onClick={handleRunTest}
          >
            开始并发测速
          </Button>
        </Col>
      </Row>

      {result ? (
        <>
          <Space size={8} wrap style={{ marginBottom: 10 }}>
            <Tag color="blue">总计实测：{result.total} 台</Tag>
            <Tag color="success">通过：{result.succeeded} 台</Tag>
            <Tag color={result.failed > 0 ? 'error' : 'default'}>失败：{result.failed} 台</Tag>
            <Tag className="pm-mono">总耗时：{result.durationMs} ms</Tag>
          </Space>
          <Table<API.ProxyTestResult>
            size="small"
            rowKey={(r, idx) => String(r.deviceId ?? idx)}
            dataSource={result.results || []}
            columns={columns}
            pagination={{ pageSize: 10, hideOnSinglePage: true }}
            scroll={{ x: 860, y: 360 }}
          />
        </>
      ) : (
        <Alert
          type="info"
          showIcon
          message={`将对已选 ${deviceIds.length} 台设备发起并发真实出口探测`}
          description="测速将依次验证本地端口监听、反向隧道转发、蜂窝公网出口 IP、运营商归属地与宿主机 IP 隔离性；测完后支持一键仅保留勾选通过设备或直接导出通过设备的代理配置。"
        />
      )}
    </WorkspaceModal>
  );
};

// ======================== 6. 批量生命周期（停用 / 恢复 / 永久删除） ========================

export interface BatchLifecycleModalProps {
  open: boolean;
  deviceIds: number[];
  initialAction?: 'disable' | 'reactivate' | 'permanent_delete';
  onClose: () => void;
  onSuccess: () => void;
}

export const BatchLifecycleModal: React.FC<BatchLifecycleModalProps> = ({
  open,
  deviceIds,
  initialAction = 'disable',
  onClose,
  onSuccess,
}) => {
  const [action, setAction] = useState<'disable' | 'reactivate' | 'permanent_delete'>(
    initialAction,
  );
  const [confirmText, setConfirmText] = useState('');
  const [submitting, setSubmitting] = useState(false);

  useEffect(() => {
    if (open) {
      setAction(initialAction);
      setConfirmText('');
    }
  }, [open, initialAction]);

  const isPermanent = action === 'permanent_delete';
  const canConfirm = !isPermanent || confirmText.trim() === 'DELETE';

  const handleSubmit = async () => {
    if (deviceIds.length === 0) return;
    if (isPermanent && confirmText.trim() !== 'DELETE') {
      message.error('永久删除必须完整键入 DELETE 进行二次确认');
      return;
    }
    setSubmitting(true);
    try {
      const res = await batchDeviceLifecycle({
        deviceIds,
        action,
        confirmText: isPermanent ? confirmText.trim() : undefined,
      });
      const actionLabel =
        action === 'disable'
          ? '批量停用'
          : action === 'reactivate'
          ? '批量恢复启用'
          : '批量永久删除';
      if (res?.skipped > 0 || (res?.errors && res.errors.length > 0)) {
        message.warning(
          `${actionLabel}完成：成功 ${res?.succeeded ?? 0} / ${res?.requested ?? deviceIds.length} 台，跳过 ${res?.skipped ?? 0} 台`,
        );
      } else {
        message.success(
          `${actionLabel}成功：共处理 ${res?.succeeded ?? deviceIds.length} 台设备`,
        );
      }
      onSuccess();
      onClose();
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <WorkspaceModal
      title={
        <Space size={8}>
          <DeleteOutlined style={{ color: isPermanent ? '#ef4444' : '#1677ff' }} />
          <span>批量设备生命周期管控（已选 {deviceIds.length} 台）</span>
        </Space>
      }
      open={open}
      onCancel={onClose}
      destroyOnClose
      defaultWidth="min(560px, 94vw)"
      allowFullscreen={false}
      okText={
        action === 'disable'
          ? `确认批量停用 (${deviceIds.length} 台)`
          : action === 'reactivate'
          ? `确认批量恢复 (${deviceIds.length} 台)`
          : `确认永久删除 (${deviceIds.length} 台)`
      }
      okButtonProps={{
        danger: isPermanent,
        disabled: !canConfirm,
      }}
      confirmLoading={submitting}
      onOk={handleSubmit}
    >
      <Radio.Group
        value={action}
        onChange={(e) => {
          setAction(e.target.value);
          setConfirmText('');
        }}
        style={{ display: 'flex', flexDirection: 'column', gap: 12, marginTop: 4 }}
      >
        <Radio value="disable">
          <b>批量停用（推荐）</b> — 停止专属代理端口并断开隧道，保留设备档案、历史流量与日志，随时可恢复
        </Radio>
        <Radio value="reactivate">
          <b>批量恢复启用</b> — 将已停用设备重新置为在役状态，并按策略恢复代理服务
        </Radio>
        <Radio value="permanent_delete">
          <span style={{ color: '#ef4444', fontWeight: 600 }}>批量永久删除（不可恢复）</span> —
          彻底清除设备记录、代理端口映射、历史日志与录屏文件
        </Radio>
      </Radio.Group>

      {isPermanent && (
        <div style={{ marginTop: 16 }}>
          <Alert
            type="error"
            showIcon
            style={{ marginBottom: 10 }}
            message={`高危操作二次确认：即将永久删除 ${deviceIds.length} 台设备及全部关联数据`}
            description="请在下方输入框完整键入 DELETE 以解锁确认按钮，该操作不可撤销。"
          />
          <Input
            placeholder="请输入 DELETE"
            value={confirmText}
            onChange={(e) => setConfirmText(e.target.value)}
            status={confirmText && confirmText.trim() !== 'DELETE' ? 'error' : undefined}
          />
        </div>
      )}
    </WorkspaceModal>
  );
};

// ======================== 7. 单机 / 批量实时推送剪贴板文本（零落库） ========================

const MAX_CLIPBOARD_BYTES = 65536;

export interface BatchClipboardPushModalProps {
  open: boolean;
  deviceIds: number[];
  singleDevice?: API.Device | null;
  onClose: () => void;
}

export const BatchClipboardPushModal: React.FC<BatchClipboardPushModalProps> = ({
  open,
  deviceIds,
  singleDevice,
  onClose,
}) => {
  const [text, setText] = useState('');
  const [sensitive, setSensitive] = useState(false);
  const [autoPaste, setAutoPaste] = useState(false);
  const [submitting, setSubmitting] = useState(false);

  useEffect(() => {
    if (open) {
      setText('');
      setSensitive(false);
      setAutoPaste(false);
    }
  }, [open, singleDevice?.id]);

  const byteLen = useMemo(() => {
    if (!text) return 0;
    try {
      return new TextEncoder().encode(text).length;
    } catch {
      return text.length * 3;
    }
  }, [text]);

  const isOverLimit = byteLen > MAX_CLIPBOARD_BYTES;
  const isSingle = Boolean(singleDevice);
  const targetCount = isSingle ? 1 : deviceIds.length;

  const handleSubmit = async () => {
    if (!text.trim()) {
      message.warning('请输入要推送的剪贴板文本内容');
      return;
    }
    if (isOverLimit) {
      message.error('剪贴板文本超出 64 KiB 限制，请精简后再推送');
      return;
    }
    setSubmitting(true);
    try {
      if (singleDevice) {
        await pushDeviceClipboard(singleDevice.id, {
          text,
          sensitive,
          autoPaste,
        });
        message.success(
          `已向「${singleDevice.name || `设备 #${singleDevice.id}`}」实时推送剪贴板文本${
            autoPaste ? '并尝试自动粘贴' : ''
          }`,
        );
      } else {
        if (deviceIds.length === 0) return;
        const res = await pushBatchDeviceClipboard({
          deviceIds,
          text,
          sensitive,
          autoPaste,
        });
        const skippedParts: string[] = [];
        if (res?.skippedOffline) skippedParts.push(`跳过离线 ${res.skippedOffline} 台`);
        if (res?.skippedForbidden) skippedParts.push(`跳过无权 ${res.skippedForbidden} 台`);
        const suffix = skippedParts.length > 0 ? `（${skippedParts.join('，')}）` : '';
        if ((res?.dispatched ?? 0) > 0) {
          message.success(`剪贴板推送完成：已实时直传 ${res.dispatched} 台在线设备${suffix}`);
        } else {
          message.warning(`未命中可推送的在线设备${suffix}`);
        }
      }
      onClose();
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <WorkspaceModal
      title={
        <Space size={8}>
          <CopyOutlined style={{ color: '#1677ff' }} />
          <span>
            {isSingle
              ? `推送剪贴板文本 — ${singleDevice?.name || `设备 #${singleDevice?.id}`}`
              : `批量推送剪贴板文本（已选 ${targetCount} 台）`}
          </span>
        </Space>
      }
      subtitle="仅内存实时直传在线设备，绝不入库保存"
      open={open}
      onCancel={onClose}
      destroyOnClose
      defaultWidth="min(600px, 94vw)"
      allowFullscreen={false}
      okText={isSingle ? '立即实时推送' : `立即推送至在线设备 (${targetCount} 台)`}
      okButtonProps={{
        disabled: !text.trim() || isOverLimit || (!isSingle && deviceIds.length === 0),
      }}
      confirmLoading={submitting}
      onOk={handleSubmit}
    >
      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 14 }}
        message="零落库隐私边界保障"
        description="剪贴板文本全程仅通过内存反向隧道实时直传当前在线设备，绝不入库保存至指令队列或审计日志（审计仅记录字符长度与操作时间）；离线设备将被自动跳过。"
      />

      <Form layout="vertical">
        <Form.Item
          label={
            <Space size={8}>
              <span>剪贴板正文内容</span>
              <Typography.Text
                type={isOverLimit ? 'danger' : 'secondary'}
                style={{ fontSize: 12 }}
                className="pm-mono"
              >
                {text.length} 字 · {formatBytes(byteLen)} / 64 KB
              </Typography.Text>
            </Space>
          }
          validateStatus={isOverLimit ? 'error' : undefined}
          help={isOverLimit ? '正文超过 64 KiB 上限，请缩短内容' : undefined}
          style={{ marginBottom: 14 }}
        >
          <Input.TextArea
            rows={5}
            value={text}
            onChange={(e) => setText(e.target.value)}
            placeholder="粘贴或输入推广链接、客服话术、验证码、账号文案等（支持多行、中文与 Emoji）..."
            autoFocus
          />
        </Form.Item>

        <Row gutter={[16, 10]}>
          <Col xs={24} sm={12}>
            <div
              style={{
                border: '1px solid #e2e8f0',
                borderRadius: 8,
                padding: '10px 12px',
                background: '#f8fafc',
                display: 'flex',
                justifyContent: 'space-between',
                alignItems: 'center',
                gap: 10,
              }}
            >
              <div style={{ minWidth: 0 }}>
                <div style={{ fontWeight: 500, fontSize: 13 }}>隐藏明文预览</div>
                <div style={{ fontSize: 11.5, color: '#64748b' }}>
                  Android 13+ 屏蔽系统底部明文浮窗
                </div>
              </div>
              <Switch checked={sensitive} onChange={setSensitive} />
            </div>
          </Col>

          <Col xs={24} sm={12}>
            <div
              style={{
                border: '1px solid #e2e8f0',
                borderRadius: 8,
                padding: '10px 12px',
                background: '#f8fafc',
                display: 'flex',
                justifyContent: 'space-between',
                alignItems: 'center',
                gap: 10,
              }}
            >
              <div style={{ minWidth: 0 }}>
                <div style={{ fontWeight: 500, fontSize: 13 }}>自动尝试粘贴</div>
                <div style={{ fontSize: 11.5, color: '#64748b' }}>
                  同时尝试自动粘贴到当前输入框
                </div>
              </div>
              <Switch checked={autoPaste} onChange={setAutoPaste} />
            </div>
          </Col>
        </Row>
      </Form>
    </WorkspaceModal>
  );
};
