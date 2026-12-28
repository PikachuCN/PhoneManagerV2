import {
  BellOutlined,
  DesktopOutlined,
  EnvironmentOutlined,
  FileTextOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
  StopOutlined,
} from '@ant-design/icons';
import { PageContainer } from '@ant-design/pro-components';
import { history, useAccess, useParams } from '@umijs/max';
import { Badge, Button, Space, Tag, message } from 'antd';
import React, { useCallback, useState } from 'react';
import DeviceDetailContent from '@/components/Device/DeviceDetailContent';
import OsBadge from '@/components/Device/OsBadge';
import type { RemoteOpenOptions } from '@/components/Device/RemoteConsoleContent';
import RemoteConsoleModal from '@/components/Device/RemoteConsoleModal';
import { sendDeviceCommand } from '@/services/device';
import { formatRelativeTime } from '@/utils/format';

const DeviceDetailPage: React.FC = () => {
  const { id } = useParams<{ id: string }>();
  const access = useAccess();
  const [device, setDevice] = useState<API.Device | null>(null);
  const [activeTab, setActiveTab] = useState('overview');
  const [refreshKey, setRefreshKey] = useState(0);
  const [remoteOpen, setRemoteOpen] = useState(false);
  const [remoteOptions, setRemoteOptions] = useState<RemoteOpenOptions | undefined>(undefined);

  const handleDeviceLoaded = useCallback((dev: API.Device) => {
    setDevice(dev);
  }, []);

  const handleOpenRemote = useCallback(
    (_targetDeviceId: number | string, options?: RemoteOpenOptions) => {
      setRemoteOptions(options);
      setRemoteOpen(true);
    },
    [],
  );

  const sendCmd = async (cmd: string, label: string) => {
    if (!id) return;
    await sendDeviceCommand(id, cmd);
    message.success(`已下发「${label}」指令`);
  };

  return (
    <PageContainer
      onBack={() => history.push('/devices/list')}
      title={
        <Space size={8} wrap>
          <Badge status={device?.isOnline ? 'success' : 'default'} />
          <span>{device?.name || `设备 #${id}`}</span>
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
              企业专机 (Device Owner)
            </Tag>
          ) : (
            <Tag style={{ marginInlineEnd: 0 }}>标准托管模式</Tag>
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
      subTitle={
        <span
          className="pm-mono"
          style={{ overflowWrap: 'anywhere', wordBreak: 'break-word' }}
        >
          UUID: {device?.deviceUuid || '-'} · 最近心跳: {formatRelativeTime(device?.lastHeartbeatAt)}
        </span>
      }
      extra={[
        <Button key="refresh" icon={<ReloadOutlined />} onClick={() => setRefreshKey((k) => k + 1)}>
          刷新
        </Button>,
        <Button
          key="logs"
          icon={<FileTextOutlined />}
          type={activeTab === 'logs' ? 'primary' : 'default'}
          ghost={activeTab === 'logs'}
          onClick={() => setActiveTab('logs')}
        >
          实时日志
        </Button>,
        <Button key="ring" icon={<BellOutlined />} onClick={() => sendCmd('ring', '响铃找机')}>
          响铃
        </Button>,
        <Button key="loc" icon={<EnvironmentOutlined />} onClick={() => sendCmd('locate', '精确定位')}>
          定位
        </Button>,
        access.canRemoteControl && (
          <Button
            key="remote"
            type="primary"
            icon={<DesktopOutlined />}
            onClick={() => {
              setRemoteOptions(undefined);
              setRemoteOpen(true);
            }}
          >
            远程控制台
          </Button>
        ),
      ]}
    >
      {id && (
        <DeviceDetailContent
          deviceId={id}
          activeTab={activeTab}
          onTabChange={setActiveTab}
          refreshKey={refreshKey}
          onDeviceLoaded={handleDeviceLoaded}
          onOpenRemote={handleOpenRemote}
        />
      )}

      <RemoteConsoleModal
        deviceId={id || null}
        open={remoteOpen}
        initialOptions={remoteOptions}
        onClose={() => {
          setRemoteOpen(false);
          setRemoteOptions(undefined);
        }}
      />
    </PageContainer>
  );
};

export default DeviceDetailPage;
