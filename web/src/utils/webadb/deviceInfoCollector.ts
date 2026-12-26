import type { Adb } from '@yume-chan/adb';
import {
  parseAgentProvisioning,
  parseBattery,
  parseCpuInfo,
  parseDf,
  parseIphonesubinfo,
  parseMeminfo,
  parseWifi,
  parseWmDensity,
  parseWmSize,
  type UsbDeviceInfo,
} from './parsers';

export const AGENT_PACKAGE = 'com.mcms.phonemanager.agent';
export const AGENT_PROVISIONING_URI = 'content://com.mcms.phonemanager.agent.provisioning/device';

export async function execAdbShell(adb: Adb, command: string): Promise<string> {
  try {
    return await adb.subprocess.noneProtocol.spawnWaitText(command);
  } catch (e) {
    console.warn(`[WebADB] shell failed: ${command}`, e);
    return '';
  }
}

export async function executeCommand(adb: Adb, command: string): Promise<string> {
  try {
    return await adb.subprocess.noneProtocol.spawnWaitText(command);
  } catch (e: any) {
    return `[Error] ${e?.message || e}`;
  }
}

export async function collectDeviceInfo(adb: Adb): Promise<UsbDeviceInfo> {
  const propKeys = [
    'ro.product.model',
    'ro.product.brand',
    'ro.product.manufacturer',
    'ro.build.version.release',
    'ro.build.version.sdk',
    'ro.serialno',
    'ro.product.cpu.abi',
    'ro.hardware',
    'gsm.operator.alpha',
    'gsm.sim.state',
  ];

  const imeiPropKeys = [
    'persist.radio.imei1',
    'persist.radio.imei2',
    'persist.radio.imei',
    'ro.ril.miui.imei0',
    'ro.ril.miui.imei1',
    'ro.ril.oem.imei1',
    'ro.ril.oem.imei2',
    'ro.ril.oem.imei',
    'gsm.sim.imei1',
    'gsm.sim.imei2',
    'ril.gsm.imei',
  ];

  const [
    props,
    imeiProps,
    battery,
    df,
    meminfo,
    wifi,
    iphonesubinfo,
    wmSize,
    wmDensity,
    cpuinfo,
    agentProv,
  ] = await Promise.all([
    Promise.all(propKeys.map((k) => execAdbShell(adb, `getprop ${k}`))),
    Promise.all(imeiPropKeys.map((k) => execAdbShell(adb, `getprop ${k}`))),
    execAdbShell(adb, 'dumpsys battery'),
    execAdbShell(adb, 'df /data'),
    execAdbShell(adb, 'dumpsys meminfo'),
    execAdbShell(adb, 'dumpsys wifi'),
    execAdbShell(adb, 'dumpsys iphonesubinfo').then(
      (r) => r || execAdbShell(adb, 'service call iphonesubinfo 1'),
    ),
    execAdbShell(adb, 'wm size'),
    execAdbShell(adb, 'wm density'),
    execAdbShell(adb, 'cat /proc/cpuinfo'),
    execAdbShell(adb, `content query --uri ${AGENT_PROVISIONING_URI}`),
  ]);

  const info: UsbDeviceInfo = {};
  const [model, brand, manuf, ver, sdk, serial, abi, hw, carrier, simState] = props;
  if (model.trim()) info.model = model.trim();
  if (brand.trim()) info.brand = brand.trim();
  if (manuf.trim()) info.manufacturer = manuf.trim();
  if (ver.trim()) info.androidVersion = ver.trim();
  if (sdk.trim()) info.sdkVersion = sdk.trim();
  if (serial.trim()) info.serialNumber = serial.trim();
  if (abi.trim()) info.cpuAbi = abi.trim();
  if (hw.trim()) info.cpuInfo = hw.trim();
  if (carrier.trim()) info.carrier = carrier.trim();
  if (simState.trim()) info.simState = simState.trim();

  Object.assign(
    info,
    parseBattery(battery),
    parseDf(df),
    parseMeminfo(meminfo),
    parseWifi(wifi),
    parseIphonesubinfo(iphonesubinfo),
    parseWmSize(wmSize),
    parseWmDensity(wmDensity),
    parseAgentProvisioning(agentProv),
  );

  const [
    imei1_persist,
    imei2_persist,
    imei_persist,
    imei_miui0,
    imei_miui1,
    imei_oem1,
    imei_oem2,
    imei_oem,
    imei_gsm1,
    imei_gsm2,
    imei_ril_gsm,
  ] = imeiProps.map((s) => (s || '').trim());

  const validImei = (s: string) => (/^\d{14,16}$/.test(s) && !/^0+$/.test(s) ? s : '');
  const pickFirstUnique = (candidates: string[], exclude = '') => {
    for (const c of candidates) {
      const v = validImei(c);
      if (v && v !== exclude) return v;
    }
    return '';
  };

  const imei1 = pickFirstUnique([
    imei1_persist,
    imei_miui0,
    imei_oem1,
    imei_persist,
    imei_oem,
    imei_gsm1,
    imei_ril_gsm,
  ]);
  const imei2 = pickFirstUnique([imei2_persist, imei_miui1, imei_oem2, imei_gsm2], imei1);
  if (imei1) info.imei = imei1;
  if (imei2) info.imei2 = imei2;

  if (!info.cpuInfo && cpuinfo) {
    info.cpuInfo = parseCpuInfo(cpuinfo);
  }

  return info;
}
