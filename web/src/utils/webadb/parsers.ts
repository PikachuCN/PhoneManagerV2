/**
 * ADB 输出解析器（适配 PhoneManager v2 Agent: com.mcms.phonemanager.agent）
 */

export interface UsbDeviceInfo {
  deviceUUID?: string;
  agentPackage?: string;
  agentVersion?: string;
  agentEnrolled?: boolean;
  isEnterpriseMode?: boolean;

  model?: string;
  brand?: string;
  manufacturer?: string;
  osName?: string;
  osVersion?: string;
  osBuild?: string;
  androidVersion?: string;
  sdkVersion?: string;
  serialNumber?: string;
  cpuAbi?: string;
  cpuInfo?: string;

  imei?: string;
  imei2?: string;
  meid?: string;
  phoneNumber?: string;
  carrier?: string;
  simState?: string;

  batteryLevel?: number;
  batteryVoltage?: number;
  batteryTemperature?: number;
  batteryTechnology?: string;
  batteryStatus?: string;
  batteryHealth?: string;

  storageTotal?: number;
  storageUsed?: number;
  storageFree?: number;
  ramTotal?: number;
  ramFree?: number;

  wifiSSID?: string;
  wifiBSSID?: string;
  wifiIP?: string;
  wifiMac?: string;
  wifiRSSI?: number;

  resolution?: string;
  density?: number;
}

/**
 * 解析 content://com.mcms.phonemanager.agent.provisioning/device 输出
 * 列: uuid, package, version, enrolled, enterpriseMode
 */
export function parseAgentProvisioning(output: string): Partial<UsbDeviceInfo> {
  const info: Partial<UsbDeviceInfo> = {};
  if (!output || output.toLowerCase().includes('no result found')) return info;
  const uuidMatch = output.match(/uuid=([^,\s]+)/);
  const pkgMatch = output.match(/package=([^,\s]+)/);
  const verMatch = output.match(/version=([^,\s]+)/);
  const enrolledMatch = output.match(/enrolled=([^,\s]+)/);
  const enterpriseMatch = output.match(/enterpriseMode=([^,\s]+)/);

  if (uuidMatch && uuidMatch[1] !== 'NULL') info.deviceUUID = uuidMatch[1].trim();
  if (pkgMatch && pkgMatch[1] !== 'NULL') info.agentPackage = pkgMatch[1].trim();
  if (verMatch && verMatch[1] !== 'NULL') info.agentVersion = verMatch[1].trim();
  if (enrolledMatch) info.agentEnrolled = enrolledMatch[1].trim() === 'true' || enrolledMatch[1].trim() === '1';
  if (enterpriseMatch) info.isEnterpriseMode = enterpriseMatch[1].trim() === 'true' || enterpriseMatch[1].trim() === '1';
  return info;
}

export function parseBattery(output: string): Partial<UsbDeviceInfo> {
  const info: Partial<UsbDeviceInfo> = {};
  const level = output.match(/level:\s*(\d+)/);
  const scale = output.match(/scale:\s*(\d+)/);
  const voltage = output.match(/voltage:\s*(\d+)/);
  const temp = output.match(/temperature:\s*(\d+)/);
  const tech = output.match(/technology:\s*(.+)/);
  const status = output.match(/status:\s*(\d+)/);
  const health = output.match(/health:\s*(\d+)/);

  if (level && scale) info.batteryLevel = Math.round((Number(level[1]) * 100) / Number(scale[1]));
  else if (level) info.batteryLevel = Number(level[1]);
  if (voltage) info.batteryVoltage = Number(voltage[1]);
  if (temp) info.batteryTemperature = Number(temp[1]) / 10;
  if (tech) info.batteryTechnology = tech[1].trim();

  const statusMap: Record<string, string> = {
    '1': '未知',
    '2': '充电中',
    '3': '放电中',
    '4': '未充电',
    '5': '已充满',
  };
  const healthMap: Record<string, string> = {
    '1': '未知',
    '2': '良好',
    '3': '过热',
    '4': '损坏',
    '5': '过电压',
    '6': '未知故障',
    '7': '低温',
  };
  if (status) info.batteryStatus = statusMap[status[1]] || '未知';
  if (health) info.batteryHealth = healthMap[health[1]] || '未知';
  return info;
}

