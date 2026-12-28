import type { Adb } from '@yume-chan/adb';
import { shellQuote } from './adbHelpers';
import { AGENT_PACKAGE, execAdbShell, executeCommand } from './deviceInfoCollector';

export type PackageProtectionLevel = 'self' | 'critical' | 'none';

/**
 * PhoneManager Agent 自身保护包（严禁卸载、停用、清除数据或强行停止）
 */
export const SELF_PROTECTED_PACKAGES: ReadonlySet<string> = new Set([
  AGENT_PACKAGE,
]);

/**
 * 防变砖核心系统包（严禁卸载、停用或清除数据）
 */
export const CRITICAL_SYSTEM_PACKAGES: ReadonlySet<string> = new Set([
  'android',
  'com.android.systemui',
  'com.android.settings',
  'com.android.phone',
  'com.android.shell',
  'com.android.providers.settings',
  'com.android.providers.telephony',
  'com.android.providers.contacts',
  'com.android.providers.media',
  'com.android.providers.media.module',
  'com.android.nfc',
  'com.android.bluetooth',
  'com.android.webview',
  'com.google.android.webview',
  'com.android.packageinstaller',
  'com.google.android.packageinstaller',
  'com.android.keychain',
  'com.android.permissioncontroller',
  'com.google.android.permissioncontroller',
  'com.android.server.telecom',
  'com.android.networkstack',
  'com.google.android.networkstack',
  'com.android.wifi.resources',
  'com.android.connectivity.resources',
  'com.android.inputmethod.latin',
]);

/**
 * 防变砖核心系统包前缀
 */
export const CRITICAL_SYSTEM_PACKAGE_PREFIXES: readonly string[] = [
  'com.android.providers.settings.',
  'com.android.providers.telephony.',
  'com.android.providers.media.',
  'com.android.networkstack.',
  'com.google.android.networkstack.',
  'com.android.permissioncontroller.',
  'com.google.android.permissioncontroller.',
  'com.android.internal.',
  'com.android.server.',
  'android.ext.',
];

export function getPackageProtection(packageName: string): PackageProtectionLevel {
  const pkg = (packageName || '').trim();
  if (!pkg) return 'none';
  if (SELF_PROTECTED_PACKAGES.has(pkg)) return 'self';
  if (
    CRITICAL_SYSTEM_PACKAGES.has(pkg) ||
    CRITICAL_SYSTEM_PACKAGE_PREFIXES.some((prefix) => pkg.startsWith(prefix))
  ) {
    return 'critical';
  }
  return 'none';
}

export function getPackageProtectionReason(packageName: string): string | undefined {
  const level = getPackageProtection(packageName);
  if (level === 'self') {
    return 'PhoneManager Agent 核心受控端，禁止卸载、冻结、清数据或强停以防设备失联';
  }
  if (level === 'critical') {
    return 'Android 核心系统组件，锁定保护以防止设备变砖或网络/界面异常';
  }
  return undefined;
}

export interface AdbPackageItem {
  packageName: string;
  appName: string;
  versionName?: string;
  versionCode?: number;
  lastUpdateTime?: number;
  firstInstallTime?: number;
  isThirdParty: boolean;
  isSystem: boolean;
  disabled: boolean;
  uninstalledForUser0: boolean;
  apkPath?: string;
  installer?: string;
  uid?: number;
  protection: PackageProtectionLevel;
}

export interface PackageOpResult {
  success: boolean;
  output: string;
  command?: string;
}

export interface UninstallPackageOptions {
  keepData?: boolean;
  isSystemUser0?: boolean;
}

export interface HighFreqAppOpDef {
  op: string;
  label: string;
  description: string;
}

