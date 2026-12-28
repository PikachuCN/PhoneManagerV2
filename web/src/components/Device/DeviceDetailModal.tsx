import {
  BellOutlined,
  DesktopOutlined,
  EnvironmentOutlined,
  ExportOutlined,
  FileTextOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
  StopOutlined,
} from '@ant-design/icons';
import { useAccess } from '@umijs/max';
import { Badge, Button, Space, Tag, Tooltip, message } from 'antd';
import React, { useCallback, useEffect, useState } from 'react';
import WorkspaceModal from '@/components/Layout/WorkspaceModal';
import { sendDeviceCommand } from '@/services/device';
import { formatRelativeTime } from '@/utils/format';
import DeviceDetailContent from './DeviceDetailContent';
import OsBadge from './OsBadge';
import type { RemoteOpenOptions } from './RemoteConsoleContent';

export interface DeviceDetailModalProps {
  deviceId: number | string | null;
  open: boolean;
  initialTab?: string;
  onClose: () => void;
  onOpenRemote?: (deviceId: number | string, options?: RemoteOpenOptions) => void;
  onDeviceLoaded?: (device: API.Device) => void;
  onUpdated?: () => void;
}

const DeviceDetailModal: React.FC<DeviceDetailModalProps> = ({
  deviceId,
  open,
  initialTab = 'overview',
  onClose,
  onOpenRemote,
  onDeviceLoaded,
  onUpdated,
}) => {
  const access = useAccess();
  const [device, setDevice] = useState<API.Device | null>(null);
  const [activeTab, setActiveTab] = useState(initialTab || 'overview');
  const [refreshKey, setRefreshKey] = useState(0);

  useEffect(() => {
    if (!open) {
      return;
    }
    setDevice(null);
  }, [open, deviceId]);

  useEffect(() => {
    if (!open) {
      return;
    }
    setActiveTab(initialTab || 'overview');
  }, [open, deviceId, initialTab]);

  const handleDeviceLoaded = useCallback(
    (dev: API.Device) => {
      setDevice(dev);
      onDeviceLoaded?.(dev);
    },
    [onDeviceLoaded],
  );

  const sendCmd = async (cmd: string, label: string) => {
    if (!deviceId) return;
    await sendDeviceCommand(deviceId, cmd);
    message.success(`已下发「${label}」指令`);
  };

  return (
    <WorkspaceModal
      open={open && deviceId != null}
      onCancel={onClose}
      footer={null}
      destroyOnClose
      defaultWidth="min(1260px, 94vw)"
      allowFullscreen
      title={
        <Space size={8} wrap>
          <Badge status={device?.isOnline ? 'success' : 'default'} />
          <span style={{ fontWeight: 600, fontSize: 16 }}>
            {device?.name || `设备 #${deviceId ?? ''}`}
          </span>
          {device && (
            <OsBadge
              size="sm"
              osName={device.osName}
              osVersion={device.osVersion}
              osBuild={device.osBuild}
              androidVersion={device.androidVersion}
              sdkInt={device.sdkInt}
            />
          )}
          {device?.isEnterpriseMode ? (
            <Tag color="purple" icon={<SafetyCertificateOutlined />} style={{ marginInlineEnd: 0 }}>
              企业专机 (DO)
            </Tag>
          ) : (
            <Tag style={{ marginInlineEnd: 0 }}>标准托管</Tag>
          )}
          {device?.cellularReady && (
            <Tag color="cyan" style={{ marginInlineEnd: 0 }}>
              4G/5G 代理就绪
            </Tag>
          )}
          {(device?.assetCode || device?.mcmsAssetCode) && (
            <Tag color="geekblue" className="pm-mono" style={{ marginInlineEnd: 0 }}>
              {device.assetCode || device.mcmsAssetCode}
            </Tag>
          )}
          {(device?.ownerName || device?.mcmsCustodianName) && (
            <Tag color="blue" style={{ marginInlineEnd: 0 }}>
              归属: {device.ownerName || device.mcmsCustodianName}
            </Tag>
          )}
          {device?.quotaExceeded && (
            <Tag color="error" icon={<StopOutlined />} style={{ marginInlineEnd: 0 }}>
              流量超额熔断
            </Tag>
          )}
        </Space>
      }
      subtitle={
        <span
          className="pm-mono"
          style={{
            overflowWrap: 'anywhere',
            wordBreak: 'break-word',
          }}
        >
          UUID: {device?.deviceUuid || '-'} · 最近心跳: {formatRelativeTime(device?.lastHeartbeatAt)}
        </span>
      }
      headerExtra={
        <Space size={6} wrap style={{ maxWidth: '100%' }}>
          <Button
            size="small"
            icon={<ReloadOutlined />}
            onClick={() => setRefreshKey((k) => k + 1)}
          >
            刷新
          </Button>
          <Button
            size="small"
            icon={<FileTextOutlined />}
            type={activeTab === 'logs' ? 'primary' : 'default'}
            ghost={activeTab === 'logs'}
            onClick={() => setActiveTab('logs')}
          >
            实时日志
          </Button>
          <Button size="small" icon={<BellOutlined />} onClick={() => sendCmd('ring', '响铃找机')}>
            响铃
          </Button>
          <Button
            size="small"
            icon={<EnvironmentOutlined />}
            onClick={() => sendCmd('locate', '精确定位')}
          >
            定位
          </Button>
          {access.canRemoteControl && onOpenRemote && deviceId != null && (
            <Button
              size="small"
              type="primary"
              icon={<DesktopOutlined />}
              onClick={() => onOpenRemote(deviceId)}
            >
              远程控制台
            </Button>
          )}
          <Tooltip title="在新标签页打开独立详情页">
            <Button
              size="small"
              icon={<ExportOutlined />}
              onClick={() => {
                if (deviceId != null) {
                  window.open(`/devices/${deviceId}`, '_blank', 'noopener,noreferrer');
                }
              }}
            />
          </Tooltip>
        </Space>
      }
    >
      {deviceId != null && (
        <DeviceDetailContent
          key={String(deviceId)}
          deviceId={deviceId}
          activeTab={activeTab}
          onTabChange={setActiveTab}
          refreshKey={refreshKey}
          onDeviceLoaded={handleDeviceLoaded}
          onUpdated={onUpdated}
          onOpenRemote={onOpenRemote}
        />
      )}
    </WorkspaceModal>
  );
};

export default DeviceDetailModal;
