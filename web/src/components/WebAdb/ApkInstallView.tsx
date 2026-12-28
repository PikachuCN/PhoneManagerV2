import {
  AndroidOutlined,
  CheckCircleOutlined,
  InboxOutlined,
  ReloadOutlined,
  RocketOutlined,
  SafetyCertificateOutlined,
  SendOutlined,
  WarningOutlined,
} from '@ant-design/icons';
import type { Adb } from '@yume-chan/adb';
import { ReadableStream } from '@yume-chan/stream-extra';
import { useAccess } from '@umijs/max';
import {
  Alert,
  Button,
  Card,
  Divider,
  List,
  Progress,
  Select,
  Space,
  Tag,
  Tooltip,
  Typography,
  Upload,
  message,
} from 'antd';
import type { UploadFile } from 'antd/es/upload/interface';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { getToken } from '@/services/api';
import { sendDeviceCommand } from '@/services/device';
import { listApkReleases, pushOtaUpgrade } from '@/services/ota';
import { formatBytes } from '@/utils/format';
import {
  reportAuditIfRemote,
  triggerDeviceAppsRefreshIfRemote,
} from '@/utils/webadb/adbHelpers';
import {
  AGENT_PACKAGE,
  AGENT_PROVISIONING_URI,
  executeCommand,
} from '@/utils/webadb/deviceInfoCollector';
import { parseAgentProvisioning } from '@/utils/webadb/parsers';

export interface ApkInstallViewProps {
  adb: Adb;
  deviceId?: number | string;
  currentAgentVersion?: string;
  currentAgentVersionCode?: number;
  onUpgradeSuccess?: () => void;
}

interface InstallTask {
  name: string;
  size: number;
  status: 'pending' | 'pushing' | 'installing' | 'success' | 'failed';
  message?: string;
  progress?: number;
}

type AppOpsMode = 'allow' | 'ignore' | 'deny' | 'default' | 'unknown';

interface AppOpsInfo {
  mode: AppOpsMode;
  summary: string;
  raw: string;
}

interface RescueResult {
  type: 'success' | 'warning' | 'error' | 'info';
  title: string;
  detail: string;
  rawOutput?: string;
  usbRestricted?: boolean;
}

function sortAgentReleases(list: API.ApkRelease[]): API.ApkRelease[] {
  return [...list].sort((a, b) => {
    const aActiveStable = a.isActive && a.channel === 'stable' ? 2 : a.isActive ? 1 : 0;
    const bActiveStable = b.isActive && b.channel === 'stable' ? 2 : b.isActive ? 1 : 0;
    if (aActiveStable !== bActiveStable) return bActiveStable - aActiveStable;
    if ((b.versionCode || 0) !== (a.versionCode || 0)) {
      return (b.versionCode || 0) - (a.versionCode || 0);
    }
    return b.id - a.id;
  });
}

function pickDefaultRelease(list: API.ApkRelease[]): API.ApkRelease | undefined {
  if (!list.length) return undefined;
  return sortAgentReleases(list)[0];
}

function isAppOpsCommandError(raw: string): boolean {
  const lower = (raw || '').trim().toLowerCase();
  if (!lower) return false;
  return (
    lower.startsWith('[error]') ||
    lower.includes('exception') ||
    lower.includes('no package') ||
    lower.includes('unknown package') ||
    lower.includes('error:')
  );
}

function parseAppOpsInstallMode(raw: string): AppOpsInfo {
  const trimmed = (raw || '').trim();
  if (!trimmed) {
    return { mode: 'unknown', summary: '无返回输出', raw: '' };
  }
  if (isAppOpsCommandError(trimmed)) {
    return {
      mode: 'unknown',
      summary: trimmed.split('\n')[0].slice(0, 80),
      raw: trimmed,
    };
  }
  const lower = trimmed.toLowerCase();
  if (lower.includes('no operations')) {
    return { mode: 'default', summary: 'default（未显式放行）', raw: trimmed };
  }
  const match = lower.match(/\b(allow|ignore|deny|default)\b/);
  if (match) {
    const m = match[1] as Exclude<AppOpsMode, 'unknown'>;
    const summaryMap: Record<Exclude<AppOpsMode, 'unknown'>, string> = {
      allow: 'allow（已放行未知应用安装）',
      ignore: 'ignore（系统拦截）',
      deny: 'deny（系统拒绝）',
      default: 'default（系统默认，可能触发拦截弹窗）',
    };
    return { mode: m, summary: summaryMap[m], raw: trimmed };
  }
  return { mode: 'unknown', summary: trimmed.split('\n')[0].slice(0, 80), raw: trimmed };
}

function isUsbInstallRestrictedError(output: string): boolean {
  const upper = (output || '').toUpperCase();
  return (
    upper.includes('INSTALL_FAILED_USER_RESTRICTED') ||
    upper.includes('INSTALL_FAILED_ABORTED') ||
    upper.includes('USER REJECTED PERMISSIONS')
  );
}

function isAdbTransportClosedError(output: string): boolean {
  const trimmed = (output || '').trim();
  if (!trimmed) return false;
  return trimmed.startsWith('[Error]') && !trimmed.toLowerCase().includes('failure');
}

