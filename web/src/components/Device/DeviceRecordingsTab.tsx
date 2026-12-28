import {
  CheckCircleOutlined,
  CloseCircleOutlined,
  CloudUploadOutlined,
  DeleteOutlined,
  DownloadOutlined,
  PlayCircleOutlined,
  ReloadOutlined,
  StopOutlined,
  SyncOutlined,
  VideoCameraOutlined,
} from '@ant-design/icons';
import { ProCard } from '@ant-design/pro-components';
import { useAccess } from '@umijs/max';
import {
  Alert,
  Button,
  Descriptions,
  Modal,
  Select,
  Space,
  Table,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { formatRecordDuration } from '@/hooks/useCanvasRecorder';
import { apiGet } from '@/services/api';
import {
  buildDeviceRecordingStreamUrl,
  deleteDeviceRecording,
  listDeviceRecordings,
  startDeviceRecording,
  stopDeviceRecording,
  syncDeviceRecordingCloud,
} from '@/services/device';
import { formatBytes, formatTime } from '@/utils/format';

export interface DeviceRecordingsTabProps {
  deviceId: number | string;
  device?: API.Device | null;
}

const DURATION_OPTIONS = [
  { label: '15 秒', value: 15 },
  { label: '30 秒', value: 30 },
  { label: '60 秒 (默认)', value: 60 },
  { label: '3 分钟 (180秒)', value: 180 },
  { label: '5 分钟 (上限)', value: 300 },
];

const RESOLUTION_OPTIONS = [
  { label: '540p 省流', value: 540 },
  { label: '720p 高清', value: 720 },
  { label: '1080p 超清', value: 1080 },
];

const TRIGGER_SOURCE_LABEL: Record<string, string> = {
  console: '远程控制台',
  detail: '设备详情',
  api: '开放接口',
  schedule: '定时任务',
};

function renderStatusTag(rec: API.DeviceRecording) {
  switch (rec.status) {
    case 'pending':
      return (
        <Tag icon={<SyncOutlined spin />} color="default" style={{ marginInlineEnd: 0 }}>
          等待响应
        </Tag>
      );
    case 'recording':
      return (
        <Tag
          color="error"
          style={{
            marginInlineEnd: 0,
            display: 'inline-flex',
            alignItems: 'center',
            gap: 5,
          }}
        >
          <span className="pm-rec-dot" style={{ width: 6, height: 6 }} />
          <span>录制中</span>
        </Tag>
      );
    case 'uploading':
      return (
        <Tag icon={<CloudUploadOutlined />} color="processing" style={{ marginInlineEnd: 0 }}>
          MP4 回传中
        </Tag>
      );
    case 'ready':
      return (
        <Tag icon={<CheckCircleOutlined />} color="success" style={{ marginInlineEnd: 0 }}>
          已就绪
        </Tag>
      );
    case 'failed':
      return (
        <Tooltip title={rec.errorMessage || '录制失败'}>
          <Tag icon={<CloseCircleOutlined />} color="warning" style={{ marginInlineEnd: 0 }}>
            失败
          </Tag>
        </Tooltip>
      );
    default:
      return <Tag style={{ marginInlineEnd: 0 }}>{rec.status || '-'}</Tag>;
  }
}

function renderCloudTag(rec: API.DeviceRecording) {
  switch (rec.cloudSyncStatus) {
    case 'synced':
      return (
        <Tooltip title={rec.cloudObjectKey || '已同步至 OSS/R2 云存储'}>
          <Tag color="cyan" style={{ marginInlineEnd: 0 }}>
            已同步云端
          </Tag>
        </Tooltip>
      );
    case 'uploading':
      return (
        <Tag icon={<SyncOutlined spin />} color="processing" style={{ marginInlineEnd: 0 }}>
          云端同步中
        </Tag>
      );
    case 'failed':
      return (
        <Tooltip title={rec.cloudSyncError || '云存储同步失败'}>
          <Tag color="error" style={{ marginInlineEnd: 0 }}>
            同步失败
          </Tag>
        </Tooltip>
      );
    default:
      return (
        <Tag color="default" style={{ marginInlineEnd: 0 }}>
          仅本地
        </Tag>
      );
  }
}

const DeviceRecordingsTab: React.FC<DeviceRecordingsTabProps> = ({ deviceId, device }) => {
  const access = useAccess();
  const canControl = access.canAny('device:accessibility:control', 'device:command');
  const canSyncCloud = access.canAny('device:command', 'ota:push');
  const canDelete = access.canAny('device:delete', 'device:command');

  const [loading, setLoading] = useState(false);
  const [list, setList] = useState<API.DeviceRecording[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(10);
  const [activeRecording, setActiveRecording] = useState<API.DeviceRecording | null>(null);

  const [durationSec, setDurationSec] = useState<number>(60);
  const [maxWidth, setMaxWidth] = useState<number>(720);
  const [starting, setStarting] = useState(false);
  const [stopping, setStopping] = useState(false);
  const [syncingId, setSyncingId] = useState<number | null>(null);

  // null = 未知（如无 ota:view 权限），true/false = 明确获知 OSS/R2 是否启用
  const [cloudEnabled, setCloudEnabled] = useState<boolean | null>(null);

  const [previewRec, setPreviewRec] = useState<API.DeviceRecording | null>(null);
  const [useLocalSource, setUseLocalSource] = useState(false);
  const [videoLoadErr, setVideoLoadErr] = useState('');

  const pageRef = useRef(page);
  const pageSizeRef = useRef(pageSize);
  pageRef.current = page;
  pageSizeRef.current = pageSize;

  const loadList = useCallback(
    async (opts?: { page?: number; pageSize?: number; silent?: boolean }) => {
      if (!deviceId) return;
      const targetPage = opts?.page ?? pageRef.current;
      const targetPageSize = opts?.pageSize ?? pageSizeRef.current;
      if (!opts?.silent) setLoading(true);
      try {
        const res = await listDeviceRecordings(
          deviceId,
          { page: targetPage, pageSize: targetPageSize },
          { silent: opts?.silent },
        );
        const rows = Array.isArray(res?.list) ? [...res.list] : [];
        // 兜底保证按 ID 倒序展示（最新数据排在最前）
        rows.sort((a, b) => (b.id || 0) - (a.id || 0));
        setList(rows);
        setTotal(typeof res?.total === 'number' ? res.total : rows.length);
        setActiveRecording(res?.activeRecording ?? null);
      } catch {
        // silent or apiRequest already notified
      } finally {
        if (!opts?.silent) setLoading(false);
      }
    },
    [deviceId],
  );

  useEffect(() => {
    setPage(1);
    loadList({ page: 1 });
  }, [deviceId, loadList]);

  useEffect(() => {
    if (!access.canViewOta) {
      setCloudEnabled(null);
      return;
    }
    apiGet<API.OtaStorageConfig>('/api/v1/ota/storage-config', undefined, { silent: true })
      .then((cfg) => {
        setCloudEnabled(Boolean(cfg?.enabled));
      })
      .catch(() => {
        setCloudEnabled(null);
      });
  }, [access.canViewOta]);

  const hasInFlightTask = useMemo(() => {
    if (
      activeRecording &&
      ['pending', 'recording', 'uploading'].includes(activeRecording.status)
    ) {
      return true;
    }
    return list.some(
      (r) =>
        ['pending', 'recording', 'uploading'].includes(r.status) ||
        r.cloudSyncStatus === 'uploading',
    );
  }, [activeRecording, list]);

  useEffect(() => {
    if (!hasInFlightTask) return;
    const timer = window.setInterval(() => {
      loadList({ silent: true });
    }, 3000);
    return () => window.clearInterval(timer);
  }, [hasInFlightTask, loadList]);

  const handleStart = async () => {
    if (!deviceId) return;
    setStarting(true);
    try {
      const rec = await startDeviceRecording(deviceId, {
        durationSec,
        maxWidth,
        maxFps: 24,
        bitrateKbps: maxWidth >= 1080 ? 3000 : maxWidth <= 540 ? 1500 : 2000,
        triggerSource: 'detail',
      });
      setActiveRecording(rec);
      message.success(`已向设备下发手机后台录屏指令（目标 ${durationSec} 秒）`);
      setPage(1);
      await loadList({ page: 1, silent: true });
    } finally {
      setStarting(false);
    }
  };

  const handleStop = async (recordingUid?: string) => {
    if (!deviceId) return;
    setStopping(true);
    try {
      await stopDeviceRecording(deviceId, recordingUid);
      message.success('已发送提前停止指令，手机封装完成后将自动回传 MP4');
      await loadList({ silent: true });
    } finally {
      setStopping(false);
    }
  };

  const handleSyncCloud = async (rec: API.DeviceRecording) => {
    setSyncingId(rec.id);
    try {
      await syncDeviceRecordingCloud(deviceId, rec.id);
      message.success('已发起云存储同步');
      await loadList({ silent: true });
    } finally {
      setSyncingId(null);
    }
  };

  const handleDelete = (rec: API.DeviceRecording) => {
    Modal.confirm({
      title: `确认永久删除录屏档案 #${rec.id}？`,
      content: (
        <div style={{ fontSize: 12.5 }}>
          <div>将永久删除该条记录与服务端本地 MP4 文件（若已同步云存储且开启远端清理也会同步删除），删除后不可恢复。</div>
          <div style={{ marginTop: 6, color: '#64748b' }}>
            录制时间：{formatTime(rec.createdAt)} · 体积：{formatBytes(rec.fileSize)}
          </div>
        </div>
      ),
      okText: '确认删除',
      okButtonProps: { danger: true },
      cancelText: '取消',
      onOk: async () => {
        await deleteDeviceRecording(deviceId, rec.id);
        message.success('录屏档案已删除');
        await loadList();
      },
    });
  };

  const openPreview = (rec: API.DeviceRecording) => {
    setUseLocalSource(false);
    setVideoLoadErr('');
    setPreviewRec(rec);
  };

  const triggerDownload = (rec: API.DeviceRecording) => {
    const url = buildDeviceRecordingStreamUrl(deviceId, rec.id, true);
    const a = document.createElement('a');
    a.href = url;
    a.download = rec.fileName || `device_${deviceId}_rec_${rec.id}.mp4`;
    a.style.display = 'none';
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
  };

  const isOnline = device ? Boolean(device.isOnline) : true;
  const activeBusy = Boolean(
    activeRecording && ['pending', 'recording', 'uploading'].includes(activeRecording.status),
  );

  const columns: ColumnsType<API.DeviceRecording> = [
    {
      title: 'ID',
      dataIndex: 'id',
      width: 68,
      render: (v) => <span className="pm-mono">#{v}</span>,
    },
    {
      title: '录制时间',
      dataIndex: 'createdAt',
      width: 168,
      render: (_, row) => (
        <div>
          <div>{formatTime(row.startedAt || row.createdAt)}</div>
          {row.finishedAt && (
            <div style={{ fontSize: 11, color: '#94a3b8' }}>
              完成：{formatTime(row.finishedAt, 'HH:mm:ss')}
            </div>
          )}
        </div>
      ),
    },
    {
      title: '状态',
      dataIndex: 'status',
      width: 130,
      render: (_, row) => (
        <div>
          {renderStatusTag(row)}
          {row.status === 'failed' && row.errorMessage && (
            <Typography.Text
              type="danger"
              ellipsis={{ tooltip: row.errorMessage }}
              style={{ display: 'block', maxWidth: 160, fontSize: 11, marginTop: 2 }}
            >
              {row.errorMessage}
            </Typography.Text>
          )}
        </div>
      ),
    },
    {
      title: '时长',
      dataIndex: 'durationSec',
      width: 116,
      render: (_, row) => (
        <span className="pm-mono">
          {row.durationSec > 0 ? formatRecordDuration(row.durationSec) : '--:--'}
          {row.targetDurationSec > 0 && (
            <span style={{ color: '#94a3b8', fontSize: 11 }}>
              {' '}
              / {formatRecordDuration(row.targetDurationSec)}
            </span>
          )}
        </span>
      ),
    },
    {
      title: '分辨率 / 码率',
      key: 'resolution',
      width: 138,
      render: (_, row) =>
        row.width > 0 && row.height > 0 ? (
          <div style={{ fontSize: 12 }}>
            <span className="pm-mono">
              {row.width}×{row.height}
            </span>
            {row.bitrateKbps > 0 && (
              <div style={{ color: '#94a3b8', fontSize: 11 }}>
                {(row.bitrateKbps / 1000).toFixed(1)} Mbps
              </div>
            )}
          </div>
        ) : (
          '-'
        ),
    },
    {
      title: '体积',
      dataIndex: 'fileSize',
      width: 96,
      render: (v) => (
        <span className="pm-mono">{v && v > 0 ? formatBytes(v) : '-'}</span>
      ),
    },
    {
      title: '云存储',
      dataIndex: 'cloudSyncStatus',
      width: 110,
      render: (_, row) => renderCloudTag(row),
    },
    {
      title: '触发人 / 来源',
      key: 'creator',
      width: 130,
      render: (_, row) => (
        <div style={{ fontSize: 12 }}>
          <div>{row.createdBy || '-'}</div>
          <div style={{ color: '#94a3b8', fontSize: 11 }}>
            {TRIGGER_SOURCE_LABEL[row.triggerSource || ''] || row.triggerSource || '-'}
          </div>
        </div>
      ),
    },
    {
      title: '操作',
      key: 'actions',
      fixed: 'right',
      width: 240,
      render: (_, row) => {
        const isReady = row.status === 'ready';
        const showSync =
          canSyncCloud &&
          isReady &&
          cloudEnabled !== false &&
          row.cloudSyncStatus !== 'synced' &&
          row.cloudSyncStatus !== 'uploading';

        return (
          <Space size={4} wrap>
            <Button
              type="link"
              size="small"
              style={{ padding: '0 4px' }}
              icon={<PlayCircleOutlined />}
              disabled={!isReady}
              onClick={() => openPreview(row)}
            >
              播放
            </Button>
            <Button
              type="link"
              size="small"
              style={{ padding: '0 4px' }}
              icon={<DownloadOutlined />}
              disabled={!isReady}
              onClick={() => triggerDownload(row)}
            >
              下载
            </Button>
            {showSync && (
              <Button
                type="link"
                size="small"
                style={{ padding: '0 4px' }}
                icon={<CloudUploadOutlined />}
                loading={syncingId === row.id}
                onClick={() => handleSyncCloud(row)}
              >
                同步云端
              </Button>
            )}
            {canDelete && (
              <Button
                type="link"
                size="small"
                danger
                style={{ padding: '0 4px' }}
                icon={<DeleteOutlined />}
                onClick={() => handleDelete(row)}
              >
                删除
              </Button>
            )}
          </Space>
        );
      },
    },
  ];

  const previewVideoUrl = previewRec
    ? buildDeviceRecordingStreamUrl(
        deviceId,
        previewRec.id,
        false,
        useLocalSource ? 'local' : undefined,
      )
    : '';

  return (
    <ProCard
      title={
        <Space wrap size={8}>
          <VideoCameraOutlined style={{ color: '#2563eb' }} />
          <span>手机端原生后台录屏档案</span>
          {hasInFlightTask && (
            <Tag icon={<SyncOutlined spin />} color="processing" style={{ marginInlineEnd: 0 }}>
              自动轮询中 (3s)
            </Tag>
          )}
        </Space>
      }
      bordered
      headStyle={{ flexWrap: 'wrap', gap: 8 }}
      extra={
        <Space wrap size={8}>
          {canControl && (
            <>
              <Select
                size="small"
                style={{ width: 126 }}
                value={durationSec}
                onChange={setDurationSec}
                disabled={activeBusy || starting}
                options={DURATION_OPTIONS}
              />
              <Select
                size="small"
                style={{ width: 108 }}
                value={maxWidth}
                onChange={setMaxWidth}
                disabled={activeBusy || starting}
                options={RESOLUTION_OPTIONS}
              />
              <Tooltip
                title={
                  !isOnline
                    ? '设备当前离线，无法下发后台录屏指令'
                    : activeBusy
                    ? '当前已有进行中的后台录屏任务，请先等待完成或提前停止'
                    : '无需打开远程桌面，手机端硬件 H.264 封装 MP4 后自动回传并清理本机临时文件'
                }
              >
                <Button
                  size="small"
                  type="primary"
                  icon={<VideoCameraOutlined />}
                  loading={starting}
                  disabled={!isOnline || activeBusy}
                  onClick={handleStart}
                >
                  发起手机后台录屏
                </Button>
              </Tooltip>
            </>
          )}
          <Button
            size="small"
            icon={<ReloadOutlined />}
            loading={loading}
            onClick={() => loadList()}
          >
            刷新
          </Button>
        </Space>
      }
    >
      {activeRecording && activeBusy && (
        <Alert
          type={activeRecording.status === 'uploading' ? 'info' : 'error'}
          showIcon
          style={{ marginBottom: 12 }}
          message={
            <Space wrap size={8}>
              {activeRecording.status === 'recording' && <span className="pm-rec-dot" />}
              <span>
                {activeRecording.status === 'pending'
                  ? `已下发后台录屏指令（目标 ${formatRecordDuration(activeRecording.targetDurationSec)}），等待手机启动录制...`
                  : activeRecording.status === 'recording'
                  ? `手机正在后台原生录屏中（目标上限 ${formatRecordDuration(activeRecording.targetDurationSec)}）`
                  : '手机录制完成，正在将 MP4 文件回传至服务端归档...'}
              </span>
            </Space>
          }
          description={
            <span style={{ fontSize: 12 }}>
              关掉当前页面或弱网波动不影响手机端本地硬件编码录屏；回传完成后手机端临时 MP4 会立即自动清理。
            </span>
          }
          action={
            canControl &&
            (activeRecording.status === 'pending' || activeRecording.status === 'recording') ? (
              <Button
                size="small"
                danger
                icon={<StopOutlined />}
                loading={stopping}
                onClick={() => handleStop(activeRecording.recordingUid)}
              >
                提前停止并回传
              </Button>
            ) : undefined
          }
        />
      )}

      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 12 }}
        message="双模录屏说明：后台原生录屏单次上限 5 分钟（50 MiB 保护），默认走 WiFi/系统网络回传归档，服务端默认保留 7 天自动清理（支持联动 OSS/R2 云存储）。"
      />

      <Table<API.DeviceRecording>
        rowKey="id"
        loading={loading}
        dataSource={list}
        columns={columns}
        size="small"
        scroll={{ x: 'max-content' }}
        pagination={{
          current: page,
          pageSize,
          total,
          showSizeChanger: true,
          showTotal: (t) => `共 ${t} 条录屏档案`,
          onChange: (nextPage, nextSize) => {
            setPage(nextPage);
            setPageSize(nextSize);
            loadList({ page: nextPage, pageSize: nextSize });
          },
        }}
      />

      <Modal
        open={Boolean(previewRec)}
        onCancel={() => {
          setPreviewRec(null);
          setVideoLoadErr('');
          setUseLocalSource(false);
        }}
        destroyOnClose
        centered
        width="min(760px, 94vw)"
        title={
          <Space size={8} wrap>
            <PlayCircleOutlined style={{ color: '#1677ff' }} />
            <span>录屏在线回放 #{previewRec?.id}</span>
            {previewRec?.width && previewRec?.height ? (
              <Tag color="blue" style={{ marginInlineEnd: 0 }}>
                {previewRec.width}×{previewRec.height}
              </Tag>
            ) : null}
            {previewRec?.durationSec ? (
              <Tag style={{ marginInlineEnd: 0 }}>
                {formatRecordDuration(previewRec.durationSec)}
              </Tag>
            ) : null}
          </Space>
        }
        footer={
          previewRec ? (
            <Space wrap>
              {previewRec.cloudSyncStatus === 'synced' && !useLocalSource && (
                <Button
                  size="small"
                  onClick={() => {
                    setVideoLoadErr('');
                    setUseLocalSource(true);
                  }}
                >
                  切换服务端本地源播放
                </Button>
              )}
              <Button
                type="primary"
                icon={<DownloadOutlined />}
                onClick={() => triggerDownload(previewRec)}
              >
                下载 MP4
              </Button>
              <Button onClick={() => setPreviewRec(null)}>关闭</Button>
            </Space>
          ) : null
        }
      >
        {previewRec && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
            {videoLoadErr && (
              <Alert
                type="warning"
                showIcon
                message={videoLoadErr}
                action={
                  !useLocalSource ? (
                    <Button
                      size="small"
                      onClick={() => {
                        setVideoLoadErr('');
                        setUseLocalSource(true);
                      }}
                    >
                      改用本地源重试
                    </Button>
                  ) : undefined
                }
              />
            )}

            <div
              style={{
                background: '#0b0f19',
                borderRadius: 10,
                padding: 8,
                display: 'flex',
                justifyContent: 'center',
                alignItems: 'center',
              }}
            >
              <video
                key={previewVideoUrl}
                src={previewVideoUrl}
                controls
                playsInline
                preload="metadata"
                onError={() => {
                  setVideoLoadErr(
                    useLocalSource
                      ? '视频加载失败，文件可能已被过期清理或浏览器不支持该编码格式，可尝试直接下载 MP4。'
                      : '视频加载异常（若云存储跨域或外链失效，可点击右侧切换服务端本地源重试）。',
                  );
                }}
                style={{
                  width: '100%',
                  maxHeight: '62dvh',
                  borderRadius: 6,
                  background: '#000',
                  outline: 'none',
                }}
              />
            </div>

            <Descriptions size="small" column={{ xs: 1, sm: 2, md: 3 }} bordered>
              <Descriptions.Item label="录制时间">
                {formatTime(previewRec.startedAt || previewRec.createdAt)}
              </Descriptions.Item>
              <Descriptions.Item label="视频时长">
                {formatRecordDuration(previewRec.durationSec)}
              </Descriptions.Item>
              <Descriptions.Item label="文件大小">
                {formatBytes(previewRec.fileSize)}
              </Descriptions.Item>
              <Descriptions.Item label="分辨率 / 码率">
                {previewRec.width > 0 && previewRec.height > 0
                  ? `${previewRec.width}×${previewRec.height}`
                  : '-'}
                {previewRec.bitrateKbps > 0
                  ? ` · ${(previewRec.bitrateKbps / 1000).toFixed(1)} Mbps`
                  : ''}
              </Descriptions.Item>
              <Descriptions.Item label="触发人">
                {previewRec.createdBy || '-'}
              </Descriptions.Item>
              <Descriptions.Item label="云存储状态">
                {renderCloudTag(previewRec)}
              </Descriptions.Item>
              {previewRec.sha256 && (
                <Descriptions.Item label="SHA-256" span={3}>
                  <span className="pm-mono" style={{ fontSize: 11, wordBreak: 'break-all' }}>
                    {previewRec.sha256}
                  </span>
                </Descriptions.Item>
              )}
            </Descriptions>
          </div>
        )}
      </Modal>
    </ProCard>
  );
};

export default DeviceRecordingsTab;
