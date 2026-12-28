import { PageContainer } from '@ant-design/pro-components';
import { history, useParams } from '@umijs/max';
import { Badge, Button, Space, Tag } from 'antd';
import React, { useCallback, useState } from 'react';
import DeviceDetailModal from '@/components/Device/DeviceDetailModal';
import OsBadge from '@/components/Device/OsBadge';
import RemoteConsoleContent from '@/components/Device/RemoteConsoleContent';

const RemoteConsolePage: React.FC = () => {
  const { id } = useParams<{ id: string }>();
  const [device, setDevice] = useState<API.Device | null>(null);
  const [detailOpen, setDetailOpen] = useState(false);

  const handleDeviceLoaded = useCallback((dev: API.Device) => {
    setDevice(dev);
  }, []);

  return (
    <PageContainer
      onBack={() => history.push('/devices/list')}
      title={
        <Space size={8} wrap>
          <Badge status={device?.isOnline ? 'success' : 'error'} />
          <span>双通道远程控制台 — {device?.name || `设备 #${id}`}</span>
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
      subTitle={
        <span style={{ overflowWrap: 'anywhere', wordBreak: 'break-word' }}>
          {device?.deviceUuid ? <span className="pm-mono">UUID: {device.deviceUuid} · </span> : null}
          通道一：反向隧道 WebADB / Scrcpy 60fps 投屏与 Shell；通道二：免 ADB 无障碍看屏触控与 UI 控件树
        </span>
      }
      extra={[
        <Button key="detail" onClick={() => setDetailOpen(true)}>
          查看设备详情
        </Button>,
      ]}
    >
      {id && <RemoteConsoleContent deviceId={id} onDeviceLoaded={handleDeviceLoaded} />}

      <DeviceDetailModal
        deviceId={id || null}
        open={detailOpen}
        onClose={() => setDetailOpen(false)}
      />
    </PageContainer>
  );
};

export default RemoteConsolePage;