export const HIGH_FREQ_APP_OPS: readonly HighFreqAppOpDef[] = [
  {
    op: 'REQUEST_INSTALL_PACKAGES',
    label: '安装未知来源应用',
    description: '允许应用发起 APK 静默/引导安装（OTA 必备）',
  },
  {
    op: 'SYSTEM_ALERT_WINDOW',
    label: '悬浮窗权限',
    description: '允许应用在其他应用上层显示悬浮窗口',
  },
  {
    op: 'RUN_IN_BACKGROUND',
    label: '后台持续运行',
    description: '允许应用在后台保活而不被系统限制冻结',
  },
  {
    op: 'PROJECT_MEDIA',
    label: '免弹窗投屏 / 录屏',
    description: '允许应用静默进行 MediaProjection 屏幕采集与录屏',
  },
];

export type AppOpMode = 'allow' | 'foreground' | 'ignore' | 'deny' | 'default' | 'unknown';

export interface PackageAppOpStatus {
  op: string;
  label: string;
  description: string;
  mode: AppOpMode;
  allowed: boolean;
  raw: string;
}

export interface PackageRuntimePermission {
  name: string;
  label: string;
  granted: boolean;
  flags?: string;
  isDangerous: boolean;
}

export interface PackageDetailInfo {
  packageName: string;
  versionName?: string;
  versionCode?: number;
  minSdk?: number;
  targetSdk?: number;
  uid?: number;
  apkPath?: string;
  splitApkPaths: string[];
  apkSizeBytes?: number;
  dataDir?: string;
  installer?: string;
  firstInstallTime?: string;
  lastUpdateTime?: string;
  runtimePermissions: PackageRuntimePermission[];
  appOps: PackageAppOpStatus[];
}

const DANGEROUS_PERMISSION_LABELS: Record<string, string> = {
  'android.permission.CAMERA': '相机拍摄',
  'android.permission.RECORD_AUDIO': '麦克风录音',
  'android.permission.ACCESS_FINE_LOCATION': '精确位置 (GPS)',
  'android.permission.ACCESS_COARSE_LOCATION': '粗略位置 (网络)',
  'android.permission.ACCESS_BACKGROUND_LOCATION': '始终允许后台定位',
  'android.permission.READ_PHONE_STATE': '读取手机状态与设备识别码',
  'android.permission.READ_PHONE_NUMBERS': '读取本机手机号',
  'android.permission.CALL_PHONE': '直接拨打电话',
  'android.permission.ANSWER_PHONE_CALLS': '接听来电',
  'android.permission.READ_CALL_LOG': '读取通话记录',
  'android.permission.WRITE_CALL_LOG': '写入/删除通话记录',
  'android.permission.PROCESS_OUTGOING_CALLS': '监控去电',
  'android.permission.READ_CONTACTS': '读取通讯录',
  'android.permission.WRITE_CONTACTS': '修改通讯录',
  'android.permission.GET_ACCOUNTS': '读取系统账号列表',
  'android.permission.READ_SMS': '读取短信',
  'android.permission.SEND_SMS': '发送短信',
  'android.permission.RECEIVE_SMS': '接收短信',
  'android.permission.RECEIVE_MMS': '接收彩信',
  'android.permission.READ_EXTERNAL_STORAGE': '读取外部存储',
  'android.permission.WRITE_EXTERNAL_STORAGE': '写入外部存储',
  'android.permission.READ_MEDIA_IMAGES': '读取相册图片',
  'android.permission.READ_MEDIA_VIDEO': '读取相册视频',
  'android.permission.READ_MEDIA_AUDIO': '读取音频文件',
  'android.permission.READ_MEDIA_VISUAL_USER_SELECTED': '部分照片和视频访问',
  'android.permission.POST_NOTIFICATIONS': '发送通知栏消息',
  'android.permission.BLUETOOTH_CONNECT': '连接蓝牙设备',
  'android.permission.BLUETOOTH_SCAN': '扫描附近蓝牙',
  'android.permission.BLUETOOTH_ADVERTISE': '蓝牙广播',
  'android.permission.NEARBY_WIFI_DEVICES': '发现附近 Wi-Fi 设备',
  'android.permission.READ_CALENDAR': '读取日历日程',
  'android.permission.WRITE_CALENDAR': '修改日历日程',
  'android.permission.BODY_SENSORS': '读取身体传感器',
  'android.permission.BODY_SENSORS_BACKGROUND': '后台身体传感器',
  'android.permission.ACTIVITY_RECOGNITION': '健身运动识别',
  'android.permission.UWB_RANGING': '超宽带 (UWB) 测距',
};

