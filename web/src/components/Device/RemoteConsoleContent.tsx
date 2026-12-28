import {
  AppstoreOutlined,
  BugOutlined,
  CameraOutlined,
  CodeOutlined,
  DesktopOutlined,
  DisconnectOutlined,
  FolderOpenOutlined,
  InfoCircleOutlined,
  LinkOutlined,
  MobileOutlined,
  QrcodeOutlined,
  SafetyCertificateOutlined,
  ThunderboltOutlined,
  ToolOutlined,
  UploadOutlined,
} from '@ant-design/icons';
import type { Adb } from '@yume-chan/adb';
import { useAccess } from '@umijs/max';
import {
  Alert,
  Badge,
  Button,
  InputNumber,
  Modal,
  Space,
  Spin,
  Tabs,
  Tooltip,
  Typography,
  message,
} from 'antd';
import React, { useCallback, useEffect, useRef, useState } from 'react';
import AdbToolboxView from '@/components/WebAdb/AdbToolboxView';
import ApkInstallView from '@/components/WebAdb/ApkInstallView';
import AppManagerView from '@/components/WebAdb/AppManagerView';
import DeviceInfoView from '@/components/WebAdb/DeviceInfoView';
import FileManagerView from '@/components/WebAdb/FileManagerView';
import LogcatView from '@/components/WebAdb/LogcatView';
import ScrcpyView from '@/components/WebAdb/ScrcpyView';
import ScreenshotView from '@/components/WebAdb/ScreenshotView';
import ShellView from '@/components/WebAdb/ShellView';
import WirelessAdbPairModal from '@/components/WebAdb/WirelessAdbPairModal';
import { useRemoteWebAdb } from '@/hooks/useRemoteWebAdb';
import AccessibilityView from '@/pages/Device/RemoteConsole/AccessibilityView';
import {
  getDeviceById,
  runWirelessAdbAutoSetup,
  sendDeviceCommand,
  syncDeviceFromUsb,
} from '@/services/device';
import { AGENT_PACKAGE, execAdbShell } from '@/utils/webadb/deviceInfoCollector';

const VALID_WEBADB_TABS = new Set([
  'scrcpy',
  'apps',
  'toolbox',
  'files',
  'apk',
  'shell',
  'logcat',
  'screenshot',
  'info',
]);

function normalizeWebAdbTab(tab?: string): string {
  return tab && VALID_WEBADB_TABS.has(tab) ? tab : 'scrcpy';
}

export interface RemoteOpenOptions {
  initialMainTab?: 'webadb' | 'accessibility';
  initialWebAdbTab?: string;
  targetPackage?: string;
  autoConnectWebAdb?: boolean;
}

export interface RemoteConsoleContentProps extends RemoteOpenOptions {
  deviceId: number | string;
  onDeviceLoaded?: (device: API.Device) => void;
}