export function parseDf(output: string): Partial<UsbDeviceInfo> {
  const info: Partial<UsbDeviceInfo> = {};
  const lines = output.trim().split('\n');
  for (const line of lines) {
    if (line.includes('/data')) {
      const parts = line.split(/\s+/);
      if (parts.length >= 4) {
        info.storageTotal = Math.round(Number(parts[1]) / 1024);
        info.storageUsed = Math.round(Number(parts[2]) / 1024);
        info.storageFree = Math.round(Number(parts[3]) / 1024);
      }
      break;
    }
  }
  return info;
}

export function parseMeminfo(output: string): Partial<UsbDeviceInfo> {
  const info: Partial<UsbDeviceInfo> = {};
  const totalMatch = output.match(/Total RAM:\s*([\d,]+)K/);
  const freeMatch = output.match(/Free RAM:\s*([\d,]+)K/);
  if (totalMatch) info.ramTotal = Math.round(Number(totalMatch[1].replace(/,/g, '')) / 1024);
  if (freeMatch) info.ramFree = Math.round(Number(freeMatch[1].replace(/,/g, '')) / 1024);
  return info;
}

export function parseWifi(output: string): Partial<UsbDeviceInfo> {
  const info: Partial<UsbDeviceInfo> = {};
  const ssidMatch = output.match(/SSID:\s*"?([^"\n,]+)"?/);
  const bssidMatch = output.match(/BSSID:\s*([0-9a-fA-F:]+)/);
  const macMatch = output.match(/MAC:\s*([0-9a-fA-F:]+)/);
  const rssiMatch = output.match(/RSSI:\s*(-?\d+)/);
  const ipMatch = output.match(/ip_address:\s*([\d.]+)/) || output.match(/Link address:\s*([\d.]+)/);
  if (ssidMatch) info.wifiSSID = ssidMatch[1].trim();
  if (bssidMatch) info.wifiBSSID = bssidMatch[1];
  if (macMatch) info.wifiMac = macMatch[1];
  if (rssiMatch) info.wifiRSSI = Number(rssiMatch[1]);
  if (ipMatch) info.wifiIP = ipMatch[1];
  return info;
}

export function parseIphonesubinfo(output: string): Partial<UsbDeviceInfo> {
  const info: Partial<UsbDeviceInfo> = {};
  const imeiMatch = output.match(/(?:Device ID|IMEI|Device Identifier)\s*[=:]?\s*(\d{14,16})/i);
  const meidMatch = output.match(/MEID\s*[=:]?\s*([0-9A-F]{14})/i);
  const phoneMatch = output.match(/Line1Number\s*[=:]?\s*(\+?\d+)/i);
  if (imeiMatch) info.imei = imeiMatch[1];
  if (meidMatch) info.meid = meidMatch[1];
  if (phoneMatch) info.phoneNumber = phoneMatch[1];
  return info;
}

export function parseWmSize(output: string): Partial<UsbDeviceInfo> {
  const info: Partial<UsbDeviceInfo> = {};
  const match = output.match(/(?:Physical|Override)\s+size:\s*(\d+x\d+)/i);
  if (match) info.resolution = match[1];
  return info;
}

export function parseWmDensity(output: string): Partial<UsbDeviceInfo> {
  const info: Partial<UsbDeviceInfo> = {};
  const match = output.match(/(?:Physical|Override)\s+density:\s*(\d+)/i);
  if (match) info.density = Number(match[1]);
  return info;
}

