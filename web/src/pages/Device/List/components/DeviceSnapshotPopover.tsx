import {
  CameraOutlined,
  DesktopOutlined,
  PictureOutlined,
  ReloadOutlined,
} from '@ant-design/icons';
import { Button, Popover, Space, Spin, Tooltip, Typography, message } from 'antd';
import React, { useEffect, useRef, useState } from 'react';
import { buildDeviceSnapshotUrl, captureDeviceSnapshot } from '@/services/device';
import { formatRelativeTime } from '@/utils/format';

export interface DeviceSnapshotPopoverProps {
  device: API.Device;
  canRemoteControl?: boolean;
  canCapture?: boolean;
  onOpenRemote?: (deviceId: number) => void;
  onCaptured?: (deviceId: number) => void;
}

const DeviceSnapshotPopover: React.FC<DeviceSnapshotPopoverProps> = ({
  device,
  canRemoteControl = false,
  canCapture = true,
  onOpenRemote,
  onCaptured,
}) => {
  const [open, setOpen] = useState(false);
  const [capturing, setCapturing] = useState(false);
  const [bustKey, setBustKey] = useState<number>(() => Date.now());
  const [localHasSnapshot, setLocalHasSnapshot] = useState<boolean>(Boolean(device.hasSnapshot));
  const [localSnapshotAt, setLocalSnapshotAt] = useState<string | undefined>(device.snapshotAt);
  const [imgError, setImgError] = useState(false);
  const [retryCount, setRetryCount] = useState(0);
  const timerRef = useRef<number | null>(null);

  useEffect(() => {
    setLocalHasSnapshot(Boolean(device.hasSnapshot));
    setLocalSnapshotAt(device.snapshotAt);
    if (device.hasSnapshot) {
      setImgError(false);
    }
  }, [device.id, device.hasSnapshot, device.snapshotAt]);

  useEffect(() => {
    return () => {
      if (timerRef.current != null) {
        window.clearTimeout(timerRef.current);
      }
    };
  }, []);

  const hasSnap = localHasSnapshot;
  const effectiveSnapshotAt = localSnapshotAt || device.snapshotAt;

  const triggerCapture = async (autoOpenPreview: boolean) => {
    if (!device.isOnline) {
      message.warning('设备当前离线，无法抓拍新画面');
      return;
    }
    if (!canCapture) {
      message.warning('当前账号缺少设备抓拍指令权限');
      return;
    }
    setCapturing(true);
    try {
      await captureDeviceSnapshot(device.id, { maxWidth: 360, quality: 55 });
      message.success(`已向「${device.name || `设备 #${device.id}`}」下发低流量抓拍指令`);
      if (timerRef.current != null) {
        window.clearTimeout(timerRef.current);
      }
      timerRef.current = window.setTimeout(() => {
        setLocalHasSnapshot(true);
        setLocalSnapshotAt(new Date().toISOString());
        setImgError(false);
        setRetryCount(0);
        setBustKey(Date.now());
        if (autoOpenPreview) {
          setOpen(true);
        }
        onCaptured?.(device.id);
      }, 1500);
    } finally {
      setCapturing(false);
    }
  };

  const handleImageError = () => {
    if (retryCount < 1) {
      setRetryCount((c) => c + 1);
      timerRef.current = window.setTimeout(() => {
        setBustKey(Date.now());
      }, 1500);
      return;
    }
    setImgError(true);
  };

  if (!hasSnap) {
    const tip = device.isOnline
      ? '暂无屏幕快照，点击立即抓拍低流量画面'
      : '暂无屏幕快照（设备离线无法抓拍）';

    return (
      <Tooltip title={tip}>
        <button
          type="button"
          className="pm-row-icon-btn"
          disabled={!device.isOnline || capturing || !canCapture}
          aria-label={`${device.name || `设备 ${device.id}`} ${tip}`}
          onClick={(e) => {
            e.stopPropagation();
            triggerCapture(true);
          }}
        >
          {capturing ? (
            <Spin size="small" />
          ) : (
            <CameraOutlined style={{ fontSize: 13 }} aria-hidden="true" />
          )}
        </button>
      </Tooltip>
    );
  }

  const snapshotUrl = buildDeviceSnapshotUrl(
    {
      ...device,
      hasSnapshot: true,
      snapshotAt: effectiveSnapshotAt,
      snapshotUrl: `/api/v1/devices/${device.id}/snapshot`,
    },
    bustKey,
  );

  const popoverContent = (
    <div style={{ width: 192 }} onClick={(e) => e.stopPropagation()}>
      <div
        style={{
          width: 176,
          aspectRatio: '9 / 19.5',
          margin: '0 auto',
          borderRadius: 14,
          padding: 4,
          background: 'linear-gradient(145deg, #334155 0%, #0f172a 100%)',
          boxShadow: '0 8px 20px rgba(15, 23, 42, 0.22)',
          overflow: 'hidden',
        }}
      >
        <div
          style={{
            width: '100%',
            height: '100%',
            borderRadius: 10,
            overflow: 'hidden',
            background: '#0b1120',
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'center',
            position: 'relative',
          }}
        >
          {imgError ? (
            <div style={{ padding: 12, textAlign: 'center', color: '#94a3b8', fontSize: 12 }}>
              <div>画面尚未上传或已过期</div>
              <Button
                size="small"
                type="link"
                style={{ marginTop: 4 }}
                onClick={() => {
                  setImgError(false);
                  setRetryCount(0);
                  setBustKey(Date.now());
                }}
              >
                重试加载
              </Button>
            </div>
          ) : (
            <img
              src={snapshotUrl}
              alt={`${device.name || `设备 #${device.id}`} 屏幕快照`}
              style={{
                width: '100%',
                height: '100%',
                objectFit: 'cover',
                display: 'block',
              }}
              onError={handleImageError}
            />
          )}
        </div>
      </div>

      <div
        style={{
          marginTop: 8,
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          fontSize: 11,
          color: '#64748b',
        }}
      >
        <span>抓拍时间</span>
        <Tooltip title={effectiveSnapshotAt || '-'}>
          <span>{formatRelativeTime(effectiveSnapshotAt)}</span>
        </Tooltip>
      </div>

      <Space size={6} style={{ marginTop: 8, width: '100%', justifyContent: 'space-between' }}>
        <Button
          size="small"
          icon={<ReloadOutlined />}
          loading={capturing}
          disabled={!device.isOnline || !canCapture}
          onClick={() => triggerCapture(false)}
          style={{ flex: 1 }}
        >
          重新抓拍
        </Button>
        {canRemoteControl && onOpenRemote && (
          <Button
            size="small"
            type="primary"
            icon={<DesktopOutlined />}
            onClick={() => {
              setOpen(false);
              onOpenRemote(device.id);
            }}
            style={{ flex: 1 }}
          >
            打开远控
          </Button>
        )}
      </Space>
    </div>
  );

  return (
    <Popover
      open={open}
      onOpenChange={setOpen}
      trigger={['hover', 'click']}
      placement="right"
      destroyTooltipOnHide
      title={
        <Space size={6}>
          <PictureOutlined style={{ color: '#0284c7' }} />
          <Typography.Text strong ellipsis style={{ maxWidth: 150, fontSize: 12.5 }}>
            {device.name || `设备 #${device.id}`}
          </Typography.Text>
        </Space>
      }
      content={popoverContent}
    >
      <button
        type="button"
        className="pm-row-icon-btn has-snapshot"
        aria-label={`预览 ${device.name || `设备 ${device.id}`} 屏幕快照`}
        onClick={(e) => {
          e.stopPropagation();
          setOpen((v) => !v);
        }}
      >
        <PictureOutlined style={{ fontSize: 13 }} aria-hidden="true" />
      </button>
    </Popover>
  );
};

export default DeviceSnapshotPopover;
