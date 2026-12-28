import {
  AimOutlined,
  ClockCircleOutlined,
  CopyOutlined,
  DesktopOutlined,
  EyeOutlined,
  FileTextOutlined,
  SearchOutlined,
  StarFilled,
  StarOutlined,
  StopOutlined,
  ThunderboltOutlined,
} from '@ant-design/icons';
import { history, useAccess } from '@umijs/max';
import { Button, Empty, Input, Modal, Space, Spin, Tag, Tooltip, Typography } from 'antd';
import type { InputRef } from 'antd';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { listDevices } from '@/services/device';
import { getProxyOverview } from '@/services/proxy';
import { useDeviceQuickStore } from '@/utils/deviceQuickStore';
import type { RecentDeviceEntry } from '@/utils/deviceQuickStore';
import { copyText } from '@/utils/format';

export const OPEN_QUICK_JUMP_EVENT = 'pm:open-device-quick-jump';

const ENTER_ACTION_STORAGE_KEY = 'pm_v2_quick_jump_enter_action';

type EnterDefaultAction = 'remote' | 'detail';

export function openDeviceQuickJump(initialQuery?: string): void {
  if (typeof window === 'undefined') return;
  window.dispatchEvent(
    new CustomEvent(OPEN_QUICK_JUMP_EVENT, {
      detail: { initialQuery },
    }),
  );
}

export interface DeviceQuickJumpModalProps {
  onOpenDetail: (deviceId: number, initialTab?: string) => void;
  onOpenRemote?: (deviceId: number) => void;
}

interface QuickDeviceItem {
  id: number;
  name: string;
  assetCode?: string;
  groupName?: string;
  ownerName?: string;
  wechatAccount?: string;
  carrier?: string;
  publicIp?: string;
  publicIpLocation?: string;
  proxyPort?: number;
  proxyPortEnabled?: boolean;
  cellularReady?: boolean;
  batteryLevel?: number;
  isCharging?: boolean;
  isOnline?: boolean;
  status?: number;
  quotaExceeded?: boolean;
  isLive?: boolean;
}

interface QuickRowEntry {
  rowKey: string;
  section: 'starred' | 'recent' | 'active' | 'search';
  device: QuickDeviceItem;
}

function toQuickDeviceItem(dev: API.Device): QuickDeviceItem {
  return {
    id: dev.id,
    name: dev.name || `设备 #${dev.id}`,
    assetCode: dev.assetCode || dev.mcmsAssetCode,
    groupName: dev.groupName,
    ownerName: dev.ownerName || dev.mcmsCustodianName,
    wechatAccount: dev.wechatAccount,
    carrier: dev.carrier || dev.publicIpIsp,
    publicIp: dev.publicIp,
    publicIpLocation: dev.publicIpLocation,
    proxyPort: dev.proxyPort,
    proxyPortEnabled: dev.proxyPortEnabled,
    cellularReady: dev.cellularReady,
    batteryLevel: dev.batteryLevel,
    isCharging: dev.isCharging,
    isOnline: dev.isOnline,
    status: dev.status,
    quotaExceeded: dev.quotaExceeded,
    isLive: true,
  };
}

function recentToQuickItem(entry: RecentDeviceEntry, live?: API.Device): QuickDeviceItem {
  if (live) return toQuickDeviceItem(live);
  return {
    id: entry.id,
    name: entry.name || `设备 #${entry.id}`,
    assetCode: entry.assetCode,
    groupName: entry.groupName,
    ownerName: entry.ownerName,
    wechatAccount: entry.wechatAccount,
    proxyPort: entry.proxyPort,
    publicIp: entry.publicIp,
    isOnline: entry.isOnline,
    isLive: false,
  };
}

function isEditableTarget(target: EventTarget | null): boolean {
  if (!target || !(target instanceof HTMLElement)) return false;
  const tag = target.tagName;
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return true;
  if (target.isContentEditable) return true;
  return Boolean(target.closest('[contenteditable="true"], .ant-select-open'));
}

