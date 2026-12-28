import { PageContainer } from '@ant-design/pro-components';
import { history, useParams, useSearchParams } from '@umijs/max';
import { Badge, Button, Space, Tag } from 'antd';
import React, { useCallback, useState } from 'react';
import DeviceDetailModal from '@/components/Device/DeviceDetailModal';
import OsBadge from '@/components/Device/OsBadge';
import RemoteConsoleContent, {
  type RemoteOpenOptions,
} from '@/components/Device/RemoteConsoleContent';

const RemoteConsolePage: React.FC = () => {
  const { id } = useParams<{ id: string }>();
  const [searchParams] = useSearchParams();
  const [device, setDevice] = useState<API.Device | null>(null);
  const [detailOpen, setDetailOpen] = useState(false);
  const [overrideOptions, setOverrideOptions] = useState<RemoteOpenOptions | undefined>(undefined);

  const mainTabParam = searchParams.get('mainTab');
  const webadbTabParam = searchParams.get('webadbTab') || undefined;
  const pkgParam = searchParams.get('pkg') || undefined;
  const autoConnectParam = searchParams.get('autoConnect');
  const autoConnectFromUrl = autoConnectParam === '1' || autoConnectParam === 'true';

  const initialMainTab: RemoteOpenOptions['initialMainTab'] =
    mainTabParam === 'accessibility'
      ? 'accessibility'
      : mainTabParam === 'webadb' || webadbTabParam || pkgParam || autoConnectFromUrl
      ? 'webadb'
      : undefined;
  const initialWebAdbTab = webadbTabParam || (pkgParam ? 'apps' : undefined);

  const handleDeviceLoaded = useCallback((dev: API.Device) => {
    setDevice(dev);
  }, []);

  const handleOpenRemoteFromDetail = useCallback(
    (_targetId: number | string, options?: RemoteOpenOptions) => {
      setDetailOpen(false);
      if (options) {
        setOverrideOptions(options);
      }
    },
    [],
  );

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
          通道一：反向隧道 WebADB / Scrcpy 60fps 投屏、应用管控与诊断工具箱；通道二：免 ADB 无障碍看屏触控与 UI 控件树
        </span>
      }
      extra={[
        <Button key="detail" onClick={() => setDetailOpen(true)}>
          查看设备详情
        </Button>,
      ]}
    >
      {id && (
        <RemoteConsoleContent
          deviceId={id}
          initialMainTab={overrideOptions?.initialMainTab ?? initialMainTab}
          initialWebAdbTab={overrideOptions?.initialWebAdbTab ?? initialWebAdbTab}
          targetPackage={overrideOptions?.targetPackage ?? pkgParam}
          autoConnectWebAdb={overrideOptions?.autoConnectWebAdb ?? autoConnectFromUrl}
          onDeviceLoaded={handleDeviceLoaded}
        />
      )}

      <DeviceDetailModal
        deviceId={id || null}
        open={detailOpen}
        onClose={() => setDetailOpen(false)}
        onOpenRemote={handleOpenRemoteFromDetail}
      />
    </PageContainer>
  );
};

export default RemoteConsolePage;
