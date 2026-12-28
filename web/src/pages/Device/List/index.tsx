import {
  ApiOutlined,
  AppstoreAddOutlined,
  AppstoreOutlined,
  BellOutlined,
  CameraOutlined,
  CheckCircleOutlined,
  CopyOutlined,
  DeleteOutlined,
  DesktopOutlined,
  DownOutlined,
  DownloadOutlined,
  EditOutlined,
  EnvironmentOutlined,
  EyeOutlined,
  FileTextOutlined,
  GlobalOutlined,
  LineChartOutlined,
  LockOutlined,
  MergeCellsOutlined,
  MinusCircleOutlined,
  PictureOutlined,
  PlusOutlined,
  RocketOutlined,
  SafetyCertificateOutlined,
  SearchOutlined,
  StarFilled,
  StarOutlined,
  StopOutlined,
  SyncOutlined,
  ThunderboltOutlined,
  UnlockOutlined,
  UsbOutlined,
  UserOutlined,
  VideoCameraOutlined,
  WechatOutlined,
} from '@ant-design/icons';
import {
  PageContainer,
  ProFormDigit,
  ProFormSelect,
  ProFormText,
  ProFormTextArea,
  ProTable,
} from '@ant-design/pro-components';
import type { ActionType, ProColumns, ProFormInstance } from '@ant-design/pro-components';
import { history, useAccess, useLocation, useModel } from '@umijs/max';
import {
  Alert,
  AutoComplete,
  Badge,
  Button,
  Col,
  Dropdown,
  Form,
  Input,
  Modal,
  Radio,
  Row,
  Space,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd';
import type { MenuProps } from 'antd';
import type { SortOrder } from 'antd/es/table/interface';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { openDeviceQuickJump } from '@/components/Device/DeviceQuickJumpModal';
import { useDeviceWorkspace } from '@/components/Device/DeviceWorkspaceModals';
import OsBadge, {
  normalizeOsFamily,
  OS_FAMILY_VALUE_ENUM,
} from '@/components/Device/OsBadge';
import WorkspaceModal, { WorkspaceModalForm } from '@/components/Layout/WorkspaceModal';
import { useResponsiveLayout } from '@/hooks/useResponsiveLayout';
import ProxyBatchExportModal from '@/pages/Proxy/Endpoints/ProxyBatchExportModal';
import {
  captureDeviceSnapshot,
  captureWallSnapshots,
  deleteDevice,
  exportDevicesCsv,
  getDeviceById,
  getDeviceListSummary,
  getFilteredDeviceIds,
  listDevices,
  listDuplicateDevices,
  mergeDeviceFrom,
  queryDeviceApps,
  reactivateDevice,
  sendBatchDeviceCommand,
  sendDeviceCommand,
  setDeviceQuotaBypass,
  updateDevice,
} from '@/services/device';
import { listDeviceGroups } from '@/services/deviceGroup';
import {
  assignProxyPorts,
  batchManageProxyPorts,
  getProxyOverview,
  listProxyPorts,
  testDeviceProxy,
} from '@/services/proxy';
import { useDeviceQuickStore } from '@/utils/deviceQuickStore';
import {
  copyText,
  formatBytes,
  formatRelativeTime,
  formatSizeMB,
  MCMS_STATUS_MAP,
  parseDeviceCustomFields,
  serializeDeviceCustomFields,
} from '@/utils/format';
import {
  BatchClipboardPushModal,
  BatchEditProfileModal,
  BatchEnterprisePolicyModal,
  BatchLifecycleModal,
  BatchOtaPushModal,
  BatchProxyTestModal,
  BatchWallpaperModal,
} from './components/DeviceBatchModals';
import DeviceSnapshotPopover from './components/DeviceSnapshotPopover';
import DeviceStatusPillsBar from './components/DeviceStatusPillsBar';
import type { DeviceStatusPillKey } from './components/DeviceStatusPillsBar';

const FORM_FILTER_KEYS = [
  'keyword',
  'groupId',
  'status',
  'online',
  'cellularReady',
  'carrier',
  'publicIp',
  'proxyState',
  'quotaState',
  'remoteChannel',
  'batteryState',
  'agentChannel',
  'agentVersion',
  'brand',
  'osFamily',
  'tag',
  'securityRisk',
  'mcmsStatus',
  'enterpriseMode',
] as const;

type FormFilterKey = (typeof FORM_FILTER_KEYS)[number];
type FilterRecord = Partial<Record<FormFilterKey, string>>;

interface SortState {
  field?: string;
  order?: SortOrder;
}

const VALID_SORT_FIELDS = new Set([
  'id',
  'name',
  'assetCode',
  'batteryLevel',
  'memoryUsedMb',
  'agentVersionCode',
  'lastHeartbeatAt',
  'createdAt',
  'todayTraffic',
  'monthTraffic',
]);

function normalizeSortOrder(raw: string | null | undefined): SortOrder {
  if (!raw) return null;
  const lower = raw.toLowerCase();
  if (lower === 'asc' || lower === 'ascend') return 'ascend';
  if (lower === 'desc' || lower === 'descend') return 'descend';
  return null;
}

function parseUrlSearch(search: string): {
  filters: FilterRecord;
  deviceId?: string;
  starredOnly: boolean;
  sort: SortState;
  openDetail?: string;
  openRemote?: string;
  detailTab?: string;
} {
  const sp = new URLSearchParams(search);
  const filters: FilterRecord = {};
  FORM_FILTER_KEYS.forEach((key) => {
    const val = sp.get(key);
    if (val != null && val.trim() !== '') {
      filters[key] = val.trim();
    }
  });
  const deviceId = sp.get('deviceId')?.trim() || undefined;
  const starredOnly = sp.get('starred') === '1' || sp.get('starred') === 'true';
  const rawSortField = sp.get('sortField')?.trim() || undefined;
  const sortOrder = normalizeSortOrder(sp.get('sortOrder'));
  const sort: SortState =
    rawSortField && VALID_SORT_FIELDS.has(rawSortField) && sortOrder
      ? { field: rawSortField, order: sortOrder }
      : { field: undefined, order: null };

  return {
    filters,
    deviceId,
    starredOnly,
    sort,
    openDetail: sp.get('openDetail')?.trim() || undefined,
    openRemote: sp.get('openRemote')?.trim() || undefined,
    detailTab: sp.get('tab')?.trim() || undefined,
  };
}

function buildUrlSearch(params: {
  filters: FilterRecord;
  deviceId?: string;
  starredOnly: boolean;
  sort: SortState;
}): string {
  const sp = new URLSearchParams();
  FORM_FILTER_KEYS.forEach((key) => {
    const val = params.filters[key];
    if (val != null && String(val).trim() !== '') {
      if (key === 'status' && val === 'active') return;
      sp.set(key, String(val).trim());
    }
  });
  if (params.deviceId) {
    sp.set('deviceId', params.deviceId);
  }
  if (params.starredOnly) {
    sp.set('starred', '1');
  }
  if (params.sort.field && params.sort.order) {
    sp.set('sortField', params.sort.field);
    sp.set('sortOrder', params.sort.order);
  }
  const str = sp.toString();
  return str ? `?${str}` : '';
}

function parseTags(raw?: string): string[] {
  if (!raw) return [];
  return raw
    .split(/[,，]/)
    .map((t) => t.trim())
    .filter(Boolean);
}

const DeviceListPage: React.FC = () => {
  const access = useAccess();
  const location = useLocation();
  const { initialState } = useModel('@@initialState');
  const { unpinTableFixed } = useResponsiveLayout();
  const actionRef = useRef<ActionType>();
  const formRef = useRef<ProFormInstance>();

  const initialParsed = useMemo(() => parseUrlSearch(location.search), []);

  const { starredIds, isStarred, toggleStar } = useDeviceQuickStore(initialState?.currentUser?.id);
  const starredIdsRef = useRef<number[]>(starredIds);
  starredIdsRef.current = starredIds;

  const [summary, setSummary] = useState<API.DeviceListSummary | null>(null);
  const [summaryLoading, setSummaryLoading] = useState(false);

  const [groups, setGroups] = useState<API.DeviceGroup[]>([]);
  const [duplicates, setDuplicates] = useState<API.DuplicateGroup[]>([]);
  const [selectedRowKeys, setSelectedRowKeys] = useState<number[]>([]);
  const [tableTotal, setTableTotal] = useState<number>(0);
  const [selectingAllFiltered, setSelectingAllFiltered] = useState(false);
  const [exportingCsv, setExportingCsv] = useState(false);

  // Filter / URL sync state
  const [activeFilters, setActiveFilters] = useState<FilterRecord>(initialParsed.filters);
  const [deviceIdFilter, setDeviceIdFilter] = useState<string | undefined>(initialParsed.deviceId);
  const deviceIdFilterRef = useRef<string | undefined>(initialParsed.deviceId);
  deviceIdFilterRef.current = deviceIdFilter;

  const [starredOnly, setStarredOnly] = useState<boolean>(initialParsed.starredOnly);
  const starredOnlyRef = useRef<boolean>(initialParsed.starredOnly);
  starredOnlyRef.current = starredOnly;

  const [sortState, setSortState] = useState<SortState>(initialParsed.sort);
  const sortStateRef = useRef<SortState>(initialParsed.sort);
  sortStateRef.current = sortState;

  const lastQueryParamsRef = useRef<Record<string, any>>({});
  const lastSyncedSearchRef = useRef<string>(location.search);
  const handledDeepLinkRef = useRef<string>('');

  // Single-row modals
  const [editOpen, setEditOpen] = useState(false);
  const [editingDevice, setEditingDevice] = useState<API.Device | null>(null);
  const [mergeOpen, setMergeOpen] = useState(false);
  const [merging, setMerging] = useState(false);

  const [deleteTarget, setDeleteTarget] = useState<API.Device | null>(null);
  const [deleteMode, setDeleteMode] = useState<'disable' | 'permanent'>('disable');
  const [deleteConfirmText, setDeleteConfirmText] = useState('');
  const [deleting, setDeleting] = useState(false);

  // Batch modals
  const [batchEditOpen, setBatchEditOpen] = useState(false);
  const [batchOtaOpen, setBatchOtaOpen] = useState(false);
  const [batchWallpaperOpen, setBatchWallpaperOpen] = useState(false);
  const [batchPolicyOpen, setBatchPolicyOpen] = useState(false);
  const [batchProxyTestOpen, setBatchProxyTestOpen] = useState(false);
  const [batchClipboardOpen, setBatchClipboardOpen] = useState(false);
  const [clipboardSingleDevice, setClipboardSingleDevice] = useState<API.Device | null>(null);
  const [batchLifecycleOpen, setBatchLifecycleOpen] = useState(false);
  const [batchLifecycleAction, setBatchLifecycleAction] = useState<
    'disable' | 'reactivate' | 'permanent_delete'
  >('disable');

  // Proxy batch export integration
  const [proxyHost, setProxyHost] = useState<string>(() =>
    typeof window !== 'undefined' ? window.location.hostname : '127.0.0.1',
  );
  const [proxyPolicy, setProxyPolicy] = useState<API.DedicatedProxyPolicy | null>(null);
  const [proxyExportOpen, setProxyExportOpen] = useState(false);
  const [proxyExportPorts, setProxyExportPorts] = useState<API.DeviceProxyPort[]>([]);
  const [proxyExportDeviceIds, setProxyExportDeviceIds] = useState<number[] | undefined>(undefined);

  const [testingProxyId, setTestingProxyId] = useState<number | null>(null);
  const [quotaBypassingId, setQuotaBypassingId] = useState<number | null>(null);

  const refreshSummary = useCallback(async () => {
    setSummaryLoading(true);
    try {
      const data = await getDeviceListSummary();
      setSummary(data);
    } catch {
      // ignore summary fetch error
    } finally {
      setSummaryLoading(false);
    }
  }, []);

  const refreshTableAndSummary = useCallback(() => {
    actionRef.current?.reload();
    refreshSummary();
  }, [refreshSummary]);

  const { openDetail, openRemote, workspaceModals } = useDeviceWorkspace(() => {
    refreshTableAndSummary();
  });

  // Handle external URL changes (e.g., QuickJumpModal navigating to /devices/list?deviceId=xxx or openDetail/openRemote)
  useEffect(() => {
    const parsed = parseUrlSearch(location.search);
    const wasSynced = location.search === lastSyncedSearchRef.current;

    // One-shot deep-link modals
    const deepKey = `${parsed.openDetail || ''}|${parsed.openRemote || ''}|${parsed.detailTab || ''}`;
    let effectiveSearch = location.search;
    if ((parsed.openDetail || parsed.openRemote) && handledDeepLinkRef.current !== deepKey) {
      handledDeepLinkRef.current = deepKey;
      if (parsed.openDetail) {
        openDetail(parsed.openDetail, parsed.detailTab);
      } else if (parsed.openRemote && access.canRemoteControl) {
        openRemote(parsed.openRemote);
      }
      const sp = new URLSearchParams(location.search);
      sp.delete('openDetail');
      sp.delete('openRemote');
      sp.delete('tab');
      effectiveSearch = sp.toString() ? `?${sp.toString()}` : '';
      lastSyncedSearchRef.current = effectiveSearch;
      history.replace({ pathname: location.pathname, search: effectiveSearch });
    }

    if (wasSynced) {
      return;
    }
    lastSyncedSearchRef.current = effectiveSearch;

    const resetPatch: Record<string, any> = {};
    FORM_FILTER_KEYS.forEach((k) => {
      resetPatch[k] = parsed.filters[k] ?? undefined;
    });
    setActiveFilters(parsed.filters);
    setDeviceIdFilter(parsed.deviceId);
    deviceIdFilterRef.current = parsed.deviceId;
    setStarredOnly(parsed.starredOnly);
    starredOnlyRef.current = parsed.starredOnly;
    setSortState(parsed.sort);
    sortStateRef.current = parsed.sort;
    formRef.current?.setFieldsValue(resetPatch);
    formRef.current?.submit();
  }, [location.search, location.pathname, openDetail, openRemote, access.canRemoteControl]);

  const tableExtraParams = useMemo(
    () => ({
      __sortField: sortState.field || '',
      __sortOrder: sortState.order || '',
      __deviceId: deviceIdFilter || '',
      __starredKey: starredOnly ? `1:${starredIds.join(',')}` : '0',
    }),
    [sortState.field, sortState.order, deviceIdFilter, starredOnly, starredIds],
  );

  const loadMeta = useCallback(async () => {
    try {
      const [gList, dupList, ov] = await Promise.all([
        listDeviceGroups().catch(() => []),
        listDuplicateDevices().catch(() => []),
        access.canViewProxy
          ? getProxyOverview({ silent: true }).catch(() => null)
          : Promise.resolve(null),
      ]);
      setGroups(Array.isArray(gList) ? gList : []);
      setDuplicates(Array.isArray(dupList) ? dupList : []);
      if (ov?.publicHost) {
        setProxyHost(ov.publicHost);
      }
      if (ov?.policy) {
        setProxyPolicy(ov.policy);
      }
    } catch {}
  }, [access.canViewProxy]);

  useEffect(() => {
    loadMeta();
    refreshSummary();
  }, [loadMeta, refreshSummary]);

  const activePill = useMemo<DeviceStatusPillKey | null>(() => {
    if (starredOnly) return 'starred';
    if (activeFilters.status === 'disabled' || activeFilters.status === '-1') return 'disabled';
    if (activeFilters.quotaState === 'exceeded') return 'quota_exceeded';
    if (activeFilters.batteryState === 'low') return 'low_battery';
    if (activeFilters.remoteChannel === 'any') return 'remote_ready';
    if (activeFilters.groupId === '0' || activeFilters.groupId === 'ungrouped') return 'ungrouped';
    if (activeFilters.cellularReady === 'true') return 'cellular';
    if (activeFilters.online === 'true') return 'online';
    if (activeFilters.online === 'false') return 'offline';
    if (!activeFilters.status || activeFilters.status === 'active') {
      const hasOtherFilter = FORM_FILTER_KEYS.some(
        (k) => k !== 'status' && Boolean(activeFilters[k]),
      );
      if (!hasOtherFilter && !deviceIdFilter) {
        return 'all_active';
      }
    }
    return null;
  }, [activeFilters, starredOnly, deviceIdFilter]);

  const hasActiveFilters = useMemo(() => {
    if (starredOnly || deviceIdFilter) return true;
    if (sortState.field && sortState.order) return true;
    return FORM_FILTER_KEYS.some((k) => {
      const val = activeFilters[k];
      if (!val) return false;
      if (k === 'status' && val === 'active') return false;
      return true;
    });
  }, [activeFilters, starredOnly, deviceIdFilter, sortState]);

  const applyFilterPatch = useCallback(
    (
      patch: Record<string, string | undefined>,
      opts?: { starredOnly?: boolean; deviceId?: string | undefined; clearSort?: boolean },
    ) => {
      if (opts?.starredOnly !== undefined) {
        setStarredOnly(opts.starredOnly);
        starredOnlyRef.current = opts.starredOnly;
      }
      if (opts && 'deviceId' in opts) {
        setDeviceIdFilter(opts.deviceId);
        deviceIdFilterRef.current = opts.deviceId;
      }
      if (opts?.clearSort) {
        const emptySort: SortState = { field: undefined, order: null };
        setSortState(emptySort);
        sortStateRef.current = emptySort;
      }
      formRef.current?.setFieldsValue(patch);
      formRef.current?.submit();
    },
    [],
  );

  const handleSelectPill = useCallback(
    (key: DeviceStatusPillKey) => {
      // Toggle off active pill (except all_active) back to default active list
      const targetKey: DeviceStatusPillKey =
        activePill === key && key !== 'all_active' ? 'all_active' : key;

      const patch: Record<string, string | undefined> = {
        status: 'active',
        online: undefined,
        cellularReady: undefined,
        quotaState: undefined,
        batteryState: undefined,
        remoteChannel: undefined,
      };
      if (activeFilters.groupId === '0' || activeFilters.groupId === 'ungrouped') {
        patch.groupId = undefined;
      }

      let nextStarred = false;
      switch (targetKey) {
        case 'online':
          patch.online = 'true';
          break;
        case 'offline':
          patch.online = 'false';
          break;
        case 'cellular':
          patch.cellularReady = 'true';
          break;
        case 'quota_exceeded':
          patch.quotaState = 'exceeded';
          break;
        case 'low_battery':
          patch.batteryState = 'low';
          break;
        case 'remote_ready':
          patch.remoteChannel = 'any';
          break;
        case 'ungrouped':
          patch.groupId = '0';
          break;
        case 'starred':
          patch.status = 'all';
          nextStarred = true;
          break;
        case 'disabled':
          patch.status = 'disabled';
          break;
        case 'all_active':
        default:
          patch.status = undefined;
          break;
      }

      applyFilterPatch(patch, { starredOnly: nextStarred, deviceId: undefined });
    },
    [activePill, activeFilters.groupId, applyFilterPatch],
  );

  const handleClearFilters = useCallback(() => {
    const emptyPatch: Record<string, undefined> = {};
    FORM_FILTER_KEYS.forEach((k) => {
      emptyPatch[k] = undefined;
    });
    applyFilterPatch(emptyPatch, { starredOnly: false, deviceId: undefined, clearSort: true });
  }, [applyFilterPatch]);

  const handleQuickTagFilter = useCallback(
    (tagName: string) => {
      applyFilterPatch({ tag: tagName });
    },
    [applyFilterPatch],
  );

  const handleQuotaBypass = async (record: API.Device, mode: API.DeviceQuotaBypassMode) => {
    setQuotaBypassingId(record.id);
    try {
      await setDeviceQuotaBypass(record.id, mode);
      const labelMap: Record<API.DeviceQuotaBypassMode, string> = {
        today: '已解除今日流量限流（当日内豁免熔断）',
        month: '已解除本月流量限流（当月内豁免熔断）',
        clear: '已恢复流量配额自动熔断保护',
      };
      message.success(`${record.name || `设备 #${record.id}`}：${labelMap[mode]}`);
      refreshTableAndSummary();
    } finally {
      setQuotaBypassingId(null);
    }
  };

  const handleSingleCommand = async (record: API.Device, cmd: string, label: string) => {
    await sendDeviceCommand(record.id, cmd);
    message.success(`已向「${record.name || `设备 #${record.id}`}」下发「${label}」指令`);
  };

  const handleQuickTestProxy = async (record: API.Device) => {
    setTestingProxyId(record.id);
    try {
      const res = await testDeviceProxy(record.id);
      if (res.success) {
        const ispPart = res.isp ? ` · ${res.isp}` : '';
        const latPart = res.latencyMs != null ? ` · ${res.latencyMs}ms` : '';
        message.success(`4G 出口实测通过：${res.exitIp || '-'}${ispPart}${latPart}`);
        actionRef.current?.reload();
      } else {
        message.error(`4G 出口实测失败：${res.error || '设备离线或移动数据未就绪'}`);
      }
    } finally {
      setTestingProxyId(null);
    }
  };

  const openEditModal = async (record: API.Device) => {
    const fresh = await getDeviceById(record.id);
    setEditingDevice(fresh);
    setEditOpen(true);
  };

  const editInitialValues = useMemo(() => {
    if (!editingDevice) return undefined;
    return {
      ...editingDevice,
      dailyQuotaMb: editingDevice.dailyQuotaMb ?? 0,
      monthlyQuotaMb: editingDevice.monthlyQuotaMb ?? 0,
      customFieldList: parseDeviceCustomFields(editingDevice.customFields),
    };
  }, [editingDevice]);

  // Cross-page select all matching current filters
  const handleSelectAllFiltered = async () => {
    if (starredOnlyRef.current && starredIdsRef.current.length === 0) {
      message.info('当前暂无星标常用设备');
      return;
    }
    setSelectingAllFiltered(true);
    try {
      const res = await getFilteredDeviceIds(lastQueryParamsRef.current);
      const ids = Array.isArray(res?.ids) ? res.ids : [];
      setSelectedRowKeys(ids);
      if (res?.truncated) {
        message.warning(
          `当前筛选共 ${res.total} 台，已达到单次批量上限并为您勾选前 ${ids.length} 台设备`,
        );
      } else {
        message.success(`已跨页全选当前筛选结果的全部 ${ids.length} 台设备`);
      }
    } finally {
      setSelectingAllFiltered(false);
    }
  };

  // CSV export (selected or current filtered all)
  const handleExportCsv = async (mode: 'selected' | 'filtered') => {
    if (mode === 'selected') {
      if (selectedRowKeys.length === 0) {
        message.warning('请先勾选要导出的设备');
        return;
      }
    } else if (starredOnlyRef.current && starredIdsRef.current.length === 0) {
      message.info('当前筛选条件下暂无可导出的设备');
      return;
    }
    setExportingCsv(true);
    try {
      const params =
        mode === 'selected'
          ? { status: 'all', deviceIds: selectedRowKeys.join(',') }
          : { ...lastQueryParamsRef.current };
      const res = await exportDevicesCsv(params);
      message.success(`设备台账 CSV 已开始下载${res?.filename ? `（${res.filename}）` : ''}`);
    } finally {
      setExportingCsv(false);
    }
  };

  // Open ProxyBatchExportModal with specific selected deviceIds
  const openProxyExportForDevices = async (deviceIds: number[]) => {
    if (deviceIds.length === 0) return;
    try {
      const [ports, ov] = await Promise.all([
        listProxyPorts().catch(() => []),
        getProxyOverview({ silent: true }).catch(() => null),
      ]);
      setProxyExportPorts(Array.isArray(ports) ? ports : []);
      if (ov?.publicHost) setProxyHost(ov.publicHost);
      if (ov?.policy) setProxyPolicy(ov.policy);
      setProxyExportDeviceIds(deviceIds);
      setProxyExportOpen(true);
    } catch {
      message.error('加载代理端口列表失败');
    }
  };

  // Batch command / proxy actions
  const handleBatchCommand = async (cmd: string, label: string) => {
    if (selectedRowKeys.length === 0) return;
    await sendBatchDeviceCommand(selectedRowKeys, cmd);
    message.success(`已向 ${selectedRowKeys.length} 台设备下发「${label}」指令`);
  };

  const handleBatchCaptureSnapshots = async () => {
    if (selectedRowKeys.length === 0) return;
    const res = await captureWallSnapshots({
      deviceIds: selectedRowKeys,
      maxWidth: 360,
      quality: 55,
    });
    message.success(
      `已向 ${res?.dispatched ?? 0} 台在线设备下发抓拍指令（跳过离线 ${res?.skippedOffline ?? 0} 台）`,
    );
    window.setTimeout(() => actionRef.current?.reload(), 1800);
  };

  const handleBatchAssignProxy = async () => {
    if (selectedRowKeys.length === 0) return;
    await assignProxyPorts({ deviceIds: selectedRowKeys, enabled: true });
    message.success(`已为 ${selectedRowKeys.length} 台设备批量分配并启用专属代理端口`);
    refreshTableAndSummary();
  };

  const handleBatchProxyPortAction = async (
    action: 'enable' | 'disable' | 'release',
    label: string,
  ) => {
    if (selectedRowKeys.length === 0) return;
    const res = await batchManageProxyPorts({ deviceIds: selectedRowKeys, action });
    if (res?.skipped > 0) {
      message.warning(
        `${label}完成：成功 ${res.succeeded} / ${res.requested} 台，跳过 ${res.skipped} 台`,
      );
    } else {
      message.success(`${label}成功：共处理 ${res?.succeeded ?? selectedRowKeys.length} 台设备`);
    }
    refreshTableAndSummary();
  };

  const handleConfirmDelete = async () => {
    if (!deleteTarget) return;
    if (deleteMode === 'permanent' && deleteConfirmText.trim() !== 'DELETE') {
      message.error('永久删除必须完整输入 DELETE 进行确认');
      return;
    }
    setDeleting(true);
    try {
      await deleteDevice(deleteTarget.id, deleteMode === 'permanent');
      message.success(deleteMode === 'permanent' ? '设备及关联数据已永久删除' : '设备已停用');
      setSelectedRowKeys((prev) => prev.filter((id) => id !== deleteTarget.id));
      setDeleteTarget(null);
      setDeleteMode('disable');
      setDeleteConfirmText('');
      refreshTableAndSummary();
    } finally {
      setDeleting(false);
    }
  };

  const handleMerge = async (winnerId: number, loserId: number) => {
    setMerging(true);
    try {
      await mergeDeviceFrom(winnerId, loserId);
      message.success('重复设备合并成功');
      await loadMeta();
      refreshTableAndSummary();
    } finally {
      setMerging(false);
    }
  };

  const groupValueEnum = useMemo(() => {
    const map: Record<string, { text: string }> = {
      '0': { text: '未分组' },
    };
    groups.forEach((g) => {
      map[String(g.id)] = { text: g.name };
    });
    return map;
  }, [groups]);

  // Batch dropdown menus for tableAlertOptionRender
  const proxyBatchMenu: MenuProps['items'] = useMemo(
    () => [
      {
        key: 'assign',
        label: '批量分配并启用专属端口',
        icon: <PlusOutlined />,
        disabled: !access.canManageProxy,
        onClick: handleBatchAssignProxy,
      },
      {
        key: 'test',
        label: '批量 4G 出口连通性实测',
        icon: <ThunderboltOutlined />,
        disabled: !access.canViewProxy,
        onClick: () => setBatchProxyTestOpen(true),
      },
      {
        key: 'export',
        label: '导出所选设备代理配置',
        icon: <DownloadOutlined />,
        disabled: !access.canViewProxy,
        onClick: () => openProxyExportForDevices(selectedRowKeys),
      },
      { type: 'divider' },
      {
        key: 'enable',
        label: '批量启用已有专属端口',
        icon: <CheckCircleOutlined />,
        disabled: !access.canManageProxy,
        onClick: () => handleBatchProxyPortAction('enable', '批量启用端口'),
      },
      {
        key: 'disable',
        label: '批量停用专属端口',
        icon: <StopOutlined />,
        disabled: !access.canManageProxy,
        onClick: () => handleBatchProxyPortAction('disable', '批量停用端口'),
      },
      {
        key: 'release',
        label: '批量释放专属端口',
        icon: <DeleteOutlined />,
        danger: true,
        disabled: !access.canManageProxy,
        onClick: () => {
          Modal.confirm({
            title: `确认批量释放 ${selectedRowKeys.length} 台设备的专属代理端口？`,
            content: '释放后端口号将归还端口池，外部软件使用原端口的连接将立即断开。',
            okText: '确认释放',
            okButtonProps: { danger: true },
            onOk: () => handleBatchProxyPortAction('release', '批量释放端口'),
          });
        },
      },
    ],
    [access.canManageProxy, access.canViewProxy, selectedRowKeys],
  );

  const deployBatchMenu: MenuProps['items'] = useMemo(
    () => [
      {
        key: 'ota',
        label: '批量推送 APK / Agent OTA 升级',
        icon: <RocketOutlined />,
        disabled: !access.canPushOta,
        onClick: () => setBatchOtaOpen(true),
      },
      {
        key: 'wallpaper',
        label: '批量下发远程企业壁纸',
        icon: <PictureOutlined />,
        disabled: !access.canAny('config:manage', 'device:command'),
        onClick: () => setBatchWallpaperOpen(true),
      },
      {
        key: 'policy',
        label: '批量配置企业专机策略 (DO)',
        icon: <SafetyCertificateOutlined />,
        disabled: !access.can('device:enterprise:policy'),
        onClick: () => setBatchPolicyOpen(true),
      },
    ],
    [access],
  );

  const opsBatchMenu: MenuProps['items'] = useMemo(
    () => [
      {
        key: 'clipboard_push',
        label: '批量推送剪贴板文本',
        icon: <CopyOutlined />,
        disabled: !access.canAny('device:command', 'device:accessibility:control'),
        onClick: () => {
          setClipboardSingleDevice(null);
          setBatchClipboardOpen(true);
        },
      },
      { type: 'divider' },
      {
        key: 'ring',
        label: '批量响铃找机',
        icon: <BellOutlined />,
        onClick: () => handleBatchCommand('ring', '响铃找机'),
      },
      {
        key: 'stop_ring',
        label: '批量停止响铃',
        icon: <StopOutlined />,
        onClick: () => handleBatchCommand('stop_ring', '停止响铃'),
      },
      {
        key: 'locate',
        label: '批量精确定位',
        icon: <EnvironmentOutlined />,
        onClick: () => handleBatchCommand('locate', '精确定位'),
      },
      {
        key: 'refresh_ip',
        label: '批量刷新公网 IP',
        icon: <GlobalOutlined />,
        onClick: () => handleBatchCommand('refresh_ip', '刷新公网 IP'),
      },
      {
        key: 'capture',
        label: '批量抓拍当前画面',
        icon: <CameraOutlined />,
        onClick: handleBatchCaptureSnapshots,
      },
      {
        key: 'refresh_apps',
        label: '批量拉取已装应用清单',
        icon: <SyncOutlined />,
        onClick: () => handleBatchCommand('refresh_apps', '拉取已装应用清单'),
      },
      {
        key: 'lock_screen',
        label: '批量远程立即锁屏',
        icon: <LockOutlined />,
        onClick: () => {
          Modal.confirm({
            title: `确认为已选 ${selectedRowKeys.length} 台设备立即远程锁屏？`,
            okText: '确认锁屏',
            okButtonProps: { danger: true },
            onOk: () => handleBatchCommand('lock_screen', '远程立即锁屏'),
          });
        },
      },
      { type: 'divider' },
      {
        key: 'refresh_config',
        label: '批量同步远程配置',
        icon: <SyncOutlined />,
        onClick: () => handleBatchCommand('refresh_config', '同步远程配置'),
      },
      {
        key: 'reconnect',
        label: '批量重连管控隧道',
        icon: <ApiOutlined />,
        onClick: () => handleBatchCommand('reconnect', '重连管控隧道'),
      },
    ],
    [selectedRowKeys, access],
  );

  const lifecycleBatchMenu: MenuProps['items'] = useMemo(
    () => [
      {
        key: 'disable',
        label: '批量停用设备',
        icon: <StopOutlined />,
        onClick: () => {
          setBatchLifecycleAction('disable');
          setBatchLifecycleOpen(true);
        },
      },
      {
        key: 'reactivate',
        label: '批量恢复启用',
        icon: <CheckCircleOutlined />,
        onClick: () => {
          setBatchLifecycleAction('reactivate');
          setBatchLifecycleOpen(true);
        },
      },
      { type: 'divider' },
      {
        key: 'permanent_delete',
        label: '批量永久删除（高危）',
        icon: <DeleteOutlined />,
        danger: true,
        onClick: () => {
          setBatchLifecycleAction('permanent_delete');
          setBatchLifecycleOpen(true);
        },
      },
    ],
    [],
  );

  const canBatchDeploy =
    access.canPushOta ||
    access.canAny('config:manage', 'device:command') ||
    access.can('device:enterprise:policy');

  const columns: ProColumns<API.Device>[] = [
    // ================= 搜索栏扩展条件（hideInTable） =================
    {
      title: '关键词',
      dataIndex: 'keyword',
      hideInTable: true,
      fieldProps: {
        placeholder: '名称 / #ID / :端口 / 编号 / 归属人 / 微信号 / 公网IP / IMEI / 标签',
      },
    },
    {
      title: '在线态',
      dataIndex: 'online',
      hideInTable: true,
      valueType: 'select',
      valueEnum: {
        true: { text: '在线' },
        false: { text: '离线' },
      },
    },
    {
      title: '蜂窝 4G/5G',
      dataIndex: 'cellularReady',
      hideInTable: true,
      valueType: 'select',
      valueEnum: {
        true: { text: '4G/5G 就绪' },
        false: { text: '无蜂窝数据' },
      },
    },
    {
      title: '运营商',
      dataIndex: 'carrier',
      hideInTable: true,
      valueType: 'select',
      valueEnum: {
        cmcc: { text: '中国移动' },
        cucc: { text: '中国联通' },
        ctcc: { text: '中国电信' },
        cbn: { text: '中国广电' },
      },
    },
    {
      title: '公网 IP / 归属地',
      dataIndex: 'publicIp',
      hideInTable: true,
      fieldProps: { placeholder: '公网 IP 或省市/归属地关键词' },
    },
    {
      title: '代理端口状态',
      dataIndex: 'proxyState',
      hideInTable: true,
      valueType: 'select',
      valueEnum: {
        enabled: { text: '已启用专属端口' },
        assigned: { text: '已分配端口（含停用）' },
        disabled: { text: '已分配但停用' },
        unassigned: { text: '未分配端口' },
      },
    },
    {
      title: '流量熔断状态',
      dataIndex: 'quotaState',
      hideInTable: true,
      valueType: 'select',
      valueEnum: {
        exceeded: { text: '超额熔断中' },
        bypassed: { text: '临时解封豁免中' },
        normal: { text: '正常未熔断' },
      },
    },
    {
      title: '电量状态',
      dataIndex: 'batteryState',
      hideInTable: true,
      valueType: 'select',
      valueEnum: {
        low: { text: '低电量 (≤20%)' },
        medium: { text: '中电量 (21%~50%)' },
        charging: { text: '充电中' },
        not_charging: { text: '未充电' },
      },
    },
    {
      title: 'OTA 升级通道',
      dataIndex: 'agentChannel',
      hideInTable: true,
      valueType: 'select',
      valueEnum: {
        stable: { text: 'stable (正式版)' },
        beta: { text: 'beta (灰度版)' },
        manual: { text: 'manual (仅手动/熔断)' },
      },
    },
    {
      title: 'Agent 版本 / 待升级',
      dataIndex: 'agentVersion',
      hideInTable: true,
      renderFormItem: () => (
        <AutoComplete
          allowClear
          placeholder="选「待升级旧版」或输版本号"
          options={[{ value: 'outdated', label: '待升级旧版 (outdated)' }]}
        />
      ),
    },
    {
      title: '品牌 / 厂商',
      dataIndex: 'brand',
      hideInTable: true,
      fieldProps: { placeholder: '例如 Xiaomi / OPPO / vivo / Samsung' },
    },
    {
      title: '操作系统',
      dataIndex: 'osFamily',
      hideInTable: true,
      valueType: 'select',
      valueEnum: OS_FAMILY_VALUE_ENUM,
    },
    {
      title: '标签',
      dataIndex: 'tag',
      hideInTable: true,
      fieldProps: { placeholder: '输入标签精准筛选，如 直播' },
    },
    {
      title: '合规风险',
      dataIndex: 'securityRisk',
      hideInTable: true,
      valueType: 'select',
      valueEnum: {
        any: { text: '存在任一合规风险' },
        root: { text: '疑似 Root 越权' },
        vpn: { text: '检测到开启 VPN' },
        high_ip: { text: '高风险公网 IP' },
      },
    },
    {
      title: '企业模式',
      dataIndex: 'enterpriseMode',
      hideInTable: true,
      valueType: 'select',
      valueEnum: {
        true: { text: '企业专机 (DO)' },
        false: { text: '标准托管模式' },
      },
    },

    // ================= 表格展示列 =================
    {
      title: 'ID',
      dataIndex: 'id',
      width: 70,
      fixed: unpinTableFixed ? undefined : 'left',
      search: false,
      sorter: true,
      sortOrder: sortState.field === 'id' ? sortState.order : null,
      render: (_, r) => (
        <span className="pm-mono" style={{ fontSize: 12, color: '#64748b' }}>
          #{r.id}
        </span>
      ),
    },
    {
      title: '设备名称 / 标识',
      dataIndex: 'name',
      width: 274,
      fixed: unpinTableFixed ? undefined : 'left',
      search: false,
      sorter: true,
      sortOrder: sortState.field === 'name' ? sortState.order : null,
      render: (_, r) => {
        const displayName = r.name || r.marketName || r.model || `设备 #${r.id}`;
        const modelText = r.marketName || `${r.brand || ''} ${r.model || ''}`.trim() || '-';
        const starred = isStarred(r.id);
        const tagList = parseTags(r.tags);
        const rowOsFamily = normalizeOsFamily(r.osName);

        return (
          <div style={{ minWidth: 0, maxWidth: 256 }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: 4, minWidth: 0 }}>
              <Tooltip title={starred ? '取消星标常用' : '加入星标常用'}>
                <button
                  type="button"
                  className={`pm-row-icon-btn ${starred ? 'is-starred' : ''}`}
                  aria-label={starred ? `取消星标 ${displayName}` : `星标常用 ${displayName}`}
                  aria-pressed={starred}
                  onClick={(e) => {
                    e.stopPropagation();
                    toggleStar(r.id);
                  }}
                >
                  {starred ? (
                    <StarFilled style={{ fontSize: 13 }} aria-hidden="true" />
                  ) : (
                    <StarOutlined style={{ fontSize: 13 }} aria-hidden="true" />
                  )}
                </button>
              </Tooltip>

              <Badge status={r.isOnline ? 'success' : 'default'} style={{ flexShrink: 0 }} />

              <Tooltip title={displayName}>
                <a
                  style={{
                    fontWeight: 600,
                    overflow: 'hidden',
                    textOverflow: 'ellipsis',
                    whiteSpace: 'nowrap',
                    minWidth: 0,
                    flex: '0 1 auto',
                  }}
                  onClick={() => openDetail(r.id)}
                >
                  {displayName}
                </a>
              </Tooltip>

              <DeviceSnapshotPopover
                device={r}
                canRemoteControl={access.canRemoteControl}
                canCapture={access.can('device:list')}
                onOpenRemote={(id) => openRemote(id)}
                onCaptured={() => actionRef.current?.reload()}
              />

              {r.isEnterpriseMode && (
                <Tooltip title="企业专机模式 (Device Owner)">
                  <Tag
                    color="purple"
                    icon={<SafetyCertificateOutlined />}
                    style={{ marginInlineEnd: 0, flexShrink: 0, paddingInline: 4 }}
                  >
                    DO
                  </Tag>
                </Tooltip>
              )}
            </div>

            <div
              style={{
                fontSize: 12,
                color: '#64748b',
                marginTop: 2,
                display: 'flex',
                alignItems: 'center',
                flexWrap: 'wrap',
                gap: 4,
                minWidth: 0,
              }}
            >
              <span
                title={modelText}
                style={{
                  overflow: 'hidden',
                  textOverflow: 'ellipsis',
                  whiteSpace: 'nowrap',
                  minWidth: 0,
                  maxWidth: 132,
                }}
              >
                {modelText}
              </span>
              <OsBadge
                size="xs"
                osName={r.osName}
                osVersion={r.osVersion}
                osBuild={r.osBuild}
                androidVersion={r.androidVersion}
                sdkInt={r.sdkInt}
                active={activeFilters.osFamily === rowOsFamily}
                onClickFilter={(family) => applyFilterPatch({ osFamily: family })}
              />
              {(r.mcmsAssetCode || r.assetCode) && (
                <Tag color="geekblue" style={{ marginInlineEnd: 0, fontSize: 11, flexShrink: 0 }}>
                  {r.mcmsAssetCode || r.assetCode}
                </Tag>
              )}
            </div>

            {tagList.length > 0 && (
              <div style={{ marginTop: 3, display: 'flex', flexWrap: 'wrap', gap: 3 }}>
                {tagList.slice(0, 3).map((tag) => (
                  <Tooltip key={tag} title={`点击按标签「${tag}」快速筛选`}>
                    <Tag
                      color={activeFilters.tag === tag ? 'processing' : 'default'}
                      style={{
                        marginInlineEnd: 0,
                        fontSize: 10.5,
                        lineHeight: '16px',
                        padding: '0 5px',
                        cursor: 'pointer',
                      }}
                      onClick={(e) => {
                        e.stopPropagation();
                        handleQuickTagFilter(tag);
                      }}
                    >
                      #{tag}
                    </Tag>
                  </Tooltip>
                ))}
                {tagList.length > 3 && (
                  <Tooltip title={tagList.slice(3).join(' / ')}>
                    <Tag
                      style={{
                        marginInlineEnd: 0,
                        fontSize: 10.5,
                        lineHeight: '16px',
                        padding: '0 4px',
                      }}
                    >
                      +{tagList.length - 3}
                    </Tag>
                  </Tooltip>
                )}
              </div>
            )}
          </div>
        );
      },
    },
    {
      title: '状态',
      dataIndex: 'status',
      width: 74,
      valueType: 'select',
      valueEnum: {
        active: { text: '在役', status: 'Success' },
        disabled: { text: '已停用', status: 'Default' },
        all: { text: '全部' },
      },
      render: (_, r) =>
        r.status < 0 ? <Tag color="default">已停用</Tag> : <Tag color="green">在役</Tag>,
    },
    {
      title: '分组',
      dataIndex: 'groupId',
      width: 104,
      valueType: 'select',
      valueEnum: groupValueEnum,
      render: (_, r) =>
        r.groupName ? (
          <Tag color="blue" className="pm-tag-ellipsis" style={{ maxWidth: 90, marginInlineEnd: 0 }}>
            {r.groupName}
          </Tag>
        ) : (
          <Tag style={{ marginInlineEnd: 0 }}>未分组</Tag>
        ),
    },
    {
      title: '归属人 / 微信号',
      dataIndex: 'ownerName',
      width: 158,
      search: false,
      render: (_, r) => {
        const effectiveOwner = r.ownerName?.trim() || r.mcmsCustodianName?.trim() || '';
        const fromMcms = !r.ownerName?.trim() && Boolean(r.mcmsCustodianName?.trim());
        const wechat = r.wechatAccount?.trim() || '';
        const customList = parseDeviceCustomFields(r.customFields);

        if (!effectiveOwner && !wechat && customList.length === 0) {
          return <Typography.Text type="secondary">未登记</Typography.Text>;
        }
        return (
          <div style={{ fontSize: 12, minWidth: 0 }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: 4, minWidth: 0 }}>
              <UserOutlined style={{ color: '#64748b', flexShrink: 0 }} />
              <Tooltip
                title={
                  fromMcms
                    ? `${effectiveOwner}（兼容显示 MCMS 保管人）`
                    : effectiveOwner || '未填写归属人'
                }
              >
                <span
                  style={{
                    fontWeight: effectiveOwner ? 500 : 400,
                    color: effectiveOwner ? '#0f172a' : '#94a3b8',
                    overflow: 'hidden',
                    textOverflow: 'ellipsis',
                    whiteSpace: 'nowrap',
                  }}
                >
                  {effectiveOwner || '-'}
                </span>
              </Tooltip>
              {fromMcms && (
                <Tag
                  style={{
                    marginInlineEnd: 0,
                    fontSize: 10,
                    lineHeight: '16px',
                    padding: '0 4px',
                    flexShrink: 0,
                  }}
                >
                  MCMS
                </Tag>
              )}
            </div>
            {wechat && (
              <div
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  gap: 4,
                  marginTop: 2,
                  color: '#15803d',
                  minWidth: 0,
                }}
              >
                <WechatOutlined style={{ flexShrink: 0 }} />
                <Tooltip title={`微信号/业务账号：${wechat}（点击复制）`}>
                  <span
                    className="pm-mono"
                    style={{
                      cursor: 'pointer',
                      overflow: 'hidden',
                      textOverflow: 'ellipsis',
                      whiteSpace: 'nowrap',
                    }}
                    onClick={() => copyText(wechat, `已复制微信号 ${wechat}`)}
                  >
                    {wechat}
                  </span>
                </Tooltip>
              </div>
            )}
            {customList.length > 0 && (
              <Tooltip
                title={
                  <div>
                    {customList.map((cf, idx) => (
                      <div key={idx}>
                        {cf.label}：{cf.value}
                      </div>
                    ))}
                  </div>
                }
              >
                <Tag
                  style={{
                    marginTop: 2,
                    marginInlineEnd: 0,
                    fontSize: 10,
                    lineHeight: '16px',
                  }}
                >
                  +{customList.length} 项自定义字段
                </Tag>
              </Tooltip>
            )}
          </div>
        );
      },
    },
    {
      title: '今日流量',
      dataIndex: 'todayTraffic',
      width: 146,
      search: false,
      sorter: true,
      sortOrder: sortState.field === 'todayTraffic' ? sortState.order : null,
      render: (_, r) => {
        const todayMetered = Math.max(r.todayCellularBytes || 0, r.todayProxyBytes || 0);
        const todayMain = (r.todayAgentBytes || 0) > 0 ? r.todayAgentBytes || 0 : todayMetered;
        const dailyLimit = r.effectiveDailyQuotaMb ?? r.dailyQuotaMb ?? 0;

        const quotaMenuItems = [
          {
            key: 'bypass-today',
            label: '解除今日限流',
            icon: <UnlockOutlined />,
            disabled: !access.canEditDevice,
            onClick: () => handleQuotaBypass(r, 'today'),
          },
          {
            key: 'bypass-month',
            label: '解除本月限流',
            icon: <UnlockOutlined />,
            disabled: !access.canEditDevice,
            onClick: () => handleQuotaBypass(r, 'month'),
          },
          {
            key: 'bypass-clear',
            label: '恢复限流',
            icon: <StopOutlined />,
            disabled: !access.canEditDevice,
            onClick: () => handleQuotaBypass(r, 'clear'),
          },
        ];

        return (
          <div style={{ fontSize: 12, minWidth: 0 }}>
            <Tooltip
              title={
                <div style={{ fontSize: 12 }}>
                  <div>
                    <b>今日</b>：Agent 总 {formatBytes(r.todayAgentBytes ?? 0)} / 4G 代理{' '}
                    {formatBytes(r.todayProxyBytes ?? 0)} / 蜂窝{' '}
                    {formatBytes(r.todayCellularBytes ?? 0)}
                    {dailyLimit > 0 ? `（限额 ${formatSizeMB(dailyLimit)}）` : '（不限额）'}
                  </div>
                  {r.quotaBypassPeriod && (
                    <div style={{ marginTop: 4, color: '#fde68a' }}>
                      当前临时解封周期：{r.quotaBypassPeriod}
                    </div>
                  )}
                  {r.quotaReason && (
                    <div style={{ marginTop: 4, color: '#fca5a5' }}>熔断原因：{r.quotaReason}</div>
                  )}
                </div>
              }
            >
              <div>
                <b className="pm-mono">{formatBytes(todayMain)}</b>
                {dailyLimit > 0 && (
                  <div style={{ color: '#94a3b8', fontSize: 11 }}>/ {formatSizeMB(dailyLimit)}</div>
                )}
              </div>
            </Tooltip>
            {(r.quotaExceeded || r.quotaBypassPeriod) && (
              <Space size={4} wrap style={{ marginTop: 3 }}>
                {r.quotaExceeded ? (
                  <Tooltip title={r.quotaReason || '已达日/月流量上限，4G 代理已自动暂停保护'}>
                    <Tag color="error" icon={<StopOutlined />} style={{ marginInlineEnd: 0 }}>
                      熔断
                    </Tag>
                  </Tooltip>
                ) : (
                  <Tag color="gold" icon={<UnlockOutlined />} style={{ marginInlineEnd: 0 }}>
                    解封
                  </Tag>
                )}
                {access.canEditDevice && (
                  <Dropdown menu={{ items: quotaMenuItems }} trigger={['click']}>
                    <Button
                      type="link"
                      size="small"
                      loading={quotaBypassingId === r.id}
                      style={{ padding: 0, height: 18, fontSize: 11.5 }}
                    >
                      调整
                    </Button>
                  </Dropdown>
                )}
              </Space>
            )}
          </div>
        );
      },
    },
    {
      title: '本月流量',
      dataIndex: 'monthTraffic',
      width: 120,
      search: false,
      sorter: true,
      sortOrder: sortState.field === 'monthTraffic' ? sortState.order : null,
      render: (_, r) => {
        const monthMetered = Math.max(r.monthCellularBytes || 0, r.monthProxyBytes || 0);
        const monthMain = (r.monthAgentBytes || 0) > 0 ? r.monthAgentBytes || 0 : monthMetered;
        const monthLimit = r.effectiveMonthlyQuotaMb ?? r.monthlyQuotaMb ?? 0;

        return (
          <Tooltip
            title={
              <div style={{ fontSize: 12 }}>
                <b>本月</b>：Agent 总 {formatBytes(r.monthAgentBytes ?? 0)} / 4G 代理{' '}
                {formatBytes(r.monthProxyBytes ?? 0)} / 蜂窝{' '}
                {formatBytes(r.monthCellularBytes ?? 0)}
                {monthLimit > 0 ? `（限额 ${formatSizeMB(monthLimit)}）` : '（不限额）'}
              </div>
            }
          >
            <div style={{ fontSize: 12 }}>
              <span className="pm-mono" style={{ fontWeight: 500 }}>
                {formatBytes(monthMain)}
              </span>
              {monthLimit > 0 && (
                <div style={{ color: '#94a3b8', fontSize: 11 }}>/ {formatSizeMB(monthLimit)}</div>
              )}
            </div>
          </Tooltip>
        );
      },
    },
    {
      title: '网络与 4G 代理',
      key: 'networkProxyCol',
      width: 205,
      search: false,
      render: (_, r) => (
        <div style={{ fontSize: 12, minWidth: 0 }}>
          <Space size={4} wrap>
            {r.cellularReady ? (
              <Tag color="cyan" style={{ marginInlineEnd: 0 }}>
                4G就绪
              </Tag>
            ) : (
              <Tag style={{ marginInlineEnd: 0 }}>无蜂窝</Tag>
            )}
            {r.proxyPort ? (
              <Space size={2}>
                <Tag
                  color={r.proxyPortEnabled ? 'green' : 'default'}
                  className="pm-mono"
                  style={{ marginInlineEnd: 0 }}
                >
                  :{r.proxyPort}
                </Tag>
                <Tooltip title={`一键复制代理地址 (${proxyHost}:${r.proxyPort})`}>
                  <Button
                    type="text"
                    size="small"
                    style={{ padding: '0 4px', height: 20 }}
                    icon={<CopyOutlined style={{ fontSize: 12, color: '#1677ff' }} />}
                    onClick={() =>
                      copyText(
                        `${proxyHost}:${r.proxyPort}`,
                        `已复制代理地址 ${proxyHost}:${r.proxyPort}`,
                      )
                    }
                  />
                </Tooltip>
                <Tooltip title="快速实测 4G 出口">
                  <Button
                    type="text"
                    size="small"
                    style={{ padding: '0 4px', height: 20 }}
                    loading={testingProxyId === r.id}
                    icon={<ThunderboltOutlined style={{ fontSize: 12, color: '#16a34a' }} />}
                    onClick={() => handleQuickTestProxy(r)}
                  />
                </Tooltip>
              </Space>
            ) : null}
          </Space>
          <div style={{ color: '#475569', marginTop: 2 }} className="pm-mono pm-nowrap-code">
            {r.publicIp || '-'}
          </div>
          {(r.publicIpLocation || r.carrier) && (
            <div
              title={[r.carrier, r.publicIpLocation].filter(Boolean).join(' · ')}
              style={{
                color: '#94a3b8',
                fontSize: 11,
                overflow: 'hidden',
                textOverflow: 'ellipsis',
                whiteSpace: 'nowrap',
              }}
            >
              {[r.carrier, r.publicIpLocation].filter(Boolean).join(' · ')}
            </div>
          )}
        </div>
      ),
    },
    {
      title: '电量 / 内存',
      dataIndex: 'batteryLevel',
      width: 110,
      search: false,
      sorter: true,
      sortOrder: sortState.field === 'batteryLevel' ? sortState.order : null,
      render: (_, r) => {
        const isLow = r.batteryLevel != null && r.batteryLevel > 0 && r.batteryLevel <= 20;
        return (
          <div style={{ fontSize: 12 }}>
            <div style={{ color: isLow ? '#ea580c' : undefined }}>
              <b>{r.batteryLevel != null ? `${r.batteryLevel}%` : '-'}</b>
              {r.isCharging ? ' ⚡' : ''}
            </div>
            <div style={{ color: '#64748b', fontSize: 11 }}>
              {r.memoryUsedMb ? `${r.memoryUsedMb}MB` : '-'}
            </div>
          </div>
        );
      },
    },
    {
      title: 'Agent 版本',
      dataIndex: 'agentVersionCode',
      width: 116,
      search: false,
      sorter: true,
      sortOrder: sortState.field === 'agentVersionCode' ? sortState.order : null,
      render: (_, r) => (
        <div style={{ fontSize: 12 }}>
          <div className="pm-mono">v{r.agentVersionName || '-'}</div>
          <div style={{ marginTop: 2 }}>
            {r.agentChannel === 'manual' ? (
              <Tag color="orange" style={{ marginInlineEnd: 0, fontSize: 10 }}>
                手动/熔断
              </Tag>
            ) : r.agentChannel === 'beta' ? (
              <Tag color="purple" style={{ marginInlineEnd: 0, fontSize: 10 }}>
                beta
              </Tag>
            ) : (
              <Typography.Text type="secondary" style={{ fontSize: 11 }}>
                {r.agentChannel || 'stable'}
              </Typography.Text>
            )}
          </div>
        </div>
      ),
    },
    {
      title: 'MCMS 资产台账',
      dataIndex: 'mcmsStatus',
      width: 126,
      valueType: 'select',
      valueEnum: {
        unbound: { text: '未关联台账' },
        in_use: { text: '在用领用' },
        in_stock: { text: '在库闲置' },
        repairing: { text: '维修中' },
        lost: { text: '已遗失' },
      },
      render: (_, r) => {
        if (!r.mcmsAssetCode) return <Typography.Text type="secondary">未关联</Typography.Text>;
        const st = MCMS_STATUS_MAP[r.mcmsAssetStatus || ''] || {
          text: r.mcmsAssetStatus || '-',
          color: 'default',
        };
        return (
          <div style={{ fontSize: 12, minWidth: 0 }}>
            <Tag color={st.color} style={{ marginInlineEnd: 0 }}>
              {st.text}
            </Tag>
            <div
              title={r.mcmsCustodianName || '无保管人'}
              style={{
                color: '#64748b',
                marginTop: 2,
                overflow: 'hidden',
                textOverflow: 'ellipsis',
                whiteSpace: 'nowrap',
              }}
            >
              {r.mcmsCustodianName || '无保管人'}
            </div>
          </div>
        );
      },
    },
    {
      title: '远程通道',
      dataIndex: 'remoteChannel',
      width: 132,
      valueType: 'select',
      valueEnum: {
        any: { text: '任一远控就绪' },
        accessibility: { text: '无障碍已开' },
        adb: { text: 'WebADB 监听中' },
        ime: { text: '防风控输入法就绪' },
        none: { text: '远控未就绪' },
      },
      render: (_, r) => (
        <Space size={4} wrap>
          <Tag color={r.adbdListening ? 'blue' : 'default'} style={{ marginInlineEnd: 0 }}>
            ADB:{r.adbdPort || 5555}
          </Tag>
          {r.accessibilityEnabled && (
            <Tag color="green" style={{ marginInlineEnd: 0 }}>
              无障碍
            </Tag>
          )}
          {(r.imeActive || r.imeAutoSwitch || r.imeEnabled) && (
            <Tooltip
              title={
                r.imeActive
                  ? '防风控远控输入法当前已激活'
                  : r.imeAutoSwitch
                  ? '已授权 WRITE_SECURE_SETTINGS，远控时自动无感切换防风控输入法'
                  : '防风控远控输入法已在系统启用'
              }
            >
              <Tag
                color={r.imeActive ? 'cyan' : r.imeAutoSwitch ? 'geekblue' : 'blue'}
                style={{ marginInlineEnd: 0 }}
              >
                输入法
              </Tag>
            </Tooltip>
          )}
        </Space>
      ),
    },
    {
      title: '最近心跳',
      dataIndex: 'lastHeartbeatAt',
      width: 100,
      search: false,
      sorter: true,
      sortOrder: sortState.field === 'lastHeartbeatAt' ? sortState.order : null,
      render: (_, r) => (
        <Tooltip title={r.lastHeartbeatAt || '-'}>
          <span style={{ fontSize: 12, color: '#64748b', whiteSpace: 'nowrap' }}>
            {formatRelativeTime(r.lastHeartbeatAt)}
          </span>
        </Tooltip>
      ),
    },
    {
      title: '操作',
      valueType: 'option',
      width: 176,
      fixed: unpinTableFixed ? undefined : 'right',
      render: (_, r) => {
        const canCmd = access.can('device:command');
        const canClipboard = access.canAny('device:command', 'device:accessibility:control');
        const canSnap = access.can('device:list');
        const rowMenuItems: MenuProps['items'] = [
          {
            type: 'group',
            label: '直达详情分栏',
            children: [
              {
                key: 'tab-logs',
                label: '实时日志',
                icon: <FileTextOutlined />,
                onClick: () => openDetail(r.id, 'logs'),
              },
              {
                key: 'tab-apps',
                label: '已装应用',
                icon: <AppstoreOutlined />,
                onClick: () => openDetail(r.id, 'apps'),
              },
              {
                key: 'tab-recordings',
                label: '录屏归档',
                icon: <VideoCameraOutlined />,
                onClick: () => openDetail(r.id, 'recordings'),
              },
              {
                key: 'tab-telemetry',
                label: '流量与电量趋势',
                icon: <LineChartOutlined />,
                onClick: () => openDetail(r.id, 'telemetry'),
              },
            ],
          },
          { type: 'divider' },
          {
            type: 'group',
            label: '单机快捷指令',
            children: [
              {
                key: 'cmd-clipboard',
                label: '推送剪贴板文本',
                icon: <CopyOutlined />,
                disabled: !canClipboard || !r.isOnline,
                onClick: () => {
                  setClipboardSingleDevice(r);
                  setBatchClipboardOpen(true);
                },
              },
              {
                key: 'cmd-ring',
                label: '响铃找机',
                icon: <BellOutlined />,
                disabled: !canCmd,
                onClick: () => handleSingleCommand(r, 'ring', '响铃找机'),
              },
              {
                key: 'cmd-refresh-ip',
                label: '刷新公网 IP',
                icon: <GlobalOutlined />,
                disabled: !canCmd,
                onClick: () => handleSingleCommand(r, 'refresh_ip', '刷新公网 IP'),
              },
              {
                key: 'cmd-locate',
                label: '精确定位',
                icon: <EnvironmentOutlined />,
                disabled: !canCmd,
                onClick: () => handleSingleCommand(r, 'locate', '精确定位'),
              },
              {
                key: 'cmd-snapshot',
                label: '抓拍当前画面',
                icon: <CameraOutlined />,
                disabled: !canSnap || !r.isOnline,
                onClick: async () => {
                  await captureDeviceSnapshot(r.id, { maxWidth: 360, quality: 55 });
                  message.success(`已向「${r.name || `设备 #${r.id}`}」下发抓拍画面指令`);
                  window.setTimeout(() => actionRef.current?.reload(), 1500);
                },
              },
              {
                key: 'cmd-apps',
                label: '拉取已装应用',
                icon: <SyncOutlined />,
                disabled: !canCmd,
                onClick: async () => {
                  await queryDeviceApps(r.id);
                  message.success(`已向「${r.name || `设备 #${r.id}`}」下发拉取应用清单指令`);
                },
              },
              {
                key: 'cmd-lock',
                label: '远程立即锁屏',
                icon: <LockOutlined />,
                disabled: !canCmd,
                onClick: () => handleSingleCommand(r, 'lock_screen', '远程立即锁屏'),
              },
            ],
          },
          { type: 'divider' },
          {
            type: 'group',
            label: '档案与限流管控',
            children: [
              {
                key: 'edit',
                label: '编辑设备信息',
                icon: <EditOutlined />,
                disabled: !access.canEditDevice,
                onClick: () => openEditModal(r),
              },
              {
                key: 'quota-bypass-today',
                label: '解除今日限流',
                icon: <UnlockOutlined />,
                disabled: !access.canEditDevice,
                onClick: () => handleQuotaBypass(r, 'today'),
              },
              {
                key: 'quota-bypass-month',
                label: '解除本月限流',
                icon: <UnlockOutlined />,
                disabled: !access.canEditDevice,
                onClick: () => handleQuotaBypass(r, 'month'),
              },
              {
                key: 'quota-bypass-clear',
                label: '恢复自动限流',
                icon: <StopOutlined />,
                disabled: !access.canEditDevice,
                onClick: () => handleQuotaBypass(r, 'clear'),
              },
            ],
          },
          { type: 'divider' },
          ...(r.status < 0
            ? [
                {
                  key: 'reactivate',
                  label: '重新启用设备',
                  icon: <CheckCircleOutlined />,
                  disabled: !access.canDeleteDevice,
                  onClick: async () => {
                    await reactivateDevice(r.id);
                    message.success('设备已重新启用');
                    refreshTableAndSummary();
                  },
                },
              ]
            : []),
          {
            key: 'delete',
            label: '停用 / 删除',
            icon: <DeleteOutlined />,
            danger: true,
            disabled: !access.canDeleteDevice,
            onClick: () => {
              setDeleteTarget(r);
              setDeleteMode('disable');
              setDeleteConfirmText('');
            },
          },
        ];

        return [
          <Space key="ops" size={2}>
            <Button
              type="link"
              size="small"
              style={{ paddingInline: 2 }}
              icon={<EyeOutlined />}
              onClick={() => openDetail(r.id)}
            >
              详情
            </Button>
            {access.canRemoteControl && (
              <Button
                type="link"
                size="small"
                style={{ paddingInline: 2 }}
                icon={<DesktopOutlined />}
                onClick={() => openRemote(r.id)}
              >
                远控
              </Button>
            )}
            <Dropdown menu={{ items: rowMenuItems }} trigger={['click']}>
              <Button type="link" size="small" style={{ paddingInline: 2 }}>
                更多
              </Button>
            </Dropdown>
          </Space>,
        ];
      },
    },
  ];

  const csvExportButton =
    selectedRowKeys.length > 0 ? (
      <Dropdown
        key="export-csv"
        menu={{
          items: [
            {
              key: 'selected',
              label: `导出已选 ${selectedRowKeys.length} 台设备 CSV`,
              icon: <DownloadOutlined />,
              onClick: () => handleExportCsv('selected'),
            },
            {
              key: 'filtered',
              label: `导出当前筛选全部 ${tableTotal} 台 CSV`,
              icon: <DownloadOutlined />,
              onClick: () => handleExportCsv('filtered'),
            },
          ],
        }}
      >
        <Button icon={<DownloadOutlined />} loading={exportingCsv}>
          导出 CSV 台账 <DownOutlined />
        </Button>
      </Dropdown>
    ) : (
      <Button
        key="export-csv"
        icon={<DownloadOutlined />}
        loading={exportingCsv}
        onClick={() => handleExportCsv('filtered')}
      >
        导出 CSV 台账
      </Button>
    );

  return (
    <PageContainer title="业务手机列表">
      {duplicates.length > 0 && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 12 }}
          message={`检测到 ${duplicates.length} 组疑似重复设备（IMEI 或序列号相同）`}
          description="建议合并重复记录以保留最新在线通道及历史流量数据。"
          action={
            <Button
              size="small"
              type="primary"
              icon={<MergeCellsOutlined />}
              onClick={() => setMergeOpen(true)}
            >
              查看并合并
            </Button>
          }
        />
      )}

      <DeviceStatusPillsBar
        summary={summary}
        loading={summaryLoading}
        starredCount={starredIds.length}
        activePill={activePill}
        hasActiveFilters={hasActiveFilters}
        onSelectPill={handleSelectPill}
        onClearFilters={handleClearFilters}
        extraTag={
          deviceIdFilter ? (
            <Tag
              color="processing"
              closable
              style={{ marginInlineEnd: 0 }}
              onClose={() => {
                setDeviceIdFilter(undefined);
                deviceIdFilterRef.current = undefined;
                formRef.current?.submit();
              }}
            >
              定位设备 #{deviceIdFilter}
            </Tag>
          ) : undefined
        }
      />

      <ProTable<API.Device>
        actionRef={actionRef}
        formRef={formRef}
        rowKey="id"
        size="middle"
        scroll={{ x: 1880 }}
        search={{ defaultCollapsed: true, labelWidth: 'auto' }}
        form={{ initialValues: initialParsed.filters }}
        params={tableExtraParams}
        onReset={() => {
          handleClearFilters();
        }}
        onChange={(_pagination, _filters, sorter) => {
          const single = Array.isArray(sorter) ? sorter[0] : sorter;
          const rawField =
            single && single.order
              ? typeof single.field === 'string'
                ? single.field
                : typeof single.columnKey === 'string'
                ? single.columnKey
                : undefined
              : undefined;
          const order: SortOrder = single && single.order ? single.order : null;
          const next: SortState =
            rawField && order ? { field: rawField, order } : { field: undefined, order: null };
          const prev = sortStateRef.current;
          if (prev.field !== next.field || prev.order !== next.order) {
            setSortState(next);
            sortStateRef.current = next;
          }
        }}
        rowSelection={{
          selectedRowKeys,
          preserveSelectedRowKeys: true,
          onChange: (keys) => setSelectedRowKeys(keys as number[]),
        }}
        tableAlertRender={({ selectedRowKeys: keys, onCleanSelected }) => (
          <Space size={12} wrap>
            <span>
              已选择 <b>{keys.length}</b> 台设备
            </span>
            {tableTotal > keys.length && (
              <Button
                type="link"
                size="small"
                style={{ padding: 0, height: 'auto' }}
                loading={selectingAllFiltered}
                onClick={handleSelectAllFiltered}
              >
                全选当前筛选结果全部 {tableTotal} 台设备
              </Button>
            )}
            <a onClick={onCleanSelected}>取消选择</a>
          </Space>
        )}
        tableAlertOptionRender={() => (
          <Space size={6} wrap>
            {access.canEditDevice && (
              <Button
                size="small"
                type="primary"
                icon={<EditOutlined />}
                onClick={() => setBatchEditOpen(true)}
              >
                批量改档案/配额/解封
              </Button>
            )}

            {(access.canViewProxy || access.canManageProxy) && (
              <Dropdown menu={{ items: proxyBatchMenu }} trigger={['click']}>
                <Button size="small" icon={<GlobalOutlined />}>
                  4G 代理批量管理 <DownOutlined />
                </Button>
              </Dropdown>
            )}

            {canBatchDeploy && (
              <Dropdown menu={{ items: deployBatchMenu }} trigger={['click']}>
                <Button size="small" icon={<AppstoreAddOutlined />}>
                  APK / 壁纸 / 企业策略 <DownOutlined />
                </Button>
              </Dropdown>
            )}

            {(access.can('device:command') ||
              access.can('device:accessibility:control') ||
              access.canEditDevice) && (
              <Dropdown menu={{ items: opsBatchMenu }} trigger={['click']}>
                <Button size="small" icon={<ThunderboltOutlined />}>
                  远程运维指令 <DownOutlined />
                </Button>
              </Dropdown>
            )}

            <Button
              size="small"
              icon={<DownloadOutlined />}
              loading={exportingCsv}
              onClick={() => handleExportCsv('selected')}
            >
              导出已选 CSV
            </Button>

            {access.canDeleteDevice && (
              <Dropdown menu={{ items: lifecycleBatchMenu }} trigger={['click']}>
                <Button size="small" danger icon={<DeleteOutlined />}>
                  生命周期 <DownOutlined />
                </Button>
              </Dropdown>
            )}
          </Space>
        )}
        toolBarRender={() => [
          <Button
            key="quick-jump"
            icon={<SearchOutlined />}
            onClick={() => openDeviceQuickJump()}
          >
            快速找机 (Ctrl+K)
          </Button>,
          csvExportButton,
          <Button
            key="wall"
            icon={<AppstoreOutlined />}
            onClick={() => history.push('/devices/wall')}
          >
            仿真设备墙
          </Button>,
          access.canProvision && (
            <Button
              key="provision"
              type="primary"
              icon={<UsbOutlined />}
              onClick={() => history.push('/devices/provision')}
            >
              USB / 二维码新机配机
            </Button>
          ),
        ]}
        request={async (params) => {
          const {
            current,
            pageSize,
            __sortField: _ignoredSortField,
            __sortOrder: _ignoredSortOrder,
            __deviceId: _ignoredDeviceId,
            __starredKey: _ignoredStarredKey,
            ...rest
          } = params as Record<string, any>;
          const cleanFilters: FilterRecord = {};
          FORM_FILTER_KEYS.forEach((key) => {
            const raw = rest[key];
            if (raw !== undefined && raw !== null && String(raw).trim() !== '') {
              cleanFilters[key] = String(raw).trim();
            }
          });
          setActiveFilters(cleanFilters);

          // Use controlled sortStateRef as the single source of truth for sorting
          const resolvedSort: SortState =
            sortStateRef.current.field && sortStateRef.current.order
              ? sortStateRef.current
              : { field: undefined, order: null };

          // Sync URL query params bidirectionally
          const nextSearch = buildUrlSearch({
            filters: cleanFilters,
            deviceId: deviceIdFilterRef.current,
            starredOnly: starredOnlyRef.current,
            sort: resolvedSort,
          });
          if (nextSearch !== location.search) {
            lastSyncedSearchRef.current = nextSearch;
            history.replace({ pathname: location.pathname, search: nextSearch });
          }

          // Build API query object
          const query: Record<string, any> = { ...cleanFilters };
          if (deviceIdFilterRef.current) {
            query.deviceId = deviceIdFilterRef.current;
            if (!query.status) query.status = 'all';
          }
          if (starredOnlyRef.current) {
            if (starredIdsRef.current.length === 0) {
              lastQueryParamsRef.current = { ...query, deviceIds: '' };
              setTableTotal(0);
              return { data: [], total: 0, success: true };
            }
            query.deviceIds = starredIdsRef.current.join(',');
            if (!query.status) query.status = 'all';
          }
          if (resolvedSort.field && resolvedSort.order) {
            query.sortField = resolvedSort.field;
            query.sortOrder = resolvedSort.order;
          }

          lastQueryParamsRef.current = query;

          const res = await listDevices({
            page: current || 1,
            pageSize: pageSize || 20,
            ...query,
          });
          const items = Array.isArray(res) ? res : res?.list || [];
          const total = Array.isArray(res) ? res.length : res?.total ?? items.length;
          setTableTotal(total);
          return { data: items, total, success: true };
        }}
        columns={columns}
        pagination={{ defaultPageSize: 20, showSizeChanger: true }}
      />

      {/* 单机编辑弹窗 */}
      <WorkspaceModalForm
        title={`编辑设备信息${editingDevice ? ` (#${editingDevice.id})` : ''}`}
        open={editOpen}
        onOpenChange={(nextOpen) => {
          setEditOpen(nextOpen);
          if (!nextOpen) {
            setEditingDevice(null);
          }
        }}
        initialValues={editInitialValues}
        modalProps={{ destroyOnClose: true }}
        grid
        rowProps={{ gutter: 16 }}
        defaultWidth="min(820px, 94vw)"
        allowFullscreen
        onFinish={async (values) => {
          if (!editingDevice) return false;
          const { customFieldList, ...rest } = values;
          await updateDevice(editingDevice.id, {
            ...rest,
            dailyQuotaMb: Number(rest.dailyQuotaMb ?? 0),
            monthlyQuotaMb: Number(rest.monthlyQuotaMb ?? 0),
            customFields: serializeDeviceCustomFields(customFieldList),
          });
          message.success('设备信息已保存，将在下一次心跳热同步至手机');
          setEditOpen(false);
          setEditingDevice(null);
          refreshTableAndSummary();
          return true;
        }}
      >
        <ProFormText
          name="name"
          label="设备名称"
          colProps={{ xs: 24, sm: 12 }}
          rules={[{ required: true }]}
        />
        <ProFormSelect
          name="groupId"
          label="所属分组"
          colProps={{ xs: 24, sm: 12 }}
          options={[
            { label: '未分组', value: 0 },
            ...groups.map((g) => ({ label: g.name, value: g.id })),
          ]}
        />
        <ProFormText
          name="assetCode"
          label="手机编号"
          placeholder="例如 SJ-2026-001"
          colProps={{ xs: 24, sm: 12 }}
        />
        <ProFormText name="phoneNumber" label="手机号码" colProps={{ xs: 24, sm: 12 }} />
        <ProFormText
          name="ownerName"
          label="归属人"
          placeholder="为空时兼容显示 MCMS 保管人"
          colProps={{ xs: 24, sm: 12 }}
        />
        <ProFormText
          name="wechatAccount"
          label="微信号 / 业务账号"
          placeholder="主微信号或主业务账号"
          colProps={{ xs: 24, sm: 12 }}
        />
        <ProFormDigit
          name="dailyQuotaMb"
          label="日流量上限 (MB)"
          tooltip="单机覆盖日流量上限，0 表示跟随全局/分组远程配置默认日限额"
          colProps={{ xs: 24, sm: 12 }}
          min={0}
          fieldProps={{ precision: 0 }}
        />
        <ProFormDigit
          name="monthlyQuotaMb"
          label="月流量上限 (MB)"
          tooltip="单机覆盖月流量上限，0 表示跟随全局/分组远程配置默认月限额"
          colProps={{ xs: 24, sm: 12 }}
          min={0}
          fieldProps={{ precision: 0 }}
        />
        <ProFormSelect
          name="agentChannel"
          label="OTA 升级通道"
          colProps={{ xs: 24, sm: 12 }}
          options={[
            { label: 'stable (正式版)', value: 'stable' },
            { label: 'beta (灰度版)', value: 'beta' },
            { label: 'manual (仅手动)', value: 'manual' },
          ]}
        />
        <ProFormDigit
          name="adbdPort"
          label="本机 ADB 端口"
          colProps={{ xs: 24, sm: 12 }}
          min={1}
          max={65535}
          fieldProps={{ precision: 0 }}
        />
        <ProFormText name="tags" label="标签（逗号分隔）" colProps={{ xs: 24 }} />
        <ProFormTextArea name="remark" label="备注说明" colProps={{ xs: 24 }} />
        <Col span={24}>
          <Form.Item
            label="自定义展示字段（标签 + 内容，最多 12 项）"
            extra="将实时同步展示于手机端业务档案卡片（如抖音号、工位号、业务线），空项自动过滤"
            style={{ marginBottom: 4 }}
          >
            <Form.List name="customFieldList">
              {(fields, { add, remove }) => (
                <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
                  {fields.map(({ key, name, ...restField }) => (
                    <Row key={key} gutter={8} align="top">
                      <Col xs={24} sm={9}>
                        <Form.Item
                          {...restField}
                          name={[name, 'label']}
                          rules={[
                            { required: true, whitespace: true, message: '请输入字段标签' },
                          ]}
                          style={{ marginBottom: 0 }}
                        >
                          <Input placeholder="标签（如 抖音号 / 工位号）" maxLength={32} />
                        </Form.Item>
                      </Col>
                      <Col xs={20} sm={13}>
                        <Form.Item
                          {...restField}
                          name={[name, 'value']}
                          rules={[
                            { required: true, whitespace: true, message: '请输入展示内容' },
                          ]}
                          style={{ marginBottom: 0 }}
                        >
                          <Input placeholder="展示内容（如 dy_01 / A区-12）" maxLength={128} />
                        </Form.Item>
                      </Col>
                      <Col xs={4} sm={2} style={{ textAlign: 'right' }}>
                        <Tooltip title="删除此项">
                          <Button
                            type="text"
                            danger
                            icon={<MinusCircleOutlined />}
                            onClick={() => remove(name)}
                          />
                        </Tooltip>
                      </Col>
                    </Row>
                  ))}
                  <Button
                    type="dashed"
                    icon={<PlusOutlined />}
                    disabled={fields.length >= 12}
                    onClick={() => add({ label: '', value: '' })}
                    block
                  >
                    添加自定义展示字段 ({fields.length}/12)
                  </Button>
                </div>
              )}
            </Form.List>
          </Form.Item>
        </Col>
      </WorkspaceModalForm>

      {/* 单机停用/永久删除弹窗 */}
      <Modal
        title={`停用或永久删除设备：${deleteTarget?.name || ''}`}
        open={!!deleteTarget}
        onCancel={() => setDeleteTarget(null)}
        onOk={handleConfirmDelete}
        confirmLoading={deleting}
        okButtonProps={{
          danger: deleteMode === 'permanent',
          disabled: deleteMode === 'permanent' && deleteConfirmText.trim() !== 'DELETE',
        }}
        okText={deleteMode === 'permanent' ? '确认永久删除' : '确认停用'}
        width="min(520px, 94vw)"
        centered
        destroyOnClose
      >
        <Radio.Group
          value={deleteMode}
          onChange={(e) => setDeleteMode(e.target.value)}
          style={{ display: 'flex', flexDirection: 'column', gap: 12, marginTop: 8 }}
        >
          <Radio value="disable">
            <b>仅停用（推荐）</b> — 保留设备档案、历史流量与日志，随时可重新启用
          </Radio>
          <Radio value="permanent">
            <span style={{ color: '#ef4444', fontWeight: 600 }}>永久删除（不可恢复）</span> —
            彻底删除设备记录、代理端口映射及全部关联历史数据
          </Radio>
        </Radio.Group>

        {deleteMode === 'permanent' && (
          <div style={{ marginTop: 16 }}>
            <Alert
              type="error"
              showIcon
              style={{ marginBottom: 10 }}
              message="高危操作确认：请在下方输入框键入 DELETE 以执行永久删除"
            />
            <Input
              placeholder="请输入 DELETE"
              value={deleteConfirmText}
              onChange={(e) => setDeleteConfirmText(e.target.value)}
            />
          </div>
        )}
      </Modal>

      {/* 重复设备合并弹窗 */}
      <WorkspaceModal
        title="重复设备合并管理"
        subtitle={`共检测到 ${duplicates.length} 组疑似重复设备，可保留主设备并合并其余历史数据`}
        open={mergeOpen}
        onCancel={() => setMergeOpen(false)}
        footer={null}
        defaultWidth="min(860px, 94vw)"
        allowFullscreen
        destroyOnClose
      >
        {duplicates.map((grp, idx) => (
          <Alert
            key={idx}
            type="info"
            style={{ marginBottom: 12 }}
            message={
              <span style={{ overflowWrap: 'anywhere', wordBreak: 'break-word' }}>
                匹配维度: {grp.matchType} = <span className="pm-mono">{grp.matchKey}</span>
              </span>
            }
            description={
              <div style={{ marginTop: 8 }}>
                {grp.devices.map((dev) => (
                  <div
                    key={dev.id}
                    style={{
                      display: 'flex',
                      justifyContent: 'space-between',
                      alignItems: 'center',
                      flexWrap: 'wrap',
                      gap: 8,
                      padding: '6px 0',
                      borderBottom: '1px dashed #e2e8f0',
                    }}
                  >
                    <Space wrap size={6} style={{ minWidth: 0, flex: '1 1 320px' }}>
                      <Badge status={dev.isOnline ? 'success' : 'default'} />
                      <b>
                        #{dev.id} {dev.name}
                      </b>
                      <span
                        className="pm-mono"
                        style={{
                          fontSize: 12,
                          color: '#64748b',
                          overflowWrap: 'anywhere',
                          wordBreak: 'break-all',
                        }}
                      >
                        {dev.deviceUuid}
                      </span>
                      <span style={{ fontSize: 12, color: '#94a3b8' }}>
                        心跳: {formatRelativeTime(dev.lastHeartbeatAt)}
                      </span>
                    </Space>
                    {grp.devices.length >= 2 && (
                      <Button
                        size="small"
                        type="primary"
                        loading={merging}
                        onClick={() => {
                          const loser = grp.devices.find((d) => d.id !== dev.id);
                          if (loser) handleMerge(dev.id, loser.id);
                        }}
                      >
                        保留此台并合并其余
                      </Button>
                    )}
                  </div>
                ))}
              </div>
            }
          />
        ))}
      </WorkspaceModal>

      {/* 全能批量管控弹窗组 */}
      <BatchEditProfileModal
        open={batchEditOpen}
        deviceIds={selectedRowKeys}
        groups={groups}
        onClose={() => setBatchEditOpen(false)}
        onSuccess={refreshTableAndSummary}
      />

      <BatchOtaPushModal
        open={batchOtaOpen}
        deviceIds={selectedRowKeys}
        onClose={() => setBatchOtaOpen(false)}
        onSuccess={refreshTableAndSummary}
      />

      <BatchWallpaperModal
        open={batchWallpaperOpen}
        deviceIds={selectedRowKeys}
        onClose={() => setBatchWallpaperOpen(false)}
      />

      <BatchEnterprisePolicyModal
        open={batchPolicyOpen}
        deviceIds={selectedRowKeys}
        onClose={() => setBatchPolicyOpen(false)}
        onSuccess={refreshTableAndSummary}
      />

      <BatchProxyTestModal
        open={batchProxyTestOpen}
        deviceIds={selectedRowKeys}
        onClose={() => setBatchProxyTestOpen(false)}
        onSelectPassedOnly={(passedIds) => setSelectedRowKeys(passedIds)}
        onExportPassedProxies={(passedIds) => {
          setBatchProxyTestOpen(false);
          openProxyExportForDevices(passedIds);
        }}
        onTested={() => actionRef.current?.reload()}
      />

      <BatchClipboardPushModal
        open={batchClipboardOpen}
        deviceIds={selectedRowKeys}
        singleDevice={clipboardSingleDevice}
        onClose={() => {
          setBatchClipboardOpen(false);
          setClipboardSingleDevice(null);
        }}
      />

      <BatchLifecycleModal
        open={batchLifecycleOpen}
        deviceIds={selectedRowKeys}
        initialAction={batchLifecycleAction}
        onClose={() => setBatchLifecycleOpen(false)}
        onSuccess={() => {
          setSelectedRowKeys([]);
          refreshTableAndSummary();
        }}
      />

      <ProxyBatchExportModal
        open={proxyExportOpen}
        onClose={() => setProxyExportOpen(false)}
        ports={proxyExportPorts}
        host={proxyHost}
        policy={proxyPolicy}
        selectedDeviceIds={proxyExportDeviceIds}
      />

      {workspaceModals}
    </PageContainer>
  );
};

export default DeviceListPage;
