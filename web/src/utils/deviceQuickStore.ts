import { useModel } from '@umijs/max';
import { useCallback, useEffect, useMemo, useState } from 'react';

export const DEVICE_QUICK_STORE_EVENT = 'pm:device-quick-store';

const STARRED_KEY_PREFIX = 'pm_v2_device_starred:';
const RECENT_KEY_PREFIX = 'pm_v2_device_recent:';
const MAX_STARRED_ITEMS = 200;
const MAX_RECENT_ITEMS = 10;

export type DeviceQuickUserKey = string | number | null | undefined;

export interface RecentDeviceEntry {
  id: number;
  name: string;
  assetCode?: string;
  groupName?: string;
  ownerName?: string;
  wechatAccount?: string;
  proxyPort?: number;
  publicIp?: string;
  isOnline?: boolean;
  visitedAt: number;
}

export type RecordRecentDeviceInput = Omit<RecentDeviceEntry, 'visitedAt'> & {
  visitedAt?: number;
};

function normalizeUserKey(userKey?: DeviceQuickUserKey): string {
  if (userKey === undefined || userKey === null) return 'anonymous';
  const s = String(userKey).trim();
  return s || 'anonymous';
}

function getStarredStorageKey(userKey?: DeviceQuickUserKey): string {
  return `${STARRED_KEY_PREFIX}${normalizeUserKey(userKey)}`;
}

function getRecentStorageKey(userKey?: DeviceQuickUserKey): string {
  return `${RECENT_KEY_PREFIX}${normalizeUserKey(userKey)}`;
}

function safeReadJson<T>(storageKey: string, fallback: T): T {
  if (typeof window === 'undefined' || !window.localStorage) return fallback;
  try {
    const raw = window.localStorage.getItem(storageKey);
    if (!raw) return fallback;
    return JSON.parse(raw) as T;
  } catch {
    return fallback;
  }
}

function safeWriteJson(storageKey: string, value: unknown): void {
  if (typeof window === 'undefined' || !window.localStorage) return;
  try {
    window.localStorage.setItem(storageKey, JSON.stringify(value));
  } catch {
    // ignore storage quota or private mode errors
  }
}

function dispatchQuickStoreEvent(userKey: string, kind: 'starred' | 'recent') {
  if (typeof window === 'undefined') return;
  window.dispatchEvent(
    new CustomEvent(DEVICE_QUICK_STORE_EVENT, {
      detail: { userKey, kind },
    }),
  );
}

export function getStarredDeviceIds(userKey?: DeviceQuickUserKey): number[] {
  const parsed = safeReadJson<unknown>(getStarredStorageKey(userKey), []);
  if (!Array.isArray(parsed)) return [];
  const seen = new Set<number>();
  const result: number[] = [];
  for (const item of parsed) {
    const num = Number(item);
    if (Number.isInteger(num) && num > 0 && !seen.has(num)) {
      seen.add(num);
      result.push(num);
      if (result.length >= MAX_STARRED_ITEMS) break;
    }
  }
  return result;
}

export function isDeviceStarred(deviceId: number, userKey?: DeviceQuickUserKey): boolean {
  const num = Number(deviceId);
  if (!Number.isInteger(num) || num <= 0) return false;
  return getStarredDeviceIds(userKey).includes(num);
}

export function toggleStarredDevice(deviceId: number, userKey?: DeviceQuickUserKey): boolean {
  const num = Number(deviceId);
  if (!Number.isInteger(num) || num <= 0) return false;
  const key = normalizeUserKey(userKey);
  const current = getStarredDeviceIds(key);
  const exists = current.includes(num);
  const next = exists
    ? current.filter((id) => id !== num)
    : [num, ...current].slice(0, MAX_STARRED_ITEMS);
  safeWriteJson(getStarredStorageKey(key), next);
  dispatchQuickStoreEvent(key, 'starred');
  return !exists;
}

export function getRecentDevices(userKey?: DeviceQuickUserKey): RecentDeviceEntry[] {
  const parsed = safeReadJson<unknown>(getRecentStorageKey(userKey), []);
  if (!Array.isArray(parsed)) return [];
  const seen = new Set<number>();
  const result: RecentDeviceEntry[] = [];
  for (const raw of parsed) {
    if (!raw || typeof raw !== 'object') continue;
    const item = raw as Record<string, any>;
    const id = Number(item.id);
    if (!Number.isInteger(id) || id <= 0 || seen.has(id)) continue;
    seen.add(id);
    result.push({
      id,
      name: String(item.name || `设备 #${id}`),
      assetCode: item.assetCode ? String(item.assetCode) : undefined,
      groupName: item.groupName ? String(item.groupName) : undefined,
      ownerName: item.ownerName ? String(item.ownerName) : undefined,
      wechatAccount: item.wechatAccount ? String(item.wechatAccount) : undefined,
      proxyPort:
        typeof item.proxyPort === 'number' && item.proxyPort > 0 ? item.proxyPort : undefined,
      publicIp: item.publicIp ? String(item.publicIp) : undefined,
      isOnline: typeof item.isOnline === 'boolean' ? item.isOnline : undefined,
      visitedAt: Number.isFinite(Number(item.visitedAt)) ? Number(item.visitedAt) : Date.now(),
    });
    if (result.length >= MAX_RECENT_ITEMS) break;
  }
  return result;
}