async function fetchReleaseApkBytes(releaseId: number): Promise<Uint8Array> {
  const headers: Record<string, string> = {};
  const token = getToken();
  if (token) {
    headers['Authorization'] = `Bearer ${token}`;
  }
  const resp = await fetch(`/api/v1/agent/apk-download/${releaseId}?format=base64`, {
    headers,
  });
  if (!resp.ok) {
    throw new Error(
      `拉取服务端 Agent APK 失败 (HTTP ${resp.status})，请确认该版本文件在服务端仍存在`,
    );
  }
  let apkBytes: Uint8Array;
  const ct = resp.headers.get('content-type') || '';
  if (ct.includes('application/json')) {
    const body = await resp.json();
    const b64: string = body?.data?.base64 || '';
    if (!b64) {
      throw new Error(body?.message || '服务端返回的 Agent APK 数据为空');
    }
    const binStr = atob(b64.replace(/\s+/g, ''));
    apkBytes = new Uint8Array(binStr.length);
    for (let i = 0; i < binStr.length; i++) {
      apkBytes[i] = binStr.charCodeAt(i);
    }
  } else {
    apkBytes = new Uint8Array(await resp.arrayBuffer());
  }

  if (apkBytes.byteLength < 10_000 || apkBytes[0] !== 0x50 || apkBytes[1] !== 0x4b) {
    throw new Error(
      `获取到的 Agent APK 文件无效 (${apkBytes.byteLength} 字节，非有效 ZIP/APK 头)，可能被浏览器下载器插件劫持，请关闭插件或改用下方本地 APK 拖拽安装`,
    );
  }
  return apkBytes;
}

