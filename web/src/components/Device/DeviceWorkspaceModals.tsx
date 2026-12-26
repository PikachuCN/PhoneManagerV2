import React, { useCallback, useState } from 'react';
import DeviceDetailModal from './DeviceDetailModal';
import RemoteConsoleModal from './RemoteConsoleModal';

/**
 * 统一的设备详情与双通道远程控制台居中弹窗工作台 Hook。
 * 在设备列表、设备墙、设备地图、运营大盘、代理中转等页面原地弹窗操作，
 * 支持「设备详情 ↔ 远程控制台」一键切换且不丢失当前页面的筛选与滚动状态。
 */
export function useDeviceWorkspace(onUpdated?: () => void) {
  const [detailDeviceId, setDetailDeviceId] = useState<number | string | null>(null);
  const [remoteDeviceId, setRemoteDeviceId] = useState<number | string | null>(null);

  const openDetail = useCallback((id: number | string) => {
    setRemoteDeviceId(null);
    setDetailDeviceId(id);
  }, []);

  const openRemote = useCallback((id: number | string) => {
    setDetailDeviceId(null);
    setRemoteDeviceId(id);
  }, []);

  const closeAll = useCallback(() => {
    setDetailDeviceId(null);
    setRemoteDeviceId(null);
  }, []);

  const workspaceModals = (
    <>
      <DeviceDetailModal
        deviceId={detailDeviceId}
        open={detailDeviceId != null}
        onClose={() => setDetailDeviceId(null)}
        onOpenRemote={(id) => openRemote(id)}
        onUpdated={onUpdated}
      />
      <RemoteConsoleModal
        deviceId={remoteDeviceId}
        open={remoteDeviceId != null}
        onClose={() => setRemoteDeviceId(null)}
        onOpenDetail={(id) => openDetail(id)}
      />
    </>
  );

  return {
    openDetail,
    openRemote,
    closeAll,
    workspaceModals,
  };
}
