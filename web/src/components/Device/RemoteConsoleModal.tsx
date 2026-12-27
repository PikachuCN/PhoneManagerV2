import {
  ExportOutlined,
  EyeOutlined,
  FullscreenExitOutlined,
  FullscreenOutlined,
} from '@ant-design/icons';
import { Badge, Button, Modal, Space, Tag, Tooltip } from 'antd';
import React, { useCallback, useEffect, useState } from 'react';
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
  const [fullscreen, setFullscreen] = useState(false);

  useEffect(() => {
    if (!open) {
      setFullscreen(false);
      return;
    }
    setDevice(null);
  }, [open, deviceId]);

  const handleDeviceLoaded = useCallback((dev: API.Device) => {
    setDevice(dev);
  }, []);

  return (
    <Modal
      open={open && deviceId != null}
      onCancel={onClose}
      footer={null}
      centered
      destroyOnClose
      maskClosable={false}
      keyboard={false}
      width={fullscreen ? '100vw' : 'min(1280px, 95vw)'}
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
              <Badge status={device?.isOnline ? 'success' : 'error'} />
              <span style={{ fontWeight: 600, fontSize: 16 }}>
                双通道远程控制台 — {device?.name || `设备 #${deviceId ?? ''}`}
              </span>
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
            <div style={{ fontSize: 12, fontWeight: 400, color: '#64748b', marginTop: 2, overflowWrap: 'break-word' }}>
              已防误触锁定遮罩 · 关闭弹窗将自动断开 WebADB / 无障碍会话释放手机截屏开销
            </div>
          </div>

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
            <Button
              size="small"
              icon={fullscreen ? <FullscreenExitOutlined /> : <FullscreenOutlined />}
              onClick={() => setFullscreen((f) => !f)}
            >
              {fullscreen ? '退出全屏' : '全屏'}
            </Button>
          </Space>
        </div>
      }
    >
      {deviceId != null && (
        <div className="pm-workspace-modal-body">
          <RemoteConsoleContent
            key={String(deviceId)}
            deviceId={deviceId}
            onDeviceLoaded={handleDeviceLoaded}
          />
        </div>
      )}
    </Modal>
  );
};

export default RemoteConsoleModal;