interface ParsedDetailedLine {
  packageName: string;
  apkPath?: string;
  installer?: string;
  uid?: number;
}

function parseSimplePackageLines(raw: string): Set<string> {
  const result = new Set<string>();
  for (const rawLine of (raw || '').split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line.startsWith('package:')) continue;
    const body = line.slice('package:'.length).trim();
    const pkg = body.split(/\s+/)[0]?.trim();
    if (pkg) result.add(pkg);
  }
  return result;
}

/**
 * 解析 `pm list packages -f -i -U` 输出行，兼容 Android 11+ 随机路径中的 `==`
 * 示例:
 *   package:/data/app/~~abc==/com.tencent.mm-xyz==/base.apk=com.tencent.mm  installer=com.xiaomi.market uid:10234
 */
function parseDetailedPackageLines(raw: string): Map<string, ParsedDetailedLine> {
  const map = new Map<string, ParsedDetailedLine>();
  for (const rawLine of (raw || '').split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line.startsWith('package:')) continue;
    let rest = line.slice('package:'.length).trim();
    if (!rest) continue;

    let uid: number | undefined;
    const uidMatch = rest.match(/\s+uid[:=](\d+)\s*$/i);
    if (uidMatch) {
      uid = Number(uidMatch[1]);
      rest = rest.slice(0, uidMatch.index).trim();
    }

    let installer: string | undefined;
    const installerMatch = rest.match(/\s+installer=(\S+)\s*$/i);
    if (installerMatch) {
      const val = installerMatch[1].trim();
      if (val && val !== 'null') {
        installer = val;
      }
      rest = rest.slice(0, installerMatch.index).trim();
    }

    // 路径可能包含 `==`，包名不含 `=`，因此按最后一个 `=` 切分
    const lastEq = rest.lastIndexOf('=');
    let apkPath: string | undefined;
    let packageName = rest.trim();
    if (lastEq > 0) {
      apkPath = rest.slice(0, lastEq).trim();
      packageName = rest.slice(lastEq + 1).trim();
    }

    if (!packageName || /\s/.test(packageName)) continue;
    map.set(packageName, { packageName, apkPath, installer, uid });
  }
  return map;
}

function isPmErrorOutput(raw: string): boolean {
  const trimmed = (raw || '').trim();
  if (!trimmed) return false;
  const lower = trimmed.toLowerCase();
  return (
    trimmed.startsWith('[Error]') ||
    lower.includes('exception') ||
    lower.includes('securityexception') ||
    lower.includes('failure [') ||
    lower.startsWith('error:') ||
    lower.includes('unknown package') ||
    lower.includes('unknown option') ||
    lower.includes('unknown permission') ||
    lower.includes('operation not allowed') ||
    lower.includes('not a changeable permission')
  );
}

/**
 * 并发拉取设备全部包信息（-f -i -U / -3 / -d / -u）并融合服务端应用台账元数据
 */