function hasVisibleAntdModal(): boolean {
  if (typeof document === 'undefined') return false;
  const wraps = document.querySelectorAll('.ant-modal-wrap');
  for (let i = 0; i < wraps.length; i += 1) {
    const el = wraps[i] as HTMLElement;
    const style = window.getComputedStyle(el);
    if (style.display !== 'none' && style.visibility !== 'hidden') {
      return true;
    }
  }
  return false;
}

function readStoredEnterAction(canRemote: boolean): EnterDefaultAction {
  if (!canRemote) return 'detail';
  if (typeof window === 'undefined' || !window.localStorage) return 'remote';
  try {
    const raw = window.localStorage.getItem(ENTER_ACTION_STORAGE_KEY);
    if (raw === 'detail' || raw === 'remote') return raw;
  } catch {
    // ignore storage errors
  }
  return 'remote';
}

const DeviceQuickJumpModal: React.FC<DeviceQuickJumpModalProps> = ({
  onOpenDetail,
  onOpenRemote,
}) => {
  const access = useAccess();
  const canRemote = Boolean(access.canRemoteControl && onOpenRemote);
  const { starredIds, recentDevices, isStarred, toggleStar } = useDeviceQuickStore();

  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState('');
  const [activeIndex, setActiveIndex] = useState(0);
  const [enterAction, setEnterAction] = useState<EnterDefaultAction>(() =>
    readStoredEnterAction(canRemote),
  );

  const [liveMap, setLiveMap] = useState<Record<number, API.Device>>({});
  const [idleLoading, setIdleLoading] = useState(false);
  const [fallbackActive, setFallbackActive] = useState<API.Device[]>([]);

  const [searchLoading, setSearchLoading] = useState(false);
  const [searchResults, setSearchResults] = useState<API.Device[]>([]);
  const [searchTotal, setSearchTotal] = useState(0);

  const [proxyHost, setProxyHost] = useState<string>(() =>
    typeof window !== 'undefined' ? window.location.hostname || '127.0.0.1' : '127.0.0.1',
  );
  const proxyHostFetchedRef = useRef(false);
  const searchSeqRef = useRef(0);
  const inputRef = useRef<InputRef>(null);
  const rowRefs = useRef<Record<string, HTMLDivElement | null>>({});

  const effectiveEnterAction: EnterDefaultAction = canRemote ? enterAction : 'detail';

  const handleChangeEnterAction = useCallback((next: EnterDefaultAction) => {
    setEnterAction(next);
    if (typeof window !== 'undefined' && window.localStorage) {
      try {
        window.localStorage.setItem(ENTER_ACTION_STORAGE_KEY, next);
      } catch {
        // ignore storage errors
      }
    }
  }, []);

  // 全局快捷键 Ctrl+K / Cmd+K 及非输入态 `/` 监听 + 自定义事件唤起
  useEffect(() => {
    if (!access.canViewDevice || typeof window === 'undefined') return undefined;

    const handleKeyDown = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && !e.altKey && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        setOpen((prev) => {
          if (!prev) {
            setActiveIndex(0);
          }
          return !prev;
        });
        return;
      }

      if (
        !e.ctrlKey &&
        !e.metaKey &&
        !e.altKey &&
        e.key === '/' &&
        !open &&
        !isEditableTarget(e.target) &&
        !hasVisibleAntdModal()
      ) {
        e.preventDefault();
        setQuery('');
        setActiveIndex(0);
        setOpen(true);
      }
    };

    const handleOpenEvent = (ev: Event) => {
      const detail = (ev as CustomEvent<{ initialQuery?: string }>).detail;
      if (typeof detail?.initialQuery === 'string') {
        setQuery(detail.initialQuery);
      } else {
        setQuery('');
      }
      setActiveIndex(0);
      setOpen(true);
    };

    window.addEventListener('keydown', handleKeyDown);
    window.addEventListener(OPEN_QUICK_JUMP_EVENT, handleOpenEvent);
    return () => {
      window.removeEventListener('keydown', handleKeyDown);
      window.removeEventListener(OPEN_QUICK_JUMP_EVENT, handleOpenEvent);
    };
  }, [access.canViewDevice, open]);

  // 弹窗打开时自动聚焦搜索框并懒加载代理主机地址
  useEffect(() => {
    if (!open) return undefined;
    const focusTimer = window.setTimeout(() => {
      inputRef.current?.focus();
      inputRef.current?.select();
    }, 30);

    if (!proxyHostFetchedRef.current) {
      proxyHostFetchedRef.current = true;
      getProxyOverview({ silent: true })
        .then((ov) => {
          if (ov?.publicHost) {
            setProxyHost(ov.publicHost);
          }
        })
        .catch(() => {
          proxyHostFetchedRef.current = false;
        });
    }

    return () => {
      window.clearTimeout(focusTimer);
    };
  }, [open]);

  // 空输入态：后台拉取星标与最近访问设备的最新在线/端口/IP 状态；若两者均空则拉取少量在役设备兜底
  const idleIdsKey = useMemo(() => {
    const merged = new Set<number>();
    starredIds.forEach((id) => merged.add(id));
    recentDevices.forEach((r) => merged.add(r.id));
    return Array.from(merged).slice(0, 40).join(',');
  }, [starredIds, recentDevices]);

  useEffect(() => {
    if (!open || query.trim() !== '') return undefined;
    let cancelled = false;
    setIdleLoading(true);

    if (idleIdsKey) {
      const idCount = idleIdsKey.split(',').length;
      listDevices({
        status: 'all',
        deviceIds: idleIdsKey,
        pageSize: Math.max(idCount, 20),
      })
        .then((res) => {
          if (cancelled) return;
          const nextMap: Record<number, API.Device> = {};
          (res?.list || []).forEach((dev) => {
            nextMap[dev.id] = dev;
          });
          setLiveMap(nextMap);
        })
        .catch(() => {
          // keep cached recent summary when refresh fails
        })
        .finally(() => {
          if (!cancelled) setIdleLoading(false);
        });
    } else {
      listDevices({ status: 'active', pageSize: 8 })
        .then((res) => {
          if (cancelled) return;
          setFallbackActive(res?.list || []);
        })
        .catch(() => {
          if (!cancelled) setFallbackActive([]);
        })
        .finally(() => {
          if (!cancelled) setIdleLoading(false);
        });
    }

    return () => {
      cancelled = true;
    };
  }, [open, query, idleIdsKey]);

  // 输入检索态：200ms 防抖搜索
  useEffect(() => {
    if (!open) return undefined;
    const trimmed = query.trim();
    if (!trimmed) {
      setSearchLoading(false);
      setSearchResults([]);
      setSearchTotal(0);
      return undefined;
    }

    const reqSeq = ++searchSeqRef.current;
    setSearchLoading(true);
    const timer = window.setTimeout(() => {
      listDevices({ status: 'all', pageSize: 12, keyword: trimmed })
        .then((res) => {
          if (reqSeq !== searchSeqRef.current) return;
          setSearchResults(res?.list || []);
          setSearchTotal(res?.total ?? (res?.list?.length || 0));
          setActiveIndex(0);
        })
        .catch(() => {
          if (reqSeq !== searchSeqRef.current) return;
          setSearchResults([]);
          setSearchTotal(0);
        })
        .finally(() => {
          if (reqSeq === searchSeqRef.current) {
            setSearchLoading(false);
          }
        });
    }, 200);

    return () => {
      window.clearTimeout(timer);
    };
  }, [open, query]);

  const recentById = useMemo(() => {
    const map: Record<number, RecentDeviceEntry> = {};
    recentDevices.forEach((r) => {
      map[r.id] = r;
    });
    return map;
  }, [recentDevices]);

  const sections = useMemo(() => {
    const trimmed = query.trim();
    if (trimmed) {
      const rows: QuickRowEntry[] = searchResults.map((dev) => ({
        rowKey: `search-${dev.id}`,
        section: 'search',
        device: toQuickDeviceItem(dev),
      }));
      return [
        {
          key: 'search' as const,
          title: `搜索结果${searchTotal > 0 ? `（匹配 ${searchTotal} 台${searchTotal > rows.length ? `，展示前 ${rows.length} 台` : ''}）` : ''}`,
          rows,
        },
      ];
    }

    const list: {
      key: 'starred' | 'recent' | 'active';
      title: string;
      rows: QuickRowEntry[];
    }[] = [];

    if (starredIds.length > 0) {
      const starredRows: QuickRowEntry[] = [];
      starredIds.forEach((id) => {
        const live = liveMap[id];
        const recent = recentById[id];
        if (live) {
          starredRows.push({
            rowKey: `starred-${id}`,
            section: 'starred',
            device: toQuickDeviceItem(live),
          });
        } else if (recent) {
          starredRows.push({
            rowKey: `starred-${id}`,
            section: 'starred',
            device: recentToQuickItem(recent),
          });
        } else if (idleLoading) {
          starredRows.push({
            rowKey: `starred-${id}`,
            section: 'starred',
            device: { id, name: `设备 #${id}`, isLive: false },
          });
        }
      });
      if (starredRows.length > 0) {
        list.push({
          key: 'starred',
          title: `星标常用 (${starredRows.length})`,
          rows: starredRows,
        });
      }
    }

    if (recentDevices.length > 0) {
      const recentRows: QuickRowEntry[] = recentDevices.map((entry) => ({
        rowKey: `recent-${entry.id}`,
        section: 'recent',
        device: recentToQuickItem(entry, liveMap[entry.id]),
      }));
      list.push({
        key: 'recent',
        title: `最近访问 (${recentRows.length})`,
        rows: recentRows,
      });
    }

    if (list.length === 0 && fallbackActive.length > 0) {
      list.push({
        key: 'active',
        title: `在役设备快捷入口 (${fallbackActive.length})`,
        rows: fallbackActive.map((dev) => ({
          rowKey: `active-${dev.id}`,
          section: 'active',
          device: toQuickDeviceItem(dev),
        })),
      });
    }

    return list;
  }, [query, searchResults, searchTotal, starredIds, liveMap, recentById, recentDevices, idleLoading, fallbackActive]);

  const flatRows = useMemo(
    () => sections.flatMap((sec) => sec.rows),
    [sections],
  );

  // 确保 activeIndex 始终落在有效区间内
  useEffect(() => {
    if (flatRows.length === 0) {
      setActiveIndex(0);
    } else if (activeIndex >= flatRows.length) {
      setActiveIndex(flatRows.length - 1);
    }
  }, [flatRows.length, activeIndex]);

  // 键盘移动时自动滚入可视区域
  useEffect(() => {
    if (!open) return;
    const current = flatRows[activeIndex];
    if (!current) return;
    const node = rowRefs.current[current.rowKey];
    if (node && typeof node.scrollIntoView === 'function') {
      node.scrollIntoView({ block: 'nearest' });
    }
  }, [open, activeIndex, flatRows]);

  const closePalette = useCallback(() => {
    setOpen(false);
  }, []);

  const triggerOpenRemote = useCallback(
    (devId: number) => {
      if (!canRemote || !onOpenRemote) return;
      closePalette();
      onOpenRemote(devId);
    },
    [canRemote, onOpenRemote, closePalette],
  );

  const triggerOpenDetail = useCallback(
    (devId: number, tab = 'overview') => {
      closePalette();
      onOpenDetail(devId, tab);
    },
    [onOpenDetail, closePalette],
  );

  const triggerLocateInList = useCallback(
    (devId: number) => {
      closePalette();
      history.push(`/devices/list?deviceId=${devId}`);
    },
    [closePalette],
  );

  const triggerDefaultAction = useCallback(
    (dev: QuickDeviceItem) => {
      if (effectiveEnterAction === 'remote' && canRemote && onOpenRemote) {
        triggerOpenRemote(dev.id);
      } else {
        triggerOpenDetail(dev.id, 'overview');
      }
    },
    [effectiveEnterAction, canRemote, onOpenRemote, triggerOpenRemote, triggerOpenDetail],
  );

  const handleModalKeyDown = useCallback(
    (e: React.KeyboardEvent<HTMLDivElement>) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        closePalette();
        return;
      }
      if (e.key === 'ArrowDown') {
        if (flatRows.length === 0) return;
        e.preventDefault();
        setActiveIndex((prev) => (prev + 1) % flatRows.length);
        return;
      }
      if (e.key === 'ArrowUp') {
        if (flatRows.length === 0) return;
        e.preventDefault();
        setActiveIndex((prev) => (prev - 1 + flatRows.length) % flatRows.length);
        return;
      }
      if (e.key === 'Enter') {
        const activeTag = (document.activeElement as HTMLElement | null)?.tagName;
        if (activeTag === 'BUTTON') {
          return;
        }
        const activeRow = flatRows[activeIndex];
        if (!activeRow) return;
        e.preventDefault();
        triggerDefaultAction(activeRow.device);
      }
    },
    [flatRows, activeIndex, closePalette, triggerDefaultAction],
  );

  if (!access.canViewDevice) return null;

  const activeRow = flatRows[activeIndex];
  let runningIdx = 0;

  return (
    <>
      <style>{`
        .pm-quick-jump-modal .ant-modal-content {
          padding: 0 !important;
          border-radius: 14px !important;
          overflow: hidden;
        }
        .pm-quick-jump-row {
          display: flex;
          align-items: center;
          justify-content: space-between;
          gap: 10px;
          padding: 9px 12px;
          border-radius: 9px;
          border: 1px solid transparent;
          cursor: pointer;
          transition: background-color 0.14s ease, border-color 0.14s ease;
        }
        .pm-quick-jump-row:hover {
          background-color: #f8fafc;
        }
        .pm-quick-jump-row.is-active {
          background-color: #eff6ff;
          border-color: #93c5fd;
        }
        .pm-quick-jump-row:focus-visible,
        .pm-quick-jump-action-btn:focus-visible,
        .pm-quick-jump-pref-btn:focus-visible {
          outline: 2px solid #1677ff !important;
          outline-offset: 2px !important;
        }
        .pm-quick-jump-pref-btn {
          border: none;
          background: transparent;
          padding: 2px 8px;
          border-radius: 6px;
          font-size: 12px;
          line-height: 20px;
          cursor: pointer;
          color: #475569;
          transition: background-color 0.15s ease, color 0.15s ease;
        }
        .pm-quick-jump-pref-btn[aria-pressed="true"] {
          background: #1677ff;
          color: #ffffff;
          font-weight: 500;
        }
        .pm-quick-jump-pref-btn:disabled {
          opacity: 0.45;
          cursor: not-allowed;
        }
      `}</style>
      <Modal
        open={open}
        onCancel={closePalette}
        footer={null}
        closable={false}
        destroyOnClose
        maskClosable
        keyboard={false}
        width="min(780px, 94vw)"
        style={{ top: '10vh' }}
        className="pm-quick-jump-modal"
        aria-label="快速找机命令面板"
      >
        <div onKeyDown={handleModalKeyDown} role="dialog" aria-label="快速找机命令面板">
          {/* 顶部搜索栏 + 回车默认动作偏好开关 */}
          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              flexWrap: 'wrap',
              gap: 10,
              padding: '12px 14px',
              borderBottom: '1px solid #e2e8f0',
              background: '#ffffff',
            }}
          >
            <Input
              ref={inputRef}
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              allowClear
              variant="borderless"
              size="large"
              style={{ flex: '1 1 260px', paddingInline: 0 }}
              prefix={<SearchOutlined style={{ color: '#64748b', fontSize: 16 }} />}
              suffix={
                searchLoading || idleLoading ? <Spin size="small" /> : undefined
              }
              placeholder="搜名称、#ID、编号、:端口、归属人、微信号、IMEI、公网IP..."
              aria-label="搜索设备关键词"
              role="combobox"
              aria-expanded={open}
              aria-controls="pm-quick-jump-listbox"
              aria-activedescendant={activeRow ? `pm-qj-opt-${activeRow.rowKey}` : undefined}
            />
            <div
              role="group"
              aria-label="回车默认打开动作"
              style={{
                display: 'inline-flex',
                alignItems: 'center',
                gap: 2,
                padding: 2,
                borderRadius: 8,
                background: '#f1f5f9',
                border: '1px solid #e2e8f0',
                flexShrink: 0,
              }}
            >
              <span style={{ fontSize: 11, color: '#64748b', paddingInline: 6 }}>回车默认</span>
              <button
                type="button"
                className="pm-quick-jump-pref-btn"
                aria-pressed={effectiveEnterAction === 'remote'}
                disabled={!canRemote}
                title={canRemote ? '按 Enter 直接打开远程控制台' : '当前账号无远程控制权限'}
                onClick={() => handleChangeEnterAction('remote')}
              >
                远控
              </button>
              <button
                type="button"
                className="pm-quick-jump-pref-btn"
                aria-pressed={effectiveEnterAction === 'detail'}
                title="按 Enter 直接打开设备详情弹窗"
                onClick={() => handleChangeEnterAction('detail')}
              >
                详情
              </button>
            </div>
          </div>

          {/* 列表结果区 */}
          <div
            id="pm-quick-jump-listbox"
            role="listbox"
            aria-label="匹配设备列表"
            style={{
              maxHeight: 'min(58vh, 460px)',
              overflowY: 'auto',
              padding: '8px 10px 10px',
              background: '#ffffff',
            }}
          >
            {flatRows.length === 0 ? (
              <div style={{ padding: '28px 12px' }}>
                {searchLoading || idleLoading ? (
                  <div style={{ textAlign: 'center', padding: 16 }}>
                    <Spin tip="正在检索设备..." />
                  </div>
                ) : (
                  <Empty
                    image={Empty.PRESENTED_IMAGE_SIMPLE}
                    description={
                      query.trim()
                        ? `未找到匹配「${query.trim()}」的设备（支持 #ID、:端口、编号、微信号、归属人、公网IP）`
                        : '暂无星标或最近访问设备，请直接输入关键词检索'
                    }
                  />
                )}
              </div>
            ) : (
              sections.map((section) => {
                if (section.rows.length === 0) return null;
                return (
                  <div key={section.key} style={{ marginBottom: 8 }}>
                    <div
                      style={{
                        display: 'flex',
                        alignItems: 'center',
                        gap: 6,
                        padding: '4px 8px 6px',
                        fontSize: 12,
                        fontWeight: 600,
                        color: '#64748b',
                      }}
                    >
                      {section.key === 'starred' && (
                        <StarFilled style={{ color: '#f59e0b', fontSize: 12 }} />
                      )}
                      {section.key === 'recent' && (
                        <ClockCircleOutlined style={{ color: '#3b82f6', fontSize: 12 }} />
                      )}
                      {section.key === 'active' && (
                        <ThunderboltOutlined style={{ color: '#10b981', fontSize: 12 }} />
                      )}
                      {section.key === 'search' && (
                        <SearchOutlined style={{ color: '#6366f1', fontSize: 12 }} />
                      )}
                      <span>{section.title}</span>
                    </div>

                    <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                      {section.rows.map((entry) => {
                        const rowIdx = runningIdx;
                        runningIdx += 1;
                        const isActive = rowIdx === activeIndex;
                        const dev = entry.device;
                        const starred = isStarred(dev.id);
                        const hasProxy = Boolean(dev.proxyPort && dev.proxyPort > 0);
                        const proxyAddr = hasProxy ? `${proxyHost}:${dev.proxyPort}` : '';

                        return (
                          <div
                            key={entry.rowKey}
                            id={`pm-qj-opt-${entry.rowKey}`}
                            ref={(el) => {
                              rowRefs.current[entry.rowKey] = el;
                            }}
                            role="option"
                            aria-selected={isActive}
                            className={`pm-quick-jump-row${isActive ? ' is-active' : ''}`}
                            onMouseEnter={() => setActiveIndex(rowIdx)}
                            onClick={() => triggerDefaultAction(dev)}
                          >
                            {/* 左侧设备主信息 */}
                            <div style={{ minWidth: 0, flex: 1 }}>
                              <div
                                style={{
                                  display: 'flex',
                                  alignItems: 'center',
                                  flexWrap: 'wrap',
                                  gap: 6,
                                }}
                              >
                                <span
                                  aria-label={dev.isOnline ? '在线' : '离线'}
                                  style={{
                                    width: 8,
                                    height: 8,
                                    borderRadius: '50%',
                                    backgroundColor: dev.isOnline ? '#22c55e' : '#94a3b8',
                                    flexShrink: 0,
                                  }}
                                />
                                <span
                                  style={{
                                    fontWeight: 600,
                                    fontSize: 13.5,
                                    color: '#0f172a',
                                    overflow: 'hidden',
                                    textOverflow: 'ellipsis',
                                    whiteSpace: 'nowrap',
                                    maxWidth: 200,
                                  }}
                                >
                                  {dev.name}
                                </span>
                                <span
                                  className="pm-mono"
                                  style={{ fontSize: 11.5, color: '#64748b' }}
                                >
                                  #{dev.id}
                                </span>
                                {dev.assetCode && (
                                  <Tag
                                    color="geekblue"
                                    className="pm-mono"
                                    style={{ marginInlineEnd: 0, fontSize: 11, lineHeight: '18px' }}
                                  >
                                    {dev.assetCode}
                                  </Tag>
                                )}
                                {dev.groupName && (
                                  <Tag
                                    style={{ marginInlineEnd: 0, fontSize: 11, lineHeight: '18px' }}
                                  >
                                    {dev.groupName}
                                  </Tag>
                                )}
                                {dev.status === -1 && (
                                  <Tag
                                    color="default"
                                    style={{ marginInlineEnd: 0, fontSize: 11, lineHeight: '18px' }}
                                  >
                                    已停用
                                  </Tag>
                                )}
                                {dev.quotaExceeded && (
                                  <Tag
                                    color="error"
                                    icon={<StopOutlined />}
                                    style={{ marginInlineEnd: 0, fontSize: 11, lineHeight: '18px' }}
                                  >
                                    超额熔断
                                  </Tag>
                                )}
                              </div>

                              <div
                                style={{
                                  display: 'flex',
                                  alignItems: 'center',
                                  flexWrap: 'wrap',
                                  gap: '2px 10px',
                                  marginTop: 3,
                                  paddingLeft: 14,
                                  fontSize: 12,
                                  color: '#64748b',
                                }}
                              >
                                {dev.ownerName && <span>归属: {dev.ownerName}</span>}
                                {dev.wechatAccount && (
                                  <span className="pm-mono">微信: {dev.wechatAccount}</span>
                                )}
                                {hasProxy && (
                                  <span
                                    className="pm-mono"
                                    style={{
                                      color: dev.proxyPortEnabled ? '#15803d' : '#64748b',
                                      fontWeight: dev.proxyPortEnabled ? 500 : 400,
                                    }}
                                  >
                                    {dev.cellularReady ? '4G ' : ''}:{dev.proxyPort}
                                  </span>
                                )}
                                {dev.publicIp && (
                                  <span className="pm-mono">
                                    {dev.publicIp}
                                    {dev.carrier ? ` (${dev.carrier})` : ''}
                                  </span>
                                )}
                                {typeof dev.batteryLevel === 'number' && dev.batteryLevel > 0 && (
                                  <span
                                    style={{
                                      color:
                                        dev.batteryLevel <= 20
                                          ? '#d97706'
                                          : '#64748b',
                                    }}
                                  >
                                    电量 {dev.batteryLevel}%{dev.isCharging ? '⚡' : ''}
                                  </span>
                                )}
                              </div>
                            </div>

                            {/* 右侧单行快捷操作按钮组 */}
                            <Space
                              size={2}
                              style={{ flexShrink: 0 }}
                              onClick={(e) => e.stopPropagation()}
                            >
                              {canRemote && (
                                <Tooltip title="打开双通道远程控制台">
                                  <Button
                                    type={isActive && effectiveEnterAction === 'remote' ? 'primary' : 'text'}
                                    size="small"
                                    className="pm-quick-jump-action-btn"
                                    icon={<DesktopOutlined />}
                                    aria-label={`远控 ${dev.name}`}
                                    onClick={() => triggerOpenRemote(dev.id)}
                                  >
                                    远控
                                  </Button>
                                </Tooltip>
                              )}
                              <Tooltip title="打开设备详情弹窗">
                                <Button
                                  type={isActive && effectiveEnterAction === 'detail' ? 'primary' : 'text'}
                                  size="small"
                                  className="pm-quick-jump-action-btn"
                                  icon={<EyeOutlined />}
                                  aria-label={`详情 ${dev.name}`}
                                  onClick={() => triggerOpenDetail(dev.id, 'overview')}
                                >
                                  详情
                                </Button>
                              </Tooltip>
                              <Tooltip title="直达实时运行日志">
                                <Button
                                  type="text"
                                  size="small"
                                  className="pm-quick-jump-action-btn"
                                  icon={<FileTextOutlined />}
                                  aria-label={`查看 ${dev.name} 实时日志`}
                                  onClick={() => triggerOpenDetail(dev.id, 'logs')}
                                >
                                  日志
                                </Button>
                              </Tooltip>
                              {hasProxy && (
                                <Tooltip title={`复制代理地址 (${proxyAddr})`}>
                                  <Button
                                    type="text"
                                    size="small"
                                    className="pm-quick-jump-action-btn"
                                    icon={<CopyOutlined />}
                                    aria-label={`复制 ${dev.name} 代理地址`}
                                    onClick={() =>
                                      copyText(proxyAddr, `已复制代理地址 ${proxyAddr}`)
                                    }
                                  >
                                    复制代理
                                  </Button>
                                </Tooltip>
                              )}
                              <Tooltip title={starred ? '取消星标常用' : '加入星标常用'}>
                                <Button
                                  type="text"
                                  size="small"
                                  className="pm-quick-jump-action-btn"
                                  aria-label={starred ? `取消星标 ${dev.name}` : `星标 ${dev.name}`}
                                  aria-pressed={starred}
                                  icon={
                                    starred ? (
                                      <StarFilled style={{ color: '#f59e0b' }} />
                                    ) : (
                                      <StarOutlined style={{ color: '#94a3b8' }} />
                                    )
                                  }
                                  onClick={() => toggleStar(dev.id)}
                                />
                              </Tooltip>
                              <Tooltip title="在设备列表中定位该设备">
                                <Button
                                  type="text"
                                  size="small"
                                  className="pm-quick-jump-action-btn"
                                  icon={<AimOutlined />}
                                  aria-label={`在设备列表定位 ${dev.name}`}
                                  onClick={() => triggerLocateInList(dev.id)}
                                >
                                  定位
                                </Button>
                              </Tooltip>
                            </Space>
                          </div>
                        );
                      })}
                    </div>
                  </div>
                );
              })
            )}
          </div>

          {/* 底部键盘快捷键提示栏 */}
          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              flexWrap: 'wrap',
              gap: 8,
              padding: '8px 14px',
              borderTop: '1px solid #e2e8f0',
              background: '#f8fafc',
              fontSize: 12,
              color: '#64748b',
            }}
          >
            <Space size={12} wrap>
              <span>
                <Typography.Text keyboard>↑</Typography.Text>
                <Typography.Text keyboard>↓</Typography.Text> 切换
              </span>
              <span>
                <Typography.Text keyboard>Enter</Typography.Text>{' '}
                {effectiveEnterAction === 'remote' ? '打开远控' : '打开详情'}
              </span>
              <span>
                <Typography.Text keyboard>Esc</Typography.Text> 关闭
              </span>
            </Space>
            {query.trim() ? (
              <Button
                type="link"
                size="small"
                style={{ padding: 0, height: 'auto', fontSize: 12 }}
                onClick={() => {
                  const kw = query.trim();
                  closePalette();
                  history.push(`/devices/list?keyword=${encodeURIComponent(kw)}`);
                }}
              >
                在设备列表中筛选「{query.trim()}」→
              </Button>
            ) : (
              <span>技巧：输入 #ID 或 :端口号 可秒级直达</span>
            )}
          </div>
        </div>
      </Modal>
    </>
  );
};

export default DeviceQuickJumpModal;
