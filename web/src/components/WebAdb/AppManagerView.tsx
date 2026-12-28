import {
  ClearOutlined,
  CopyOutlined,
  DeleteOutlined,
  DownOutlined,
  DownloadOutlined,
  LockOutlined,
  PauseCircleOutlined,
  PoweroffOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
  SearchOutlined,
  StopOutlined,
  UndoOutlined,
} from '@ant-design/icons';
import type { Adb } from '@yume-chan/adb';
import {
  Alert,
  Badge,
  Button,
  Checkbox,
  Descriptions,
  Divider,
  Dropdown,
  Empty,
  Input,
  Modal,
  Progress,
  Segmented,
  Space,
  Spin,
  Switch,
  Table,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd';
import type { MenuProps } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import AdaptiveDescriptions from '@/components/Layout/AdaptiveDescriptions';
import { getDeviceApps } from '@/services/device';
import { copyText, formatBytes, formatTime } from '@/utils/format';
import {
  reportAuditIfRemote,
  triggerDeviceAppsRefreshIfRemote,
} from '@/utils/webadb/adbHelpers';
import {
  clearPackageData,
  forceStopPackage,
  getPackageDetailAndPermissions,
  getPackageProtectionReason,
  launchPackage,
  listAdbPackages,
  pullPackageApk,
  restoreSystemPackage,
  setPackageAppOp,
  setPackageEnabled,
  setPackageRuntimePermission,
  uninstallPackage,
  type AdbPackageItem,
  type AppOpMode,
  type PackageDetailInfo,
} from '@/utils/webadb/packageManager';

export interface AppManagerViewProps {
  adb: Adb;
  deviceId?: number | string;
  initialFilterPackage?: string;
  onAppsChanged?: () => void;
}

type ScopeTab = 'third_party' | 'system' | 'disabled' | 'uninstalled' | 'all';

const INSTALLER_LABELS: Record<string, string> = {
  'com.android.vending': 'Google Play',
  'com.xiaomi.market': '小米应用商店',
  'com.huawei.appmarket': '华为应用市场',
  'com.hihonor.appmarket': '荣耀应用市场',
  'com.heytap.market': 'OPPO 软件商店',
  'com.oppo.market': 'OPPO 软件商店',
  'com.bbk.appstore': 'vivo 应用商店',
  'com.sec.android.app.samsungapps': '三星应用商店',
  'com.android.shell': 'ADB 推送安装',
  'com.mcms.phonemanager.agent': 'PhoneManager OTA',
  'com.android.packageinstaller': '系统安装器',
  'com.google.android.packageinstaller': '系统安装器',
};

function formatInstaller(installer?: string): string {
  if (!installer) return '系统内置 / 未知';
  return INSTALLER_LABELS[installer] || installer;
}

function appOpModeColor(mode: AppOpMode): string {
  switch (mode) {
    case 'allow':
    case 'foreground':
      return 'success';
    case 'ignore':
    case 'deny':
      return 'error';
    case 'default':
      return 'warning';
    default:
      return 'default';
  }
}

const AppManagerView: React.FC<AppManagerViewProps> = ({
  adb,
  deviceId,
  initialFilterPackage,
  onAppsChanged,
}) => {
  const isMountedRef = useRef(true);
  const loadSeqRef = useRef(0);
  const lastAppliedInitialRef = useRef('');
  const pendingAutoScopePkgRef = useRef('');

  const [packages, setPackages] = useState<AdbPackageItem[]>([]);
  const [loading, setLoading] = useState(false);
  const [scope, setScope] = useState<ScopeTab>('third_party');
  const [searchText, setSearchText] = useState('');
  const [selectedRowKeys, setSelectedRowKeys] = useState<string[]>([]);
  const [busyPkg, setBusyPkg] = useState<string | null>(null);

  // 批量操作进度状态
  const [batchRunning, setBatchRunning] = useState(false);
  const [batchProgress, setBatchProgress] = useState<{
    label: string;
    done: number;
    total: number;
  } | null>(null);

  // 单行卸载弹窗
  const [uninstallTarget, setUninstallTarget] = useState<AdbPackageItem | null>(null);
  const [uninstallKeepData, setUninstallKeepData] = useState(false);
  const [uninstallSubmitting, setUninstallSubmitting] = useState(false);

  // 批量卸载弹窗
  const [batchUninstallOpen, setBatchUninstallOpen] = useState(false);
  const [batchKeepData, setBatchKeepData] = useState(false);

  // 清除数据确认弹窗
  const [clearTarget, setClearTarget] = useState<AdbPackageItem | null>(null);
  const [clearSubmitting, setClearSubmitting] = useState(false);

  // 应用详情与权限弹窗（严格使用居中 Modal，严禁使用 Drawer）
  const [detailTarget, setDetailTarget] = useState<AdbPackageItem | null>(null);
  const [detailInfo, setDetailInfo] = useState<PackageDetailInfo | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [onlyDangerousPerms, setOnlyDangerousPerms] = useState(true);
  const [permSearch, setPermSearch] = useState('');
  const [togglingPerm, setTogglingPerm] = useState<string | null>(null);
  const [togglingOp, setTogglingOp] = useState<string | null>(null);

  // APK 导出进度状态
  const [pullProgress, setPullProgress] = useState<{
    pkg: string;
    transferred: number;
    total: number;
  } | null>(null);

  useEffect(() => {
    isMountedRef.current = true;
    return () => {
      isMountedRef.current = false;
    };
  }, []);

  const loadPackages = useCallback(async () => {
    const seq = ++loadSeqRef.current;
    setLoading(true);
    try {
      const serverAppsPromise =
        deviceId !== undefined && deviceId !== null && String(deviceId).trim() !== ''
          ? getDeviceApps(deviceId, undefined, { silent: true }).catch(() => [])
          : Promise.resolve<API.DeviceApp[]>([]);

      const serverApps = await serverAppsPromise;
      const list = await listAdbPackages(adb, Array.isArray(serverApps) ? serverApps : []);
      if (!isMountedRef.current || seq !== loadSeqRef.current) return;
      setPackages(list);
      // 剔除已不在当前列表中的勾选键
      const validSet = new Set(list.map((p) => p.packageName));
      setSelectedRowKeys((prev) => prev.filter((k) => validSet.has(k)));
    } catch (err: any) {
      if (!isMountedRef.current || seq !== loadSeqRef.current) return;
      message.error(`加载设备应用列表失败：${err?.message || err}`);
    } finally {
      if (isMountedRef.current && seq === loadSeqRef.current) {
        setLoading(false);
      }
    }
  }, [adb, deviceId]);

  useEffect(() => {
    setSelectedRowKeys([]);
    setDetailTarget(null);
    setDetailInfo(null);
    loadPackages();
  }, [loadPackages]);

  // 响应外部 initialFilterPackage 变化：自动填充搜索词并触发分组自动切换
  useEffect(() => {
    const trimmed = (initialFilterPackage || '').trim();
    if (trimmed && trimmed !== lastAppliedInitialRef.current) {
      lastAppliedInitialRef.current = trimmed;
      pendingAutoScopePkgRef.current = trimmed;
      setSearchText(trimmed);
    } else if (!trimmed) {
      lastAppliedInitialRef.current = '';
      pendingAutoScopePkgRef.current = '';
    }
  }, [initialFilterPackage]);

  useEffect(() => {
    const target = pendingAutoScopePkgRef.current;
    if (!target || packages.length === 0) return;
    const exact = packages.find((p) => p.packageName === target);
    const matched =
      exact ||
      packages.find((p) => p.packageName.toLowerCase().includes(target.toLowerCase()));
    if (matched) {
      if (matched.uninstalledForUser0) {
        setScope('uninstalled');
      } else if (matched.disabled) {
        setScope('disabled');
      } else if (matched.isThirdParty) {
        setScope('third_party');
      } else if (matched.isSystem) {
        setScope('system');
      } else {
        setScope('all');
      }
    } else {
      setScope('all');
    }
    pendingAutoScopePkgRef.current = '';
  }, [packages, initialFilterPackage]);

  const counts = useMemo(() => {
    let thirdParty = 0;
    let system = 0;
    let disabled = 0;
    let uninstalled = 0;
    for (const p of packages) {
      if (p.uninstalledForUser0) {
        uninstalled++;
      } else {
        if (p.isThirdParty) thirdParty++;
        if (p.isSystem) system++;
        if (p.disabled) disabled++;
      }
    }
    return {
      thirdParty,
      system,
      disabled,
      uninstalled,
      all: packages.length,
    };
  }, [packages]);

  const scopedPackages = useMemo(() => {
    switch (scope) {
      case 'third_party':
        return packages.filter((p) => !p.uninstalledForUser0 && p.isThirdParty);
      case 'system':
        return packages.filter((p) => !p.uninstalledForUser0 && p.isSystem);
      case 'disabled':
        return packages.filter((p) => !p.uninstalledForUser0 && p.disabled);
      case 'uninstalled':
        return packages.filter((p) => p.uninstalledForUser0);
      case 'all':
      default:
        return packages;
    }
  }, [packages, scope]);

  const filteredPackages = useMemo(() => {
    const q = searchText.trim().toLowerCase();
    if (!q) return scopedPackages;
    return scopedPackages.filter(
      (p) =>
        p.packageName.toLowerCase().includes(q) ||
        (p.appName && p.appName.toLowerCase().includes(q)) ||
        (p.versionName && p.versionName.toLowerCase().includes(q)) ||
        (p.installer && p.installer.toLowerCase().includes(q)),
    );
  }, [scopedPackages, searchText]);

  const packageMap = useMemo(() => {
    const m = new Map<string, AdbPackageItem>();
    for (const p of packages) m.set(p.packageName, p);
    return m;
  }, [packages]);

  const selectedPackages = useMemo(
    () =>
      selectedRowKeys
        .map((k) => packageMap.get(k))
        .filter((p): p is AdbPackageItem => Boolean(p && p.protection === 'none')),
    [selectedRowKeys, packageMap],
  );

  const selectedInstalled = useMemo(
    () => selectedPackages.filter((p) => !p.uninstalledForUser0),
    [selectedPackages],
  );

  const selectedUninstalled = useMemo(
    () => selectedPackages.filter((p) => p.uninstalledForUser0),
    [selectedPackages],
  );

  const notifyAppsMutated = useCallback(() => {
    triggerDeviceAppsRefreshIfRemote(deviceId);
    onAppsChanged?.();
  }, [deviceId, onAppsChanged]);

  // ======================== 单行应用操作 ========================

  const handleLaunch = async (record: AdbPackageItem) => {
    setBusyPkg(record.packageName);
    try {
      const res = await launchPackage(adb, record.packageName);
      reportAuditIfRemote(deviceId, {
        action: 'app_launch',
        target: record.packageName,
        result: res.success ? 'success' : 'failed',
        detail: res.output,
      });
      if (res.success) {
        message.success(`已启动 ${record.appName || record.packageName}`);
      } else {
        message.warning(`启动失败：${res.output}`);
      }
    } finally {
      if (isMountedRef.current) setBusyPkg(null);
    }
  };

  const handleForceStop = async (record: AdbPackageItem) => {
    setBusyPkg(record.packageName);
    try {
      const res = await forceStopPackage(adb, record.packageName);
      reportAuditIfRemote(deviceId, {
        action: 'app_force_stop',
        target: record.packageName,
        result: res.success ? 'success' : 'failed',
        detail: res.output,
      });
      if (res.success) {
        message.success(`已强行停止 ${record.appName || record.packageName}`);
      } else {
        message.error(`强行停止失败：${res.output}`);
      }
    } finally {
      if (isMountedRef.current) setBusyPkg(null);
    }
  };

  const handleToggleEnabled = async (record: AdbPackageItem) => {
    const nextEnabled = record.disabled;
    setBusyPkg(record.packageName);
    try {
      const res = await setPackageEnabled(adb, record.packageName, nextEnabled);
      reportAuditIfRemote(deviceId, {
        action: nextEnabled ? 'app_enable' : 'app_disable',
        target: record.packageName,
        result: res.success ? 'success' : 'failed',
        detail: res.output,
      });
      if (res.success) {
        message.success(
          `${nextEnabled ? '已启用' : '已冻结'} ${record.appName || record.packageName}`,
        );
        await loadPackages();
      } else {
        message.error(`${nextEnabled ? '启用' : '冻结'}失败：${res.output}`);
      }
    } finally {
      if (isMountedRef.current) setBusyPkg(null);
    }
  };

  const handleRestore = async (record: AdbPackageItem) => {
    setBusyPkg(record.packageName);
    try {
      const res = await restoreSystemPackage(adb, record.packageName);
      reportAuditIfRemote(deviceId, {
        action: 'app_restore',
        target: record.packageName,
        result: res.success ? 'success' : 'failed',
        detail: res.output,
      });
      if (res.success) {
        message.success(`已恢复系统预装 ${record.appName || record.packageName}`);
        notifyAppsMutated();
        await loadPackages();
      } else {
        message.error(`恢复失败：${res.output}`);
      }
    } finally {
      if (isMountedRef.current) setBusyPkg(null);
    }
  };

  const handleConfirmSingleUninstall = async () => {
    if (!uninstallTarget) return;
    setUninstallSubmitting(true);
    try {
      const isSystemUser0 = uninstallTarget.isSystem;
      const res = await uninstallPackage(adb, uninstallTarget.packageName, {
        keepData: uninstallKeepData,
        isSystemUser0,
      });
      reportAuditIfRemote(deviceId, {
        action: isSystemUser0 ? 'app_debloat' : 'app_uninstall',
        target: uninstallTarget.packageName,
        result: res.success ? 'success' : 'failed',
        detail: `${uninstallKeepData ? '[keepData=-k] ' : ''}${res.output}`,
      });
      if (res.success) {
        message.success(
          isSystemUser0
            ? `已对当前用户移除预装 ${uninstallTarget.appName || uninstallTarget.packageName}（可随时恢复）`
            : `已卸载 ${uninstallTarget.appName || uninstallTarget.packageName}`,
        );
        setUninstallTarget(null);
        setUninstallKeepData(false);
        notifyAppsMutated();
        await loadPackages();
      } else {
        message.error(`卸载失败：${res.output}`);
      }
    } finally {
      if (isMountedRef.current) setUninstallSubmitting(false);
    }
  };

  const handleConfirmClearData = async () => {
    if (!clearTarget) return;
    setClearSubmitting(true);
    try {
      const res = await clearPackageData(adb, clearTarget.packageName);
      reportAuditIfRemote(deviceId, {
        action: 'app_clear_data',
        target: clearTarget.packageName,
        result: res.success ? 'success' : 'failed',
        detail: res.output,
      });
      if (res.success) {
        message.success(`已清除 ${clearTarget.appName || clearTarget.packageName} 全部本地数据`);
        setClearTarget(null);
      } else {
        message.error(`清除数据失败：${res.output}`);
      }
    } finally {
      if (isMountedRef.current) setClearSubmitting(false);
    }
  };

  const handlePullApk = async (record: AdbPackageItem) => {
    if (pullProgress) {
      message.info('正在导出其他 APK，请稍候...');
      return;
    }
    setPullProgress({ pkg: record.packageName, transferred: 0, total: 0 });
    try {
      const result = await pullPackageApk(adb, record.packageName, (transferred, total) => {
        if (isMountedRef.current) {
          setPullProgress({ pkg: record.packageName, transferred, total });
        }
      });
      reportAuditIfRemote(deviceId, {
        action: 'app_pull_apk',
        target: record.packageName,
        result: 'success',
        detail: `${result.remotePath} (${formatBytes(result.size)})`,
      });
      message.success(`已导出 ${result.fileName} (${formatBytes(result.size)})`);
    } catch (err: any) {
      const errMsg = err?.message || String(err);
      reportAuditIfRemote(deviceId, {
        action: 'app_pull_apk',
        target: record.packageName,
        result: 'failed',
        detail: errMsg,
      });
      message.error(`提取导出 APK 失败：${errMsg}`);
    } finally {
      if (isMountedRef.current) setPullProgress(null);
    }
  };

  // ======================== 详情与权限居中 Modal ========================

  const loadPackageDetail = useCallback(
    async (pkg: string) => {
      setDetailLoading(true);
      try {
        const info = await getPackageDetailAndPermissions(adb, pkg);
        if (isMountedRef.current) {
          setDetailInfo(info);
        }
      } catch (err: any) {
        if (isMountedRef.current) {
          message.error(`加载应用详情失败：${err?.message || err}`);
        }
      } finally {
        if (isMountedRef.current) {
          setDetailLoading(false);
        }
      }
    },
    [adb],
  );

  const openDetailModal = (record: AdbPackageItem) => {
    setDetailTarget(record);
    setDetailInfo(null);
    setOnlyDangerousPerms(true);
    setPermSearch('');
    loadPackageDetail(record.packageName);
  };

  const handleToggleRuntimePerm = async (permName: string, nextGranted: boolean) => {
    if (!detailTarget) return;
    setTogglingPerm(permName);
    try {
      const res = await setPackageRuntimePermission(
        adb,
        detailTarget.packageName,
        permName,
        nextGranted,
      );
      reportAuditIfRemote(deviceId, {
        action: 'app_permission_change',
        target: `${detailTarget.packageName}:${permName}`,
        result: res.success ? 'success' : 'failed',
        detail: `${nextGranted ? 'grant' : 'revoke'} -> ${res.output}`,
      });
      if (res.success) {
        message.success(nextGranted ? `已授予 ${permName}` : `已撤销 ${permName}`);
        setDetailInfo((prev) =>
          prev
            ? {
                ...prev,
                runtimePermissions: prev.runtimePermissions.map((item) =>
                  item.name === permName ? { ...item, granted: nextGranted } : item,
                ),
              }
            : prev,
        );
      } else {
        message.error(`修改权限失败：${res.output}`);
      }
    } finally {
      if (isMountedRef.current) setTogglingPerm(null);
    }
  };

  const handleToggleAppOp = async (opName: string, nextAllow: boolean) => {
    if (!detailTarget) return;
    setTogglingOp(opName);
    try {
      const res = await setPackageAppOp(adb, detailTarget.packageName, opName, nextAllow);
      reportAuditIfRemote(deviceId, {
        action: 'app_appop_change',
        target: `${detailTarget.packageName}:${opName}`,
        result: res.success ? 'success' : 'failed',
        detail: `${nextAllow ? 'allow' : 'ignore'} -> ${res.output}`,
      });
      if (res.success) {
        message.success(`已将 ${opName} 设为 ${nextAllow ? 'allow' : 'ignore'}`);
        setDetailInfo((prev) =>
          prev
            ? {
                ...prev,
                appOps: prev.appOps.map((item) =>
                  item.op === opName
                    ? {
                        ...item,
                        mode: nextAllow ? 'allow' : 'ignore',
                        allowed: nextAllow,
                      }
                    : item,
                ),
              }
            : prev,
        );
      } else {
        message.error(`修改 AppOp 失败：${res.output}`);
      }
    } finally {
      if (isMountedRef.current) setTogglingOp(null);
    }
  };

  // ======================== 批量操作 ========================

  const runBatchAction = async (
    label: string,
    auditAction: string,
    targets: AdbPackageItem[],
    executor: (item: AdbPackageItem) => Promise<{ success: boolean; output: string }>,
    mutatesAppList: boolean,
  ) => {
    if (!targets.length) return;
    setBatchRunning(true);
    setBatchProgress({ label, done: 0, total: targets.length });
    let okCount = 0;
    const failedItems: string[] = [];

    try {
      for (let i = 0; i < targets.length; i++) {
        const item = targets[i];
        const res = await executor(item);
        if (res.success) {
          okCount++;
        } else {
          failedItems.push(`${item.packageName}(${res.output.slice(0, 60)})`);
        }
        if (isMountedRef.current) {
          setBatchProgress({ label, done: i + 1, total: targets.length });
        }
      }

      const failCount = failedItems.length;
      reportAuditIfRemote(deviceId, {
        action: auditAction,
        target: targets.map((t) => t.packageName).join(',').slice(0, 240),
        result: failCount === 0 ? 'success' : okCount > 0 ? 'warning' : 'failed',
        detail: `${label}：成功 ${okCount}/${targets.length}${
          failCount ? `；失败：${failedItems.slice(0, 3).join('; ')}` : ''
        }`,
      });

      if (failCount === 0) {
        message.success(`${label}完成：成功处理 ${okCount} 个应用`);
      } else if (okCount > 0) {
        message.warning(`${label}部分完成：成功 ${okCount} 个，失败 ${failCount} 个`);
      } else {
        message.error(`${label}全部失败（${failCount} 个）：${failedItems[0] || ''}`);
      }

      if (mutatesAppList && okCount > 0) {
        notifyAppsMutated();
      }
      setSelectedRowKeys([]);
      await loadPackages();
    } finally {
      if (isMountedRef.current) {
        setBatchRunning(false);
        setBatchProgress(null);
      }
    }
  };

  const handleConfirmBatchUninstall = async () => {
    const targets = [...selectedInstalled];
    if (!targets.length) return;
    await runBatchAction(
      '批量卸载',
      'app_batch_uninstall',
      targets,
      (item) =>
        uninstallPackage(adb, item.packageName, {
          keepData: batchKeepData,
          isSystemUser0: item.isSystem,
        }),
      true,
    );
    if (isMountedRef.current) {
      setBatchUninstallOpen(false);
      setBatchKeepData(false);
    }
  };

  // ======================== 详情弹窗过滤后的权限 ========================

  const visiblePermissions = useMemo(() => {
    const list = detailInfo?.runtimePermissions || [];
    const q = permSearch.trim().toLowerCase();
    return list.filter((perm) => {
      if (onlyDangerousPerms && !perm.isDangerous) return false;
      if (!q) return true;
      return (
        perm.name.toLowerCase().includes(q) || perm.label.toLowerCase().includes(q)
      );
    });
  }, [detailInfo, onlyDangerousPerms, permSearch]);

  // ======================== 表格列定义 ========================

  const columns: ColumnsType<AdbPackageItem> = [
    {
      title: '应用 / 包名',
      dataIndex: 'packageName',
      width: 300,
      ellipsis: true,
      render: (_: string, record: AdbPackageItem) => {
        const protectTip = getPackageProtectionReason(record.packageName);
        return (
          <div style={{ minWidth: 0 }}>
            <Space size={4} wrap={false} style={{ maxWidth: '100%' }}>
              <Typography.Text
                strong
                ellipsis={{ tooltip: record.appName || record.packageName }}
                style={{ maxWidth: 180 }}
              >
                {record.appName || record.packageName}
              </Typography.Text>
              {record.protection === 'self' && (
                <Tooltip title={protectTip}>
                  <Tag
                    color="purple"
                    icon={<LockOutlined />}
                    style={{ marginInlineEnd: 0, flexShrink: 0 }}
                  >
                    Agent保护
                  </Tag>
                </Tooltip>
              )}
              {record.protection === 'critical' && (
                <Tooltip title={protectTip}>
                  <Tag
                    color="red"
                    icon={<LockOutlined />}
                    style={{ marginInlineEnd: 0, flexShrink: 0 }}
                  >
                    核心系统
                  </Tag>
                </Tooltip>
              )}
              {record.protection === 'none' && record.isThirdParty && (
                <Tag color="blue" style={{ marginInlineEnd: 0, flexShrink: 0 }}>
                  第三方
                </Tag>
              )}
              {record.protection === 'none' && record.isSystem && !record.uninstalledForUser0 && (
                <Tag style={{ marginInlineEnd: 0, flexShrink: 0 }}>系统</Tag>
              )}
            </Space>
            <div style={{ marginTop: 2 }}>
              <Typography.Text
                type="secondary"
                style={{ fontSize: 12, fontFamily: 'monospace' }}
                ellipsis={{ tooltip: record.packageName }}
              >
                {record.packageName}
              </Typography.Text>
            </div>
          </div>
        );
      },
    },
    {
      title: '版本 / UID',
      dataIndex: 'versionName',
      width: 145,
      render: (_: string | undefined, record: AdbPackageItem) => (
        <div style={{ fontSize: 12 }}>
          <div
            style={{
              whiteSpace: 'nowrap',
              overflow: 'hidden',
              textOverflow: 'ellipsis',
              maxWidth: 130,
            }}
            title={
              record.versionName
                ? `v${record.versionName}${record.versionCode ? ` (${record.versionCode})` : ''}`
                : undefined
            }
          >
            {record.versionName
              ? `v${record.versionName}${record.versionCode ? ` (${record.versionCode})` : ''}`
              : '-'}
          </div>
          <Typography.Text type="secondary" style={{ fontSize: 11, whiteSpace: 'nowrap' }}>
            {record.uid !== undefined ? `UID ${record.uid}` : 'UID -'}
          </Typography.Text>
        </div>
      ),
    },
    {
      title: '状态与来源',
      dataIndex: 'installer',
      width: 165,
      render: (_: string | undefined, record: AdbPackageItem) => (
        <div style={{ fontSize: 12 }}>
          <div>
            {record.uninstalledForUser0 ? (
              <Tag color="volcano" style={{ marginInlineEnd: 0 }}>
                已去预装(可恢复)
              </Tag>
            ) : record.disabled ? (
              <Tag color="warning" style={{ marginInlineEnd: 0 }}>
                已冻结停用
              </Tag>
            ) : (
              <Tag color="success" style={{ marginInlineEnd: 0 }}>
                正常启用
              </Tag>
            )}
          </div>
          <Typography.Text
            type="secondary"
            style={{ fontSize: 11, display: 'block', marginTop: 2, maxWidth: 150 }}
            ellipsis={{ tooltip: record.installer || '系统内置 / 未知' }}
          >
            {formatInstaller(record.installer)}
          </Typography.Text>
        </div>
      ),
    },
    {
      title: '操作',
      key: 'actions',
      width: 268,
      fixed: 'right',
      render: (_: any, record: AdbPackageItem) => {
        const isRowBusy = busyPkg === record.packageName || batchRunning;
        const isProtected = record.protection !== 'none';
        const protectReason = getPackageProtectionReason(record.packageName);

        if (record.uninstalledForUser0) {
          return (
            <Space size={2}>
              <Button
                type="link"
                size="small"
                style={{ paddingInline: 4 }}
                icon={<UndoOutlined />}
                loading={busyPkg === record.packageName}
                disabled={batchRunning}
                onClick={() => handleRestore(record)}
              >
                恢复预装
              </Button>
              <Button
                type="link"
                size="small"
                style={{ paddingInline: 4 }}
                icon={<CopyOutlined />}
                onClick={() => copyText(record.packageName, '已复制包名')}
              >
                复制包名
              </Button>
            </Space>
          );
        }

        const moreItems: MenuProps['items'] = [
          {
            key: 'detail',
            icon: <SafetyCertificateOutlined />,
            label: '权限与详情',
            onClick: () => openDetailModal(record),
          },
          {
            key: 'pull',
            icon: <DownloadOutlined />,
            label: '提取导出 APK',
            disabled: Boolean(pullProgress),
            onClick: () => handlePullApk(record),
          },
          {
            key: 'copy',
            icon: <CopyOutlined />,
            label: '复制包名',
            onClick: () => copyText(record.packageName, '已复制包名'),
          },
          { type: 'divider' },
          {
            key: 'clear',
            icon: <ClearOutlined />,
            label: '清除数据',
            danger: true,
            disabled: isProtected,
            onClick: () => setClearTarget(record),
          },
        ];

        return (
          <Space size={0}>
            <Button
              type="link"
              size="small"
              style={{ paddingInline: 4 }}
              disabled={isRowBusy || record.disabled}
              onClick={() => handleLaunch(record)}
            >
              启动
            </Button>
            <Tooltip title={isProtected ? protectReason : '强行停止进程'}>
              <Button
                type="link"
                size="small"
                style={{ paddingInline: 4 }}
                disabled={isRowBusy || isProtected || record.disabled}
                onClick={() => handleForceStop(record)}
              >
                强停
              </Button>
            </Tooltip>
            <Tooltip
              title={
                !record.disabled && isProtected
                  ? protectReason
                  : record.disabled
                    ? '重新启用该应用'
                    : '冻结停用该应用（不卸载数据）'
              }
            >
              <Button
                type="link"
                size="small"
                style={{ paddingInline: 4 }}
                disabled={isRowBusy || (!record.disabled && isProtected)}
                onClick={() => handleToggleEnabled(record)}
              >
                {record.disabled ? '启用' : '冻结'}
              </Button>
            </Tooltip>
            <Tooltip title={isProtected ? protectReason : undefined}>
              <Button
                type="link"
                size="small"
                danger
                style={{ paddingInline: 4 }}
                disabled={isRowBusy || isProtected}
                onClick={() => {
                  setUninstallKeepData(false);
                  setUninstallTarget(record);
                }}
              >
                卸载
              </Button>
            </Tooltip>
            <Dropdown menu={{ items: moreItems }} trigger={['click']} disabled={isRowBusy}>
              <Button type="link" size="small" style={{ paddingInline: 4 }}>
                更多 <DownOutlined style={{ fontSize: 10 }} />
              </Button>
            </Dropdown>
          </Space>
        );
      },
    },
  ];

  const segmentedOptions = useMemo(
    () => [
      {
        value: 'third_party' as ScopeTab,
        label: (
          <Space size={4}>
            <span>第三方应用</span>
            <Badge
              count={counts.thirdParty}
              showZero
              overflowCount={9999}
              size="small"
              color={scope === 'third_party' ? '#1677ff' : '#94a3b8'}
            />
          </Space>
        ),
      },
      {
        value: 'system' as ScopeTab,
        label: (
          <Space size={4}>
            <span>系统应用</span>
            <Badge
              count={counts.system}
              showZero
              overflowCount={9999}
              size="small"
              color={scope === 'system' ? '#1677ff' : '#94a3b8'}
            />
          </Space>
        ),
      },
      {
        value: 'disabled' as ScopeTab,
        label: (
          <Space size={4}>
            <span>已停用(冻结)</span>
            <Badge
              count={counts.disabled}
              showZero
              overflowCount={9999}
              size="small"
              color={counts.disabled > 0 ? '#fa8c16' : '#94a3b8'}
            />
          </Space>
        ),
      },
      {
        value: 'uninstalled' as ScopeTab,
        label: (
          <Space size={4}>
            <span>已去预装(可恢复)</span>
            <Badge
              count={counts.uninstalled}
              showZero
              overflowCount={9999}
              size="small"
              color={counts.uninstalled > 0 ? '#fa541c' : '#94a3b8'}
            />
          </Space>
        ),
      },
      {
        value: 'all' as ScopeTab,
        label: (
          <Space size={4}>
            <span>全部</span>
            <Badge
              count={counts.all}
              showZero
              overflowCount={9999}
              size="small"
              color={scope === 'all' ? '#1677ff' : '#94a3b8'}
            />
          </Space>
        ),
      },
    ],
    [counts, scope],
  );

  return (
    <div>
      {/* 顶部筛选与工具栏 */}
      <div
        style={{
          display: 'flex',
          flexWrap: 'wrap',
          justifyContent: 'space-between',
          alignItems: 'center',
          gap: 10,
          marginBottom: 12,
        }}
      >
        <div style={{ overflowX: 'auto', maxWidth: '100%' }}>
          <Segmented
            value={scope}
            options={segmentedOptions}
            onChange={(val) => {
              setScope(val as ScopeTab);
              setSelectedRowKeys([]);
            }}
          />
        </div>

        <Space wrap size={8}>
          <Input
            allowClear
            prefix={<SearchOutlined style={{ color: '#94a3b8' }} />}
            placeholder="搜索应用名、包名、版本或来源"
            value={searchText}
            onChange={(e) => setSearchText(e.target.value)}
            style={{ width: 'min(260px, 100%)' }}
          />
          <Button
            icon={<ReloadOutlined />}
            loading={loading}
            disabled={batchRunning}
            onClick={loadPackages}
          >
            刷新列表
          </Button>
        </Space>
      </div>

      {/* APK 导出实时进度条 */}
      {pullProgress && (
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 10 }}
          message={
            <Space size={12} wrap>
              <span>正在提取导出 APK：{pullProgress.pkg}</span>
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                {formatBytes(pullProgress.transferred)}
                {pullProgress.total > 0 ? ` / ${formatBytes(pullProgress.total)}` : ''}
              </Typography.Text>
            </Space>
          }
          description={
            <Progress
              percent={
                pullProgress.total > 0
                  ? Math.min(99, Math.round((pullProgress.transferred / pullProgress.total) * 100))
                  : 50
              }
              size="small"
              status="active"
              style={{ marginBottom: 0, marginTop: 4 }}
            />
          }
        />
      )}

      {/* 批量执行实时进度条 */}
      {batchProgress && (
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 10 }}
          message={`正在执行${batchProgress.label}（${batchProgress.done} / ${batchProgress.total}）...`}
          description={
            <Progress
              percent={
                batchProgress.total > 0
                  ? Math.round((batchProgress.done / batchProgress.total) * 100)
                  : 0
              }
              size="small"
              status="active"
              style={{ marginBottom: 0, marginTop: 4 }}
            />
          }
        />
      )}

      {/* 批量操作栏 */}
      {selectedPackages.length > 0 && (
        <div
          style={{
            display: 'flex',
            flexWrap: 'wrap',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: 8,
            padding: '8px 12px',
            marginBottom: 10,
            background: '#eff6ff',
            border: '1px solid #bfdbfe',
            borderRadius: 6,
          }}
        >
          <Space size={8} wrap>
            <Typography.Text strong>
              已选中 {selectedPackages.length} 个应用
            </Typography.Text>
            <Button
              type="link"
              size="small"
              style={{ paddingInline: 0 }}
              disabled={batchRunning}
              onClick={() => setSelectedRowKeys([])}
            >
              清空选择
            </Button>
          </Space>

          <Space size={8} wrap>
            {selectedInstalled.length > 0 && (
              <>
                <Button
                  size="small"
                  danger
                  icon={<DeleteOutlined />}
                  disabled={batchRunning}
                  onClick={() => {
                    setBatchKeepData(false);
                    setBatchUninstallOpen(true);
                  }}
                >
                  批量卸载 ({selectedInstalled.length})
                </Button>
                <Button
                  size="small"
                  icon={<PauseCircleOutlined />}
                  disabled={batchRunning}
                  onClick={() =>
                    runBatchAction(
                      '批量冻结',
                      'app_batch_disable',
                      selectedInstalled,
                      (item) => setPackageEnabled(adb, item.packageName, false),
                      false,
                    )
                  }
                >
                  批量冻结
                </Button>
                <Button
                  size="small"
                  icon={<PoweroffOutlined />}
                  disabled={batchRunning}
                  onClick={() =>
                    runBatchAction(
                      '批量启用',
                      'app_batch_enable',
                      selectedInstalled,
                      (item) => setPackageEnabled(adb, item.packageName, true),
                      false,
                    )
                  }
                >
                  批量启用
                </Button>
                <Button
                  size="small"
                  icon={<StopOutlined />}
                  disabled={batchRunning}
                  onClick={() =>
                    runBatchAction(
                      '批量强行停止',
                      'app_batch_force_stop',
                      selectedInstalled,
                      (item) => forceStopPackage(adb, item.packageName),
                      false,
                    )
                  }
                >
                  批量强行停止
                </Button>
              </>
            )}
            {selectedUninstalled.length > 0 && (
              <Button
                size="small"
                type="primary"
                icon={<UndoOutlined />}
                disabled={batchRunning}
                onClick={() =>
                  runBatchAction(
                    '批量恢复预装',
                    'app_batch_restore',
                    selectedUninstalled,
                    (item) => restoreSystemPackage(adb, item.packageName),
                    true,
                  )
                }
              >
                批量恢复预装 ({selectedUninstalled.length})
              </Button>
            )}
          </Space>
        </div>
      )}

      {/* 应用列表表格 */}
      <Table<AdbPackageItem>
        rowKey="packageName"
        size="small"
        loading={loading}
        dataSource={filteredPackages}
        columns={columns}
        scroll={{ x: 920 }}
        pagination={{
          pageSize: 15,
          showSizeChanger: true,
          pageSizeOptions: ['15', '30', '50', '100'],
          showTotal: (total) => `共 ${total} 个应用`,
        }}
        rowSelection={{
          selectedRowKeys,
          onChange: (keys) => setSelectedRowKeys(keys as string[]),
          getCheckboxProps: (record) => ({
            disabled: record.protection !== 'none' || batchRunning,
          }),
        }}
        locale={{
          emptyText: (
            <Empty
              image={Empty.PRESENTED_IMAGE_SIMPLE}
              description={
                searchText.trim()
                  ? `当前分组下未匹配到「${searchText.trim()}」，可尝试切换至「全部」分组`
                  : '当前分组暂无应用'
              }
            />
          ),
        }}
      />

      {/* 单应用卸载 / 去预装居中 Modal */}
      <Modal
        centered
        destroyOnClose
        width={520}
        title={uninstallTarget?.isSystem ? '移除系统预装应用 (--user 0)' : '卸载应用确认'}
        open={Boolean(uninstallTarget)}
        onCancel={() => {
          if (!uninstallSubmitting) {
            setUninstallTarget(null);
            setUninstallKeepData(false);
          }
        }}
        onOk={handleConfirmSingleUninstall}
        okText={uninstallTarget?.isSystem ? '确认去预装' : '确认卸载'}
        okButtonProps={{ danger: true, loading: uninstallSubmitting }}
        cancelButtonProps={{ disabled: uninstallSubmitting }}
      >
        {uninstallTarget && (
          <Space direction="vertical" size={12} style={{ width: '100%' }}>
            <div>
              即将卸载：
              <Typography.Text strong>
                {uninstallTarget.appName || uninstallTarget.packageName}
              </Typography.Text>
              <div style={{ marginTop: 4 }}>
                <Typography.Text type="secondary" style={{ fontSize: 12, fontFamily: 'monospace' }}>
                  {uninstallTarget.packageName}
                </Typography.Text>
              </div>
            </div>

            {uninstallTarget.isSystem ? (
              <Alert
                type="info"
                showIcon
                message="系统预装安全去预装模式（无需 Root）"
                description="将执行 pm uninstall --user 0 仅对当前用户隐藏并移除该系统预装应用，不破坏系统分区；后续可随时在「已去预装(可恢复)」分组一键无损恢复。"
              />
            ) : (
              <Alert
                type="warning"
                showIcon
                message="卸载第三方应用后需重新安装 APK 方可恢复"
              />
            )}

            <Checkbox
              checked={uninstallKeepData}
              onChange={(e) => setUninstallKeepData(e.target.checked)}
            >
              保留应用数据与缓存（附加 <Typography.Text code>-k</Typography.Text> 参数）
            </Checkbox>
          </Space>
        )}
      </Modal>

      {/* 批量卸载居中 Modal */}
      <Modal
        centered
        destroyOnClose
        width={560}
        title={`批量卸载确认（共 ${selectedInstalled.length} 个应用）`}
        open={batchUninstallOpen}
        onCancel={() => {
          if (!batchRunning) {
            setBatchUninstallOpen(false);
            setBatchKeepData(false);
          }
        }}
        onOk={handleConfirmBatchUninstall}
        okText="开始批量卸载"
        okButtonProps={{ danger: true, loading: batchRunning }}
        cancelButtonProps={{ disabled: batchRunning }}
      >
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          {selectedInstalled.some((item) => item.isSystem) && (
            <Alert
              type="info"
              showIcon
              message="所选应用中包含系统预装应用"
              description="系统预装应用将自动使用 pm uninstall --user 0 执行无损去预装，后续可在「已去预装(可恢复)」一键恢复。"
            />
          )}

          <div
            style={{
              maxHeight: 200,
              overflowY: 'auto',
              border: '1px solid #f0f0f0',
              borderRadius: 6,
              padding: '6px 10px',
              background: '#fafafa',
            }}
          >
            {selectedInstalled.map((item) => (
              <div
                key={item.packageName}
                style={{
                  display: 'flex',
                  justifyContent: 'space-between',
                  alignItems: 'center',
                  gap: 8,
                  padding: '4px 0',
                  borderBottom: '1px dashed #efefef',
                }}
              >
                <div style={{ minWidth: 0 }}>
                  <Typography.Text ellipsis style={{ maxWidth: 340, display: 'block' }}>
                    {item.appName ? `${item.appName} (${item.packageName})` : item.packageName}
                  </Typography.Text>
                </div>
                <Tag color={item.isSystem ? 'default' : 'blue'} style={{ marginInlineEnd: 0 }}>
                  {item.isSystem ? '系统 --user 0' : '第三方'}
                </Tag>
              </div>
            ))}
          </div>

          <Checkbox
            checked={batchKeepData}
            disabled={batchRunning}
            onChange={(e) => setBatchKeepData(e.target.checked)}
          >
            保留应用数据与缓存（附加 <Typography.Text code>-k</Typography.Text> 参数）
          </Checkbox>

          {batchProgress && (
            <Progress
              percent={
                batchProgress.total > 0
                  ? Math.round((batchProgress.done / batchProgress.total) * 100)
                  : 0
              }
              size="small"
              status="active"
            />
          )}
        </Space>
      </Modal>

      {/* 清除数据居中确认 Modal */}
      <Modal
        centered
        destroyOnClose
        width={480}
        title="清除应用本地数据确认"
        open={Boolean(clearTarget)}
        onCancel={() => {
          if (!clearSubmitting) setClearTarget(null);
        }}
        onOk={handleConfirmClearData}
        okText="确认清除"
        okButtonProps={{ danger: true, loading: clearSubmitting }}
        cancelButtonProps={{ disabled: clearSubmitting }}
      >
        {clearTarget && (
          <Space direction="vertical" size={10} style={{ width: '100%' }}>
            <Alert
              type="warning"
              showIcon
              message="此操作将执行 pm clear，不可撤销"
              description="该应用的登录态、本地数据库、聊天/业务缓存与配置项将被彻底清空并重置为刚安装状态。"
            />
            <div>
              目标应用：
              <Typography.Text strong>
                {clearTarget.appName || clearTarget.packageName}
              </Typography.Text>
              <div style={{ marginTop: 2 }}>
                <Typography.Text type="secondary" style={{ fontSize: 12, fontFamily: 'monospace' }}>
                  {clearTarget.packageName}
                </Typography.Text>
              </div>
            </div>
          </Space>
        )}
      </Modal>

      {/* 应用详情、高频 AppOps 与运行时危险权限居中 Modal（严禁使用 Drawer） */}
      <Modal
        centered
        destroyOnClose
        width="min(780px, calc(100vw - 32px))"
        title={
          detailTarget ? (
            <Space size={8} wrap>
              <SafetyCertificateOutlined style={{ color: '#1677ff' }} />
              <span>{detailTarget.appName || detailTarget.packageName}</span>
              <Tag style={{ marginInlineEnd: 0, fontFamily: 'monospace' }}>
                {detailTarget.packageName}
              </Tag>
            </Space>
          ) : (
            '应用详情与权限管理'
          )
        }
        open={Boolean(detailTarget)}
        onCancel={() => {
          setDetailTarget(null);
          setDetailInfo(null);
        }}
        footer={[
          detailTarget && !detailTarget.uninstalledForUser0 ? (
            <Button
              key="pull"
              icon={<DownloadOutlined />}
              loading={pullProgress?.pkg === detailTarget.packageName}
              onClick={() => handlePullApk(detailTarget)}
            >
              提取导出 APK
            </Button>
          ) : null,
          detailTarget ? (
            <Button
              key="reload"
              icon={<ReloadOutlined />}
              loading={detailLoading}
              onClick={() => loadPackageDetail(detailTarget.packageName)}
            >
              刷新权限与详情
            </Button>
          ) : null,
          <Button
            key="close"
            type="primary"
            onClick={() => {
              setDetailTarget(null);
              setDetailInfo(null);
            }}
          >
            关闭
          </Button>,
        ].filter(Boolean)}
        styles={{
          body: {
            maxHeight: '72vh',
            overflowY: 'auto',
            paddingTop: 12,
          },
        }}
      >
        {detailLoading && !detailInfo ? (
          <div style={{ textAlign: 'center', padding: 48 }}>
            <Spin />
            <div style={{ marginTop: 10, color: '#64748b', fontSize: 13 }}>
              正在读取应用元数据、AppOps 与运行时权限...
            </div>
          </div>
        ) : detailTarget && detailInfo ? (
          <div>
            {/* 基础信息区 */}
            <AdaptiveDescriptions
              title="基础元信息"
              maxColumns={2}
              bordered
              size="small"
              style={{ marginBottom: 16 }}
            >
              <Descriptions.Item label="应用名称">
                {detailTarget.appName || '-'}
              </Descriptions.Item>
              <Descriptions.Item label="包名">
                <Typography.Text copyable style={{ fontFamily: 'monospace', fontSize: 12 }}>
                  {detailInfo.packageName}
                </Typography.Text>
              </Descriptions.Item>
              <Descriptions.Item label="版本信息">
                {detailInfo.versionName || detailTarget.versionName || '-'}
                {detailInfo.versionCode ?? detailTarget.versionCode
                  ? ` (code ${detailInfo.versionCode ?? detailTarget.versionCode})`
                  : ''}
              </Descriptions.Item>
              <Descriptions.Item label="UID / SDK">
                UID {detailInfo.uid ?? detailTarget.uid ?? '-'} · minSdk{' '}
                {detailInfo.minSdk ?? '-'} / targetSdk {detailInfo.targetSdk ?? '-'}
              </Descriptions.Item>
              <Descriptions.Item label="安装来源">
                {formatInstaller(detailInfo.installer || detailTarget.installer)}
                {(detailInfo.installer || detailTarget.installer) && (
                  <Typography.Text
                    type="secondary"
                    style={{ fontSize: 11, marginLeft: 6, fontFamily: 'monospace' }}
                  >
                    ({detailInfo.installer || detailTarget.installer})
                  </Typography.Text>
                )}
              </Descriptions.Item>
              <Descriptions.Item label="APK 文件体积">
                <Space size={6} wrap>
                  <span>{formatBytes(detailInfo.apkSizeBytes)}</span>
                  {detailInfo.splitApkPaths.length > 1 && (
                    <Tag color="blue" style={{ marginInlineEnd: 0 }}>
                      共 {detailInfo.splitApkPaths.length} 个 Split APK
                    </Tag>
                  )}
                </Space>
              </Descriptions.Item>
              <Descriptions.Item label="APK 路径" span={2}>
                {detailInfo.apkPath ? (
                  <Typography.Text
                    copyable
                    style={{ fontFamily: 'monospace', fontSize: 12, overflowWrap: 'anywhere' }}
                  >
                    {detailInfo.apkPath}
                  </Typography.Text>
                ) : (
                  '-'
                )}
              </Descriptions.Item>
              <Descriptions.Item label="数据目录" span={2}>
                <Typography.Text
                  style={{ fontFamily: 'monospace', fontSize: 12, overflowWrap: 'anywhere' }}
                >
                  {detailInfo.dataDir || '-'}
                </Typography.Text>
              </Descriptions.Item>
              <Descriptions.Item label="首次安装时间">
                {detailInfo.firstInstallTime ||
                  (detailTarget.firstInstallTime
                    ? formatTime(detailTarget.firstInstallTime)
                    : '-')}
              </Descriptions.Item>
              <Descriptions.Item label="最近更新时间">
                {detailInfo.lastUpdateTime ||
                  (detailTarget.lastUpdateTime ? formatTime(detailTarget.lastUpdateTime) : '-')}
              </Descriptions.Item>
            </AdaptiveDescriptions>

            {/* 高频特殊权限 AppOps */}
            <Divider orientation="left" orientationMargin={0} style={{ marginTop: 8, marginBottom: 10 }}>
              高频特殊权限（AppOps 快捷开关）
            </Divider>
            <div
              style={{
                display: 'grid',
                gridTemplateColumns: 'repeat(auto-fit, minmax(260px, 1fr))',
                gap: 8,
                marginBottom: 16,
              }}
            >
              {detailInfo.appOps.map((item) => (
                <div
                  key={item.op}
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    gap: 10,
                    padding: '8px 12px',
                    border: '1px solid #e2e8f0',
                    borderRadius: 6,
                    background: '#f8fafc',
                  }}
                >
                  <div style={{ minWidth: 0 }}>
                    <Space size={6} wrap>
                      <Typography.Text strong style={{ fontSize: 13 }}>
                        {item.label}
                      </Typography.Text>
                      <Tag color={appOpModeColor(item.mode)} style={{ marginInlineEnd: 0 }}>
                        {item.mode}
                      </Tag>
                    </Space>
                    <div style={{ fontSize: 11, color: '#64748b', marginTop: 2 }}>
                      {item.description}
                    </div>
                    <div
                      style={{
                        fontSize: 11,
                        color: '#94a3b8',
                        fontFamily: 'monospace',
                        overflowWrap: 'anywhere',
                      }}
                    >
                      {item.op}
                    </div>
                  </div>
                  <Switch
                    checked={item.allowed}
                    loading={togglingOp === item.op}
                    checkedChildren="放行"
                    unCheckedChildren="拦截"
                    onChange={(checked) => handleToggleAppOp(item.op, checked)}
                  />
                </div>
              ))}
            </div>

            {/* 运行时危险权限列表 */}
            <Divider orientation="left" orientationMargin={0} style={{ marginTop: 8, marginBottom: 10 }}>
              运行时权限（pm grant / pm revoke）
            </Divider>
            <div
              style={{
                display: 'flex',
                flexWrap: 'wrap',
                justifyContent: 'space-between',
                alignItems: 'center',
                gap: 8,
                marginBottom: 10,
              }}
            >
              <Space size={10} wrap>
                <Checkbox
                  checked={onlyDangerousPerms}
                  onChange={(e) => setOnlyDangerousPerms(e.target.checked)}
                >
                  仅看常见危险权限
                </Checkbox>
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                  当前展示 {visiblePermissions.length} / 总计 {detailInfo.runtimePermissions.length} 项
                </Typography.Text>
              </Space>
              <Input
                allowClear
                size="small"
                prefix={<SearchOutlined style={{ color: '#94a3b8' }} />}
                placeholder="筛选权限名称"
                value={permSearch}
                onChange={(e) => setPermSearch(e.target.value)}
                style={{ width: 210 }}
              />
            </div>

            {visiblePermissions.length === 0 ? (
              <Empty
                image={Empty.PRESENTED_IMAGE_SIMPLE}
                description={
                  detailInfo.runtimePermissions.length === 0
                    ? '该应用未声明可动态管理的运行时权限'
                    : '未匹配到符合条件的运行时权限，可取消勾选「仅看常见危险权限」查看全部'
                }
              />
            ) : (
              <div
                style={{
                  border: '1px solid #f0f0f0',
                  borderRadius: 6,
                  overflow: 'hidden',
                }}
              >
                {visiblePermissions.map((perm, idx) => (
                  <div
                    key={perm.name}
                    style={{
                      display: 'flex',
                      alignItems: 'center',
                      justifyContent: 'space-between',
                      gap: 12,
                      padding: '8px 12px',
                      borderTop: idx === 0 ? 'none' : '1px solid #f0f0f0',
                      background: idx % 2 === 0 ? '#ffffff' : '#fafafa',
                    }}
                  >
                    <div style={{ minWidth: 0 }}>
                      <Space size={6} wrap>
                        <Typography.Text strong style={{ fontSize: 13 }}>
                          {perm.label}
                        </Typography.Text>
                        {perm.isDangerous && (
                          <Tag color="gold" style={{ marginInlineEnd: 0 }}>
                            危险权限
                          </Tag>
                        )}
                        <Tag color={perm.granted ? 'success' : 'default'} style={{ marginInlineEnd: 0 }}>
                          {perm.granted ? '已授予' : '未授予'}
                        </Tag>
                      </Space>
                      <div
                        style={{
                          fontSize: 11,
                          color: '#64748b',
                          fontFamily: 'monospace',
                          overflowWrap: 'anywhere',
                          marginTop: 2,
                        }}
                      >
                        {perm.name}
                      </div>
                    </div>
                    <Switch
                      checked={perm.granted}
                      loading={togglingPerm === perm.name}
                      checkedChildren="已授"
                      unCheckedChildren="未授"
                      onChange={(checked) => handleToggleRuntimePerm(perm.name, checked)}
                    />
                  </div>
                ))}
              </div>
            )}
          </div>
        ) : (
          <Empty description="暂无应用详情数据" />
        )}
      </Modal>
    </div>
  );
};

export default AppManagerView;