export async function listAdbPackages(
  adb: Adb,
  deviceApps?: API.DeviceApp[],
): Promise<AdbPackageItem[]> {
  const [detailedRaw, thirdPartyRaw, disabledRaw, allIncludingUninstalledRaw] =
    await Promise.all([
      execAdbShell(adb, 'pm list packages -f -i -U'),
      execAdbShell(adb, 'pm list packages -3'),
      execAdbShell(adb, 'pm list packages -d'),
      execAdbShell(adb, 'pm list packages -u'),
    ]);

  let installedMap = parseDetailedPackageLines(detailedRaw);
  // 兼容 Android 8 等不支持 -U 的 ROM
  if (installedMap.size === 0) {
    const fallbackFi = await execAdbShell(adb, 'pm list packages -f -i');
    installedMap = parseDetailedPackageLines(fallbackFi);
    if (installedMap.size === 0) {
      const fallbackF = await execAdbShell(adb, 'pm list packages -f');
      installedMap = parseDetailedPackageLines(fallbackF);
    }
  }

  const thirdPartySet = parseSimplePackageLines(thirdPartyRaw);
  const disabledSet = parseSimplePackageLines(disabledRaw);
  const allUninstalledSet = parseSimplePackageLines(allIncludingUninstalledRaw);

  const serverAppMap = new Map<string, API.DeviceApp>();
  if (Array.isArray(deviceApps)) {
    for (const app of deviceApps) {
      if (app?.packageName) {
        serverAppMap.set(app.packageName, app);
      }
    }
  }

  const allPackageNames = new Set<string>([
    ...installedMap.keys(),
    ...allUninstalledSet.values(),
  ]);

  const items: AdbPackageItem[] = [];
  for (const pkg of allPackageNames) {
    const installed = installedMap.get(pkg);
    const serverApp = serverAppMap.get(pkg);
    const uninstalledForUser0 = !installed;
    const isThirdParty = !uninstalledForUser0 && thirdPartySet.has(pkg);
    const isSystem = uninstalledForUser0
      ? serverApp?.isSystem !== false
      : !isThirdParty;

    items.push({
      packageName: pkg,
      appName: (serverApp?.appName || '').trim(),
      versionName: serverApp?.versionName || undefined,
      versionCode: serverApp?.versionCode || undefined,
      lastUpdateTime: serverApp?.lastUpdateTime || undefined,
      firstInstallTime: serverApp?.firstInstallTime || undefined,
      isThirdParty,
      isSystem,
      disabled: !uninstalledForUser0 && disabledSet.has(pkg),
      uninstalledForUser0,
      apkPath: installed?.apkPath,
      installer: installed?.installer || serverApp?.installerPackage || undefined,
      uid: installed?.uid,
      protection: getPackageProtection(pkg),
    });
  }

  items.sort((a, b) => {
    if (a.uninstalledForUser0 !== b.uninstalledForUser0) {
      return a.uninstalledForUser0 ? 1 : -1;
    }
    const ta = a.lastUpdateTime || 0;
    const tb = b.lastUpdateTime || 0;
    if (ta !== tb) return tb - ta;
    return a.packageName.localeCompare(b.packageName);
  });

  return items;
}

/**
 * 卸载应用或对系统预装执行 --user 0 无损移除
 */
export async function uninstallPackage(
  adb: Adb,
  pkg: string,
  options: UninstallPackageOptions = {},
): Promise<PackageOpResult> {
  const reason = getPackageProtectionReason(pkg);
  if (reason) {
    return { success: false, output: reason };
  }
  const flags: string[] = [];
  if (options.keepData) flags.push('-k');
  if (options.isSystemUser0) flags.push('--user 0');
  const command = `pm uninstall ${flags.length ? `${flags.join(' ')} ` : ''}${shellQuote(pkg)}`;
  const raw = (await executeCommand(adb, command)).trim();
  const success =
    /\bsuccess\b/i.test(raw) && !/\bfailure\b/i.test(raw) && !raw.startsWith('[Error]');
  return {
    success,
    output: raw || (success ? 'Success' : '卸载命令无输出'),
    command,
  };
}

/**
 * 一键恢复被 --user 0 移除的系统预装应用
 */
export async function restoreSystemPackage(
  adb: Adb,
  pkg: string,
): Promise<PackageOpResult> {
  const cmd1 = `cmd package install-existing --user 0 ${shellQuote(pkg)}`;
  const out1 = (await executeCommand(adb, cmd1)).trim();
  const ok1 =
    !isPmErrorOutput(out1) &&
    (/installed for user/i.test(out1) || /\bsuccess\b/i.test(out1));
  if (ok1) {
    return { success: true, output: out1, command: cmd1 };
  }

  // 回退 Android 8/9 兼容命令
  const cmd2 = `pm install-existing ${shellQuote(pkg)}`;
  const out2 = (await executeCommand(adb, cmd2)).trim();
  const ok2 =
    !isPmErrorOutput(out2) &&
    (/installed for user/i.test(out2) || /\bsuccess\b/i.test(out2));
  return {
    success: ok2,
    output: out2 || out1 || '恢复失败（未找到系统分区安装包）',
    command: ok2 ? cmd2 : cmd1,
  };
}

