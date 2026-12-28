import type { Adb } from '@yume-chan/adb';
import { ReadableStream } from '@yume-chan/stream-extra';
import { getToken } from '@/services/api';
import { syncDeviceFromUsb } from '@/services/device';
import { AGENT_PACKAGE, collectDeviceInfo, execAdbShell } from './deviceInfoCollector';
import type { UsbDeviceInfo } from './parsers';

export const ENTERPRISE_ADMIN_COMPONENT = `${AGENT_PACKAGE}/.enterprise.EnterpriseAdminReceiver`;
export const ACCESSIBILITY_COMPONENT = `${AGENT_PACKAGE}/.accessibility.AgentAccessibilityService`;
export const PROVISION_ACTION = `${AGENT_PACKAGE}.ACTION_PROVISION`;

export interface ProvisionOptions {
  serverUrl: string;
  serverUrls?: string[];
  enrollmentToken: string;
  groupId?: number;
  deviceName?: string;
  installAgentApk: boolean;
  apkDownloadUrl?: string;
  localApkFile?: File | null;
  enableEnterpriseMode: boolean;
  grantPermissions: boolean;
  enableAccessibility: boolean;
  enableTcpip5555: boolean;
}

export interface ProvisionStepLog {
  step: string;
  status: 'running' | 'success' | 'warning' | 'error';
  detail: string;
}

