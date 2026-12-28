import {
  CameraOutlined,
  CodeOutlined,
  DesktopOutlined,
  DisconnectOutlined,
  FolderOpenOutlined,
  InfoCircleOutlined,
  LinkOutlined,
  MobileOutlined,
  ThunderboltOutlined,
  UploadOutlined,
} from '@ant-design/icons';
import type { Adb } from '@yume-chan/adb';
import { useAccess } from '@umijs/max';
import { Alert, Badge, Button, InputNumber, Space, Tabs, Tooltip, Typography, message } from 'antd';
import React, { useCallback, useEffect, useRef, useState } from 'react';
import ApkInstallView from '@/components/WebAdb/ApkInstallView';
import FileManagerView from '@/components/WebAdb/FileManagerView';
import ScrcpyView from '@/components/WebAdb/ScrcpyView';
import ScreenshotView from '@/components/WebAdb/ScreenshotView';
import ShellView from '@/components/WebAdb/ShellView';
import { useRemoteWebAdb } from '@/hooks/useRemoteWebAdb';
import AccessibilityView from '@/pages/Device/RemoteConsole/AccessibilityView';
import { getDeviceById, sendDeviceCommand } from '@/services/device';
import { AGENT_PACKAGE, execAdbShell } from '@/utils/webadb/deviceInfoCollector';

export interface RemoteConsoleContentProps {
  deviceId: number | string;
  onDeviceLoaded?: (device: API.Device) => void;
}

const RemoteConsoleContent: React.FC<RemoteConsoleContentProps> = ({
  deviceId,
  onDeviceLoaded,
}) => {
  const access = useAccess();
  const [adbPort, setAdbPort] = useState<number>(5555);
  const [enablingAdb, setEnablingAdb] = useState(false);
  const [device, setDevice] = useState<API.Device | null>(null);
  const grantedProjAdbRef = useRef<Adb | null>(null);
  const reloadDeviceTimerRef = useRef<number | null>(null);

  const remoteAdb = useRemoteWebAdb(deviceId || '');

  const loadDevice = useCallback(async () => {
    if (!deviceId) return;
    try {
      const dev = await getDeviceById(deviceId);
      setDevice(dev);
      onDeviceLoaded?.(dev);
      if (dev.adbdPort && dev.adbdPort > 0) {
        setAdbPort(dev.adbdPort);
      }
    } catch {}
  }, [deviceId, onDeviceLoaded]);

  useEffect(() => {
    loadDevice();
  }, [loadDevice]);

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

  const canWebAdb = access.can('device:webadb:remote');
  const canAcc = access.can('device:accessibility:control');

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
                  loading={remoteAdb.connecting}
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
                icon={<ThunderboltOutlined />}
                loading={enablingAdb}
                onClick={handleEnableRemoteWebAdb}
              >
                远程开启 / 探测端口
              </Button>
            </Space>

            <Space size={6}>
              <Badge status={remoteAdb.connected ? 'success' : 'default'} />
              <span style={{ fontSize: 12, color: remoteAdb.connected ? '#15803d' : '#64748b' }}>
                {remoteAdb.connected ? '远程 ADB 隧道已认证' : '未连接'}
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
                  <div style={{ marginTop: 4, color: '#64748b' }}>
                    提示：若手机重启导致 5555 端口关闭，请先切换到「无障碍远程桌面」Tab 免 ADB 操控，并点击「打开无线调试设置」恢复！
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
                defaultActiveKey="scrcpy"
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
                        deviceName={device?.name || `device_${deviceId}`}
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
                    children: <ShellView adb={remoteAdb.adb} />,
                  },
                  {
                    key: 'files',
                    label: (
                      <Space size={4}>
                        <FolderOpenOutlined />
                        <span>文件管理</span>
                      </Space>
                    ),
                    children: <FileManagerView adb={remoteAdb.adb} />,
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
              <DesktopOutlined style={{ fontSize: 38, color: '#1677ff' }} />
              <Typography.Text strong style={{ fontSize: 15 }}>
                通过 Smux v2 反向隧道直连手机 WebADB（127.0.0.1:{adbPort}）
              </Typography.Text>
              <Typography.Text type="secondary" style={{ maxWidth: 520, fontSize: 12 }}>
                免公网暴露、零客户端软件，连接后即可开启 60fps Scrcpy 实时投屏、Shell 终端、文件管理与 APK 推送安装。若 5555 端口未开启，可切换至「无障碍远程桌面」免 ADB 操控。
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
                  icon={<ThunderboltOutlined />}
                  loading={enablingAdb}
                  onClick={handleEnableRemoteWebAdb}
                >
                  远程开启 / 探测端口
                </Button>
              </Space>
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
          deviceName={device?.name || `device_${deviceId}`}
        />
      ),
    });
  }

  return (
    <Tabs
      defaultActiveKey={canWebAdb ? 'webadb' : 'accessibility'}
      type="card"
      size="small"
      destroyInactiveTabPane
      tabBarStyle={{ marginBottom: 10 }}
      items={mainTabs}
    />
  );
};

export default RemoteConsoleContent;