/**
 * 冻结（停用）或启用应用
 */
export async function setPackageEnabled(
  adb: Adb,
  pkg: string,
  enabled: boolean,
): Promise<PackageOpResult> {
  if (!enabled) {
    const reason = getPackageProtectionReason(pkg);
    if (reason) {
      return { success: false, output: reason };
    }
    const cmd1 = `pm disable-user --user 0 ${shellQuote(pkg)}`;
    const out1 = (await executeCommand(adb, cmd1)).trim();
    if (!isPmErrorOutput(out1) && /disabled/i.test(out1)) {
      return { success: true, output: out1, command: cmd1 };
    }
    const cmd2 = `pm disable-user ${shellQuote(pkg)}`;
    const out2 = (await executeCommand(adb, cmd2)).trim();
    const ok2 = !isPmErrorOutput(out2) && /disabled/i.test(out2);
    return {
      success: ok2,
      output: out2 || out1 || '停用失败',
      command: ok2 ? cmd2 : cmd1,
    };
  }

  const cmd = `pm enable ${shellQuote(pkg)}`;
  const out = (await executeCommand(adb, cmd)).trim();
  const ok = !isPmErrorOutput(out) && /enabled/i.test(out);
  return {
    success: ok,
    output: out || '启用失败',
    command: cmd,
  };
}

/**
 * 强行停止应用进程
 */
export async function forceStopPackage(
  adb: Adb,
  pkg: string,
): Promise<PackageOpResult> {
  const reason = getPackageProtectionReason(pkg);
  if (reason) {
    return { success: false, output: reason };
  }
  const command = `am force-stop ${shellQuote(pkg)}`;
  const out = (await executeCommand(adb, command)).trim();
  const success = !isPmErrorOutput(out) && !/not found/i.test(out);
  return {
    success,
    output: out || '已执行强行停止',
    command,
  };
}

/**
 * 清除应用全部本地数据与缓存
 */
export async function clearPackageData(
  adb: Adb,
  pkg: string,
): Promise<PackageOpResult> {
  const reason = getPackageProtectionReason(pkg);
  if (reason) {
    return { success: false, output: reason };
  }
  const command = `pm clear ${shellQuote(pkg)}`;
  const out = (await executeCommand(adb, command)).trim();
  const success =
    /\bsuccess\b/i.test(out) && !/\bfailed\b/i.test(out) && !out.startsWith('[Error]');
  return {
    success,
    output: out || (success ? 'Success' : '清除数据失败'),
    command,
  };
}

/**
 * 启动应用主界面（优先 monkey LAUNCHER，失败时尝试 resolve-activity + am start）
 */
export async function launchPackage(
  adb: Adb,
  pkg: string,
): Promise<PackageOpResult> {
  const cmd1 = `monkey -p ${shellQuote(pkg)} -c android.intent.category.LAUNCHER 1`;
  const out1 = (await executeCommand(adb, cmd1)).trim();
  if (/events injected:\s*1/i.test(out1) && !/aborted|no activities found/i.test(out1)) {
    return { success: true, output: out1, command: cmd1 };
  }

  // 回退通过 resolve-activity 查找入口并 am start
  const resolveOut = (
    await execAdbShell(adb, `cmd package resolve-activity --brief ${shellQuote(pkg)}`)
  ).trim();
  const componentLine = resolveOut
    .split(/\r?\n/)
    .map((l) => l.trim())
    .reverse()
    .find((l) => l.includes('/') && !l.startsWith('priority'));
  if (componentLine) {
    const cmd2 = `am start -n ${shellQuote(componentLine)}`;
    const out2 = (await executeCommand(adb, cmd2)).trim();
    const ok2 =
      !isPmErrorOutput(out2) &&
      !/error type/i.test(out2) &&
      (/starting:/i.test(out2) || out2 === '');
    if (ok2) {
      return { success: true, output: out2 || `已启动 ${componentLine}`, command: cmd2 };
    }
    return { success: false, output: out2 || out1 || '启动失败', command: cmd2 };
  }

  return {
    success: false,
    output: out1 || '该应用没有可启动的桌面入口 Activity',
    command: cmd1,
  };
}