function shellEscape(val: string): string {
  return `'${val.replace(/'/g, `'\\''`)}'`;
}

const INSTALL_USER_RESTRICTED_RE =
  /INSTALL_FAILED_USER_RESTRICTED|Install canceled by user|user restricted/i;

const HYPEROS_SECURITY_BLOCK_RE =
  /SecurityException|USB debugging \(Security settings\)|Operation not allowed|Neither user \d+ nor current process has/i;

function isInstallUserRestricted(output: string): boolean {
  return INSTALL_USER_RESTRICTED_RE.test(output || '');
}

function buildInstallRestrictedError(rawOutput: string): string {
  const detail = (rawOutput || '').trim().split(/\r?\n/)[0] || 'INSTALL_FAILED_USER_RESTRICTED';
  return `被手机系统拦截安装（${detail}）：请开启 HyperOS「开发者选项 → USB 安装」并在手机弹窗点击「继续安装」后重试；或取消勾选「推送安装最新 Agent APK」，改用「预配置 APK 直装」扫码安装后再补权。`;
}

interface CheckedShellResult {
  output: string;
  securityBlocked: boolean;
}

async function execCheckedShell(adb: Adb, cmd: string): Promise<CheckedShellResult> {
  const output = (await execAdbShell(adb, cmd)).trim();
  return {
    output,
    securityBlocked: HYPEROS_SECURITY_BLOCK_RE.test(output),
  };
}

export async function runUsbProvisionWorkflow(
  adb: Adb,
  options: ProvisionOptions,
  onLog: (entry: ProvisionStepLog) => void,
): Promise<{ deviceInfo: UsbDeviceInfo; syncedDevice?: API.Device }> {
  // 1. 采集硬件信息
  onLog({ step: '采集硬件指纹', status: 'running', detail: '正在读取 IMEI1/2、MEID、SN 与系统信息...' });
  let info = await collectDeviceInfo(adb);
  onLog({
    step: '采集硬件指纹',
    status: 'success',
    detail: `机型: ${info.brand || ''} ${info.model || '-'}${
      info.osName ? ` · 系统: ${info.osName}${info.osVersion ? ` ${info.osVersion}` : ''}` : ''
    } · SN: ${info.serialNumber || '-'} · IMEI1: ${info.imei || '未读到'}`,
  });

  // 2. 推送安装 Agent APK
  if (options.installAgentApk) {
    onLog({ step: '推送安装 Agent APK', status: 'running', detail: '正在准备 PhoneManager Agent v2 安装包...' });
    let apkBytes: Uint8Array | null = null;
    if (options.localApkFile) {
      apkBytes = new Uint8Array(await options.localApkFile.arrayBuffer());
    } else if (options.apkDownloadUrl) {
      const headers: Record<string, string> = {};
      const token = getToken();
      if (token) headers['Authorization'] = `Bearer ${token}`;
      const sep = options.apkDownloadUrl.includes('?') ? '&' : '?';
      const jsonUrl = `${options.apkDownloadUrl}${sep}format=base64`;
      const resp = await fetch(jsonUrl, { headers });
      if (!resp.ok) {
        throw new Error(`下载最新 Agent APK 失败 (HTTP ${resp.status})，请先在 OTA 版本中心上传或同步 APK，或手动选择本地 APK`);
      }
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
      if (
        apkBytes.byteLength < 10_000 ||
        apkBytes[0] !== 0x50 ||
        apkBytes[1] !== 0x4b
      ) {
        throw new Error(
          `获取到的 Agent APK 文件无效 (${apkBytes.byteLength} 字节)，可能被浏览器下载器插件拦截，可改用「本地 APK 文件」推送`,
        );
      }
    } else {
      throw new Error('未找到可用的 Agent APK，请先在 OTA 版本中心发布版本或选择本地 APK 文件');
    }

    const remotePath = `/data/local/tmp/pm_agent_${Date.now()}.apk`;
    const sync = await adb.sync();
    try {
      const stream = new ReadableStream<Uint8Array>({
        start(controller) {
          controller.enqueue(apkBytes!);
          controller.close();
        },
      });
      await sync.write({ filename: remotePath, file: stream as any });
    } finally {
      await sync.dispose();
    }

    try {
      const installOut = await execAdbShell(adb, `pm install -r -g "${remotePath}"`);
      if (!installOut.toLowerCase().includes('success')) {
        if (isInstallUserRestricted(installOut)) {
          throw new Error(buildInstallRestrictedError(installOut));
        }
        // 某些 ROM 不支持 -g，回退纯 -r
        const retry = await execAdbShell(adb, `pm install -r "${remotePath}"`);
        if (!retry.toLowerCase().includes('success')) {
          const combined = `${installOut}\n${retry}`.trim();
          if (isInstallUserRestricted(combined)) {
            throw new Error(buildInstallRestrictedError(combined));
          }
          throw new Error(`Agent APK 安装失败: ${installOut || retry}`);
        }
      }
    } finally {
      await execAdbShell(adb, `rm -f "${remotePath}"`);
    }
    onLog({
      step: '推送安装 Agent APK',
      status: 'success',
      detail: `已安装 (${(apkBytes.byteLength / 1024 / 1024).toFixed(2)} MB)`,
    });
  }

  // 3. 可选：激活企业模式 (Device Owner)
  if (options.enableEnterpriseMode) {
    onLog({
      step: '激活企业模式 (Device Owner)',
      status: 'running',
      detail: `执行 dpm set-device-owner ${ENTERPRISE_ADMIN_COMPONENT}`,
    });
    const dpmOut = await execAdbShell(adb, `dpm set-device-owner ${ENTERPRISE_ADMIN_COMPONENT}`);
    if (dpmOut.toLowerCase().includes('success') || dpmOut.toLowerCase().includes('active')) {
      onLog({ step: '激活企业模式 (Device Owner)', status: 'success', detail: dpmOut.trim() });
    } else {
      onLog({
        step: '激活企业模式 (Device Owner)',
        status: 'warning',
        detail: `未能激活 Device Owner（若手机已登录账号或存在多用户请先移除账号）：${dpmOut.trim() || '无输出'}`,
      });
    }
  }

  // 4. 授予运行时权限 & 电池白名单 & 无障碍服务
  let accessibilityBlocked = false;
  if (options.grantPermissions) {
    onLog({ step: '预授权限与省电白名单', status: 'running', detail: '正在授予电话/定位/通知权限与后台保活白名单...' });
    const blockedItems: string[] = [];
    const grantCommands: Array<{ label: string; cmd: string }> = [
      { label: 'READ_PHONE_STATE', cmd: `pm grant ${AGENT_PACKAGE} android.permission.READ_PHONE_STATE` },
      { label: 'ACCESS_FINE_LOCATION', cmd: `pm grant ${AGENT_PACKAGE} android.permission.ACCESS_FINE_LOCATION` },
      { label: 'ACCESS_COARSE_LOCATION', cmd: `pm grant ${AGENT_PACKAGE} android.permission.ACCESS_COARSE_LOCATION` },
      { label: 'ACCESS_BACKGROUND_LOCATION', cmd: `pm grant ${AGENT_PACKAGE} android.permission.ACCESS_BACKGROUND_LOCATION` },
      { label: 'POST_NOTIFICATIONS', cmd: `pm grant ${AGENT_PACKAGE} android.permission.POST_NOTIFICATIONS` },
      { label: 'Doze省电白名单', cmd: `dumpsys deviceidle whitelist +${AGENT_PACKAGE}` },
      { label: 'RUN_IN_BACKGROUND', cmd: `appops set ${AGENT_PACKAGE} RUN_IN_BACKGROUND allow` },
      { label: 'RUN_ANY_IN_BACKGROUND', cmd: `appops set ${AGENT_PACKAGE} RUN_ANY_IN_BACKGROUND allow` },
      { label: 'PROJECT_MEDIA(免弹窗投屏)', cmd: `appops set ${AGENT_PACKAGE} PROJECT_MEDIA allow` },
      { label: 'WRITE_SECURE_SETTINGS', cmd: `pm grant ${AGENT_PACKAGE} android.permission.WRITE_SECURE_SETTINGS` },
      { label: 'Agent输入法', cmd: `ime enable ${AGENT_PACKAGE}/.ime.AgentInputMethodService` },
    ];
    for (const item of grantCommands) {
      const res = await execCheckedShell(adb, item.cmd);
      if (res.securityBlocked) {
        blockedItems.push(item.label);
      }
    }
    if (blockedItems.length > 0) {
      onLog({
        step: '预授权限与省电白名单',
        status: 'warning',
        detail: `检测到 HyperOS 未开启「开发者选项 → USB 调试（安全设置）」导致自动赋权被拦截（受阻项：${blockedItems.join('、')}）；已继续完成配置注入与设备入库，开启该开关后可重新补授`,
      });
    } else {
      onLog({
        step: '预授权限与省电白名单',
        status: 'success',
        detail: '运行时权限、Doze 白名单、免弹窗投屏与防风控输入法自动切换权限配置完成',
      });
    }
  }

  if (options.enableAccessibility) {
    onLog({ step: '开启无障碍管控服务', status: 'running', detail: `写入 enabled_accessibility_services` });
    const existing = (await execAdbShell(adb, 'settings get secure enabled_accessibility_services')).trim();
    const list =
      existing && existing !== 'null'
        ? existing
            .split(':')
            .map((s) => s.trim())
            .filter(Boolean)
        : [];
    if (!list.includes(ACCESSIBILITY_COMPONENT)) {
      list.push(ACCESSIBILITY_COMPONENT);
    }
    const putServicesRes = await execCheckedShell(
      adb,
      `settings put secure enabled_accessibility_services ${shellEscape(list.join(':'))}`,
    );
    const putEnabledRes = await execCheckedShell(adb, 'settings put secure accessibility_enabled 1');
    if (putServicesRes.securityBlocked || putEnabledRes.securityBlocked) {
      accessibilityBlocked = true;
      onLog({
        step: '开启无障碍管控服务',
        status: 'warning',
        detail:
          '检测到 HyperOS 未开启「开发者选项 → USB 调试（安全设置）」导致自动赋权被拦截；已继续完成配置注入与设备入库，开启该开关后可重新补授',
      });
    } else {
      onLog({ step: '开启无障碍管控服务', status: 'success', detail: ACCESSIBILITY_COMPONENT });
    }
  }

  // 5. 向 Agent 静默注入服务端地址与注册口令并拉起
  onLog({ step: '注入后台地址与注册口令', status: 'running', detail: `发送广播 ${PROVISION_ACTION}` });
  const normalizedServerUrls = Array.from(
    new Set(
      [options.serverUrl, ...(options.serverUrls || [])]
        .map((u) => (u || '').trim().replace(/\/+$/, ''))
        .filter(Boolean),
    ),
  );
  const serverUrlsExtra =
    normalizedServerUrls.length > 1 || (options.serverUrls && options.serverUrls.length > 0)
      ? ` --es serverUrls ${shellEscape(normalizedServerUrls.join(','))}`
      : '';
  await execAdbShell(
    adb,
    `am broadcast -a ${PROVISION_ACTION} -p ${AGENT_PACKAGE} --es serverUrl ${shellEscape(options.serverUrl)}${serverUrlsExtra} --es enrollmentToken ${shellEscape(options.enrollmentToken)} --include-stopped-packages`,
  );
  await execAdbShell(adb, `monkey -p ${AGENT_PACKAGE} -c android.intent.category.LAUNCHER 1`);
  // 等待 Agent 完成首次启动并暴露 UUID
  await new Promise((r) => window.setTimeout(r, 1500));
  info = await collectDeviceInfo(adb);
  onLog({
    step: '注入后台地址与注册口令',
    status: 'success',
    detail: `已下发配置${
      normalizedServerUrls.length > 1 ? `（共 ${normalizedServerUrls.length} 个服务器地址）` : ''
    }并启动 Agent${info.deviceUUID ? ` (UUID: ${info.deviceUUID})` : ''}`,
  });

  // 6. 开启无线 ADB (tcpip 5555) 以支持后续远程 WebADB / Scrcpy
  if (options.enableTcpip5555) {
    onLog({ step: '开启远程 WebADB (tcpip 5555)', status: 'running', detail: '正在切换 adbd 监听端口 5555...' });
    try {
      const sock = await adb.createSocket('tcpip:5555');
      await sock.close();
      onLog({ step: '开启远程 WebADB (tcpip 5555)', status: 'success', detail: '已发送 tcpip:5555（重启手机前远程 WebADB 均可直连）' });
    } catch (e: any) {
      onLog({
        step: '开启远程 WebADB (tcpip 5555)',
        status: 'warning',
        detail: `tcpip:5555 返回异常（可能已开启或需重连）：${e?.message || e}`,
      });
    }
  }

  // 7. 同步硬件指纹入库后端
  onLog({ step: '同步设备档案入库', status: 'running', detail: '调用 POST /api/v1/devices/sync-from-usb' });
  const syncedDevice = await syncDeviceFromUsb({
    deviceUuid: info.deviceUUID,
    name: options.deviceName || `${info.brand || ''} ${info.model || ''}`.trim() || undefined,
    groupId: options.groupId,
    brand: info.brand,
    manufacturer: info.manufacturer,
    model: info.model,
    cpuModel: info.cpuInfo,
    osName: info.osName,
    osVersion: info.osVersion,
    osBuild: info.osBuild,
    androidVersion: info.androidVersion,
    sdkInt: info.sdkVersion ? Number(info.sdkVersion) : undefined,
    cpuAbi: info.cpuAbi,
    serialNumber: info.serialNumber,
    screenResolution: info.resolution,
    imei: info.imei,
    imei2: info.imei2,
    meid: info.meid,
    phoneNumber: info.phoneNumber,
    totalRamMb: info.ramTotal,
    totalStorageGb: info.storageTotal ? Math.round(info.storageTotal / 1024) : undefined,
    isEnterpriseMode: options.enableEnterpriseMode || info.isEnterpriseMode,
    accessibilityEnabled: options.enableAccessibility && !accessibilityBlocked,
    adbdPort: options.enableTcpip5555 ? 5555 : undefined,
  });
  onLog({
    step: '同步设备档案入库',
    status: 'success',
    detail: `入库成功！设备 ID: #${syncedDevice?.id ?? '-'}`,
  });

  return { deviceInfo: info, syncedDevice };
}