const ApkInstallView: React.FC<ApkInstallViewProps> = ({
  adb,
  deviceId,
  currentAgentVersion,
  currentAgentVersionCode,
  onUpgradeSuccess,
}) => {
  const access = useAccess();
  const isMountedRef = useRef(true);

  // 本地拖拽 / 多选 APK 安装队列状态（保持原功能完整不变）
  const [tasks, setTasks] = useState<InstallTask[]>([]);
  const [installing, setInstalling] = useState(false);

  // 服务端 OTA 版本库一键 ADB 救援升级与权限修复状态
  const [releases, setReleases] = useState<API.ApkRelease[]>([]);
  const [loadingReleases, setLoadingReleases] = useState(false);
  const [releasesError, setReleasesError] = useState<string>('');
  const [selectedReleaseId, setSelectedReleaseId] = useState<number | undefined>(undefined);

  const [detectedAgentVersion, setDetectedAgentVersion] = useState<string | undefined>(undefined);
  const [appOpsInfo, setAppOpsInfo] = useState<AppOpsInfo | null>(null);
  const [checkingAppOps, setCheckingAppOps] = useState(false);
  const [fixingAppOps, setFixingAppOps] = useState(false);

  const [otaUpgrading, setOtaUpgrading] = useState(false);
  const [otaProgress, setOtaProgress] = useState(0);
  const [otaStepText, setOtaStepText] = useState('');
  const [rescueResult, setRescueResult] = useState<RescueResult | null>(null);
  const [fallbackDispatching, setFallbackDispatching] = useState(false);

  useEffect(() => {
    isMountedRef.current = true;
    return () => {
      isMountedRef.current = false;
    };
  }, []);

  const loadAgentReleases = useCallback(async () => {
    setLoadingReleases(true);
    setReleasesError('');
    try {
      const list = await listApkReleases({ packageScope: 'agent' });
      if (!isMountedRef.current) return;
      const arr = Array.isArray(list) ? sortAgentReleases(list) : [];
      setReleases(arr);
      setSelectedReleaseId((prev) => {
        if (prev && arr.some((r) => r.id === prev)) return prev;
        return pickDefaultRelease(arr)?.id;
      });
    } catch (e: any) {
      if (!isMountedRef.current) return;
      setReleasesError(e?.message || '加载服务端 Agent 版本列表失败');
    } finally {
      if (isMountedRef.current) {
        setLoadingReleases(false);
      }
    }
  }, []);

  const checkAppOpsStatus = useCallback(async () => {
    setCheckingAppOps(true);
    try {
      const out = await executeCommand(
        adb,
        `appops get ${AGENT_PACKAGE} REQUEST_INSTALL_PACKAGES`,
      );
      if (!isMountedRef.current) return null;
      const parsed = parseAppOpsInstallMode(out);
      setAppOpsInfo(parsed);
      return parsed;
    } finally {
      if (isMountedRef.current) {
        setCheckingAppOps(false);
      }
    }
  }, [adb]);

  useEffect(() => {
    loadAgentReleases();
  }, [loadAgentReleases]);

  useEffect(() => {
    let cancelled = false;
    (async () => {
      await checkAppOpsStatus();
      if (!cancelled && !currentAgentVersion && !currentAgentVersionCode) {
        const provOut = await executeCommand(
          adb,
          `content query --uri ${AGENT_PROVISIONING_URI}`,
        );
        if (!cancelled && isMountedRef.current) {
          const parsed = parseAgentProvisioning(provOut);
          if (parsed.agentVersion) {
            setDetectedAgentVersion(parsed.agentVersion);
          }
        }
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [adb, checkAppOpsStatus, currentAgentVersion, currentAgentVersionCode]);

  const selectedRelease = useMemo(
    () => releases.find((r) => r.id === selectedReleaseId),
    [releases, selectedReleaseId],
  );

  const effectiveCurrentVersion = currentAgentVersion || detectedAgentVersion;
  const canDeviceCommand = access.can('device:command');
  const canPushOta = access.can('ota:push');
  const canFallbackChannel = canDeviceCommand || canPushOta;

  const handleRefreshAll = async () => {
    await Promise.all([loadAgentReleases(), checkAppOpsStatus()]);
  };

  const handleFixAppOpsOnly = async () => {
    setFixingAppOps(true);
    setRescueResult(null);
    try {
      const setOut = await executeCommand(
        adb,
        `appops set ${AGENT_PACKAGE} REQUEST_INSTALL_PACKAGES allow`,
      );
      const getOut = await executeCommand(
        adb,
        `appops get ${AGENT_PACKAGE} REQUEST_INSTALL_PACKAGES`,
      );
      if (!isMountedRef.current) return;
      const parsed = parseAppOpsInstallMode(getOut);
      setAppOpsInfo(parsed);

      if (isAppOpsCommandError(setOut)) {
        setRescueResult({
          type: 'error',
          title: 'appops 权限修复命令返回异常',
          detail: `未能为 ${AGENT_PACKAGE} 放行 REQUEST_INSTALL_PACKAGES（请确认设备已安装 Agent 且 ADB 连接正常）。`,
          rawOutput: setOut.trim(),
        });
        message.error('appops 权限修复失败');
        reportAuditIfRemote(deviceId, {
          action: 'appops_fix',
          target: AGENT_PACKAGE,
          result: 'failed',
          detail: setOut.trim().slice(0, 500) || 'appops 权限修复命令返回异常',
        });
      } else if (parsed.mode === 'allow') {
        setRescueResult({
          type: 'success',
          title: '客户端安装未知应用权限修复成功',
          detail: `已执行 appops set ${AGENT_PACKAGE} REQUEST_INSTALL_PACKAGES allow，当前状态：${parsed.summary}。后续客户端通道 OTA 升级不再被「安装未知应用」权限拦截。`,
          rawOutput: parsed.raw,
        });
        message.success('已放行客户端安装未知应用权限 (allow)');
        reportAuditIfRemote(deviceId, {
          action: 'appops_fix',
          target: AGENT_PACKAGE,
          result: 'success',
          detail: `已放行 REQUEST_INSTALL_PACKAGES (${parsed.summary})`,
        });
      } else {
        setRescueResult({
          type: 'warning',
          title: '已下发 appops 放行命令，请复核当前状态',
          detail: `命令未报错，但 appops get 返回状态为「${parsed.summary}」，部分 ROM 可能需要同时在手机「安装未知应用」设置页确认。`,
          rawOutput: [setOut.trim(), parsed.raw].filter(Boolean).join('\n'),
        });
        message.warning('appops 命令已执行，请留意返回状态');
        reportAuditIfRemote(deviceId, {
          action: 'appops_fix',
          target: AGENT_PACKAGE,
          result: 'warning',
          detail: `已下发 appops 放行命令，当前状态：${parsed.summary}`,
        });
      }
    } catch (e: any) {
      if (!isMountedRef.current) return;
      const errMsg = e?.message || String(e);
      setRescueResult({
        type: 'error',
        title: '执行 appops 权限修复失败',
        detail: errMsg,
      });
      message.error(`执行 appops 失败: ${errMsg}`);
      reportAuditIfRemote(deviceId, {
        action: 'appops_fix',
        target: AGENT_PACKAGE,
        result: 'failed',
        detail: errMsg.slice(0, 500),
      });
    } finally {
      if (isMountedRef.current) {
        setFixingAppOps(false);
      }
    }
  };

  const handleOtaRescueUpgrade = async () => {
    if (!selectedRelease) {
      message.warning('请先选择服务端 Agent 版本');
      return;
    }
    setOtaUpgrading(true);
    setOtaProgress(10);
    setOtaStepText('步骤 1/4：正在静默执行 appops 修复客户端「安装未知应用」权限...');
    setRescueResult(null);

    try {
      // (a) 先静默执行 appops 补齐安装未知应用权限
      const appOpsSetOut = await executeCommand(
        adb,
        `appops set ${AGENT_PACKAGE} REQUEST_INSTALL_PACKAGES allow`,
      );
      const appOpsGetOut = await executeCommand(
        adb,
        `appops get ${AGENT_PACKAGE} REQUEST_INSTALL_PACKAGES`,
      );
      const parsedOps = parseAppOpsInstallMode(appOpsGetOut);
      if (isMountedRef.current) {
        setAppOpsInfo(parsedOps);
      }
      const appOpsOk = !isAppOpsCommandError(appOpsSetOut) && parsedOps.mode !== 'deny';

      // (b) 从服务端拉取 Base64 编码 APK 并校验 ZIP 魔数头
      if (isMountedRef.current) {
        setOtaProgress(32);
        setOtaStepText(
          `步骤 2/4：正在拉取服务端 v${selectedRelease.versionName} (${formatBytes(selectedRelease.fileSize)})...`,
        );
      }
      const apkBytes = await fetchReleaseApkBytes(selectedRelease.id);

      // 推送到 /data/local/tmp/pm_agent_ota_<ts>.apk
      if (isMountedRef.current) {
        setOtaProgress(58);
        setOtaStepText('步骤 3/4：正在通过 ADB Sync 推送 APK 到设备临时目录...');
      }
      const remotePath = `/data/local/tmp/pm_agent_ota_${Date.now()}.apk`;
      const sync = await adb.sync();
      try {
        const stream = new ReadableStream<Uint8Array>({
          start(controller) {
            controller.enqueue(apkBytes);
            controller.close();
          },
        });
        await sync.write({ filename: remotePath, file: stream as any });
      } finally {
        await sync.dispose();
      }

      // 执行 pm install -r -g，失败回退 pm install -r，最后清理临时文件
      if (isMountedRef.current) {
        setOtaProgress(82);
        setOtaStepText('步骤 4/4：正在执行 pm install -r -g 覆盖升级...');
      }
      let installOut = '';
      let retryOut = '';
      let installSuccess = false;
      try {
        installOut = await executeCommand(adb, `pm install -r -g "${remotePath}"`);
        if (installOut.toLowerCase().includes('success')) {
          installSuccess = true;
        } else {
          if (isMountedRef.current) {
            setOtaStepText('步骤 4/4：pm install -r -g 未成功，正在回退 pm install -r...');
          }
          retryOut = await executeCommand(adb, `pm install -r "${remotePath}"`);
          if (retryOut.toLowerCase().includes('success')) {
            installSuccess = true;
          }
        }
      } finally {
        await executeCommand(adb, `rm -f "${remotePath}"`).catch(() => {});
      }

      if (!isMountedRef.current) return;
      const combinedOut = [
        installOut.trim(),
        retryOut.trim() && retryOut.trim() !== installOut.trim()
          ? `[回退 pm install -r] ${retryOut.trim()}`
          : '',
      ]
        .filter(Boolean)
        .join('\n');

      const targetTag = `${selectedRelease.packageName || AGENT_PACKAGE}@v${selectedRelease.versionName}`;

      if (installSuccess) {
        setOtaProgress(100);
        setOtaStepText('升级完成');
        setDetectedAgentVersion(selectedRelease.versionName);
        setRescueResult({
          type: 'success',
          title: `已通过 ADB 成功升级至 v${selectedRelease.versionName} (code ${selectedRelease.versionCode})`,
          detail: appOpsOk
            ? `已同步放行客户端安装未知应用权限 (${parsedOps.summary}) 并清理临时 APK；Agent 进程重启后将在数秒内自动重连。`
            : `ADB 覆盖安装已完成并清理临时 APK（appops 返回：${appOpsSetOut.trim() || parsedOps.summary}）。`,
          rawOutput: combinedOut || 'Success',
        });
        message.success(`ADB 覆盖升级成功：v${selectedRelease.versionName}`);
        reportAuditIfRemote(deviceId, {
          action: 'ota_rescue_upgrade',
          target: targetTag,
          result: 'success',
          detail: `通过 WebADB 一键救援覆盖升级至 v${selectedRelease.versionName} (code ${selectedRelease.versionCode})`,
        });
        triggerDeviceAppsRefreshIfRemote(deviceId);
        onUpgradeSuccess?.();
      } else if (isUsbInstallRestrictedError(combinedOut)) {
        // (c) 小米等设备未开启开发者选项「USB 安装」时的精准引导与客户端通道一键兜底
        setOtaProgress(100);
        setOtaStepText('ADB 安装受限，已切换为客户端通道兜底提示');
        setRescueResult({
          type: 'warning',
          title: '已通过 appops 补齐客户端安装未知应用权限，但设备未开启开发者选项「USB 安装」',
          detail: deviceId
            ? '系统拦截了 ADB pm install（常见于小米 MIUI / 澎湃 OS 未开启「开发者选项 → USB 安装」）。由于前置步骤已为客户端放行 REQUEST_INSTALL_PACKAGES 权限，您可直接点击下方按钮改由客户端通道下发升级（无 USB 安装限制）。'
            : '系统拦截了 ADB pm install（常见于小米 MIUI / 澎湃 OS 未开启「开发者选项 → USB 安装」）。前置步骤已为客户端放行 REQUEST_INSTALL_PACKAGES 权限，请在手机开发者选项中开启「USB 安装」后重试，或前往设备远程控制台改由客户端通道下发升级。',
          rawOutput: combinedOut || 'INSTALL_FAILED_USER_RESTRICTED',
          usbRestricted: true,
        });
        message.warning('设备未开启「USB 安装」，已放行 appops 权限，可改由客户端通道升级');
        reportAuditIfRemote(deviceId, {
          action: 'ota_rescue_upgrade',
          target: targetTag,
          result: 'warning',
          detail: '已放行 appops 权限，但设备未开启「USB 安装」(INSTALL_FAILED_USER_RESTRICTED)',
        });
      } else if (isAdbTransportClosedError(installOut) && !combinedOut.toLowerCase().includes('failure')) {
        // 远程 WebADB 经 Smux 隧道覆盖升级 Agent 自身时，Android 替换包会立即重启旧进程导致隧道瞬断
        setOtaProgress(100);
        setOtaStepText('ADB 通道在安装过程中断开（可能正在重启新版 Agent）');
        setRescueResult({
          type: 'info',
          title: 'ADB 连接在执行 pm install 期间断开（Agent 可能已覆盖重启）',
          detail:
            '通过远程 WebADB 覆盖升级 Agent 自身时，系统会在替换瞬间终止旧版进程导致 Smux 隧道瞬断，这通常意味着新包已生效。请等待 5~10 秒后查看设备版本是否已更新为目标版本；若未更新请重新连接远程 WebADB 后重试。',
          rawOutput: combinedOut,
        });
        message.info('远程 ADB 通道在安装时断开，请稍候核对设备是否已自动升级重连');
        reportAuditIfRemote(deviceId, {
          action: 'ota_rescue_upgrade',
          target: targetTag,
          result: 'warning',
          detail: '覆盖升级 Agent 期间 ADB 隧道瞬断（Agent 可能已重启生效）',
        });
        triggerDeviceAppsRefreshIfRemote(deviceId);
        onUpgradeSuccess?.();
      } else {
        setOtaProgress(0);
        setOtaStepText('');
        setRescueResult({
          type: 'error',
          title: 'ADB 覆盖升级失败',
          detail:
            'pm install 执行未返回 Success（请检查 APK 签名是否与设备已装版本一致，或目标版本是否低于当前版本）。',
          rawOutput: combinedOut || '无输出',
        });
        message.error('ADB 覆盖升级失败，请查看下方错误详情');
        reportAuditIfRemote(deviceId, {
          action: 'ota_rescue_upgrade',
          target: targetTag,
          result: 'failed',
          detail: (combinedOut || 'pm install 未返回 Success').slice(0, 500),
        });
      }
    } catch (e: any) {
      if (!isMountedRef.current) return;
      const errMsg = e?.message || String(e);
      setOtaProgress(0);
      setOtaStepText('');
      setRescueResult({
        type: 'error',
        title: '一键拉取并 ADB 覆盖升级中断',
        detail: errMsg,
      });
      message.error(`升级失败: ${errMsg}`);
      reportAuditIfRemote(deviceId, {
        action: 'ota_rescue_upgrade',
        target: `${selectedRelease.packageName || AGENT_PACKAGE}@v${selectedRelease.versionName}`,
        result: 'failed',
        detail: errMsg.slice(0, 500),
      });
    } finally {
      if (isMountedRef.current) {
        setOtaUpgrading(false);
      }
    }
  };

  const handleFallbackAgentChannelUpgrade = async () => {
    if (!deviceId || !selectedRelease) return;
    if (!canFallbackChannel) {
      message.warning('当前账号缺少 device:command 或 ota:push 权限，无法通过客户端通道下发升级');
      return;
    }
    setFallbackDispatching(true);
    try {
      const relLocalPath = `/api/v1/agent/apk-download/${selectedRelease.id}`;
      const primaryUrl =
        selectedRelease.cloudSyncStatus === 'synced' && selectedRelease.effectiveDownloadUrl
          ? selectedRelease.effectiveDownloadUrl
          : selectedRelease.externalDownloadUrl?.trim() || relLocalPath;

      if (canDeviceCommand) {
        const res: any = await sendDeviceCommand(deviceId, 'install_apk', {
          releaseId: selectedRelease.id,
          packageName: selectedRelease.packageName || AGENT_PACKAGE,
          versionCode: selectedRelease.versionCode,
          versionName: selectedRelease.versionName,
          sha256: selectedRelease.sha256,
          fileSize: selectedRelease.fileSize,
          downloadUrl: primaryUrl,
          fallbackDownloadUrl: relLocalPath,
          localDownloadUrl: relLocalPath,
          isAgentUpgrade: true,
          installMode: 'silent',
          allowMetered: true,
          approved: true,
          manualTriggered: true,
        });
        if (!isMountedRef.current) return;
        const sentNow = Boolean(res?.sentNow);
        setRescueResult({
          type: 'success',
          title: '已改由客户端通道下发升级指令',
          detail: sentNow
            ? `已立即通过 Smux 通道向设备推送 v${selectedRelease.versionName} (code ${selectedRelease.versionCode}) 安装任务；客户端已具备 appops 安装权限，设备端将自动拉取并安装（如出现系统确认框可配合无障碍或远控点击确认）。`
            : `设备当前未建立实时控制通道，已将 v${selectedRelease.versionName} 安装指令写入待发队列，设备下次心跳/重连后自动执行。`,
          usbRestricted: false,
        });
        message.success('已改由客户端通道下发升级指令');
        reportAuditIfRemote(deviceId, {
          action: 'ota_rescue_fallback',
          target: `${selectedRelease.packageName || AGENT_PACKAGE}@v${selectedRelease.versionName}`,
          result: 'success',
          detail: `USB 安装受限后已通过客户端通道下发 v${selectedRelease.versionName} 升级指令`,
        });
        triggerDeviceAppsRefreshIfRemote(deviceId);
        onUpgradeSuccess?.();
      } else if (canPushOta) {
        const numericId = Number(deviceId);
        if (!Number.isFinite(numericId) || numericId <= 0) {
          throw new Error('无效的设备 ID');
        }
        const res = await pushOtaUpgrade({
          releaseId: selectedRelease.id,
          deviceIds: [numericId],
          installMode: 'silent',
          allowMetered: true,
        });
        if (!isMountedRef.current) return;
        if (res.targetCount === 0 && res.skippedCount > 0) {
          setRescueResult({
            type: 'warning',
            title: 'OTA 推送已跳过该设备',
            detail:
              '服务端判定设备当前版本号不低于目标版本，已跳过推送；如需强制同版本覆盖安装，请授予账号 device:command 权限。',
            usbRestricted: false,
          });
          message.warning('服务端 OTA 推送已跳过（当前版本不低于目标版本）');
          return;
        }
        setRescueResult({
          type: 'success',
          title: '已通过 OTA 通道下发客户端升级任务',
          detail: `已创建 OTA 升级任务（目标 ${res.targetCount} 台，实时下发 ${res.dispatchedNow} 台），设备将在手机端直接拉取并安装 v${selectedRelease.versionName}。`,
          usbRestricted: false,
        });
        message.success('已通过 OTA 通道下发升级任务');
        reportAuditIfRemote(deviceId, {
          action: 'ota_rescue_fallback',
          target: `${selectedRelease.packageName || AGENT_PACKAGE}@v${selectedRelease.versionName}`,
          result: 'success',
          detail: `USB 安装受限后已通过 OTA 通道下发 v${selectedRelease.versionName} 升级任务`,
        });
        triggerDeviceAppsRefreshIfRemote(deviceId);
        onUpgradeSuccess?.();
      }
    } catch (e: any) {
      if (!isMountedRef.current) return;
      const errMsg = e?.message || String(e);
      setRescueResult((prev) => ({
        type: 'error',
        title: '改由客户端通道下发升级失败',
        detail: errMsg,
        rawOutput: prev?.rawOutput,
        usbRestricted: prev?.usbRestricted,
      }));
    } finally {
      if (isMountedRef.current) {
        setFallbackDispatching(false);
      }
    }
  };

  // ======================== 原有本地拖拽 / 多选 APK 队列安装逻辑 ========================

  const updateTask = (name: string, patch: Partial<InstallTask>) => {
    setTasks((prev) => prev.map((t) => (t.name === name ? { ...t, ...patch } : t)));
  };

  const installApk = async (file: File): Promise<boolean> => {
    const remotePath = `/data/local/tmp/${Date.now()}_${file.name.replace(/[^a-zA-Z0-9._-]/g, '_')}`;
    updateTask(file.name, { status: 'pushing', progress: 20 });

    try {
      const sync = await adb.sync();
      try {
        const buffer = await file.arrayBuffer();
        const stream = new ReadableStream<Uint8Array>({
          start(controller) {
            controller.enqueue(new Uint8Array(buffer));
            controller.close();
          },
        });
        await sync.write({ filename: remotePath, file: stream as any });
      } finally {
        await sync.dispose();
      }

      updateTask(file.name, { status: 'installing', progress: 65 });
      const result = await executeCommand(adb, `pm install -r "${remotePath}"`);
      const ok = result.toLowerCase().includes('success');
      if (ok) {
        updateTask(file.name, { status: 'success', progress: 100, message: '安装成功' });
        reportAuditIfRemote(deviceId, {
          action: 'apk_install',
          target: file.name,
          result: 'success',
          detail: `通过 WebADB 本地推送安装 APK 成功 (${formatBytes(file.size)})`,
        });
      } else {
        updateTask(file.name, { status: 'failed', message: result || '安装失败' });
        reportAuditIfRemote(deviceId, {
          action: 'apk_install',
          target: file.name,
          result: 'failed',
          detail: (result || '安装失败').slice(0, 500),
        });
      }
      executeCommand(adb, `rm -f "${remotePath}"`).catch(() => {});
      return ok;
    } catch (e: any) {
      const errMsg = e?.message || String(e);
      updateTask(file.name, { status: 'failed', message: errMsg });
      reportAuditIfRemote(deviceId, {
        action: 'apk_install',
        target: file.name,
        result: 'failed',
        detail: errMsg.slice(0, 500),
      });
      return false;
    }
  };

  const handleUpload = async (fileList: UploadFile[]) => {
    setTasks(fileList.map((f) => ({ name: f.name, size: f.size || 0, status: 'pending' })));
    setInstalling(true);
    let anySuccess = false;
    for (const f of fileList) {
      if (f.originFileObj) {
        const ok = await installApk(f.originFileObj);
        if (ok) anySuccess = true;
      }
    }
    setInstalling(false);
    if (anySuccess) {
      triggerDeviceAppsRefreshIfRemote(deviceId);
    }
  };

  const statusColor = (s: InstallTask['status']) =>
    ({ pending: 'default', pushing: 'blue', installing: 'processing', success: 'success', failed: 'error' } as const)[s];
  const statusText = (s: InstallTask['status']) =>
    ({ pending: '排队中', pushing: '推送中', installing: '安装中', success: '成功', failed: '失败' })[s];

  const renderAppOpsTag = () => {
    if (checkingAppOps && !appOpsInfo) {
      return <Tag style={{ marginInlineEnd: 0 }}>权限检测中...</Tag>;
    }
    if (!appOpsInfo) {
      return <Tag style={{ marginInlineEnd: 0 }}>安装权限: 未检测</Tag>;
    }
    const colorMap: Record<AppOpsMode, string> = {
      allow: 'success',
      default: 'warning',
      ignore: 'error',
      deny: 'error',
      unknown: 'default',
    };
    return (
      <Tooltip title={appOpsInfo.raw || appOpsInfo.summary}>
        <Tag
          color={colorMap[appOpsInfo.mode]}
          icon={appOpsInfo.mode === 'allow' ? <CheckCircleOutlined /> : <WarningOutlined />}
          style={{ marginInlineEnd: 0 }}
        >
          安装权限: {appOpsInfo.mode === 'unknown' ? '未知' : appOpsInfo.mode}
        </Tag>
      </Tooltip>
    );
  };

  const renderVersionCompareTag = () => {
    if (!selectedRelease) return null;
    if (typeof currentAgentVersionCode === 'number' && currentAgentVersionCode > 0) {
      if (selectedRelease.versionCode > currentAgentVersionCode) {
        return <Tag color="processing">可升级</Tag>;
      }
      if (selectedRelease.versionCode === currentAgentVersionCode) {
        return <Tag color="default">同版本覆盖重装</Tag>;
      }
      return <Tag color="warning">目标低于当前版本</Tag>;
    }
    if (effectiveCurrentVersion && effectiveCurrentVersion === selectedRelease.versionName) {
      return <Tag color="default">与当前版本相同</Tag>;
    }
    return null;
  };

  return (
    <div>
      {/* 服务端 OTA 版本库一键 ADB 救援升级与权限修复 */}
      <Card
        size="small"
        style={{
          marginBottom: 14,
          borderColor: '#bfdbfe',
          background: '#f8fbff',
        }}
        title={
          <Space size={6} wrap>
            <RocketOutlined style={{ color: '#1677ff' }} />
            <span>服务端 OTA 版本库一键 ADB 救援升级与权限修复</span>
          </Space>
        }
        extra={
          <Space size={6} wrap>
            {renderAppOpsTag()}
            <Button
              size="small"
              icon={<ReloadOutlined />}
              loading={loadingReleases || checkingAppOps}
              disabled={otaUpgrading || fixingAppOps}
              onClick={handleRefreshAll}
            >
              刷新
            </Button>
          </Space>
        }
      >
        <Typography.Paragraph
          type="secondary"
          style={{ fontSize: 12, marginBottom: 10 }}
        >
          针对存量设备（如 v3.0.6）因缺少「安装未知应用」权限导致后台 OTA 被系统拒装的场景：一键先静默执行{' '}
          <Typography.Text code style={{ fontSize: 11 }}>
            appops set {AGENT_PACKAGE} REQUEST_INSTALL_PACKAGES allow
          </Typography.Text>
          ，再直连服务端版本库拉取 Agent APK 通过 ADB 覆盖升级。
        </Typography.Paragraph>

        {(deviceId !== undefined || effectiveCurrentVersion || currentAgentVersionCode) && (
          <div
            style={{
              background: '#ffffff',
              border: '1px solid #e2e8f0',
              borderRadius: 6,
              padding: '6px 10px',
              marginBottom: 10,
              fontSize: 12,
              display: 'flex',
              flexWrap: 'wrap',
              alignItems: 'center',
              gap: 8,
            }}
          >
            <Typography.Text type="secondary">版本对比：</Typography.Text>
            <Space size={4} wrap>
              <span>当前设备</span>
              <Tag style={{ marginInlineEnd: 0 }}>
                {effectiveCurrentVersion ? `v${effectiveCurrentVersion}` : '未知版本'}
                {currentAgentVersionCode ? ` (code ${currentAgentVersionCode})` : ''}
              </Tag>
              <span>→</span>
              <span>目标版本</span>
              {selectedRelease ? (
                <Tag color="blue" style={{ marginInlineEnd: 0 }}>
                  v{selectedRelease.versionName} (code {selectedRelease.versionCode})
                </Tag>
              ) : (
                <Tag style={{ marginInlineEnd: 0 }}>未选择</Tag>
              )}
              {renderVersionCompareTag()}
            </Space>
          </div>
        )}

        {releasesError && (
          <Alert
            type="warning"
            showIcon
            style={{ marginBottom: 10 }}
            message={releasesError}
            action={
              <Button size="small" type="link" onClick={loadAgentReleases}>
                重试加载
              </Button>
            }
          />
        )}

        <div
          style={{
            display: 'flex',
            flexWrap: 'wrap',
            gap: 8,
            alignItems: 'center',
            marginBottom: 8,
          }}
        >
          <Select<number>
            style={{ flex: '1 1 280px', minWidth: 240 }}
            placeholder={loadingReleases ? '正在加载服务端 Agent 版本...' : '选择服务端 Agent APK 版本'}
            loading={loadingReleases}
            value={selectedReleaseId}
            onChange={(val) => {
              setSelectedReleaseId(val);
              setRescueResult(null);
            }}
            disabled={otaUpgrading || installing || releases.length === 0}
            options={releases.map((r) => ({
              value: r.id,
              label: (
                <Space size={6} wrap={false}>
                  <Typography.Text strong>v{r.versionName}</Typography.Text>
                  <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                    code {r.versionCode} · {formatBytes(r.fileSize)}
                  </Typography.Text>
                  <Tag
                    color={r.channel === 'stable' ? 'blue' : 'orange'}
                    style={{ marginInlineEnd: 0 }}
                  >
                    {r.channel || 'stable'}
                  </Tag>
                  {r.isActive && (
                    <Tag color="green" style={{ marginInlineEnd: 0 }}>
                      当前激活
                    </Tag>
                  )}
                </Space>
              ),
            }))}
          />
          <Space wrap size={8}>
            <Button
              type="primary"
              icon={<RocketOutlined />}
              loading={otaUpgrading}
              disabled={!selectedRelease || installing || fixingAppOps}
              onClick={handleOtaRescueUpgrade}
            >
              一键拉取并 ADB 覆盖升级
            </Button>
            <Button
              icon={<SafetyCertificateOutlined />}
              loading={fixingAppOps}
              disabled={otaUpgrading || installing}
              onClick={handleFixAppOpsOnly}
            >
              仅修复客户端安装权限 (appops)
            </Button>
          </Space>
        </div>

        {selectedRelease ? (
          <div style={{ fontSize: 12, color: '#64748b' }}>
            已选版本：v{selectedRelease.versionName}（code {selectedRelease.versionCode}） · 大小{' '}
            {formatBytes(selectedRelease.fileSize)} · 包名{' '}
            <Typography.Text code style={{ fontSize: 11 }}>
              {selectedRelease.packageName || AGENT_PACKAGE}
            </Typography.Text>
            {selectedRelease.sha256 ? ` · SHA-256 ${selectedRelease.sha256.slice(0, 12)}...` : ''}
          </div>
        ) : !loadingReleases && !releasesError ? (
          <div style={{ fontSize: 12, color: '#94a3b8' }}>
            服务端暂未找到可用的 Agent APK，请先在「OTA 版本中心」上传或同步版本，或直接使用下方本地拖拽安装。
          </div>
        ) : null}

        {otaUpgrading && (
          <div style={{ marginTop: 10 }}>
            <Progress percent={otaProgress} size="small" status="active" />
            {otaStepText && (
              <div style={{ fontSize: 12, color: '#1677ff', marginTop: 2 }}>{otaStepText}</div>
            )}
          </div>
        )}

        {rescueResult && (
          <Alert
            style={{ marginTop: 10 }}
            type={rescueResult.type}
            showIcon
            closable
            onClose={() => setRescueResult(null)}
            message={rescueResult.title}
            description={
              <div style={{ fontSize: 12 }}>
                <div>{rescueResult.detail}</div>
                {rescueResult.rawOutput && (
                  <div style={{ marginTop: 6 }}>
                    <Typography.Text
                      code
                      style={{
                        fontSize: 11,
                        whiteSpace: 'pre-wrap',
                        wordBreak: 'break-all',
                        display: 'inline-block',
                      }}
                    >
                      {rescueResult.rawOutput}
                    </Typography.Text>
                  </div>
                )}
                {rescueResult.usbRestricted && deviceId !== undefined && selectedRelease && (
                  <div style={{ marginTop: 8 }}>
                    <Tooltip
                      title={
                        canFallbackChannel
                          ? '直接向在线设备发送客户端安装任务，绕过小米「USB 安装」开关限制'
                          : '当前账号缺少 device:command 或 ota:push 权限'
                      }
                    >
                      <Button
                        type="primary"
                        size="small"
                        icon={<SendOutlined />}
                        loading={fallbackDispatching}
                        disabled={!canFallbackChannel}
                        onClick={handleFallbackAgentChannelUpgrade}
                      >
                        改由客户端通道下发升级
                      </Button>
                    </Tooltip>
                  </div>
                )}
              </div>
            }
          />
        )}
      </Card>

      <Divider plain style={{ margin: '12px 0', fontSize: 12, color: '#64748b' }}>
        本地 APK 拖拽 / 队列安装
      </Divider>

      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 12 }}
        message="拖放或选择 APK 直接通过 ADB 推送至 /data/local/tmp/ 并静默执行 pm install -r"
      />
      <Upload.Dragger
        multiple
        accept=".apk"
        showUploadList={false}
        beforeUpload={() => false}
        onChange={({ fileList }) => {
          if (fileList.length > 0 && !installing && !otaUpgrading) handleUpload(fileList);
        }}
        disabled={installing || otaUpgrading}
      >
        <p className="ant-upload-drag-icon">
          <InboxOutlined />
        </p>
        <p className="ant-upload-text">点击或拖放 APK 安装包到此区域</p>
        <p className="ant-upload-hint">支持批量队列安装，安装后自动清理临时文件</p>
      </Upload.Dragger>

      {tasks.length > 0 && (
        <List
          style={{ marginTop: 16 }}
          bordered
          dataSource={tasks}
          renderItem={(t) => (
            <List.Item>
              <List.Item.Meta
                avatar={<AndroidOutlined style={{ fontSize: 22, color: '#16a34a' }} />}
                title={
                  <Space>
                    <Typography.Text>{t.name}</Typography.Text>
                    <Tag color={statusColor(t.status)}>{statusText(t.status)}</Tag>
                  </Space>
                }
                description={
                  <div>
                    <div>{formatBytes(t.size)}</div>
                    {t.message && (
                      <div style={{ color: t.status === 'failed' ? '#ef4444' : '#64748b' }}>{t.message}</div>
                    )}
                    {(t.status === 'pushing' || t.status === 'installing') && (
                      <Progress percent={t.progress || 0} size="small" />
                    )}
                  </div>
                }
              />
            </List.Item>
          )}
        />
      )}
    </div>
  );
};

export default ApkInstallView;