function parsePmPaths(raw: string): string[] {
  const paths: string[] = [];
  for (const rawLine of (raw || '').split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line.startsWith('package:')) continue;
    const p = line.slice('package:'.length).trim();
    if (p) paths.push(p);
  }
  return paths;
}

/**
 * 提取并导出应用 base.apk 到浏览器下载
 */
export async function pullPackageApk(
  adb: Adb,
  pkg: string,
  onProgress?: (transferred: number, total: number) => void,
): Promise<{ fileName: string; remotePath: string; size: number }> {
  const pathRaw = await execAdbShell(adb, `pm path ${shellQuote(pkg)}`);
  const paths = parsePmPaths(pathRaw);
  const remotePath = paths.find((p) => p.endsWith('/base.apk')) || paths[0];
  if (!remotePath) {
    throw new Error('未找到该应用的 APK 文件路径（可能未安装或无读取权限）');
  }

  const sync = await adb.sync();
  try {
    let expectedTotal = 0;
    try {
      const stat = await sync.lstat(remotePath);
      expectedTotal = Number(stat.size || 0);
    } catch {
      expectedTotal = 0;
    }

    onProgress?.(0, expectedTotal);

    const chunks: Uint8Array[] = [];
    let transferred = 0;
    const reader = sync.read(remotePath).getReader();
    try {
      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        if (value && value.byteLength > 0) {
          chunks.push(value);
          transferred += value.byteLength;
          onProgress?.(transferred, expectedTotal || transferred);
        }
      }
    } finally {
      try {
        reader.releaseLock();
      } catch {
        // ignore
      }
    }

    if (transferred === 0) {
      throw new Error('读取到的 APK 内容为空，设备可能限制读取该路径');
    }

    const safePkg = pkg.replace(/[^a-zA-Z0-9._-]/g, '_');
    const fileName = `${safePkg}.apk`;
    const blob = new Blob(chunks as BlobPart[], {
      type: 'application/vnd.android.package-archive',
    });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = fileName;
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    window.setTimeout(() => URL.revokeObjectURL(url), 3000);

    onProgress?.(transferred, transferred);
    return { fileName, remotePath, size: transferred };
  } finally {
    await sync.dispose();
  }
}

function parseAppOpMode(raw: string): AppOpMode {
  const trimmed = (raw || '').trim();
  if (!trimmed || isPmErrorOutput(trimmed)) return 'unknown';
  const lower = trimmed.toLowerCase();
  if (lower.includes('no operations')) return 'default';
  const m = lower.match(/\b(allow|foreground|ignore|deny|default)\b/);
  if (m) {
    return m[1] as Exclude<AppOpMode, 'unknown'>;
  }
  return 'unknown';
}

