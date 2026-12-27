import {
  BellOutlined,
  DesktopOutlined,
  EnvironmentOutlined,
  ExportOutlined,
  FileTextOutlined,
  FullscreenExitOutlined,
  FullscreenOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
} from '@ant-design/icons';
import { useAccess } from '@umijs/max';
import { Badge, Button, Modal, Space, Tag, Tooltip, message } from 'antd';
import React, { useCallback, useEffect, useState } from 'react';
import { sendDeviceCommand } from '@/services/device';
import { formatRelativeTime } from '@/utils/format';
import DeviceDetailContent from './DeviceDetailContent';

export interface DeviceDetailModalProps {
  deviceId: number | string | null;
  open: boolean;
  onClose: () => void;
  onOpenRemote?: (deviceId: number | string) => void;
  onUpdated?: () => void;
}

const DeviceDetailModal: React.FC<DeviceDetailModalProps> = ({
  deviceId,
  open,
  onClose,
  onOpenRemote,
  onUpdated,
}) => {
  const access = useAccess();
  const [device, setDevice] = useState<API.Device | null>(null);
  const [activeTab, setActiveTab] = useState('overview');
  const [refreshKey, setRefreshKey] = useState(0);
  const [fullscreen, setFullscreen] = useState(false);

  useEffect(() => {
    if (!open) {
      setFullscreen(false);
      return;
    }
    setDevice(null);
    setActiveTab('overview');
  }, [open, deviceId]);

  const handleDeviceLoaded = useCallback((dev: API.Device) => {
    setDevice(dev);
  }, []);

  const sendCmd = async (cmd: string, label: string) => {
    if (!deviceId) return;
    await sendDeviceCommand(deviceId, cmd);
    message.success(`已下发「${label}」指令`);
  };

  return (
    <Modal
      open={open && deviceId != null}
      onCancel={onClose}
      footer={null}
      centered
      destroyOnClose
      width={fullscreen ? '100vw' : 'min(1260px, 95vw)'}
      className={
        fullscreen
          ? 'pm-workspace-modal pm-workspace-modal-fullscreen'
          : 'pm-workspace-modal'
      }
      title={
        <div
          style={{
            display: 'flex',
            flexWrap: 'wrap',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: 10,
            paddingRight: 32,
          }}
        >
          <div style={{ minWidth: 0, flex: '1 1 280px' }}>
            <Space size={8} wrap>
              <Badge status={device?.isOnline ? 'success' : 'default'} />
              <span style={{ fontWeight: 600, fontSize: 16 }}>
                {device?.name || `设备 #${deviceId ?? ''}`}
              </span>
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
            </Space>
            <div
              className="pm-mono"
              style={{
                fontSize: 12,
                fontWeight: 400,
                color: '#64748b',
                marginTop: 2,
                overflowWrap: 'anywhere',
                wordBreak: 'break-word',
              }}
            >
              UUID: {device?.deviceUuid || '-'} · 最近心跳: {formatRelativeTime(device?.lastHeartbeatAt)}
            </div>
          </div>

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
            <Tooltip title={fullscreen ? '退出全屏' : '全屏显示'}>
              <Button
                size="small"
                icon={fullscreen ? <FullscreenExitOutlined /> : <FullscreenOutlined />}
                onClick={() => setFullscreen((f) => !f)}
              />
            </Tooltip>
          </Space>
        </div>
      }
    >
      {deviceId != null && (
        <div className="pm-workspace-modal-body">
          <DeviceDetailContent
            key={String(deviceId)}
            deviceId={deviceId}
            activeTab={activeTab}
            onTabChange={setActiveTab}
            refreshKey={refreshKey}
            onDeviceLoaded={handleDeviceLoaded}
            onUpdated={onUpdated}
          />
        </div>
      )}
    </Modal>
  );
};

export default DeviceDetailModal;
