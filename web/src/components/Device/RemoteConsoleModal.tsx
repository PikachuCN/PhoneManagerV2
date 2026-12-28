import { ExportOutlined, EyeOutlined } from '@ant-design/icons';
import { Badge, Button, Space, Tag, Tooltip } from 'antd';
import React, { useCallback, useEffect, useState } from 'react';
import WorkspaceModal from '@/components/Layout/WorkspaceModal';
import OsBadge from './OsBadge';
import RemoteConsoleContent from './RemoteConsoleContent';

export interface RemoteConsoleModalProps {
  deviceId: number | string | null;
  open: boolean;
  onClose: () => void;
  onOpenDetail?: (deviceId: number | string) => void;
}

const RemoteConsoleModal: React.FC<RemoteConsoleModalProps> = ({
  deviceId,
  open,
  onClose,
  onOpenDetail,
}) => {
  const [device, setDevice] = useState<API.Device | null>(null);

  useEffect(() => {
    if (!open) {
      return;
    }
    setDevice(null);
  }, [open, deviceId]);

  const handleDeviceLoaded = useCallback((dev: API.Device) => {
    setDevice(dev);
  }, []);

  return (
    <WorkspaceModal
      open={open && deviceId != null}
      onCancel={onClose}
      footer={null}
      destroyOnClose
      maskClosable={false}
      keyboard={false}
      defaultWidth="min(1280px, 94vw)"
      allowFullscreen
      bodyStyle={{ paddingTop: 10 }}
      title={
        <Space size={8} wrap>
          <Badge status={device?.isOnline ? 'success' : 'error'} />
          <span style={{ fontWeight: 600, fontSize: 16 }}>
            双通道远程控制台 — {device?.name || `设备 #${deviceId ?? ''}`}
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
          {device?.isEnterpriseMode && (
            <Tag color="purple" style={{ marginInlineEnd: 0 }}>
              企业专机 (DO)
            </Tag>
          )}
          {device?.accessibilityEnabled && (
            <Tag color="green" style={{ marginInlineEnd: 0 }}>
              无障碍就绪
            </Tag>
          )}
        </Space>
      }
      subtitle="已防误触锁定遮罩 · 关闭弹窗将自动断开 WebADB / 无障碍会话释放手机截屏开销"
      headerExtra={
        <Space size={6} wrap style={{ maxWidth: '100%' }}>
          {onOpenDetail && deviceId != null && (
            <Button
              size="small"
              icon={<EyeOutlined />}
              onClick={() => onOpenDetail(deviceId)}
            >
              查看设备详情
            </Button>
          )}
          <Tooltip title="在新标签页独立窗口打开（适合多机并行操控）">
            <Button
              size="small"
              icon={<ExportOutlined />}
              onClick={() => {
                if (deviceId != null) {
                  window.open(`/devices/${deviceId}/remote`, '_blank', 'noopener,noreferrer');
                }
              }}
            >
              新标签打开
            </Button>
          </Tooltip>
        </Space>
      }
    >
      {deviceId != null && (
        <RemoteConsoleContent
          key={String(deviceId)}
          deviceId={deviceId}
          onDeviceLoaded={handleDeviceLoaded}
        />
      )}
    </WorkspaceModal>
  );
};

export default RemoteConsoleModal;