function parseRuntimePermissions(dumpsysOut: string): PackageRuntimePermission[] {
  const lines = (dumpsysOut || '').split(/\r?\n/);
  const permsMap = new Map<string, PackageRuntimePermission>();
  const requestedPerms = new Set<string>();

  let section: 'none' | 'runtime' | 'requested' = 'none';
  let sectionIndent = -1;

  for (const rawLine of lines) {
    const trimmed = rawLine.trim();
    if (!trimmed) {
      section = 'none';
      continue;
    }

    const indent = rawLine.length - rawLine.trimStart().length;

    if (/^runtime permissions:\s*$/i.test(trimmed)) {
      section = 'runtime';
      sectionIndent = indent;
      continue;
    }

    if (/^requested permissions:\s*$/i.test(trimmed)) {
      section = 'requested';
      sectionIndent = indent;
      continue;
    }

    if (section !== 'none' && indent <= sectionIndent) {
      section = 'none';
      continue;
    }

    if (section === 'runtime') {
      // 形如: android.permission.CAMERA: granted=true, flags=[ USER_SET ]
      const m = trimmed.match(
        /^([a-zA-Z0-9_.-]+\.permission\.[A-Z0-9_]+|[a-zA-Z0-9_.-]+):\s*granted=(true|false)(?:,\s*flags=\[(.*?)\])?/i,
      );
      if (m) {
        const name = m[1];
        const granted = m[2].toLowerCase() === 'true';
        const flags = m[3]?.trim() || undefined;
        const knownLabel = DANGEROUS_PERMISSION_LABELS[name];
        const shortSuffix = name.includes('.') ? name.slice(name.lastIndexOf('.') + 1) : name;
        // 若 User 0 已解析过同一权限，保留首次（User 0）记录
        if (!permsMap.has(name)) {
          permsMap.set(name, {
            name,
            label: knownLabel || shortSuffix,
            granted,
            flags,
            isDangerous: Boolean(knownLabel),
          });
        }
      }
    } else if (section === 'requested') {
      const permName = trimmed.split(/[\s:]/)[0];
      if (permName && DANGEROUS_PERMISSION_LABELS[permName]) {
        requestedPerms.add(permName);
      }
    }
  }

  // 兼容 Android 8/9：已声明但尚未弹窗请求的危险权限可能仅出现在 requested permissions 中
  for (const name of requestedPerms) {
    if (!permsMap.has(name)) {
      permsMap.set(name, {
        name,
        label: DANGEROUS_PERMISSION_LABELS[name],
        granted: false,
        isDangerous: true,
      });
    }
  }

  return Array.from(permsMap.values()).sort((a, b) => {
    if (a.isDangerous !== b.isDangerous) return a.isDangerous ? -1 : 1;
    if (a.granted !== b.granted) return a.granted ? -1 : 1;
    return a.name.localeCompare(b.name);
  });
}

function parseDumpsysField(text: string, regex: RegExp): string | undefined {
  const m = text.match(regex);
  return m?.[1]?.trim() || undefined;
}

/**
 * 读取应用详情元数据（版本/SDK/APK体积/路径/安装来源）、运行时危险权限列表与高频 AppOps 状态
 */
