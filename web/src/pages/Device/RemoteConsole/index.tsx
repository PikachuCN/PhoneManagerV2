import {
  CameraOutlined,
  CodeOutlined,
  DesktopOutlined,
  DisconnectOutlined,
  FolderOpenOutlined,
  LinkOutlined,
  MobileOutlined,
  ThunderboltOutlined,
  UploadOutlined,
} from '@ant-design/icons';
import { PageContainer, ProCard } from '@ant-design/pro-components';
import { history, useAccess, useParams } from '@umijs/max';
import { Alert, Badge, Button, InputNumber, Space, Tabs, Tag, message } from 'antd';
import React, { useEffect, useState } from 'react';
import ApkInstallView from '@/components/WebAdb/ApkInstallView';
import FileManagerView from '@/components/WebAdb/FileManagerView';
import ScrcpyView from '@/components/WebAdb/ScrcpyView';
import ScreenshotView from '@/components/WebAdb/ScreenshotView';
import ShellView from '@/components/WebAdb/ShellView';
import { useRemoteWebAdb } from '@/hooks/useRemoteWebAdb';
import { getDeviceById, sendDeviceCommand } from '@/services/device';
import AccessibilityView from './AccessibilityView';

const RemoteConsolePage: React.FC = () => {
  const { id } = useParams<{ id: string }>();
  const access = useAccess();
  const [device, setDevice] = useState<API.Device | null>(null);
  const [adbPort, setAdbPort] = useState<number>(5555);
  const [enablingAdb, setEnablingAdb] = useState(false);

  const remoteAdb = useRemoteWebAdb(id || '');

  const loadDevice = async () => {
    if (!id) return;
    try {
      const dev = await getDeviceById(id);
      setDevice(dev);
      if (dev.adbdPort && dev.adbdPort > 0) {
        setAdbPort(dev.adbdPort);
      }
    } catch {}
  };

  useEffect(() => {
    loadDevice();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [id]);

  const handleEnableRemoteWebAdb = async () => {
    if (!id) return;
    setEnablingAdb(true);
    try {
      await sendDeviceCommand(id, 'open_wireless_adb', { port: adbPort });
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
          <ProCard bordered style={{ marginBottom: 16 }}>
            <Space wrap style={{ width: '100%', justifyContent: 'space-between' }}>
              <Space wrap>
                <span>目标本机 ADB 端口:</span>
                <InputNumber
                  min={1}
                  max={65535}
                  value={adbPort}
                  onChange={(v) => setAdbPort(v || 5555)}
                  disabled={remoteAdb.connected}
                  style={{ width: 100 }}
                />
                {!remoteAdb.connected ? (
                  <Button
                    type="primary"
                    icon={<LinkOutlined />}
                    loading={remoteAdb.connecting}
                    onClick={() => remoteAdb.connect(adbPort)}
                  >
                    通过反向隧道连接远程 WebADB
                  </Button>
                ) : (
                  <Button danger icon={<DisconnectOutlined />} onClick={remoteAdb.disconnect}>
                    断开远程 WebADB
                  </Button>
                )}
                <Button
                  icon={<ThunderboltOutlined />}
                  loading={enablingAdb}
                  onClick={handleEnableRemoteWebAdb}
                >
                  远程开启 WebADB / 探测端口
                </Button>
              </Space>
              <Space>
                <Badge status={remoteAdb.connected ? 'success' : 'default'} />
                <span>{remoteAdb.connected ? '远程 ADB 隧道已认证' : '未连接'}</span>
              </Space>
            </Space>

            {remoteAdb.error && (
              <Alert
                type="error"
                showIcon
                style={{ marginTop: 12 }}
                message="远程 WebADB 连接失败"
                description={
                  <div>
                    <div>{remoteAdb.error}</div>
                    <div style={{ marginTop: 4, fontSize: 12, color: '#64748b' }}>
                      提示：若手机重启导致 5555 端口关闭，请先切换到「无障碍远程桌面」Tab 免 ADB 操控，并点击「打开无线调试设置」恢复！
                    </div>
                  </div>
                }
              />
            )}
          </ProCard>

          {remoteAdb.connected && remoteAdb.adb ? (
            <ProCard bordered>
              <Tabs
                defaultActiveKey="scrcpy"
                items={[
                  {
                    key: 'scrcpy',
                    label: (
                      <Space size={4}>
                        <DesktopOutlined />
                        <span>Scrcpy 实时投屏</span>
                      </Space>
                    ),
                    children: <ScrcpyView adb={remoteAdb.adb} />,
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
                    children: <ApkInstallView adb={remoteAdb.adb} />,
                  },
                ]}
              />
            </ProCard>
          ) : (
            <Alert
              type="info"
              showIcon
              message="免公网暴露 · 零客户端软件"
              description="远程 WebADB 通过手机已建立的 Smux v2 反向隧道直连手机 127.0.0.1:5555（或动态无线调试端口），所有传输均经 RBAC 鉴权与操作审计。"
            />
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
          <span>无障碍远程桌面（免 ADB 永驻兜底）</span>
        </Space>
      ),
      children: (
        <ProCard bordered>
          <AccessibilityView deviceId={id || ''} />
        </ProCard>
      ),
    });
  }

  return (
    <PageContainer
      onBack={() => history.push(`/devices/${id}`)}
      title={
        <Space>
          <Badge status={device?.isOnline ? 'success' : 'error'} />
          <span>双通道远程控制台 — {device?.name || `设备 #${id}`}</span>
          {device?.isEnterpriseMode && <Tag color="purple">企业专机 (DO)</Tag>}
          {device?.accessibilityEnabled && <Tag color="green">无障碍就绪</Tag>}
        </Space>
      }
      subTitle="通道一：反向隧道 WebADB / Scrcpy 60fps 投屏与 Shell；通道二：免 ADB 无障碍看屏触控与 UI 控件树"
      extra={[
        <Button key="detail" onClick={() => history.push(`/devices/${id}`)}>
          返回设备详情
        </Button>,
      ]}
    >
      <Tabs defaultActiveKey={canWebAdb ? 'webadb' : 'accessibility'} type="card" items={mainTabs} />
    </PageContainer>
  );
};

export default RemoteConsolePage;