const RemoteConsoleContent: React.FC<RemoteConsoleContentProps> = ({
  deviceId,
  initialMainTab,
  initialWebAdbTab,
  targetPackage,
  autoConnectWebAdb,
  onDeviceLoaded,
}) => {
  const access = useAccess();
  const canWebAdb = access.can('device:webadb:remote');
  const canAcc = access.can('device:accessibility:control');

  const resolveMainTab = useCallback(
    (preferred?: 'webadb' | 'accessibility'): 'webadb' | 'accessibility' => {
      if (preferred === 'webadb' && canWebAdb) return 'webadb';
      if (preferred === 'accessibility' && canAcc) return 'accessibility';
      if (canWebAdb) return 'webadb';
      return 'accessibility';
    },
    [canWebAdb, canAcc],
  );

  const [mainActiveTab, setMainActiveTab] = useState<string>(() =>
    resolveMainTab(initialMainTab),
  );
  const [webAdbActiveTab, setWebAdbActiveTab] = useState<string>(() =>
    normalizeWebAdbTab(initialWebAdbTab),
  );
  const [appFilterPkg, setAppFilterPkg] = useState<string>(() => targetPackage || '');

  const [adbPort, setAdbPort] = useState<number>(5555);
  const [enablingAdb, setEnablingAdb] = useState(false);
  const [pairModalOpen, setPairModalOpen] = useState(false);
  const [runningAutoSetup, setRunningAutoSetup] = useState(false);
  const [device, setDevice] = useState<API.Device | null>(null);
  const [deviceLoadSettled, setDeviceLoadSettled] = useState(false);
  const grantedProjAdbRef = useRef<Adb | null>(null);
  const reloadDeviceTimerRef = useRef<number | null>(null);
  const autoConnectTriggeredRef = useRef(false);

  const remoteAdb = useRemoteWebAdb(deviceId || '');

  useEffect(() => {
    if (initialMainTab) {
      setMainActiveTab(resolveMainTab(initialMainTab));
    }
  }, [initialMainTab, resolveMainTab]);

  useEffect(() => {
    if (initialWebAdbTab) {
      setWebAdbActiveTab(normalizeWebAdbTab(initialWebAdbTab));
    } else if (targetPackage) {
      setWebAdbActiveTab('apps');
    } else {
      setWebAdbActiveTab('scrcpy');
    }
  }, [initialWebAdbTab, targetPackage]);

  useEffect(() => {
    setAppFilterPkg(targetPackage || '');
  }, [targetPackage]);

  useEffect(() => {
    setDevice(null);
    setDeviceLoadSettled(false);
    autoConnectTriggeredRef.current = false;
  }, [deviceId]);

  const loadDevice = useCallback(async () => {
    if (!deviceId) return;
    try {
      const dev = await getDeviceById(deviceId);
      setDevice(dev);
      onDeviceLoaded?.(dev);
      if (dev.adbdPort && dev.adbdPort > 0) {
        setAdbPort(dev.adbdPort);
      }
    } catch {
      // ignore; error toast already handled by apiGet
    } finally {
      setDeviceLoadSettled(true);
    }
  }, [deviceId, onDeviceLoaded]);

  useEffect(() => {
    loadDevice();
  }, [loadDevice]);

  // 智能自动连接：当携带 autoConnectWebAdb 且具备远程 WebADB 权限、设备已加载且在线时自动建立一次连接
  useEffect(() => {
    if (!autoConnectWebAdb || !canWebAdb) return;
    if (!device || String(device.id) !== String(deviceId)) return;
    if (autoConnectTriggeredRef.current) return;
    autoConnectTriggeredRef.current = true;
    if (device.isOnline && !remoteAdb.connected && !remoteAdb.connecting) {
      const resolvedPort = device.adbdPort && device.adbdPort > 0 ? device.adbdPort : adbPort;
      remoteAdb.connect(resolvedPort);
    }
  }, [
    autoConnectWebAdb,
    canWebAdb,
    device,
    deviceId,
    adbPort,
    remoteAdb.connected,
    remoteAdb.connecting,
    remoteAdb.connect,
  ]);

  useEffect(() => {
    return () => {
      if (reloadDeviceTimerRef.current !== null) {
        window.clearTimeout(reloadDeviceTimerRef.current);
      }
    };
  }, []);

  const scheduleReloadDevice = useCallback(
    (delayMs = 3500) => {
      if (reloadDeviceTimerRef.current !== null) {
        window.clearTimeout(reloadDeviceTimerRef.current);
      }
      reloadDeviceTimerRef.current = window.setTimeout(() => {
        reloadDeviceTimerRef.current = null;
        loadDevice();
      }, delayMs);
    },
    [loadDevice],
  );

  // 远程 WebADB 成功连接后，静默为存量在线设备补齐 PROJECT_MEDIA 免弹窗投屏权限及防风控输入法无感切换权限（失败忽略不影响主流程）
  useEffect(() => {
    const adb = remoteAdb.adb;
    if (!remoteAdb.connected || !adb || grantedProjAdbRef.current === adb) return;
    grantedProjAdbRef.current = adb;
    execAdbShell(adb, `appops set ${AGENT_PACKAGE} PROJECT_MEDIA allow`).catch(() => {});
    execAdbShell(adb, `pm grant ${AGENT_PACKAGE} android.permission.WRITE_SECURE_SETTINGS`).catch(
      () => {},
    );
    execAdbShell(adb, `ime enable ${AGENT_PACKAGE}/.ime.AgentInputMethodService`).catch(() => {});
  }, [remoteAdb.connected, remoteAdb.adb]);

  const handleEnableRemoteWebAdb = async () => {
    if (!deviceId) return;
    setEnablingAdb(true);
    try {
      await sendDeviceCommand(deviceId, 'open_wireless_adb', { port: adbPort });
      message.success('已向设备下发「远程开启 / 探测 WebADB」指令，请稍候点击连接');
      window.setTimeout(loadDevice, 2000);
    } finally {
      setEnablingAdb(false);
    }
  };

  const handleWirelessPaired = useCallback(
    (finalAdbPort: number) => {
      const targetPort = finalAdbPort > 0 ? finalAdbPort : adbPort || 5555;
      setAdbPort(targetPort);
      loadDevice();
      remoteAdb.connect(targetPort);
    },
    [adbPort, loadDevice, remoteAdb.connect],
  );

  const handleRunAutoSetup = async () => {
    if (!deviceId) return;
    setRunningAutoSetup(true);
    try {
      const res = await runWirelessAdbAutoSetup(deviceId, {
        port: adbPort,
        grantPermissions: true,
        switchTcpip5555: true,
      });
      const nextPort = res.finalAdbPort > 0 ? res.finalAdbPort : adbPort;
      if (nextPort !== adbPort) {
        setAdbPort(nextPort);
      }
      scheduleReloadDevice(1200);
      if (res.securitySettingsBlocked) {
        Modal.warning({
          title: '部分自动赋权被 HyperOS「USB 调试（安全设置）」拦截',
          width: 'min(560px, 92vw)',
          centered: true,
          content: (
            <div style={{ fontSize: 13 }}>
              <div style={{ marginBottom: 8 }}>
                {res.message ||
                  '请先在手机「开发者选项」开启「USB 调试（安全设置）」，然后再次点击「一键补权 / 切 5555」。'}
              </div>
              {Array.isArray(res.permissionSteps) && res.permissionSteps.length > 0 && (
                <div
                  style={{
                    background: '#f8fafc',
                    border: '1px solid #e2e8f0',
                    borderRadius: 6,
                    padding: '8px 10px',
                    fontSize: 12,
                  }}
                >
                  {res.permissionSteps.map((st, i) => (
                    <div key={`${st.name}-${i}`} style={{ marginBottom: 4 }}>
                      <b>{st.name}：</b>
                      <span style={{ color: st.ok ? '#15803d' : st.warning ? '#b45309' : '#b91c1c' }}>
                        {st.detail}
                      </span>
                    </div>
                  ))}
                </div>
              )}
            </div>
          ),
        });
      } else if (res.ok) {
        message.success(
          res.message || `一键补权并切换端口成功（当前端口 ${nextPort}）`,
        );
      } else {
        message.warning(res.message || '一键补权完成，但存在部分未成功项');
      }
    } finally {
      setRunningAutoSetup(false);
    }
  };

  const isAutoConnecting = Boolean(
    autoConnectWebAdb &&
      canWebAdb &&
      !remoteAdb.connected &&
      !remoteAdb.error &&
      (remoteAdb.connecting ||
        (!autoConnectTriggeredRef.current && (!deviceLoadSettled || Boolean(device?.isOnline)))),
  );

  const effectiveMainTab =
    mainActiveTab === 'webadb' && canWebAdb
      ? 'webadb'
      : mainActiveTab === 'accessibility' && canAcc
      ? 'accessibility'
      : canWebAdb
      ? 'webadb'
      : 'accessibility';

  const deviceDisplayName = device?.name || `device_${deviceId}`;

  const mainTabs = [];
  if (canWebAdb) {
    mainTabs.push({
      key: 'webadb',
      label: (
        <Space size={6}>
          <DesktopOutlined />
          <span>远程 WebADB / Scrcpy (60fps)</span>
        </Space>
      ),
      children: (
        <div>
          {/* 紧凑单行连接状态栏，释放 720p 矮屏垂直空间 */}
          <div
            style={{
              background: '#f8fafc',
              border: '1px solid #e2e8f0',
              borderRadius: 8,
              padding: '8px 12px',
              marginBottom: 10,
              display: 'flex',
              flexWrap: 'wrap',
              alignItems: 'center',
              justifyContent: 'space-between',
              gap: 8,
            }}
          >
            <Space wrap size={8}>
              <span style={{ fontSize: 12, color: '#475569' }}>ADB 端口:</span>
              <InputNumber
                size="small"
                min={1}
                max={65535}
                value={adbPort}
                onChange={(v) => setAdbPort(v || 5555)}
                disabled={remoteAdb.connected}
                style={{ width: 84 }}
              />
              {!remoteAdb.connected ? (
                <Button
                  size="small"
                  type="primary"
                  icon={<LinkOutlined />}
                  loading={remoteAdb.connecting || isAutoConnecting}
                  onClick={() => remoteAdb.connect(adbPort)}
                >
                  连接远程 WebADB
                </Button>
              ) : (
                <Button
                  size="small"
                  danger
                  icon={<DisconnectOutlined />}
                  onClick={remoteAdb.disconnect}
                >
                  断开连接
                </Button>
              )}
              <Button
                size="small"
                type={remoteAdb.connected ? 'default' : 'primary'}
                ghost={!remoteAdb.connected}
                icon={<QrcodeOutlined />}
                onClick={() => setPairModalOpen(true)}
              >
                无线调试配对（二维码 / 配对码）
              </Button>
              <Tooltip title="对已配对或已连通的设备重新执行：自动补授无障碍/输入法/免弹窗投屏/省电白名单 + 切换持久 tcpip 5555">
                <Button
                  size="small"
                  icon={<SafetyCertificateOutlined />}
                  loading={runningAutoSetup}
                  onClick={handleRunAutoSetup}
                >
                  一键补权 / 切 5555
                </Button>
              </Tooltip>
              <Button
                size="small"
                icon={<ThunderboltOutlined />}
                loading={enablingAdb}
                onClick={handleEnableRemoteWebAdb}
              >
                远程开启 / 探测端口
              </Button>
            </Space>

            <Space size={6}>
              <Badge
                status={
                  remoteAdb.connected
                    ? 'success'
                    : remoteAdb.connecting || isAutoConnecting
                    ? 'processing'
                    : 'default'
                }
              />
              <span style={{ fontSize: 12, color: remoteAdb.connected ? '#15803d' : '#64748b' }}>
                {remoteAdb.connected
                  ? '远程 ADB 隧道已认证'
                  : isAutoConnecting
                  ? '正在自动建立远程 WebADB 连接...'
                  : remoteAdb.connecting
                  ? '正在连接...'
                  : '未连接'}
              </span>
              <Tooltip title="免公网暴露 · 零客户端软件：通过手机 Smux v2 反向隧道直连手机 127.0.0.1:5555（或动态无线调试端口），全程经 RBAC 鉴权与操作审计。">
                <InfoCircleOutlined style={{ color: '#94a3b8', cursor: 'help' }} />
              </Tooltip>
            </Space>
          </div>

          {remoteAdb.error && (
            <Alert
              type="error"
              showIcon
              style={{ marginBottom: 10 }}
              message="远程 WebADB 连接失败"
              description={
                <div style={{ fontSize: 12 }}>
                  <div>{remoteAdb.error}</div>
                  <div style={{ marginTop: 6, color: '#475569' }}>
                    推荐操作：对于 Android 11+ / Xiaomi HyperOS 3.0 设备，请直接点击{' '}
                    <Button
                      type="link"
                      size="small"
                      icon={<QrcodeOutlined />}
                      style={{ padding: 0, height: 'auto', fontSize: 12, fontWeight: 600 }}
                      onClick={() => setPairModalOpen(true)}
                    >
                      「无线调试配对（二维码 / 配对码）」
                    </Button>{' '}
                    完成跨公网 SPAKE2+ 配对并自动切换持久 5555 端口；若未开无线调试，也可先切至「无障碍远程桌面」Tab 免 ADB 操控手机。
                  </div>
                </div>
              }
            />
          )}

          {remoteAdb.connected && remoteAdb.adb ? (
            <div
              style={{
                border: '1px solid #e2e8f0',
                borderRadius: 10,
                padding: '6px 12px 12px',
                background: '#ffffff',
              }}
            >
              <Tabs
                size="small"
                activeKey={webAdbActiveTab}
                onChange={setWebAdbActiveTab}
                destroyInactiveTabPane={false}
                tabBarStyle={{ marginBottom: 10 }}
                items={[
                  {
                    key: 'scrcpy',
                    label: (
                      <Space size={4}>
                        <DesktopOutlined />
                        <span>Scrcpy 实时投屏</span>
                      </Space>
                    ),
                    children: (
                      <ScrcpyView
                        adb={remoteAdb.adb}
                        deviceId={deviceId}
                        deviceName={deviceDisplayName}
                        onNavigateToPackage={(pkg) => {
                          setAppFilterPkg(pkg);
                          setWebAdbActiveTab('apps');
                        }}
                      />
                    ),
                  },
                  {
                    key: 'apps',
                    label: (
                      <Space size={4}>
                        <AppstoreOutlined />
                        <span>应用管理</span>
                      </Space>
                    ),
                    children: (
                      <AppManagerView
                        adb={remoteAdb.adb}
                        deviceId={deviceId}
                        initialFilterPackage={appFilterPkg}
                      />
                    ),
                  },
                  {
                    key: 'toolbox',
                    label: (
                      <Space size={4}>
                        <ToolOutlined />
                        <span>ADB 工具箱</span>
                      </Space>
                    ),
                    children: (
                      <AdbToolboxView
                        adb={remoteAdb.adb}
                        deviceId={deviceId}
                        device={device}
                        isRemote
                        onDeviceChanged={() => scheduleReloadDevice(1500)}
                      />
                    ),
                  },
                  {
                    key: 'files',
                    label: (
                      <Space size={4}>
                        <FolderOpenOutlined />
                        <span>文件管理</span>
                      </Space>
                    ),
                    children: <FileManagerView adb={remoteAdb.adb} deviceId={deviceId} />,
                  },
                  {
                    key: 'apk',
                    label: (
                      <Space size={4}>
                        <UploadOutlined />
                        <span>推送安装 APK</span>
                      </Space>
                    ),
                    children: (
                      <ApkInstallView
                        adb={remoteAdb.adb}
                        deviceId={deviceId}
                        currentAgentVersion={device?.agentVersionName}
                        currentAgentVersionCode={device?.agentVersionCode}
                        onUpgradeSuccess={() => scheduleReloadDevice(3500)}
                      />
                    ),
                  },
                  {
                    key: 'shell',
                    label: (
                      <Space size={4}>
                        <CodeOutlined />
                        <span>Shell 终端</span>
                      </Space>
                    ),
                    children: <ShellView adb={remoteAdb.adb} deviceId={deviceId} />,
                  },
                  {
                    key: 'logcat',
                    label: (
                      <Space size={4}>
                        <BugOutlined />
                        <span>Logcat 诊断</span>
                      </Space>
                    ),
                    children: (
                      <LogcatView
                        adb={remoteAdb.adb}
                        deviceId={deviceId}
                        deviceName={deviceDisplayName}
                      />
                    ),
                  },
                  {
                    key: 'screenshot',
                    label: (
                      <Space size={4}>
                        <CameraOutlined />
                        <span>快速截图</span>
                      </Space>
                    ),
                    children: <ScreenshotView adb={remoteAdb.adb} />,
                  },
                  {
                    key: 'info',
                    label: (
                      <Space size={4}>
                        <InfoCircleOutlined />
                        <span>硬件与状态</span>
                      </Space>
                    ),
                    children: (
                      <DeviceInfoView
                        adb={remoteAdb.adb}
                        onSyncToServer={async (info) => {
                          await syncDeviceFromUsb({
                            deviceUuid: info.deviceUUID || device?.deviceUuid,
                            brand: info.brand,
                            manufacturer: info.manufacturer,
                            model: info.model,
                            cpuModel: info.cpuInfo,
                            osName: info.osName,
                            osVersion: info.osVersion,
                            osBuild: info.osBuild,
                            androidVersion: info.androidVersion,
                            sdkInt: info.sdkVersion ? Number(info.sdkVersion) : undefined,
                            serialNumber: info.serialNumber,
                            screenResolution: info.resolution,
                            imei: info.imei,
                            imei2: info.imei2,
                            meid: info.meid,
                            totalRamMb: info.ramTotal,
                            totalStorageGb: info.storageTotal
                              ? Math.round(info.storageTotal / 1024)
                              : undefined,
                            isEnterpriseMode: info.isEnterpriseMode,
                          });
                          scheduleReloadDevice(1000);
                        }}
                      />
                    ),
                  },
                ]}
              />
            </div>
          ) : (
            <div
              style={{
                border: '1px dashed #cbd5e1',
                borderRadius: 10,
                background: '#f8fafc',
                minHeight: 'clamp(240px, 42dvh, 420px)',
                display: 'flex',
                flexDirection: 'column',
                alignItems: 'center',
                justifyContent: 'center',
                textAlign: 'center',
                padding: '24px 16px',
                gap: 10,
              }}
            >
              {isAutoConnecting ? (
                <>
                  <Spin size="large" />
                  <Typography.Text strong style={{ fontSize: 15 }}>
                    正在自动建立远程 WebADB 连接...
                  </Typography.Text>
                  <Typography.Text type="secondary" style={{ maxWidth: 520, fontSize: 12 }}>
                    正在通过 Smux v2 反向隧道直连手机 127.0.0.1:{adbPort}，连接成功后将自动进入目标调试面板。
                  </Typography.Text>
                </>
              ) : (
                <>
                  <DesktopOutlined style={{ fontSize: 38, color: '#1677ff' }} />
                  <Typography.Text strong style={{ fontSize: 15 }}>
                    通过 Smux v2 反向隧道直连手机 WebADB（127.0.0.1:{adbPort}）
                  </Typography.Text>
                  <Typography.Text type="secondary" style={{ maxWidth: 540, fontSize: 12 }}>
                    免公网暴露、零客户端软件，连接后即可开启 60fps Scrcpy 实时投屏、应用卸载管理、ADB 系统工具箱、文件管理、APK 推送安装、Shell 终端、Logcat 实时诊断与硬件状态采集。若 5555 端口未开启，可切换至「无障碍远程桌面」免 ADB 操控。
                  </Typography.Text>
                  <Space wrap style={{ marginTop: 4 }}>
                    <Button
                      type="primary"
                      icon={<LinkOutlined />}
                      loading={remoteAdb.connecting}
                      onClick={() => remoteAdb.connect(adbPort)}
                    >
                      立即连接远程 WebADB
                    </Button>
                    <Button
                      type="primary"
                      ghost
                      icon={<QrcodeOutlined />}
                      onClick={() => setPairModalOpen(true)}
                    >
                      无线调试配对（二维码 / 配对码）
                    </Button>
                    <Button
                      icon={<ThunderboltOutlined />}
                      loading={enablingAdb}
                      onClick={handleEnableRemoteWebAdb}
                    >
                      远程开启 / 探测端口
                    </Button>
                  </Space>
                </>
              )}
            </div>
          )}
        </div>
      ),
    });
  }

  if (canAcc) {
    mainTabs.push({
      key: 'accessibility',
      label: (
        <Space size={6}>
          <MobileOutlined />
          <span>无障碍远程桌面（免 ADB 高清 H.264 / WebP）</span>
        </Space>
      ),
      children: (
        <AccessibilityView
          deviceId={deviceId}
          deviceName={deviceDisplayName}
        />
      ),
    });
  }

  return (
    <>
      <Tabs
        activeKey={effectiveMainTab}
        onChange={setMainActiveTab}
        type="card"
        size="small"
        destroyInactiveTabPane
        tabBarStyle={{ marginBottom: 10 }}
        items={mainTabs}
      />
      {canWebAdb && (
        <WirelessAdbPairModal
          open={pairModalOpen}
          deviceId={deviceId}
          deviceName={deviceDisplayName}
          deviceOnline={device?.isOnline ?? true}
          onClose={() => setPairModalOpen(false)}
          onPaired={handleWirelessPaired}
        />
      )}
    </>
  );
};

export default RemoteConsoleContent;