export async function getPackageDetailAndPermissions(
  adb: Adb,
  pkg: string,
): Promise<PackageDetailInfo> {
  const quotedPkg = shellQuote(pkg);
  const appOpsBatchCmd = HIGH_FREQ_APP_OPS.map(
    (item) => `echo "===OP:${item.op}==="; appops get ${quotedPkg} ${item.op} 2>&1`,
  ).join('; ');

  const [dumpsysOut, pmPathOut, appOpsOut] = await Promise.all([
    execAdbShell(adb, `dumpsys package ${quotedPkg}`),
    execAdbShell(adb, `pm path ${quotedPkg}`),
    execAdbShell(adb, appOpsBatchCmd),
  ]);

  const splitApkPaths = parsePmPaths(pmPathOut);
  const apkPath =
    splitApkPaths.find((p) => p.endsWith('/base.apk')) ||
    splitApkPaths[0] ||
    parseDumpsysField(dumpsysOut, /^\s*codePath=(.+)$/m);

  // 查询 APK 文件体积（优先 stat -c %s，失败回退 ls -l）
  let apkSizeBytes: number | undefined;
  if (apkPath && apkPath.endsWith('.apk')) {
    const sizeRaw = (
      await execAdbShell(
        adb,
        `stat -c %s ${shellQuote(apkPath)} 2>/dev/null || ls -l ${shellQuote(apkPath)} 2>/dev/null`,
      )
    ).trim();
    const pureNum = sizeRaw.match(/^(\d+)$/);
    if (pureNum) {
      apkSizeBytes = Number(pureNum[1]);
    } else {
      const lsMatch = sizeRaw.match(/\S+\s+\d+\s+\S+\s+\S+\s+(\d+)\s+/);
      if (lsMatch) {
        apkSizeBytes = Number(lsMatch[1]);
      }
    }
  }

  const versionName = parseDumpsysField(dumpsysOut, /^\s*versionName=(.+)$/m);
  const versionCodeStr = parseDumpsysField(dumpsysOut, /\bversionCode=(\d+)/);
  const minSdkStr = parseDumpsysField(dumpsysOut, /\bminSdk=(\d+)/);
  const targetSdkStr = parseDumpsysField(dumpsysOut, /\btargetSdk=(\d+)/);
  const uidStr =
    parseDumpsysField(dumpsysOut, /\buserId=(\d+)/) ||
    parseDumpsysField(dumpsysOut, /\bappId=(\d+)/);
  const dataDir = parseDumpsysField(dumpsysOut, /^\s*dataDir=(.+)$/m);
  const installerRaw = parseDumpsysField(dumpsysOut, /^\s*installerPackageName=(.+)$/m);
  const installer = installerRaw && installerRaw !== 'null' ? installerRaw : undefined;
  const firstInstallTime = parseDumpsysField(dumpsysOut, /^\s*firstInstallTime=(.+)$/m);
  const lastUpdateTime = parseDumpsysField(dumpsysOut, /^\s*lastUpdateTime=(.+)$/m);

  const runtimePermissions = parseRuntimePermissions(dumpsysOut);

  // 解析批量 AppOps 输出
  const opRawMap = new Map<string, string>();
  const opSections = (appOpsOut || '').split(/===OP:([A-Z0-9_]+)===/);
  for (let i = 1; i < opSections.length; i += 2) {
    const opName = opSections[i];
    const body = (opSections[i + 1] || '').trim();
    opRawMap.set(opName, body);
  }

  const appOps: PackageAppOpStatus[] = HIGH_FREQ_APP_OPS.map((def) => {
    const raw = opRawMap.get(def.op) || '';
    const mode = parseAppOpMode(raw);
    return {
      op: def.op,
      label: def.label,
      description: def.description,
      mode,
      allowed: mode === 'allow' || mode === 'foreground',
      raw,
    };
  });

  return {
    packageName: pkg,
    versionName,
    versionCode: versionCodeStr ? Number(versionCodeStr) : undefined,
    minSdk: minSdkStr ? Number(minSdkStr) : undefined,
    targetSdk: targetSdkStr ? Number(targetSdkStr) : undefined,
    uid: uidStr ? Number(uidStr) : undefined,
    apkPath,
    splitApkPaths,
    apkSizeBytes,
    dataDir,
    installer,
    firstInstallTime,
    lastUpdateTime,
    runtimePermissions,
    appOps,
  };
}

/**
 * 动态授予或撤销运行时权限（pm grant / pm revoke）
 */
export async function setPackageRuntimePermission(
  adb: Adb,
  pkg: string,
  permission: string,
  granted: boolean,
): Promise<PackageOpResult> {
  const command = `pm ${granted ? 'grant' : 'revoke'} ${shellQuote(pkg)} ${shellQuote(permission)}`;
  const out = (await executeCommand(adb, command)).trim();
  const success = !isPmErrorOutput(out) && !/failed/i.test(out);
  return {
    success,
    output: out || (granted ? '已授予权限' : '已撤销权限'),
    command,
  };
}

/**
 * 修改应用 AppOps 特殊权限（allow / ignore）
 */
export async function setPackageAppOp(
  adb: Adb,
  pkg: string,
  op: string,
  allow: boolean,
): Promise<PackageOpResult> {
  const mode = allow ? 'allow' : 'ignore';
  const command = `appops set ${shellQuote(pkg)} ${shellQuote(op)} ${mode}`;
  const out = (await executeCommand(adb, command)).trim();
  const success = !isPmErrorOutput(out) && !/failed/i.test(out);
  return {
    success,
    output: out || `已设置为 ${mode}`,
    command,
  };
}