export function parseCpuInfo(output: string): string {
  const hw = output.match(/Hardware\s*:\s*(.+)/);
  if (hw) return hw[1].trim();
  const mn = output.match(/model name\s*:\s*(.+)/);
  if (mn) return mn[1].trim();
  return output.trim().split('\n')[0] || '';
}

function extractShortVersion(raw: string): string {
  const cleaned = raw.trim();
  if (!cleaned) return '';
  const match = cleaned.match(/(\d+(?:\.\d+){0,2})/);
  if (!match) return '';
  const parts = match[1].split('.');
  if (parts.length >= 3 && parts[2] === '0') {
    return `${parts[0]}.${parts[1]}`;
  }
  return match[1];
}

function parseMiuiVersion(raw: string): string {
  const cleaned = raw.trim();
  const compact = cleaned.match(/^V(\d{2})(\d)$/i);
  if (compact) {
    return compact[2] === '0' ? compact[1] : `${compact[1]}.${compact[2]}`;
  }
  return extractShortVersion(cleaned.replace(/^V/i, ''));
}

function parseOneUiVersion(raw: string): string {
  const cleaned = raw.trim();
  if (/^\d{5,6}$/.test(cleaned)) {
    const num = Number(cleaned);
    const major = Math.floor(num / 10000);
    const minor = Math.floor((num % 10000) / 100);
    const patch = num % 100;
    return patch > 0 ? `${major}.${minor}.${patch}` : `${major}.${minor}`;
  }
  return extractShortVersion(cleaned);
}

/**
 * 从 getprop 键值映射识别主流厂商定制系统 (ROM / OS) 名称、精简版本与完整固件号
 */
