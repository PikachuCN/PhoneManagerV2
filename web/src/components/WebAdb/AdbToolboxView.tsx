import {
  ApiOutlined,
  AudioMutedOutlined,
  BulbOutlined,
  CheckCircleOutlined,
  CloseCircleOutlined,
  CopyOutlined,
  DeleteOutlined,
  DesktopOutlined,
  ExclamationCircleFilled,
  GlobalOutlined,
  KeyOutlined,
  LinkOutlined,
  LockOutlined,
  MobileOutlined,
  PoweroffOutlined,
  ReloadOutlined,
  RocketOutlined,
  SafetyCertificateOutlined,
  SendOutlined,
  SettingOutlined,
  SlidersOutlined,
  ThunderboltOutlined,
  ToolOutlined,
  UndoOutlined,
  WifiOutlined,
} from '@ant-design/icons';
import type { Adb } from '@yume-chan/adb';
import {
  Alert,
  Badge,
  Button,
  Card,
  Col,
  Divider,
  Input,
  InputNumber,
  Modal,
  Row,
  Select,
  Space,
  Spin,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd';
import React, { useCallback, useEffect, useRef, useState } from 'react';
import { copyText } from '@/utils/format';
import { reportAuditIfRemote, shellQuote } from '@/utils/webadb/adbHelpers';
import { AGENT_PACKAGE, execAdbShell, executeCommand } from '@/utils/webadb/deviceInfoCollector';
import { ACCESSIBILITY_COMPONENT, ENTERPRISE_ADMIN_COMPONENT } from '@/utils/webadb/provisioner';

export interface AdbToolboxViewProps {
  adb: Adb;
  deviceId?: number | string;
  device?: API.Device | null;
  isRemote?: boolean;
  onDeviceChanged?: () => void;
}

interface DeviceToolboxStatus {
  physicalSize: string;
  overrideSize: string;
  physicalDensity: string;
  overrideDensity: string;
  windowAnimScale: string;
  transitionAnimScale: string;
  animatorDurationScale: string;
  httpProxy: string;
  accessibilityEnabled: boolean;
  agentAccessibilityIncluded: boolean;
  enabledAccessibilityRaw: string;
  imeList: string[];
  defaultIme: string;
  stayOnMode: string;
  airplaneModeOn: boolean;
  refreshedAt: string;
}

interface LastActionSummary {
  title: string;
  status: 'success' | 'warning' | 'error';
  detail: string;
  rawOutput?: string;
  time: string;
}

const AGENT_FULL_ACCESSIBILITY_COMPONENT = `${AGENT_PACKAGE}/${AGENT_PACKAGE}.accessibility.AgentAccessibilityService`;
const AGENT_IME_COMPONENT = `${AGENT_PACKAGE}/.ime.AgentInputMethodService`;
const AGENT_MAIN_ACTIVITY = `${AGENT_PACKAGE}/.ui.MainActivity`;
const AGENT_CORE_SERVICE = `${AGENT_PACKAGE}/.core.CoreManageService`;

const AGENT_RUNTIME_PERMISSIONS = [
  'android.permission.READ_PHONE_STATE',
  'android.permission.ACCESS_FINE_LOCATION',
  'android.permission.ACCESS_COARSE_LOCATION',
  'android.permission.ACCESS_BACKGROUND_LOCATION',
  'android.permission.POST_NOTIFICATIONS',
  'android.permission.WRITE_SECURE_SETTINGS',
];

const AGENT_APPOPS = [
  'RUN_IN_BACKGROUND',
  'RUN_ANY_IN_BACKGROUND',
  'REQUEST_INSTALL_PACKAGES',
  'PROJECT_MEDIA',
];

interface QuickSettingEntry {
  key: string;
  label: string;
  commands: string[];
}

const QUICK_SETTINGS: QuickSettingEntry[] = [
  {
    key: 'dev_options',
    label: '开发者选项',
    commands: ['am start -a android.settings.APPLICATION_DEVELOPMENT_SETTINGS'],
  },
  {
    key: 'wireless_debug',
    label: '无线调试 / 应用开发',
    commands: [
      `am start -n ${shellQuote('com.android.settings/.Settings$WirelessDebuggingActivity')}`,
      'am start -a android.settings.APPLICATION_DEVELOPMENT_SETTINGS',
    ],
  },
  {
    key: 'wifi_settings',
    label: 'WLAN 设置',
    commands: ['am start -a android.settings.WIFI_SETTINGS'],
  },
  {
    key: 'mobile_network',
    label: '移动网络',
    commands: [
      'am start -a android.settings.DATA_ROAMING_SETTINGS',
      'am start -a android.settings.NETWORK_OPERATOR_SETTINGS',
      'am start -a android.settings.WIRELESS_SETTINGS',
    ],
  },
  {
    key: 'app_list',
    label: '应用列表',
    commands: [
      'am start -a android.settings.MANAGE_ALL_APPLICATIONS_SETTINGS',
      'am start -a android.settings.APPLICATION_SETTINGS',
    ],
  },
  {
    key: 'battery_opt',
    label: '电池优化设置',
    commands: [
      'am start -a android.settings.IGNORE_BATTERY_OPTIMIZATION_SETTINGS',
      'am start -a android.settings.BATTERY_SAVER_SETTINGS',
    ],
  },
];

function cleanSettingValue(raw: string): string {
  const val = (raw || '').trim();
  if (!val || val.toLowerCase() === 'null') return '';
  return val;
}

function parseWmSizeDetail(raw: string): { physical: string; override: string } {
  const physicalMatch = raw.match(/Physical\s+size:\s*(\d+x\d+)/i);
  const overrideMatch = raw.match(/Override\s+size:\s*(\d+x\d+)/i);
  return {
    physical: physicalMatch?.[1] || '',
    override: overrideMatch?.[1] || '',
  };
}

function parseWmDensityDetail(raw: string): { physical: string; override: string } {
  const physicalMatch = raw.match(/Physical\s+density:\s*(\d+)/i);
  const overrideMatch = raw.match(/Override\s+density:\s*(\d+)/i);
  return {
    physical: physicalMatch?.[1] || '',
    override: overrideMatch?.[1] || '',
  };
}

function normalizeProxyDisplay(raw: string): string {
  const cleaned = cleanSettingValue(raw);
  if (!cleaned || cleaned === ':0') return '';
  return cleaned;
}

function formatScaleLabel(raw: string): string {
  if (!raw) return '1x (默认)';
  const num = Number.parseFloat(raw);
  if (Number.isNaN(num)) return raw;
  return `${num}x`;
}

function isSameScale(currentRaw: string, target: string): boolean {
  const cur = currentRaw ? Number.parseFloat(currentRaw) : 1;
  const tgt = Number.parseFloat(target);
  if (Number.isNaN(cur) || Number.isNaN(tgt)) return false;
  return Math.abs(cur - tgt) < 0.01;
}

function parseStayOnKey(raw: string): 'false' | 'usb' | 'ac' | 'true' | '' {
  const v = Number.parseInt(raw, 10);
  if (Number.isNaN(v)) return '';
  if (v === 0) return 'false';
  if (v === 1) return 'ac';
  if (v === 2) return 'usb';
  if (v >= 3) return 'true';
  return '';
}

function formatImeLabel(imeId: string): string {
  if (imeId === AGENT_IME_COMPONENT || imeId.startsWith(`${AGENT_PACKAGE}/`)) {
    return `PhoneManager 远程输入法 (${imeId})`;
  }
  return imeId;
}

function hasAmStartFailure(out: string): boolean {
  const lower = (out || '').toLowerCase();
  return (
    lower.includes('[error]') ||
    lower.includes('error:') ||
    lower.includes('unable to resolve') ||
    lower.includes('does not exist') ||
    lower.includes('securityexception') ||
    lower.includes('permission denial')
  );
}

const INITIAL_STATUS: DeviceToolboxStatus = {
  physicalSize: '',
  overrideSize: '',
  physicalDensity: '',
  overrideDensity: '',
  windowAnimScale: '',
  transitionAnimScale: '',
  animatorDurationScale: '',
  httpProxy: '',
  accessibilityEnabled: false,
  agentAccessibilityIncluded: false,
  enabledAccessibilityRaw: '',
  imeList: [],
  defaultIme: '',
  stayOnMode: '',
  airplaneModeOn: false,
  refreshedAt: '',
};

const AdbToolboxView: React.FC<AdbToolboxViewProps> = ({
  adb,
  deviceId,
  device,
  isRemote = false,
  onDeviceChanged,
}) => {
  const mountedRef = useRef(true);
  const [statusLoading, setStatusLoading] = useState(false);
  const [status, setStatus] = useState<DeviceToolboxStatus>(INITIAL_STATUS);
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [lastResult, setLastResult] = useState<LastActionSummary | null>(null);

  // Device Owner 原始输出展示
  const [dpmRawOutput, setDpmRawOutput] = useState<{
    status: 'success' | 'warning';
    text: string;
  } | null>(null);

  // 分辨率与 DPI 输入
  const [sizeInput, setSizeInput] = useState('');
  const [densityInput, setDensityInput] = useState<number | null>(null);

  // 全局 HTTP 代理输入
  const [proxyInput, setProxyInput] = useState('');

  // URL / DeepLink 与输入法
  const [urlInput, setUrlInput] = useState('');
  const [selectedIme, setSelectedIme] = useState<string | undefined>(undefined);

  // 实时网络摘要 Modal
  const [netModalOpen, setNetModalOpen] = useState(false);
  const [netModalLoading, setNetModalLoading] = useState(false);
  const [netSummary, setNetSummary] = useState<{ ipAddr: string; ipRoute: string; updatedAt: string }>({
    ipAddr: '',
    ipRoute: '',
    updatedAt: '',
  });

  // 执行详情弹窗（用于查看较长的多行原始输出）
  const [detailModalOpen, setDetailModalOpen] = useState(false);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const recordResult = useCallback(
    (
      title: string,
      resultStatus: 'success' | 'warning' | 'error',
      detail: string,
      rawOutput?: string,
    ) => {
      if (!mountedRef.current) return;
      setLastResult({
        title,
        status: resultStatus,
        detail,
        rawOutput,
        time: new Date().toLocaleTimeString(),
      });
    },
    [],
  );

  const loadStatus = useCallback(async () => {
    setStatusLoading(true);
    try {
      const [
        wmSizeRaw,
        wmDensityRaw,
        winAnimRaw,
        transAnimRaw,
        durAnimRaw,
        httpProxyRaw,
        accServicesRaw,
        accEnabledRaw,
        imeListRaw,
        defaultImeRaw,
        stayOnRaw,
        airplaneRaw,
      ] = await Promise.all([
        execAdbShell(adb, 'wm size'),
        execAdbShell(adb, 'wm density'),
        execAdbShell(adb, 'settings get global window_animation_scale'),
        execAdbShell(adb, 'settings get global transition_animation_scale'),
        execAdbShell(adb, 'settings get global animator_duration_scale'),
        execAdbShell(adb, 'settings get global http_proxy'),
        execAdbShell(adb, 'settings get secure enabled_accessibility_services'),
        execAdbShell(adb, 'settings get secure accessibility_enabled'),
        execAdbShell(adb, 'ime list -s'),
        execAdbShell(adb, 'settings get secure default_input_method'),
        execAdbShell(adb, 'settings get global stay_on_while_plugged_in'),
        execAdbShell(adb, 'settings get global airplane_mode_on'),
      ]);

      if (!mountedRef.current) return;

      const sizeInfo = parseWmSizeDetail(wmSizeRaw);
      const densityInfo = parseWmDensityDetail(wmDensityRaw);
      const httpProxy = normalizeProxyDisplay(httpProxyRaw);
      const accServices = cleanSettingValue(accServicesRaw);
      const accServiceList = accServices
        ? accServices
            .split(':')
            .map((item) => item.trim())
            .filter(Boolean)
        : [];
      const agentAccIncluded = accServiceList.some(
        (item) => item === ACCESSIBILITY_COMPONENT || item === AGENT_FULL_ACCESSIBILITY_COMPONENT,
      );
      const accEnabled = cleanSettingValue(accEnabledRaw) === '1';
      const imeList = (imeListRaw || '')
        .split(/\r?\n/)
        .map((line) => line.trim())
        .filter((line) => Boolean(line) && !line.startsWith('[Error]'));
      const defaultIme = cleanSettingValue(defaultImeRaw);

      const nextStatus: DeviceToolboxStatus = {
        physicalSize: sizeInfo.physical,
        overrideSize: sizeInfo.override,
        physicalDensity: densityInfo.physical,
        overrideDensity: densityInfo.override,
        windowAnimScale: cleanSettingValue(winAnimRaw),
        transitionAnimScale: cleanSettingValue(transAnimRaw),
        animatorDurationScale: cleanSettingValue(durAnimRaw),
        httpProxy,
        accessibilityEnabled: accEnabled,
        agentAccessibilityIncluded: agentAccIncluded,
        enabledAccessibilityRaw: accServices,
        imeList,
        defaultIme,
        stayOnMode: cleanSettingValue(stayOnRaw),
        airplaneModeOn: cleanSettingValue(airplaneRaw) === '1',
        refreshedAt: new Date().toLocaleTimeString(),
      };

      setStatus(nextStatus);
      setSizeInput(sizeInfo.override || sizeInfo.physical || '');
      const parsedDensity = Number.parseInt(densityInfo.override || densityInfo.physical || '', 10);
      setDensityInput(Number.isNaN(parsedDensity) ? null : parsedDensity);
      setProxyInput(httpProxy);
      setSelectedIme((prev) => {
        if (defaultIme && imeList.includes(defaultIme)) return defaultIme;
        if (prev && imeList.includes(prev)) return prev;
        return defaultIme || imeList[0];
      });
    } catch (err: any) {
      message.error(`刷新设备状态失败: ${err?.message || err}`);
    } finally {
      if (mountedRef.current) {
        setStatusLoading(false);
      }
    }
  }, [adb]);

  useEffect(() => {
    setLastResult(null);
    setDpmRawOutput(null);
    setNetModalOpen(false);
    loadStatus();
  }, [adb, loadStatus]);

  const runAction = useCallback(
    async (key: string, fn: () => Promise<void>) => {
      if (busyKey) return;
      setBusyKey(key);
      try {
        await fn();
      } catch (err: any) {
        const msg = err?.message || String(err);
        message.error(`执行失败: ${msg}`);
        recordResult(key, 'error', msg);
      } finally {
        if (mountedRef.current) {
          setBusyKey(null);
        }
      }
    },
    [busyKey, recordResult],
  );

  // =========================================================================
  // 分区 1：Agent 守护与系统特权一键自愈
  // =========================================================================
  const handleFixAccessibility = () =>
    runAction('fix_accessibility', async () => {
      const existingRaw = cleanSettingValue(
        await execAdbShell(adb, 'settings get secure enabled_accessibility_services'),
      );
      const list = existingRaw
        ? existingRaw
            .split(':')
            .map((s) => s.trim())
            .filter(Boolean)
        : [];
      const alreadyIncluded = list.some(
        (s) => s === ACCESSIBILITY_COMPONENT || s === AGENT_FULL_ACCESSIBILITY_COMPONENT,
      );
      if (!alreadyIncluded) {
        list.push(ACCESSIBILITY_COMPONENT);
      }
      const nextVal = list.join(':');
      const out1 = await executeCommand(
        adb,
        `settings put secure enabled_accessibility_services ${shellQuote(nextVal)}`,
      );
      const out2 = await executeCommand(adb, 'settings put secure accessibility_enabled 1');
      const combined = [out1, out2].map((s) => s.trim()).filter(Boolean).join('\n');
      const failed = combined.includes('[Error]');

      reportAuditIfRemote(deviceId, {
        action: 'toolbox_fix_accessibility',
        target: ACCESSIBILITY_COMPONENT,
        result: failed ? 'failed' : 'success',
        detail: alreadyIncluded
          ? '已确认保留现有无障碍列表并开启总开关'
          : `已无损追加 ${ACCESSIBILITY_COMPONENT} 并开启无障碍`,
      });

      if (failed) {
        message.error('无障碍服务配置写入失败');
        recordResult('修复无障碍管控服务', 'error', '写入系统设置失败，请检查 ADB 权限', combined);
      } else {
        message.success('已无损追加 Agent 无障碍服务并开启总开关');
        recordResult(
          '修复无障碍管控服务',
          'success',
          alreadyIncluded
            ? 'Agent 已存在于无障碍列表，已重新开启无障碍总开关'
            : `已无损追加 ${ACCESSIBILITY_COMPONENT}（保留原有 ${Math.max(list.length - 1, 0)} 项服务）`,
          `enabled_accessibility_services=${nextVal}\naccessibility_enabled=1${combined ? `\n${combined}` : ''}`,
        );
      }
      await loadStatus();
      onDeviceChanged?.();
    });

  const handleGrantAllPrivileges = () =>
    runAction('grant_privileges', async () => {
      const logs: string[] = [];
      let warningCount = 0;

      for (const perm of AGENT_RUNTIME_PERMISSIONS) {
        const out = (await executeCommand(adb, `pm grant ${AGENT_PACKAGE} ${perm}`)).trim();
        if (out) {
          logs.push(`pm grant ${perm}: ${out}`);
          if (out.toLowerCase().includes('error') || out.toLowerCase().includes('exception')) {
            warningCount += 1;
          }
        } else {
          logs.push(`pm grant ${perm}: OK`);
        }
      }

      const idleOut = (
        await executeCommand(adb, `dumpsys deviceidle whitelist +${AGENT_PACKAGE}`)
      ).trim();
      logs.push(`deviceidle whitelist: ${idleOut || 'OK'}`);

      for (const op of AGENT_APPOPS) {
        const out = (await executeCommand(adb, `appops set ${AGENT_PACKAGE} ${op} allow`)).trim();
        if (out) {
          logs.push(`appops ${op}: ${out}`);
          if (out.toLowerCase().includes('error')) {
            warningCount += 1;
          }
        } else {
          logs.push(`appops ${op}: allow`);
        }
      }

      const imeOut = (await executeCommand(adb, `ime enable ${AGENT_IME_COMPONENT}`)).trim();
      logs.push(`ime enable: ${imeOut || 'OK'}`);

      const rawOutput = logs.join('\n');
      const resultLevel = warningCount > 0 ? 'warning' : 'success';
      reportAuditIfRemote(deviceId, {
        action: 'toolbox_grant_agent_privileges',
        target: AGENT_PACKAGE,
        result: resultLevel,
        detail:
          warningCount > 0
            ? `已执行全部授权项，存在 ${warningCount} 项 ROM 兼容告警`
            : '运行时权限、Doze 白名单、后台运行、应用安装与免弹窗投屏授权全部完成',
      });

      if (warningCount > 0) {
        message.warning(`特权补齐完成（有 ${warningCount} 项 ROM 提示，点击查看详情）`);
      } else {
        message.success('运行时权限、Doze 白名单、后台运行与免弹窗投屏权限已全部补齐');
      }
      recordResult(
        '补齐 Agent 运行时权限与保活白名单',
        resultLevel,
        warningCount > 0
          ? `已完成授权（${warningCount} 项存在系统提示，部分低版本 Android 可能忽略新权限）`
          : '已授予电话/定位/通知/安全设置权限、Doze 白名单、后台运行、安装未知应用与 PROJECT_MEDIA 免弹窗投屏',
        rawOutput,
      );
      await loadStatus();
      onDeviceChanged?.();
    });

  const handleActivateDeviceOwner = () =>
    runAction('activate_device_owner', async () => {
      const out = (
        await executeCommand(adb, `dpm set-device-owner ${ENTERPRISE_ADMIN_COMPONENT}`)
      ).trim();
      const lower = out.toLowerCase();
      const ok = lower.includes('success') || lower.includes('active');

      if (mountedRef.current) {
        setDpmRawOutput({
          status: ok ? 'success' : 'warning',
          text: out || '(命令无输出)',
        });
      }

      reportAuditIfRemote(deviceId, {
        action: 'toolbox_set_device_owner',
        target: ENTERPRISE_ADMIN_COMPONENT,
        result: ok ? 'success' : 'warning',
        detail: (out || '无输出').slice(0, 300),
      });

      if (ok) {
        message.success('企业专机模式 (Device Owner) 激活成功');
        recordResult('激活企业专机模式', 'success', out, out);
      } else {
        message.warning('未能激活 Device Owner，请查看返回的原始输出');
        recordResult(
          '激活企业专机模式',
          'warning',
          '系统拒绝激活（常见原因：手机已登录系统账号、存在应用双开/多用户或已激活其他 Device Owner）',
          out || '(命令无输出)',
        );
      }
      onDeviceChanged?.();
    });

  const handleWakeAgent = () =>
    runAction('wake_agent', async () => {
      const activityOut = (
        await executeCommand(adb, `am start -n ${AGENT_MAIN_ACTIVITY}`)
      ).trim();
      const outputs: string[] = [`am start: ${activityOut || 'OK'}`];

      if (hasAmStartFailure(activityOut)) {
        const monkeyOut = (
          await executeCommand(
            adb,
            `monkey -p ${AGENT_PACKAGE} -c android.intent.category.LAUNCHER 1`,
          )
        ).trim();
        outputs.push(`monkey fallback: ${monkeyOut || 'OK'}`);
      }

      const svcOut = (
        await executeCommand(
          adb,
          `am start-foreground-service -n ${AGENT_CORE_SERVICE} 2>/dev/null || am startservice -n ${AGENT_CORE_SERVICE} 2>/dev/null || true`,
        )
      ).trim();
      if (svcOut) {
        outputs.push(`service: ${svcOut}`);
      }

      const combined = outputs.join('\n');
      reportAuditIfRemote(deviceId, {
        action: 'toolbox_wake_agent',
        target: AGENT_PACKAGE,
        result: 'success',
        detail: '已拉起 Agent 主界面与核心守护服务',
      });
      message.success('已唤醒并拉起 Agent 主界面与服务');
      recordResult('唤醒并拉起 Agent', 'success', '已发送启动指令拉起主界面与守护服务', combined);
      onDeviceChanged?.();
    });

  // =========================================================================
  // 分区 2：电源、屏幕显示与动画调优
  // =========================================================================
  const handleScreenPower = (mode: 'wakeup' | 'sleep') =>
    runAction(`screen_${mode}`, async () => {
      const keycode = mode === 'wakeup' ? 'KEYCODE_WAKEUP' : 'KEYCODE_SLEEP';
      const label = mode === 'wakeup' ? '亮屏唤醒' : '息屏锁屏';
      const out = (await executeCommand(adb, `input keyevent ${keycode}`)).trim();
      const failed = out.includes('[Error]');
      reportAuditIfRemote(deviceId, {
        action: mode === 'wakeup' ? 'toolbox_screen_wakeup' : 'toolbox_screen_sleep',
        target: keycode,
        result: failed ? 'failed' : 'success',
        detail: out || label,
      });
      if (failed) {
        message.error(`${label}失败: ${out}`);
        recordResult(label, 'error', out, out);
      } else {
        message.success(`已执行${label}`);
        recordResult(label, 'success', `已发送 ${keycode}`, out || 'OK');
      }
    });

  const executeReboot = async (mode: 'normal' | 'recovery' | 'bootloader') => {
    const labelMap: Record<typeof mode, string> = {
      normal: '正常重启设备',
      recovery: '重启至 Recovery',
      bootloader: '重启至 Bootloader',
    };
    const label = labelMap[mode];
    await runAction(`reboot_${mode}`, async () => {
      reportAuditIfRemote(deviceId, {
        action: 'toolbox_reboot',
        target: mode,
        result: 'success',
        detail: `${isRemote ? '[远程]' : '[USB]'} 触发${label}`,
      });
      if (mode === 'normal') {
        await adb.power.reboot();
      } else if (mode === 'recovery') {
        await adb.power.reboot('recovery');
      } else {
        await adb.power.reboot('bootloader');
      }
      message.success(`已下发${label}指令`);
      recordResult(
        label,
        'warning',
        isRemote
          ? '已下发重启指令，当前远程 WebADB 连接将随即断开，请等待设备重新上线'
          : '已下发重启指令，请等待设备重启完成',
      );
      onDeviceChanged?.();
    });
  };

  const confirmReboot = (mode: 'normal' | 'recovery' | 'bootloader') => {
    const titleMap: Record<typeof mode, string> = {
      normal: '确认重启手机？',
      recovery: '高危确认：重启至 Recovery 模式？',
      bootloader: '高危确认：重启至 Bootloader 模式？',
    };
    const extraModeWarn =
      mode === 'normal'
        ? null
        : mode === 'recovery'
          ? '设备将停留在 Recovery 恢复界面，不会自动进入 Android 系统，需人工在物理机上操作退出！'
          : '设备将停留在 Bootloader / Fastboot 界面，不会自动启动 Android 与 Agent，需人工在物理机上操作退出！';

    Modal.confirm({
      title: titleMap[mode],
      icon: (
        <ExclamationCircleFilled
          style={{ color: isRemote || mode !== 'normal' ? '#ff4d4f' : '#faad14' }}
        />
      ),
      centered: true,
      okText: mode === 'normal' ? '确认重启' : '我已了解风险，继续重启',
      cancelText: '取消',
      okButtonProps: { danger: isRemote || mode !== 'normal' },
      content: (
        <Space direction="vertical" size={8} style={{ width: '100%' }}>
          {isRemote && (
            <Alert
              type="error"
              showIcon
              message="远程防断联警告"
              description="重启将立即断开当前远程隧道；非 Root 手机重启后 5555 无线调试会关闭，需待手机重连后前往『无障碍远程桌面』重新开启无线调试。"
            />
          )}
          {extraModeWarn && <Alert type="warning" showIcon message={extraModeWarn} />}
          {!isRemote && mode === 'normal' && (
            <Typography.Text type="secondary">
              重启过程中 USB 连接将短暂断开，重启完成后需重新连接设备。
            </Typography.Text>
          )}
        </Space>
      ),
      onOk: () => executeReboot(mode),
    });
  };

  const handleApplyWmSize = () =>
    runAction('wm_size_set', async () => {
      const normalized = sizeInput.trim().toLowerCase();
      if (!/^\d{3,4}x\d{3,4}$/.test(normalized)) {
        message.warning('请输入有效分辨率格式，例如 720x1600 或 1080x2400');
        return;
      }
      const out = (await executeCommand(adb, `wm size ${normalized}`)).trim();
      const failed = out.includes('[Error]') || out.toLowerCase().includes('bad size');
      reportAuditIfRemote(deviceId, {
        action: 'toolbox_wm_size',
        target: normalized,
        result: failed ? 'failed' : 'success',
        detail: out || `wm size ${normalized}`,
      });
      if (failed) {
        message.error(`修改分辨率失败: ${out}`);
        recordResult('设置分辨率', 'error', out, out);
      } else {
        message.success(`分辨率已设置为 ${normalized}`);
        recordResult('设置分辨率', 'success', `已覆盖分辨率为 ${normalized}`, out || 'OK');
      }
      await loadStatus();
      onDeviceChanged?.();
    });

  const handleResetWmSize = () =>
    runAction('wm_size_reset', async () => {
      const out = (await executeCommand(adb, 'wm size reset')).trim();
      const failed = out.includes('[Error]');
      reportAuditIfRemote(deviceId, {
        action: 'toolbox_wm_size_reset',
        target: 'reset',
        result: failed ? 'failed' : 'success',
        detail: out || 'wm size reset',
      });
      if (failed) {
        message.error(`还原分辨率失败: ${out}`);
        recordResult('还原默认分辨率', 'error', out, out);
      } else {
        message.success('已还原物理默认分辨率');
        recordResult('还原默认分辨率', 'success', '已执行 wm size reset', out || 'OK');
      }
      await loadStatus();
      onDeviceChanged?.();
    });

  const handleApplyWmDensity = () =>
    runAction('wm_density_set', async () => {
      if (densityInput == null || !Number.isFinite(densityInput) || densityInput < 72 || densityInput > 1200) {
        message.warning('请输入有效 DPI 数值（建议 120 ~ 640）');
        return;
      }
      const target = Math.round(densityInput);
      const out = (await executeCommand(adb, `wm density ${target}`)).trim();
      const failed = out.includes('[Error]') || out.toLowerCase().includes('bad density');
      reportAuditIfRemote(deviceId, {
        action: 'toolbox_wm_density',
        target: String(target),
        result: failed ? 'failed' : 'success',
        detail: out || `wm density ${target}`,
      });
      if (failed) {
        message.error(`修改 DPI 失败: ${out}`);
        recordResult('设置 DPI', 'error', out, out);
      } else {
        message.success(`DPI 已设置为 ${target}`);
        recordResult('设置 DPI', 'success', `已覆盖 DPI 为 ${target}`, out || 'OK');
      }
      await loadStatus();
      onDeviceChanged?.();
    });

  const handleResetWmDensity = () =>
    runAction('wm_density_reset', async () => {
      const out = (await executeCommand(adb, 'wm density reset')).trim();
      const failed = out.includes('[Error]');
      reportAuditIfRemote(deviceId, {
        action: 'toolbox_wm_density_reset',
        target: 'reset',
        result: failed ? 'failed' : 'success',
        detail: out || 'wm density reset',
      });
      if (failed) {
        message.error(`还原 DPI 失败: ${out}`);
        recordResult('还原默认 DPI', 'error', out, out);
      } else {
        message.success('已还原物理默认 DPI');
        recordResult('还原默认 DPI', 'success', '已执行 wm density reset', out || 'OK');
      }
      await loadStatus();
      onDeviceChanged?.();
    });

  const handleStayOn = (mode: 'false' | 'usb' | 'ac' | 'true', label: string) =>
    runAction(`stayon_${mode}`, async () => {
      const out = (await executeCommand(adb, `svc power stayon ${mode}`)).trim();
      const failed = out.includes('[Error]');
      reportAuditIfRemote(deviceId, {
        action: 'toolbox_stayon',
        target: mode,
        result: failed ? 'failed' : 'success',
        detail: out || `充电常亮策略: ${label}`,
      });
      if (failed) {
        message.error(`设置充电常亮失败: ${out}`);
        recordResult('充电常亮策略', 'error', out, out);
      } else {
        message.success(`充电常亮已切换为「${label}」`);
        recordResult('充电常亮策略', 'success', `已执行 svc power stayon ${mode} (${label})`, out || 'OK');
      }
      await loadStatus();
    });

  const handleAnimationScale = (scale: '0' | '0.5' | '1', label: string) =>
    runAction(`anim_${scale}`, async () => {
      const [o1, o2, o3] = await Promise.all([
        executeCommand(adb, `settings put global window_animation_scale ${scale}`),
        executeCommand(adb, `settings put global transition_animation_scale ${scale}`),
        executeCommand(adb, `settings put global animator_duration_scale ${scale}`),
      ]);
      const combined = [o1, o2, o3].map((s) => s.trim()).filter(Boolean).join('\n');
      const failed = combined.includes('[Error]');
      reportAuditIfRemote(deviceId, {
        action: 'toolbox_animation_scale',
        target: scale,
        result: failed ? 'failed' : 'success',
        detail: `已同步三项系统动画倍速为 ${label}`,
      });
      if (failed) {
        message.error(`设置动画倍速失败: ${combined}`);
        recordResult('调整系统动画倍速', 'error', combined, combined);
      } else {
        message.success(`系统动画倍速已切换为「${label}」`);
        recordResult(
          '调整系统动画倍速',
          'success',
          `窗口/过渡/动画程序时长缩放已同步设为 ${scale}x`,
          combined || 'OK',
        );
      }
      await loadStatus();
    });

  // =========================================================================
  // 分区 3：网络、全局 HTTP 代理排障与机房静音
  // =========================================================================
  const handleSetHttpProxy = () =>
    runAction('proxy_set', async () => {
      const val = proxyInput.trim();
      if (!val || !/^[^:\s]+:\d{1,5}$/.test(val)) {
        message.warning('请输入合法的代理地址，格式为 host:port（如 192.168.1.100:8888）');
        return;
      }
      const out = (
        await executeCommand(adb, `settings put global http_proxy ${shellQuote(val)}`)
      ).trim();
      const failed = out.includes('[Error]');
      reportAuditIfRemote(deviceId, {
        action: 'toolbox_set_http_proxy',
        target: val,
        result: failed ? 'failed' : 'success',
        detail: out || `http_proxy=${val}`,
      });
      if (failed) {
        message.error(`设置全局代理失败: ${out}`);
        recordResult('设置全局 HTTP 代理', 'error', out, out);
      } else {
        message.success(`全局 HTTP 代理已设置为 ${val}`);
        recordResult('设置全局 HTTP 代理', 'success', `已写入 http_proxy=${val}`, out || 'OK');
      }
      await loadStatus();
      onDeviceChanged?.();
    });

  const handleClearHttpProxy = () =>
    runAction('proxy_clear', async () => {
      const outputs = await Promise.all([
        executeCommand(adb, 'settings put global http_proxy :0'),
        executeCommand(adb, 'settings delete global http_proxy'),
        executeCommand(adb, 'settings delete global global_http_proxy_host'),
        executeCommand(adb, 'settings delete global global_http_proxy_port'),
      ]);
      const combined = outputs.map((s) => s.trim()).filter(Boolean).join('\n');
      const failed = combined.includes('[Error]');
      reportAuditIfRemote(deviceId, {
        action: 'toolbox_clear_http_proxy',
        target: 'global_http_proxy',
        result: failed ? 'failed' : 'success',
        detail: '已清除 http_proxy / global_http_proxy_host / global_http_proxy_port',
      });
      if (failed) {
        message.error(`清除残留代理失败: ${combined}`);
        recordResult('清除残留全局代理', 'error', combined, combined);
      } else {
        message.success('已清除系统残留全局 HTTP 代理配置');
        recordResult(
          '清除残留全局代理',
          'success',
          '已重置 http_proxy=:0 并删除残留代理键值',
          combined || 'OK',
        );
      }
      await loadStatus();
      onDeviceChanged?.();
    });

  const runNetworkToggle = async (
    kind: 'wifi' | 'data' | 'airplane',
    enable: boolean,
  ) => {
    const labelMap = {
      wifi: enable ? '开启 WiFi' : '关闭 WiFi',
      data: enable ? '开启移动数据' : '关闭移动数据',
      airplane: enable ? '开启飞行模式' : '关闭飞行模式',
    };
    const label = labelMap[kind];

    await runAction(`net_${kind}_${enable ? 'on' : 'off'}`, async () => {
      let cmd = '';
      if (kind === 'wifi') {
        cmd = enable ? 'svc wifi enable' : 'svc wifi disable';
      } else if (kind === 'data') {
        cmd = enable ? 'svc data enable' : 'svc data disable';
      } else {
        const flag = enable ? '1' : '0';
        const stateBool = enable ? 'true' : 'false';
        const actionWord = enable ? 'enable' : 'disable';
        cmd = `cmd connectivity airplane-mode ${actionWord} 2>/dev/null || (settings put global airplane_mode_on ${flag} && am broadcast -a android.intent.action.AIRPLANE_MODE --ez state ${stateBool})`;
      }

      const out = (await executeCommand(adb, cmd)).trim();
      const failed = out.includes('[Error]');
      reportAuditIfRemote(deviceId, {
        action: `toolbox_${kind}_toggle`,
        target: enable ? 'enable' : 'disable',
        result: failed ? 'failed' : 'success',
        detail: out || label,
      });

      if (failed) {
        message.error(`${label}失败: ${out}`);
        recordResult(label, 'error', out, out);
      } else {
        message.success(`已执行${label}`);
        recordResult(label, 'success', `${label}指令已下发`, out || 'OK');
      }
      await loadStatus();
      onDeviceChanged?.();
    });
  };

  const handleNetworkToggle = (kind: 'wifi' | 'data' | 'airplane', enable: boolean) => {
    const isHighRisk =
      isRemote &&
      ((kind === 'wifi' && !enable) ||
        (kind === 'data' && !enable) ||
        (kind === 'airplane' && enable));

    if (!isHighRisk) {
      runNetworkToggle(kind, enable);
      return;
    }

    const wifiText = device?.wifiSsid ? `已连接 (${device.wifiSsid})` : '未连接或未知';
    const cellularText =
      device?.cellularReady === true
        ? `已就绪${device?.networkType ? ` (${device.networkType})` : ''}`
        : device?.cellularReady === false
          ? '未就绪'
          : '状态未知';

    const riskDescMap: Record<'wifi' | 'data' | 'airplane', string> = {
      wifi:
        '远程模式下关闭 WiFi，若当前蜂窝通道不可用或 Agent 正经由办公 WiFi 维持隧道，将立即导致远程断联且无法恢复！',
      data:
        '远程模式下关闭移动数据，将中断 4G/5G 蜂窝代理出口；若设备未连接稳定 WiFi，远程隧道将立即断开并失联！',
      airplane:
        '远程模式下开启飞行模式将同时切断 WiFi 与 4G/5G 蜂窝网络，设备会立即完全离线，只能人工在物理机上关闭飞行模式！',
    };

    const titleMap: Record<'wifi' | 'data' | 'airplane', string> = {
      wifi: '高危确认：远程关闭设备 WiFi？',
      data: '高危确认：远程关闭设备移动数据？',
      airplane: '高危确认：远程开启设备飞行模式？',
    };

    Modal.confirm({
      title: titleMap[kind],
      icon: <ExclamationCircleFilled style={{ color: '#ff4d4f' }} />,
      centered: true,
      okText: '确认执行高危操作',
      cancelText: '取消',
      okButtonProps: { danger: true },
      content: (
        <Space direction="vertical" size={8} style={{ width: '100%' }}>
          <Alert type="error" showIcon message="远程断联风险提示" description={riskDescMap[kind]} />
          <div
            style={{
              background: '#f8fafc',
              border: '1px solid #e2e8f0',
              borderRadius: 6,
              padding: '8px 10px',
              fontSize: 12,
            }}
          >
            <div>
              <strong>当前设备网络通道：</strong>
            </div>
            <div style={{ marginTop: 4 }}>
              WiFi 通道：<Tag color={device?.wifiSsid ? 'blue' : 'default'}>{wifiText}</Tag>
              蜂窝通道：
              <Tag color={device?.cellularReady ? 'green' : 'warning'}>{cellularText}</Tag>
            </div>
          </div>
        </Space>
      ),
      onOk: () => runNetworkToggle(kind, enable),
    });
  };

  const handleMuteAll = () =>
    runAction('mute_all', async () => {
      // stream 3=媒体(music), 2=铃声(ring), 5=通知(notification), 4=闹钟(alarm)
      const cmd =
        'for s in 3 2 5 4; do (cmd media_session volume --stream $s --set 0 2>/dev/null || media volume --stream $s --set 0 2>&1 || true); done';
      const out = (await executeCommand(adb, cmd)).trim();
      const failed = out.includes('[Error]');
      reportAuditIfRemote(deviceId, {
        action: 'toolbox_mute_all',
        target: 'streams:3,2,5,4',
        result: failed ? 'failed' : 'success',
        detail: '已将媒体/铃声/通知/闹钟音量归零',
      });
      if (failed) {
        message.error(`机房全静音执行失败: ${out}`);
        recordResult('一键机房全静音', 'error', out, out);
      } else {
        message.success('已将媒体、铃声、通知、闹钟音量全部归零');
        recordResult(
          '一键机房全静音',
          'success',
          '已将媒体(3)、铃声(2)、通知(5)、闹钟(4)音量设为 0',
          out || 'OK',
        );
      }
    });

  const loadNetworkSummary = useCallback(async () => {
    setNetModalLoading(true);
    try {
      const [ipAddr, ipRoute] = await Promise.all([
        executeCommand(adb, 'ip addr'),
        executeCommand(adb, 'ip route'),
      ]);
      if (!mountedRef.current) return;
      setNetSummary({
        ipAddr: ipAddr.trim() || '(无输出)',
        ipRoute: ipRoute.trim() || '(无输出)',
        updatedAt: new Date().toLocaleTimeString(),
      });
    } catch (err: any) {
      message.error(`读取网络摘要失败: ${err?.message || err}`);
    } finally {
      if (mountedRef.current) {
        setNetModalLoading(false);
      }
    }
  }, [adb]);

  const handleOpenNetModal = () => {
    setNetModalOpen(true);
    loadNetworkSummary();
  };

  // =========================================================================
  // 分区 4：常用系统设置页 / URL 直达与输入法切换
  // =========================================================================
  const handleOpenSettingPage = (entry: QuickSettingEntry) =>
    runAction(`setting_${entry.key}`, async () => {
      let lastOut = '';
      let succeeded = false;
      for (const cmd of entry.commands) {
        const out = (await executeCommand(adb, cmd)).trim();
        lastOut = out;
        if (!hasAmStartFailure(out)) {
          succeeded = true;
          break;
        }
      }

      reportAuditIfRemote(deviceId, {
        action: 'toolbox_open_settings',
        target: entry.key,
        result: succeeded ? 'success' : 'warning',
        detail: `${entry.label}: ${lastOut || 'OK'}`,
      });

      if (succeeded) {
        message.success(`已在手机端打开「${entry.label}」`);
        recordResult(`打开${entry.label}`, 'success', `已拉起手机「${entry.label}」页面`, lastOut || 'OK');
      } else {
        message.warning(`尝试拉起「${entry.label}」返回异常，可能被厂商 ROM 限制`);
        recordResult(`打开${entry.label}`, 'warning', lastOut || '拉起失败', lastOut);
      }
    });

  const handleOpenUrl = () =>
    runAction('open_url', async () => {
      const target = urlInput.trim();
      if (!target || !/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(target)) {
        message.warning('请输入完整 URL 或 DeepLink（需含协议前缀，例如 https://... 或 weixin://）');
        return;
      }
      const out = (
        await executeCommand(
          adb,
          `am start -a android.intent.action.VIEW -d ${shellQuote(target)}`,
        )
      ).trim();
      const failed = hasAmStartFailure(out);
      reportAuditIfRemote(deviceId, {
        action: 'toolbox_open_url',
        target,
        result: failed ? 'failed' : 'success',
        detail: out || target,
      });
      if (failed) {
        message.error(`打开链接失败: ${out}`);
        recordResult('打开 URL / DeepLink', 'error', out, out);
      } else {
        message.success('已向手机发送 URL / DeepLink 直达指令');
        recordResult('打开 URL / DeepLink', 'success', `已打开 ${target}`, out || 'OK');
      }
    });

  const handleSwitchIme = () =>
    runAction('switch_ime', async () => {
      if (!selectedIme) {
        message.warning('请先选择目标输入法');
        return;
      }
      const out1 = (await executeCommand(adb, `ime enable ${shellQuote(selectedIme)}`)).trim();
      const out2 = (await executeCommand(adb, `ime set ${shellQuote(selectedIme)}`)).trim();
      const combined = [out1, out2].filter(Boolean).join('\n');
      const failed = combined.includes('[Error]') || combined.toLowerCase().includes('unknown id');
      reportAuditIfRemote(deviceId, {
        action: 'toolbox_switch_ime',
        target: selectedIme,
        result: failed ? 'failed' : 'success',
        detail: combined || selectedIme,
      });
      if (failed) {
        message.error(`切换输入法失败: ${combined}`);
        recordResult('切换默认输入法', 'error', combined, combined);
      } else {
        message.success(`默认输入法已切换为 ${selectedIme}`);
        recordResult('切换默认输入法', 'success', `已启用并切换为 ${selectedIme}`, combined || 'OK');
      }
      await loadStatus();
      onDeviceChanged?.();
    });

  const currentStayOn = parseStayOnKey(status.stayOnMode);

  return (
    <div style={{ minWidth: 0 }}>
      {/* 顶部设备实时状态与刷新栏 */}
      <Card
        size="small"
        style={{ marginBottom: 12, background: '#f8fafc', borderColor: '#e2e8f0' }}
        styles={{ body: { padding: '10px 14px' } }}
      >
        <div
          style={{
            display: 'flex',
            flexWrap: 'wrap',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: 8,
          }}
        >
          <Space size={[6, 6]} wrap>
            <Tag color={isRemote ? 'processing' : 'cyan'} style={{ marginInlineEnd: 0 }}>
              {isRemote ? '远程 WebADB 通道' : '本地 USB 通道'}
            </Tag>
            <Tag icon={<DesktopOutlined />} style={{ marginInlineEnd: 0 }}>
              分辨率:{' '}
              <span className="pm-mono">
                {status.overrideSize
                  ? `${status.overrideSize} (物理 ${status.physicalSize || '-'})`
                  : status.physicalSize || '-'}
              </span>
            </Tag>
            <Tag style={{ marginInlineEnd: 0 }}>
              DPI:{' '}
              <span className="pm-mono">
                {status.overrideDensity
                  ? `${status.overrideDensity} (物理 ${status.physicalDensity || '-'})`
                  : status.physicalDensity || '-'}
              </span>
            </Tag>
            <Tag icon={<ThunderboltOutlined />} style={{ marginInlineEnd: 0 }}>
              动画: {formatScaleLabel(status.windowAnimScale)}
            </Tag>
            <Tag
              color={status.httpProxy ? 'orange' : 'green'}
              icon={<GlobalOutlined />}
              style={{ marginInlineEnd: 0 }}
            >
              全局代理: {status.httpProxy || '未设置'}
            </Tag>
            <Tag
              color={
                status.accessibilityEnabled && status.agentAccessibilityIncluded
                  ? 'green'
                  : 'warning'
              }
              icon={
                status.accessibilityEnabled && status.agentAccessibilityIncluded ? (
                  <CheckCircleOutlined />
                ) : (
                  <CloseCircleOutlined />
                )
              }
              style={{ marginInlineEnd: 0 }}
            >
              Agent 无障碍:{' '}
              {status.accessibilityEnabled && status.agentAccessibilityIncluded
                ? '已开启'
                : status.agentAccessibilityIncluded
                  ? '列表存在但总开关关闭'
                  : '未启用'}
            </Tag>
            {status.airplaneModeOn && (
              <Tag color="red" style={{ marginInlineEnd: 0 }}>
                飞行模式已开启
              </Tag>
            )}
          </Space>

          <Space size={8}>
            {status.refreshedAt && (
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                同步于 {status.refreshedAt}
              </Typography.Text>
            )}
            <Button
              size="small"
              icon={<ReloadOutlined />}
              loading={statusLoading}
              onClick={loadStatus}
            >
              刷新状态
            </Button>
          </Space>
        </div>

        <div style={{ marginTop: 6, fontSize: 12, color: '#64748b' }}>
          <span>当前默认输入法：</span>
          <Tooltip title={status.defaultIme || '未读取到'}>
            <Typography.Text
              code
              style={{
                fontSize: 12,
                maxWidth: '100%',
                wordBreak: 'break-all',
              }}
            >
              {status.defaultIme ? formatImeLabel(status.defaultIme) : '未读取到'}
            </Typography.Text>
          </Tooltip>
          <span style={{ marginLeft: 10 }}>
            已安装输入法：<Badge count={status.imeList.length} showZero color="#64748b" />
          </span>
        </div>
      </Card>

      {/* 最近一条执行结果摘要条 */}
      {lastResult && (
        <Alert
          type={lastResult.status}
          showIcon
          closable
          onClose={() => setLastResult(null)}
          style={{ marginBottom: 12 }}
          message={
            <div
              style={{
                display: 'flex',
                flexWrap: 'wrap',
                alignItems: 'center',
                justifyContent: 'space-between',
                gap: 8,
              }}
            >
              <span>
                <strong>最近执行：{lastResult.title}</strong>
                <Typography.Text type="secondary" style={{ marginLeft: 8, fontSize: 12 }}>
                  {lastResult.time}
                </Typography.Text>
              </span>
              {lastResult.rawOutput && (
                <Space size={4}>
                  <Button
                    size="small"
                    type="link"
                    style={{ paddingInline: 4, height: 'auto' }}
                    onClick={() => setDetailModalOpen(true)}
                  >
                    查看原始输出
                  </Button>
                  <Button
                    size="small"
                    type="link"
                    icon={<CopyOutlined />}
                    style={{ paddingInline: 4, height: 'auto' }}
                    onClick={() => copyText(lastResult.rawOutput || '', '已复制原始输出')}
                  >
                    复制
                  </Button>
                </Space>
              )}
            </div>
          }
          description={
            <Typography.Text style={{ fontSize: 12, wordBreak: 'break-word' }}>
              {lastResult.detail}
            </Typography.Text>
          }
        />
      )}

      {/* 四大运维功能分区（响应式两列） */}
      <Row gutter={[12, 12]}>
        {/* 分区 1：Agent 守护与系统特权一键自愈 */}
        <Col xs={24} lg={12}>
          <Card
            size="small"
            style={{ height: '100%' }}
            title={
              <Space size={6}>
                <SafetyCertificateOutlined style={{ color: '#1677ff' }} />
                <span>Agent 守护与系统特权一键自愈</span>
              </Space>
            }
          >
            <Space direction="vertical" size={10} style={{ width: '100%' }}>
              <div>
                <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginBottom: 6 }}>
                  无障碍与核心权限自愈（保留手机已有其他无障碍服务，不覆盖破坏）
                </Typography.Text>
                <Space wrap size={[8, 8]}>
                  <Button
                    type="primary"
                    icon={<ToolOutlined />}
                    loading={busyKey === 'fix_accessibility'}
                    disabled={Boolean(busyKey && busyKey !== 'fix_accessibility')}
                    onClick={handleFixAccessibility}
                  >
                    一键修复并开启无障碍
                  </Button>
                  <Button
                    icon={<KeyOutlined />}
                    loading={busyKey === 'grant_privileges'}
                    disabled={Boolean(busyKey && busyKey !== 'grant_privileges')}
                    onClick={handleGrantAllPrivileges}
                  >
                    一键补齐权限 / 白名单 / 免弹窗投屏
                  </Button>
                </Space>
              </div>

              <Divider style={{ margin: '4px 0' }} />

              <div>
                <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginBottom: 6 }}>
                  企业专机模式（Device Owner）与 Agent 服务唤醒
                </Typography.Text>
                <Space wrap size={[8, 8]}>
                  <Button
                    icon={<SafetyCertificateOutlined />}
                    loading={busyKey === 'activate_device_owner'}
                    disabled={Boolean(busyKey && busyKey !== 'activate_device_owner')}
                    onClick={handleActivateDeviceOwner}
                  >
                    尝试激活企业专机模式 (Device Owner)
                  </Button>
                  <Button
                    icon={<RocketOutlined />}
                    loading={busyKey === 'wake_agent'}
                    disabled={Boolean(busyKey && busyKey !== 'wake_agent')}
                    onClick={handleWakeAgent}
                  >
                    一键唤醒并拉起 Agent
                  </Button>
                </Space>
                <Typography.Text
                  type="secondary"
                  style={{ fontSize: 11.5, display: 'block', marginTop: 6 }}
                >
                  提示：激活 Device Owner 需先移除手机中所有已登录账号且不存在应用双开 / 多用户。
                </Typography.Text>
                {dpmRawOutput && (
                  <Alert
                    type={dpmRawOutput.status}
                    showIcon
                    style={{ marginTop: 8 }}
                    message="dpm set-device-owner 原始输出"
                    description={
                      <pre
                        className="pm-mono"
                        style={{
                          margin: 0,
                          fontSize: 11.5,
                          whiteSpace: 'pre-wrap',
                          wordBreak: 'break-all',
                          maxHeight: 110,
                          overflowY: 'auto',
                        }}
                      >
                        {dpmRawOutput.text}
                      </pre>
                    }
                  />
                )}
              </div>
            </Space>
          </Card>
        </Col>

        {/* 分区 2：电源、屏幕显示与动画调优 */}
        <Col xs={24} lg={12}>
          <Card
            size="small"
            style={{ height: '100%' }}
            title={
              <Space size={6}>
                <PoweroffOutlined style={{ color: '#fa8c16' }} />
                <span>电源、屏幕显示与动画调优</span>
              </Space>
            }
          >
            <Space direction="vertical" size={10} style={{ width: '100%' }}>
              {/* 亮息屏与重启 */}
              <div>
                <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginBottom: 6 }}>
                  亮屏 / 息屏与电源重启
                  {isRemote && (
                    <Tag color="red" style={{ marginLeft: 6, fontSize: 11 }}>
                      远程重启将断联
                    </Tag>
                  )}
                </Typography.Text>
                <Space wrap size={[6, 6]}>
                  <Button
                    size="small"
                    icon={<BulbOutlined />}
                    loading={busyKey === 'screen_wakeup'}
                    disabled={Boolean(busyKey && busyKey !== 'screen_wakeup')}
                    onClick={() => handleScreenPower('wakeup')}
                  >
                    亮屏唤醒
                  </Button>
                  <Button
                    size="small"
                    icon={<LockOutlined />}
                    loading={busyKey === 'screen_sleep'}
                    disabled={Boolean(busyKey && busyKey !== 'screen_sleep')}
                    onClick={() => handleScreenPower('sleep')}
                  >
                    息屏锁屏
                  </Button>
                  <Button
                    size="small"
                    danger={isRemote}
                    icon={<PoweroffOutlined />}
                    loading={busyKey === 'reboot_normal'}
                    disabled={Boolean(busyKey && busyKey !== 'reboot_normal')}
                    onClick={() => confirmReboot('normal')}
                  >
                    正常重启
                  </Button>
                  <Button
                    size="small"
                    danger
                    loading={busyKey === 'reboot_recovery'}
                    disabled={Boolean(busyKey && busyKey !== 'reboot_recovery')}
                    onClick={() => confirmReboot('recovery')}
                  >
                    重启至 Recovery
                  </Button>
                  <Button
                    size="small"
                    danger
                    loading={busyKey === 'reboot_bootloader'}
                    disabled={Boolean(busyKey && busyKey !== 'reboot_bootloader')}
                    onClick={() => confirmReboot('bootloader')}
                  >
                    重启至 Bootloader
                  </Button>
                </Space>
              </div>

              <Divider style={{ margin: '4px 0' }} />

              {/* 分辨率与 DPI */}
              <div>
                <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginBottom: 6 }}>
                  分辨率与 DPI（物理：{status.physicalSize || '-'} / {status.physicalDensity || '-'}
                  {status.overrideSize || status.overrideDensity
                    ? ` · 当前覆盖：${status.overrideSize || '默认'} / ${status.overrideDensity || '默认'}`
                    : ' · 当前未覆盖'}
                  ）
                </Typography.Text>
                <Row gutter={[8, 8]}>
                  <Col xs={24} sm={13}>
                    <Space.Compact style={{ width: '100%' }} size="small">
                      <Input
                        value={sizeInput}
                        onChange={(e) => setSizeInput(e.target.value)}
                        onPressEnter={handleApplyWmSize}
                        placeholder="宽x高 如 720x1600"
                        disabled={Boolean(busyKey)}
                      />
                      <Button
                        type="primary"
                        loading={busyKey === 'wm_size_set'}
                        disabled={Boolean(busyKey && busyKey !== 'wm_size_set')}
                        onClick={handleApplyWmSize}
                      >
                        设分辨率
                      </Button>
                      <Tooltip title="执行 wm size reset 还原物理默认分辨率">
                        <Button
                          icon={<UndoOutlined />}
                          loading={busyKey === 'wm_size_reset'}
                          disabled={Boolean(busyKey && busyKey !== 'wm_size_reset')}
                          onClick={handleResetWmSize}
                        >
                          还原
                        </Button>
                      </Tooltip>
                    </Space.Compact>
                  </Col>
                  <Col xs={24} sm={11}>
                    <Space.Compact style={{ width: '100%' }} size="small">
                      <InputNumber<number>
                        style={{ width: '100%' }}
                        min={72}
                        max={1200}
                        step={10}
                        value={densityInput}
                        onChange={(val) =>
                          setDensityInput(typeof val === 'number' ? val : null)
                        }
                        onPressEnter={handleApplyWmDensity}
                        placeholder="DPI 如 320"
                        disabled={Boolean(busyKey)}
                      />
                      <Button
                        type="primary"
                        loading={busyKey === 'wm_density_set'}
                        disabled={Boolean(busyKey && busyKey !== 'wm_density_set')}
                        onClick={handleApplyWmDensity}
                      >
                        设 DPI
                      </Button>
                      <Tooltip title="执行 wm density reset 还原物理默认 DPI">
                        <Button
                          icon={<UndoOutlined />}
                          loading={busyKey === 'wm_density_reset'}
                          disabled={Boolean(busyKey && busyKey !== 'wm_density_reset')}
                          onClick={handleResetWmDensity}
                        >
                          还原
                        </Button>
                      </Tooltip>
                    </Space.Compact>
                  </Col>
                </Row>
              </div>

              <Divider style={{ margin: '4px 0' }} />

              {/* 充电常亮与系统动画倍速 */}
              <Row gutter={[8, 8]}>
                <Col xs={24} sm={13}>
                  <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginBottom: 4 }}>
                    充电常亮策略 (stayon)
                  </Typography.Text>
                  <Space wrap size={[4, 4]}>
                    {(
                      [
                        { key: 'false', label: '关闭' },
                        { key: 'usb', label: 'USB' },
                        { key: 'ac', label: 'AC' },
                        { key: 'true', label: '全部充电' },
                      ] as const
                    ).map((item) => (
                      <Button
                        key={item.key}
                        size="small"
                        type={currentStayOn === item.key ? 'primary' : 'default'}
                        loading={busyKey === `stayon_${item.key}`}
                        disabled={Boolean(busyKey && busyKey !== `stayon_${item.key}`)}
                        onClick={() => handleStayOn(item.key, item.label)}
                      >
                        {item.label}
                      </Button>
                    ))}
                  </Space>
                </Col>
                <Col xs={24} sm={11}>
                  <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginBottom: 4 }}>
                    系统动画倍速
                  </Typography.Text>
                  <Space wrap size={[4, 4]}>
                    {(
                      [
                        { scale: '0', label: '0x 极速远控' },
                        { scale: '0.5', label: '0.5x' },
                        { scale: '1', label: '1x 默认' },
                      ] as const
                    ).map((item) => (
                      <Button
                        key={item.scale}
                        size="small"
                        type={isSameScale(status.windowAnimScale, item.scale) ? 'primary' : 'default'}
                        loading={busyKey === `anim_${item.scale}`}
                        disabled={Boolean(busyKey && busyKey !== `anim_${item.scale}`)}
                        onClick={() => handleAnimationScale(item.scale, item.label)}
                      >
                        {item.label}
                      </Button>
                    ))}
                  </Space>
                </Col>
              </Row>
            </Space>
          </Card>
        </Col>

        {/* 分区 3：网络、全局 HTTP 代理排障与机房静音 */}
        <Col xs={24} lg={12}>
          <Card
            size="small"
            style={{ height: '100%' }}
            title={
              <Space size={6}>
                <WifiOutlined style={{ color: '#13c2c2' }} />
                <span>网络、全局 HTTP 代理排障与机房静音</span>
              </Space>
            }
          >
            <Space direction="vertical" size={10} style={{ width: '100%' }}>
              {/* 全局 HTTP 代理 */}
              <div>
                <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginBottom: 6 }}>
                  系统全局 HTTP 代理（当前：
                  {status.httpProxy ? (
                    <Typography.Text code style={{ fontSize: 12 }}>
                      {status.httpProxy}
                    </Typography.Text>
                  ) : (
                    '无代理'
                  )}
                  ）
                </Typography.Text>
                <Space.Compact style={{ width: '100%' }} size="small">
                  <Input
                    value={proxyInput}
                    onChange={(e) => setProxyInput(e.target.value)}
                    onPressEnter={handleSetHttpProxy}
                    placeholder="host:port 例如 192.168.1.100:8888"
                    disabled={Boolean(busyKey)}
                  />
                  <Button
                    type="primary"
                    loading={busyKey === 'proxy_set'}
                    disabled={Boolean(busyKey && busyKey !== 'proxy_set')}
                    onClick={handleSetHttpProxy}
                  >
                    应用代理
                  </Button>
                  <Button
                    danger
                    icon={<DeleteOutlined />}
                    loading={busyKey === 'proxy_clear'}
                    disabled={Boolean(busyKey && busyKey !== 'proxy_clear')}
                    onClick={handleClearHttpProxy}
                  >
                    一键清除残留代理
                  </Button>
                </Space.Compact>
              </div>

              <Divider style={{ margin: '4px 0' }} />

              {/* WiFi / 移动数据 / 飞行模式 */}
              <div>
                <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginBottom: 6 }}>
                  网络通道控制
                  {isRemote && (
                    <Typography.Text type="danger" style={{ fontSize: 11.5, marginLeft: 6 }}>
                      （远程断开通道已启用高危二次确认）
                    </Typography.Text>
                  )}
                </Typography.Text>
                <Space wrap size={[6, 6]}>
                  <Button
                    size="small"
                    icon={<WifiOutlined />}
                    loading={busyKey === 'net_wifi_on'}
                    disabled={Boolean(busyKey && busyKey !== 'net_wifi_on')}
                    onClick={() => handleNetworkToggle('wifi', true)}
                  >
                    开启 WiFi
                  </Button>
                  <Button
                    size="small"
                    danger={isRemote}
                    loading={busyKey === 'net_wifi_off'}
                    disabled={Boolean(busyKey && busyKey !== 'net_wifi_off')}
                    onClick={() => handleNetworkToggle('wifi', false)}
                  >
                    关闭 WiFi
                  </Button>
                  <Button
                    size="small"
                    icon={<MobileOutlined />}
                    loading={busyKey === 'net_data_on'}
                    disabled={Boolean(busyKey && busyKey !== 'net_data_on')}
                    onClick={() => handleNetworkToggle('data', true)}
                  >
                    开启移动数据
                  </Button>
                  <Button
                    size="small"
                    danger={isRemote}
                    loading={busyKey === 'net_data_off'}
                    disabled={Boolean(busyKey && busyKey !== 'net_data_off')}
                    onClick={() => handleNetworkToggle('data', false)}
                  >
                    关闭移动数据
                  </Button>
                  <Button
                    size="small"
                    loading={busyKey === 'net_airplane_off'}
                    disabled={Boolean(busyKey && busyKey !== 'net_airplane_off')}
                    onClick={() => handleNetworkToggle('airplane', false)}
                  >
                    关闭飞行模式
                  </Button>
                  <Button
                    size="small"
                    danger
                    loading={busyKey === 'net_airplane_on'}
                    disabled={Boolean(busyKey && busyKey !== 'net_airplane_on')}
                    onClick={() => handleNetworkToggle('airplane', true)}
                  >
                    开启飞行模式
                  </Button>
                </Space>
              </div>

              <Divider style={{ margin: '4px 0' }} />

              {/* 机房全静音 & 实时网络摘要 */}
              <Space wrap size={[8, 8]}>
                <Button
                  icon={<AudioMutedOutlined />}
                  loading={busyKey === 'mute_all'}
                  disabled={Boolean(busyKey && busyKey !== 'mute_all')}
                  onClick={handleMuteAll}
                >
                  一键机房全静音（媒体/铃声/通知/闹钟）
                </Button>
                <Button icon={<ApiOutlined />} onClick={handleOpenNetModal}>
                  查看实时网络摘要 (ip addr / route)
                </Button>
              </Space>
            </Space>
          </Card>
        </Col>

        {/* 分区 4：常用系统设置页 / URL 直达与输入法切换 */}
        <Col xs={24} lg={12}>
          <Card
            size="small"
            style={{ height: '100%' }}
            title={
              <Space size={6}>
                <SettingOutlined style={{ color: '#722ed1' }} />
                <span>常用系统设置页 / URL 直达与输入法切换</span>
              </Space>
            }
          >
            <Space direction="vertical" size={10} style={{ width: '100%' }}>
              {/* 常用设置页 */}
              <div>
                <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginBottom: 6 }}>
                  一键拉起手机系统设置页
                </Typography.Text>
                <Space wrap size={[6, 6]}>
                  {QUICK_SETTINGS.map((item) => (
                    <Button
                      key={item.key}
                      size="small"
                      icon={<SlidersOutlined />}
                      loading={busyKey === `setting_${item.key}`}
                      disabled={Boolean(busyKey && busyKey !== `setting_${item.key}`)}
                      onClick={() => handleOpenSettingPage(item)}
                    >
                      {item.label}
                    </Button>
                  ))}
                </Space>
              </div>

              <Divider style={{ margin: '4px 0' }} />

              {/* URL / DeepLink 直达 */}
              <div>
                <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginBottom: 6 }}>
                  URL / App DeepLink 一键直达手机端
                </Typography.Text>
                <Space.Compact style={{ width: '100%' }} size="small">
                  <Input
                    prefix={<LinkOutlined style={{ color: '#94a3b8' }} />}
                    value={urlInput}
                    onChange={(e) => setUrlInput(e.target.value)}
                    onPressEnter={handleOpenUrl}
                    placeholder="输入 https://... 或 DeepLink（如 weixin://、market://...）"
                    disabled={Boolean(busyKey)}
                  />
                  <Button
                    type="primary"
                    icon={<SendOutlined />}
                    loading={busyKey === 'open_url'}
                    disabled={Boolean(busyKey && busyKey !== 'open_url')}
                    onClick={handleOpenUrl}
                  >
                    手机打开
                  </Button>
                </Space.Compact>
              </div>

              <Divider style={{ margin: '4px 0' }} />

              {/* 输入法列表切换 */}
              <div>
                <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginBottom: 6 }}>
                  默认输入法快速切换（执行 ime enable + ime set）
                </Typography.Text>
                <Space.Compact style={{ width: '100%' }} size="small">
                  <Select<string>
                    style={{ width: '100%', minWidth: 0 }}
                    value={selectedIme}
                    onChange={(val) => setSelectedIme(val)}
                    placeholder={status.imeList.length ? '选择已安装输入法' : '暂未读取到输入法列表'}
                    disabled={Boolean(busyKey) || status.imeList.length === 0}
                    options={status.imeList.map((imeId) => ({
                      value: imeId,
                      label: formatImeLabel(imeId),
                    }))}
                  />
                  <Button
                    type="primary"
                    loading={busyKey === 'switch_ime'}
                    disabled={Boolean(busyKey && busyKey !== 'switch_ime') || !selectedIme}
                    onClick={handleSwitchIme}
                  >
                    切换默认
                  </Button>
                </Space.Compact>
              </div>
            </Space>
          </Card>
        </Col>
      </Row>

      {/* 居中 Modal：实时网络摘要 (ip addr + ip route) */}
      <Modal
        title="实时网络摘要 (ip addr / ip route)"
        open={netModalOpen}
        onCancel={() => setNetModalOpen(false)}
        centered
        destroyOnClose
        width="min(880px, 92vw)"
        footer={
          <Space>
            {netSummary.updatedAt && (
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                采集时间：{netSummary.updatedAt}
              </Typography.Text>
            )}
            <Button
              icon={<ReloadOutlined />}
              loading={netModalLoading}
              onClick={loadNetworkSummary}
            >
              刷新
            </Button>
            <Button
              icon={<CopyOutlined />}
              disabled={netModalLoading}
              onClick={() =>
                copyText(
                  `=== ip addr ===\n${netSummary.ipAddr}\n\n=== ip route ===\n${netSummary.ipRoute}`,
                  '已复制实时网络摘要',
                )
              }
            >
              复制全部
            </Button>
            <Button type="primary" onClick={() => setNetModalOpen(false)}>
              关闭
            </Button>
          </Space>
        }
      >
        <Spin spinning={netModalLoading} tip="正在采集设备网卡与路由表...">
          <Space direction="vertical" size={12} style={{ width: '100%' }}>
            <div>
              <div
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  marginBottom: 6,
                }}
              >
                <Typography.Text strong>网卡接口地址 (ip addr)</Typography.Text>
                <Button
                  size="small"
                  type="link"
                  icon={<CopyOutlined />}
                  onClick={() => copyText(netSummary.ipAddr, '已复制 ip addr 输出')}
                >
                  复制
                </Button>
              </div>
              <div className="pm-terminal" style={{ maxHeight: '30vh', color: '#e2e8f0' }}>
                {netSummary.ipAddr || '等待采集...'}
              </div>
            </div>
            <div>
              <div
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  marginBottom: 6,
                }}
              >
                <Typography.Text strong>系统路由表 (ip route)</Typography.Text>
                <Button
                  size="small"
                  type="link"
                  icon={<CopyOutlined />}
                  onClick={() => copyText(netSummary.ipRoute, '已复制 ip route 输出')}
                >
                  复制
                </Button>
              </div>
              <div className="pm-terminal" style={{ maxHeight: '24vh', color: '#93c5fd' }}>
                {netSummary.ipRoute || '等待采集...'}
              </div>
            </div>
          </Space>
        </Spin>
      </Modal>

      {/* 居中 Modal：最近命令原始输出详情 */}
      <Modal
        title={lastResult ? `执行输出详情：${lastResult.title}` : '执行输出详情'}
        open={detailModalOpen && Boolean(lastResult?.rawOutput)}
        onCancel={() => setDetailModalOpen(false)}
        centered
        destroyOnClose
        width="min(760px, 92vw)"
        footer={
          <Space>
            <Button
              icon={<CopyOutlined />}
              onClick={() => copyText(lastResult?.rawOutput || '', '已复制原始输出')}
            >
              复制输出
            </Button>
            <Button type="primary" onClick={() => setDetailModalOpen(false)}>
              关闭
            </Button>
          </Space>
        }
      >
        <div className="pm-terminal" style={{ maxHeight: '56vh', color: '#e2e8f0' }}>
          {lastResult?.rawOutput}
        </div>
      </Modal>
    </div>
  );
};

export default AdbToolboxView;