export function recordRecentDevice(
  entry: RecordRecentDeviceInput,
  userKey?: DeviceQuickUserKey,
): RecentDeviceEntry[] {
  const id = Number(entry?.id);
  if (!Number.isInteger(id) || id <= 0) {
    return getRecentDevices(userKey);
  }
  const key = normalizeUserKey(userKey);
  const normalized: RecentDeviceEntry = {
    id,
    name: String(entry.name || `设备 #${id}`),
    assetCode: entry.assetCode ? String(entry.assetCode) : undefined,
    groupName: entry.groupName ? String(entry.groupName) : undefined,
    ownerName: entry.ownerName ? String(entry.ownerName) : undefined,
    wechatAccount: entry.wechatAccount ? String(entry.wechatAccount) : undefined,
    proxyPort:
      typeof entry.proxyPort === 'number' && entry.proxyPort > 0 ? entry.proxyPort : undefined,
    publicIp: entry.publicIp ? String(entry.publicIp) : undefined,
    isOnline: typeof entry.isOnline === 'boolean' ? entry.isOnline : undefined,
    visitedAt: entry.visitedAt ?? Date.now(),
  };
  const current = getRecentDevices(key).filter((item) => item.id !== id);
  const next = [normalized, ...current].slice(0, MAX_RECENT_ITEMS);
  safeWriteJson(getRecentStorageKey(key), next);
  dispatchQuickStoreEvent(key, 'recent');
  return next;
}

export function useDeviceQuickStore(userKey?: DeviceQuickUserKey) {
  const { initialState } = useModel('@@initialState');
  const resolvedUserKey = useMemo(
    () =>
      normalizeUserKey(
        userKey ?? initialState?.currentUser?.id ?? initialState?.currentUser?.username,
      ),
    [userKey, initialState?.currentUser?.id, initialState?.currentUser?.username],
  );

  const [starredIds, setStarredIds] = useState<number[]>(() =>
    getStarredDeviceIds(resolvedUserKey),
  );
  const [recentDevices, setRecentDevices] = useState<RecentDeviceEntry[]>(() =>
    getRecentDevices(resolvedUserKey),
  );

  useEffect(() => {
    setStarredIds(getStarredDeviceIds(resolvedUserKey));
    setRecentDevices(getRecentDevices(resolvedUserKey));
  }, [resolvedUserKey]);

  useEffect(() => {
    if (typeof window === 'undefined') return undefined;
    const starKey = getStarredStorageKey(resolvedUserKey);
    const recentKey = getRecentStorageKey(resolvedUserKey);

    const handleCustomSync = (ev: Event) => {
      const detail = (ev as CustomEvent<{ userKey?: string; kind?: string }>).detail;
      if (detail?.userKey && detail.userKey !== resolvedUserKey) return;
      if (!detail?.kind || detail.kind === 'starred') {
        setStarredIds(getStarredDeviceIds(resolvedUserKey));
      }
      if (!detail?.kind || detail.kind === 'recent') {
        setRecentDevices(getRecentDevices(resolvedUserKey));
      }
    };

    const handleStorageSync = (ev: StorageEvent) => {
      if (ev.key === null || ev.key === starKey) {
        setStarredIds(getStarredDeviceIds(resolvedUserKey));
      }
      if (ev.key === null || ev.key === recentKey) {
        setRecentDevices(getRecentDevices(resolvedUserKey));
      }
    };

    window.addEventListener(DEVICE_QUICK_STORE_EVENT, handleCustomSync);
    window.addEventListener('storage', handleStorageSync);
    return () => {
      window.removeEventListener(DEVICE_QUICK_STORE_EVENT, handleCustomSync);
      window.removeEventListener('storage', handleStorageSync);
    };
  }, [resolvedUserKey]);

  const starredSet = useMemo(() => new Set<number>(starredIds), [starredIds]);

  const isStarred = useCallback((deviceId: number) => starredSet.has(Number(deviceId)), [starredSet]);

  const toggleStar = useCallback(
    (deviceId: number) => toggleStarredDevice(deviceId, resolvedUserKey),
    [resolvedUserKey],
  );

  return {
    starredIds,
    recentDevices,
    isStarred,
    toggleStar,
  };
}