export function parseRomProps(
  props: Record<string, string>,
  fallback?: { brand?: string; manufacturer?: string; androidVersion?: string },
): Pick<UsbDeviceInfo, 'osName' | 'osVersion' | 'osBuild'> {
  const get = (k: string) => (props[k] || '').trim();
  const displayId = get('ro.build.display.id');
  const incremental = get('ro.build.version.incremental');
  const brandLower = `${fallback?.brand || ''} ${fallback?.manufacturer || ''}`.toLowerCase();

  // 1. Xiaomi HyperOS
  const miOsName = get('ro.mi.os.version.name');
  const miOsInc = get('ro.mi.os.version.incremental');
  const miuiName = get('ro.miui.ui.version.name');
  if (miOsName || miOsInc || /^V816/i.test(miuiName) || /^OS\d+\./i.test(incremental)) {
    const ver =
      extractShortVersion(miOsName.replace(/^OS/i, '')) ||
      extractShortVersion(miOsInc.replace(/^OS/i, '')) ||
      extractShortVersion(incremental.replace(/^OS/i, '')) ||
      (/^V816/i.test(miuiName) ? '1.0' : '');
    return {
      osName: 'HyperOS',
      osVersion: ver,
      osBuild: miOsInc || incremental || displayId,
    };
  }

  // 2. Xiaomi MIUI
  if (miuiName) {
    return {
      osName: 'MIUI',
      osVersion: parseMiuiVersion(miuiName),
      osBuild: incremental || displayId,
    };
  }

  // 3. Huawei HarmonyOS
  const harmonyVer = get('hw_sc.build.platform.version');
  if (harmonyVer) {
    return {
      osName: 'HarmonyOS',
      osVersion: extractShortVersion(harmonyVer),
      osBuild: displayId || harmonyVer,
    };
  }

  // 4. Honor MagicOS
  const magicVer = get('ro.build.version.magic');
  if (magicVer) {
    return {
      osName: 'MagicOS',
      osVersion: extractShortVersion(magicVer),
      osBuild: displayId || magicVer,
    };
  }

  // 5. Huawei EMUI
  const emuiVer = get('ro.build.version.emui');
  if (emuiVer) {
    return {
      osName: 'EMUI',
      osVersion: extractShortVersion(emuiVer.replace(/^EmotionUI_/i, '')),
      osBuild: displayId || emuiVer,
    };
  }

  // 6. OnePlus OxygenOS / realme UI / OPPO ColorOS
  const oxygenVer = get('ro.oxygen.version');
  if (oxygenVer) {
    return {
      osName: 'OxygenOS',
      osVersion: extractShortVersion(oxygenVer),
      osBuild: displayId || oxygenVer,
    };
  }

  const realmeVer = get('ro.build.version.realmeui');
  const oplusVer = get('ro.build.version.oplusrom');
  const oppoVer = get('ro.build.version.opporom');
  if (realmeVer || ((oplusVer || oppoVer) && brandLower.includes('realme'))) {
    const raw = realmeVer || oplusVer || oppoVer;
    return {
      osName: 'RealmeUI',
      osVersion: extractShortVersion(raw.replace(/^V/i, '')),
      osBuild: displayId || raw,
    };
  }
  if (oplusVer || oppoVer) {
    const raw = oplusVer || oppoVer;
    return {
      osName: 'ColorOS',
      osVersion: extractShortVersion(raw.replace(/^V/i, '')),
      osBuild: displayId || raw,
    };
  }

  // 7. vivo / iQOO OriginOS & FuntouchOS
  const vivoName = get('ro.vivo.os.name');
  const vivoDisplay = get('ro.vivo.os.build.display.id');
  const vivoVer = get('ro.vivo.os.version');
  if (vivoName || vivoDisplay || vivoVer) {
    const combined = `${vivoName} ${vivoDisplay}`;
    if (/origin/i.test(combined)) {
      const originMatch = vivoDisplay.match(/OriginOS[\s_]*([\d.]+)/i);
      return {
        osName: 'OriginOS',
        osVersion: (originMatch && extractShortVersion(originMatch[1])) || extractShortVersion(vivoVer),
        osBuild: vivoDisplay || displayId,
      };
    }
    return {
      osName: 'FuntouchOS',
      osVersion: extractShortVersion(vivoVer) || extractShortVersion(vivoDisplay),
      osBuild: vivoDisplay || displayId,
    };
  }

  // 8. Samsung One UI
  const oneUiVer = get('ro.build.version.oneui');
  if (oneUiVer) {
    return {
      osName: 'OneUI',
      osVersion: parseOneUiVersion(oneUiVer),
      osBuild: displayId || oneUiVer,
    };
  }

  // 9. Flyme / RedMagicOS / MyOS / ZUI
  const flymeMatch = displayId.match(/Flyme[\s_]*([\d.]+)?/i);
  if (flymeMatch) {
    return {
      osName: 'Flyme',
      osVersion: flymeMatch[1] ? extractShortVersion(flymeMatch[1]) : '',
      osBuild: displayId,
    };
  }

  const redMagicMatch = displayId.match(/RedMagic(?:OS)?[\s_V]*([\d.]+)?/i);
  if (redMagicMatch) {
    return {
      osName: 'RedMagicOS',
      osVersion: redMagicMatch[1] ? extractShortVersion(redMagicMatch[1]) : '',
      osBuild: displayId,
    };
  }

  const myOsMatch = displayId.match(/MyOS[\s_V]*([\d.]+)?/i);
  if (myOsMatch) {
    return {
      osName: 'MyOS',
      osVersion: myOsMatch[1] ? extractShortVersion(myOsMatch[1]) : '',
      osBuild: displayId,
    };
  }

  const zuiMatch = displayId.match(/ZUI[\s_V]*([\d.]+)?/i);
  if (zuiMatch) {
    return {
      osName: 'ZUI',
      osVersion: zuiMatch[1] ? extractShortVersion(zuiMatch[1]) : '',
      osBuild: displayId,
    };
  }

  // 10. 默认回退原生 Android
  return {
    osName: 'Android',
    osVersion: (fallback?.androidVersion || '').trim(),
    osBuild: displayId,
  };
}
