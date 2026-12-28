import { useModel } from '@umijs/max';
import React, { useCallback, useEffect, useRef, useState } from 'react';
import { getDeviceById } from '@/services/device';
import { recordRecentDevice } from '@/utils/deviceQuickStore';
import DeviceDetailModal from './DeviceDetailModal';
import type { RemoteOpenOptions } from './RemoteConsoleContent';
import RemoteConsoleModal from './RemoteConsoleModal';

export type { RemoteOpenOptions };

/**
 * 统一的设备详情与双通道远程控制台居中弹窗工作台 Hook。
 * 在设备列表、设备墙、设备地图、运营大盘、代理中转等页面原地弹窗操作，
 * 支持「设备详情 ↔ 远程控制台」一键切换且不丢失当前页面的筛选与滚动状态，
 * 并在加载到设备信息时自动同步写入当前用户的最近访问记录。
 */
export function useDeviceWorkspace(onUpdated?: () => void) {
  const { initialState } = useModel('@@initialState');
  const userKey = initialState?.currentUser?.id ?? initialState?.currentUser?.username;

  const [detailDeviceId, setDetailDeviceId] = useState<number | string | null>(null);
  const [detailInitialTab, setDetailInitialTab] = useState<string>('overview');
  const [remoteDeviceId, setRemoteDeviceId] = useState<number | string | null>(null);
  const [remoteOptions, setRemoteOptions] = useState<RemoteOpenOptions | undefined>(undefined);
  const loadedDevicesRef = useRef<Map<number, API.Device>>(new Map());

  const recordDeviceVisit = useCallback(
    (dev: API.Device) => {
      if (!dev || !dev.id) return;
      loadedDevicesRef.current.set(dev.id, dev);
      recordRecentDevice(
        {
          id: dev.id,
          name: dev.name || `设备 #${dev.id}`,
          assetCode: dev.assetCode || dev.mcmsAssetCode,
          groupName: dev.groupName,
          ownerName: dev.ownerName || dev.mcmsCustodianName,
          wechatAccount: dev.wechatAccount,
          proxyPort: dev.proxyPort,
          publicIp: dev.publicIp,
          isOnline: dev.isOnline,
        },
        userKey,
      );
    },
    [userKey],
  );

  useEffect(() => {
    if (remoteDeviceId == null) return undefined;
    const numericId = Number(remoteDeviceId);
    if (Number.isInteger(numericId) && loadedDevicesRef.current.has(numericId)) {
      recordDeviceVisit(loadedDevicesRef.current.get(numericId)!);
    }
    let cancelled = false;
    getDeviceById(remoteDeviceId, { silent: true })
      .then((dev) => {
        if (!cancelled && dev) {
          recordDeviceVisit(dev);
        }
      })
      .catch(() => {
        // RemoteConsoleContent will handle its own error display
      });
    return () => {
      cancelled = true;
    };
  }, [remoteDeviceId, recordDeviceVisit]);

  const openDetail = useCallback((id: number | string, initialTab?: string) => {
    setRemoteDeviceId(null);
    setRemoteOptions(undefined);
    setDetailInitialTab(initialTab || 'overview');
    setDetailDeviceId(id);
  }, []);

  const openRemote = useCallback((id: number | string, options?: RemoteOpenOptions) => {
    setDetailDeviceId(null);
    setRemoteOptions(options);
    setRemoteDeviceId(id);
  }, []);

  const closeAll = useCallback(() => {
    setDetailDeviceId(null);
    setDetailInitialTab('overview');
    setRemoteDeviceId(null);
    setRemoteOptions(undefined);
  }, []);

  const workspaceModals = (
    <>
      <DeviceDetailModal
        deviceId={detailDeviceId}
        open={detailDeviceId != null}
        initialTab={detailInitialTab}
        onClose={() => {
          setDetailDeviceId(null);
          setDetailInitialTab('overview');
        }}
        onOpenRemote={(id, options) => openRemote(id, options)}
        onDeviceLoaded={recordDeviceVisit}
        onUpdated={onUpdated}
      />
      <RemoteConsoleModal
        deviceId={remoteDeviceId}
        open={remoteDeviceId != null}
        initialOptions={remoteOptions}
        onClose={() => {
          setRemoteDeviceId(null);
          setRemoteOptions(undefined);
        }}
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
