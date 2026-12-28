import {
  CheckCircleOutlined,
  CloseCircleOutlined,
  KeyOutlined,
  MobileOutlined,
  QrcodeOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
  SyncOutlined,
  WarningOutlined,
} from '@ant-design/icons';
import {
  Alert,
  Badge,
  Button,
  Checkbox,
  Col,
  Divider,
  Form,
  Input,
  InputNumber,
  Modal,
  Row,
  Space,
  Spin,
  Steps,
  Tabs,
  Tag,
  Typography,
  message,
} from 'antd';
import { QRCodeSVG } from 'qrcode.react';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  cancelWirelessAdbPairSession,
  createWirelessAdbPairSession,
  getWirelessAdbPairSession,
  pairWirelessAdbByCode,
  runWirelessAdbAutoSetup,
  sendDeviceCommand,
} from '@/services/device';

export interface WirelessAdbPairModalProps {
  open: boolean;
  deviceId: number | string;
  deviceName?: string;
  deviceOnline?: boolean;
  onClose: () => void;
  onPaired: (finalAdbPort: number) => void;
}

const POLL_INTERVAL_MS = 1500;
const ACTIVE_STATUSES = new Set<API.WirelessAdbPairStatus>([
  'waiting_scan',
  'pairing',
  'granting_permissions',
  'switching_tcpip',
]);

function computeRemainingSeconds(expiresAt?: string): number {
  if (!expiresAt) return 90;
  const ts = Date.parse(expiresAt);
  if (Number.isNaN(ts)) return 90;
  return Math.max(0, Math.ceil((ts - Date.now()) / 1000));
}

function getStepIndex(status?: API.WirelessAdbPairStatus): number {
  switch (status) {
    case 'waiting_scan':
      return 0;
    case 'pairing':
      return 1;
    case 'granting_permissions':
      return 2;
    case 'switching_tcpip':
      return 3;
    case 'ready':
      return 4;
    default:
      return 0;
  }
}

const WirelessAdbPairModal: React.FC<WirelessAdbPairModalProps> = ({
  open,
  deviceId,
  deviceName,
  deviceOnline = true,
  onClose,
  onPaired,
}) => {
  const [activeTab, setActiveTab] = useState<'qr' | 'code'>('qr');
  const [autoGrantPermissions, setAutoGrantPermissions] = useState<boolean>(true);
  const [autoSwitchTcpip5555, setAutoSwitchTcpip5555] = useState<boolean>(true);

  const [session, setSession] = useState<API.WirelessAdbPairSession | null>(null);
  const [sessionOptionsChanged, setSessionOptionsChanged] = useState<boolean>(false);
  const [creatingQr, setCreatingQr] = useState<boolean>(false);
  const [qrError, setQrError] = useState<string>('');
  const [remainingSec, setRemainingSec] = useState<number>(90);

  const [openingSettings, setOpeningSettings] = useState<boolean>(false);
  const [codePairing, setCodePairing] = useState<boolean>(false);
  const [codeResult, setCodeResult] = useState<API.WirelessAdbPairSession | null>(null);
  const [codeError, setCodeError] = useState<string>('');
  const [retryingAutoSetup, setRetryingAutoSetup] = useState<boolean>(false);
  const [retrySetupResult, setRetrySetupResult] = useState<API.WirelessAdbAutoSetupResult | null>(
    null,
  );

  const [codeForm] = Form.useForm();

  const pollTimerRef = useRef<number | null>(null);
  const countdownTimerRef = useRef<number | null>(null);
  const activeSessionRef = useRef<{ sessionId: string; status: API.WirelessAdbPairStatus } | null>(
    null,
  );
  const requestSeqRef = useRef<number>(0);
  const notifiedReadyKeyRef = useRef<string | null>(null);
  const onPairedRef = useRef(onPaired);
  onPairedRef.current = onPaired;

  const clearTimers = useCallback(() => {
    if (pollTimerRef.current !== null) {
      window.clearInterval(pollTimerRef.current);
      pollTimerRef.current = null;
    }
    if (countdownTimerRef.current !== null) {
      window.clearInterval(countdownTimerRef.current);
      countdownTimerRef.current = null;
    }
  }, []);

  const cancelPendingQrSession = useCallback(() => {
    const cur = activeSessionRef.current;
    activeSessionRef.current = null;
    if (cur && cur.status === 'waiting_scan' && deviceId) {
      cancelWirelessAdbPairSession(deviceId, cur.sessionId).catch(() => {});
    }
  }, [deviceId]);

  const notifyPairedOnce = useCallback((readyKey: string, port?: number) => {
    if (notifiedReadyKeyRef.current === readyKey) return;
    notifiedReadyKeyRef.current = readyKey;
    onPairedRef.current(port && port > 0 ? port : 5555);
  }, []);

  const startPollingSession = useCallback(
    (sess: API.WirelessAdbPairSession, reqSeq: number) => {
      clearTimers();
      setRemainingSec(computeRemainingSeconds(sess.expiresAt));

      countdownTimerRef.current = window.setInterval(() => {
        if (requestSeqRef.current !== reqSeq) return;
        const left = computeRemainingSeconds(sess.expiresAt);
        setRemainingSec(left);
        if (left <= 0 && activeSessionRef.current?.status === 'waiting_scan') {
          setSession((prev) =>
            prev && prev.sessionId === sess.sessionId && prev.status === 'waiting_scan'
              ? { ...prev, status: 'expired', message: '配对二维码已超时过期，请点击「刷新二维码」重新生成。' }
              : prev,
          );
          activeSessionRef.current = { sessionId: sess.sessionId, status: 'expired' };
          clearTimers();
        }
      }, 1000);

      pollTimerRef.current = window.setInterval(async () => {
        if (requestSeqRef.current !== reqSeq) return;
        try {
          const latest = await getWirelessAdbPairSession(deviceId, sess.sessionId, {
            silent: true,
          });
          if (requestSeqRef.current !== reqSeq) return;
          setSession(latest);
          activeSessionRef.current = { sessionId: latest.sessionId, status: latest.status };
          setRemainingSec(computeRemainingSeconds(latest.expiresAt));

          if (!ACTIVE_STATUSES.has(latest.status)) {
            clearTimers();
            if (latest.status === 'ready') {
              const targetPort = latest.finalAdbPort || latest.connectPort || 5555;
              notifyPairedOnce(`qr:${latest.sessionId}`, targetPort);
            }
          }
        } catch {
          // 轮询瞬时抖动静默忽略，等待下一次轮询
        }
      }, POLL_INTERVAL_MS);
    },
    [clearTimers, deviceId, notifyPairedOnce],
  );

  const startQrSession = useCallback(
    async (opts?: { openSettings?: boolean }) => {
      if (!deviceId) return;
      const reqSeq = ++requestSeqRef.current;
      clearTimers();
      cancelPendingQrSession();

      setCreatingQr(true);
      setQrError('');
      setRetrySetupResult(null);
      setSessionOptionsChanged(false);

      try {
        const created = await createWirelessAdbPairSession(deviceId, {
          autoGrantPermissions,
          autoSwitchTcpip5555,
          openSettings: Boolean(opts?.openSettings),
        });
        if (requestSeqRef.current !== reqSeq) {
          cancelWirelessAdbPairSession(deviceId, created.sessionId).catch(() => {});
          return;
        }
        setSession(created);
        activeSessionRef.current = { sessionId: created.sessionId, status: created.status };
        if (ACTIVE_STATUSES.has(created.status)) {
          startPollingSession(created, reqSeq);
        } else if (created.status === 'ready') {
          notifyPairedOnce(
            `qr:${created.sessionId}`,
            created.finalAdbPort || created.connectPort || 5555,
          );
        }
      } catch (e: any) {
        if (requestSeqRef.current !== reqSeq) return;
        setSession(null);
        setQrError(e?.message || '创建无线调试配对会话失败，请确认设备在线');
      } finally {
        if (requestSeqRef.current === reqSeq) {
          setCreatingQr(false);
        }
      }
    },
    [
      deviceId,
      autoGrantPermissions,
      autoSwitchTcpip5555,
      clearTimers,
      cancelPendingQrSession,
      startPollingSession,
      notifyPairedOnce,
    ],
  );

  // 打开弹窗时初始化二维码配对会话；关闭或卸载时彻底清理定时器并通知手机停止监听
  useEffect(() => {
    if (!open) {
      requestSeqRef.current += 1;
      clearTimers();
      cancelPendingQrSession();
      setSession(null);
      setCodeResult(null);
      setRetrySetupResult(null);
      setQrError('');
      setCodeError('');
      setSessionOptionsChanged(false);
      notifiedReadyKeyRef.current = null;
      return;
    }

    setActiveTab('qr');
    startQrSession();

    return () => {
      requestSeqRef.current += 1;
      clearTimers();
      cancelPendingQrSession();
    };
    // 仅在弹窗打开/切换设备时自动初始化，避免勾选复选框导致频繁刷新正在扫描的二维码
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, deviceId]);

  const handleOpenPhoneSettings = async () => {
    if (!deviceId) return;
    setOpeningSettings(true);
    try {
      await sendDeviceCommand(deviceId, 'open_wireless_adb');
      message.success('已向手机下发打开「无线调试 / 开发者选项」指令，请留意手机屏幕');
    } finally {
      setOpeningSettings(false);
    }
  };

  const handlePairByCode = async () => {
    const values = await codeForm.validateFields();
    setCodePairing(true);
    setCodeError('');
    setRetrySetupResult(null);
    try {
      const res = await pairWirelessAdbByCode(deviceId, {
        pairingPort: Number(values.pairingPort),
        pairingCode: String(values.pairingCode || '').trim(),
        connectPort: values.connectPort ? Number(values.connectPort) : undefined,
        autoGrantPermissions,
        autoSwitchTcpip5555,
      });
      setCodeResult(res);
      if (res.status === 'ready') {
        const targetPort = res.finalAdbPort || res.connectPort || 5555;
        message.success(`无线调试配对成功！目标 ADB 端口：${targetPort}`);
        notifyPairedOnce(`code:${res.sessionId || Date.now()}`, targetPort);
      } else if (res.status === 'failed') {
        setCodeError(res.message || '无线调试配对失败，请确认配对端口与 6 位配对码未过期');
      }
    } catch (e: any) {
      setCodeError(e?.message || '6 位配对码配对失败');
    } finally {
      setCodePairing(false);
    }
  };

  const currentResult = activeTab === 'qr' ? session : codeResult;

  const effectivePermissionSteps = useMemo(() => {
    if (retrySetupResult?.permissionSteps) return retrySetupResult.permissionSteps;
    return currentResult?.permissionSteps || [];
  }, [retrySetupResult, currentResult]);

  const effectiveSecurityBlocked = useMemo(() => {
    if (retrySetupResult) return retrySetupResult.securitySettingsBlocked;
    return Boolean(currentResult?.securitySettingsBlocked);
  }, [retrySetupResult, currentResult]);

  const effectiveFinalPort = useMemo(() => {
    if (retrySetupResult?.finalAdbPort && retrySetupResult.finalAdbPort > 0) {
      return retrySetupResult.finalAdbPort;
    }
    return currentResult?.finalAdbPort || currentResult?.connectPort || 5555;
  }, [retrySetupResult, currentResult]);

  const isCurrentReady = currentResult?.status === 'ready';

  const handleRetryAutoSetup = async () => {
    if (!deviceId) return;
    setRetryingAutoSetup(true);
    try {
      const res = await runWirelessAdbAutoSetup(deviceId, {
        port: effectiveFinalPort,
        grantPermissions: true,
        switchTcpip5555: autoSwitchTcpip5555,
      });
      setRetrySetupResult(res);
      const nextPort = res.finalAdbPort > 0 ? res.finalAdbPort : effectiveFinalPort;
      if (res.securitySettingsBlocked) {
        message.warning('仍检测到 HyperOS「USB 调试（安全设置）」未开启，请确认开启后重试');
      } else if (res.ok) {
        message.success(res.message || `权限补授完成！当前 ADB 端口：${nextPort}`);
        onPairedRef.current(nextPort);
      } else {
        message.warning(res.message || '补授完成但存在部分警告，请查看明细');
      }
    } finally {
      setRetryingAutoSetup(false);
    }
  };

  const handleCheckboxChange = (field: 'grant' | 'tcpip', checked: boolean) => {
    if (field === 'grant') {
      setAutoGrantPermissions(checked);
    } else {
      setAutoSwitchTcpip5555(checked);
    }
    if (activeTab === 'qr' && session?.status === 'waiting_scan') {
      setSessionOptionsChanged(true);
    }
  };

  const handleModalClose = () => {
    requestSeqRef.current += 1;
    clearTimers();
    cancelPendingQrSession();
    onClose();
  };

  const renderPermissionStepsList = () => {
    if (!effectivePermissionSteps || effectivePermissionSteps.length === 0) return null;
    return (
      <div
        style={{
          marginTop: 10,
          background: '#f8fafc',
          border: '1px solid #e2e8f0',
          borderRadius: 8,
          padding: '10px 12px',
        }}
      >
        <div style={{ fontSize: 12, fontWeight: 600, color: '#334155', marginBottom: 6 }}>
          自动补权与端口切换明细
        </div>
        <Space direction="vertical" size={4} style={{ width: '100%' }}>
          {effectivePermissionSteps.map((step, idx) => (
            <div
              key={`${step.name}-${idx}`}
              style={{
                display: 'flex',
                alignItems: 'flex-start',
                gap: 6,
                fontSize: 12,
                lineHeight: 1.5,
              }}
            >
              {step.ok ? (
                <CheckCircleOutlined style={{ color: '#16a34a', marginTop: 3, flexShrink: 0 }} />
              ) : step.warning ? (
                <WarningOutlined style={{ color: '#d97706', marginTop: 3, flexShrink: 0 }} />
              ) : (
                <CloseCircleOutlined style={{ color: '#dc2626', marginTop: 3, flexShrink: 0 }} />
              )}
              <div>
                <span style={{ fontWeight: 500, color: '#0f172a' }}>{step.name}：</span>
                <span style={{ color: step.ok ? '#475569' : step.warning ? '#b45309' : '#b91c1c' }}>
                  {step.detail}
                </span>
              </div>
            </div>
          ))}
        </Space>
      </div>
    );
  };

  const renderResultFeedback = () => {
    if (!currentResult && !retrySetupResult) return null;
    return (
      <div style={{ marginTop: 12 }}>
        {isCurrentReady && (
          <Alert
            type={effectiveSecurityBlocked ? 'info' : 'success'}
            showIcon
            message={
              <Space wrap size={6}>
                <span>
                  {retrySetupResult
                    ? retrySetupResult.message || '无线调试权限重新补授已完成'
                    : currentResult?.message || '无线调试配对成功并已就绪'}
                </span>
                <Tag color="blue" className="pm-mono" style={{ marginInlineEnd: 0 }}>
                  端口 {effectiveFinalPort}
                </Tag>
              </Space>
            }
            description="已自动更新控制台 ADB 端口并触发远程 WebADB 连接，服务端已持久化 RSA 证书（重启后打开无线调试即可免重扫直连）。"
          />
        )}

        {effectiveSecurityBlocked && (
          <Alert
            type="warning"
            showIcon
            style={{ marginTop: 10 }}
            message="检测到 HyperOS 未开启「开发者选项 → USB 调试（安全设置）」"
            description={
              <div style={{ fontSize: 12 }}>
                <div>
                  无线调试配对本身已成功，但小米 HyperOS 拦截了部分无障碍 / 权限自动授予。请前往手机
                  <b>「设置 → 更多设置 → 开发者选项」</b>开启<b>「USB 调试（安全设置）」</b>
                  （开启需插入 SIM 卡并确认），完成后<b>无需重新扫码</b>，直接点击下方按钮即可一键重新补授权限。
                </div>
                <div style={{ marginTop: 8 }}>
                  <Button
                    type="primary"
                    size="small"
                    icon={<SafetyCertificateOutlined />}
                    loading={retryingAutoSetup}
                    onClick={handleRetryAutoSetup}
                  >
                    我已开启，立即重新补授权限
                  </Button>
                </div>
              </div>
            }
          />
        )}

        {renderPermissionStepsList()}
      </div>
    );
  };

  const qrStepCurrent = getStepIndex(session?.status);
  const qrStepStatus: 'process' | 'finish' | 'error' =
    session?.status === 'failed' || session?.status === 'expired'
      ? 'error'
      : session?.status === 'ready'
      ? 'finish'
      : 'process';

  return (
    <Modal
      open={open}
      onCancel={handleModalClose}
      destroyOnClose
      centered
      width="min(780px, 95vw)"
      title={
        <Space size={8}>
          <QrcodeOutlined style={{ color: '#1677ff' }} />
          <span>跨公网无线调试配对（Android 11+ / HyperOS 3.0）</span>
          {deviceName && (
            <Tag color="blue" style={{ marginInlineEnd: 0 }}>
              {deviceName}
            </Tag>
          )}
        </Space>
      }
      footer={
        <Space>
          <Button onClick={handleModalClose}>{isCurrentReady ? '关闭' : '取消'}</Button>
          {isCurrentReady && (
            <Button
              type="primary"
              icon={<CheckCircleOutlined />}
              onClick={() => {
                onPairedRef.current(effectiveFinalPort);
                handleModalClose();
              }}
            >
              完成并进入远程投屏
            </Button>
          )}
        </Space>
      }
    >
      {!deviceOnline && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 12 }}
          message="当前设备不在线"
          description="跨公网无线调试配对需要通过手机 Agent 的 Smux 反向隧道桥接本机 adbd，请先确保手机端 Agent 在线。"
        />
      )}

      {/* 共享自动化收尾选项（默认全选） */}
      <div
        style={{
          background: '#f8fafc',
          border: '1px solid #e2e8f0',
          borderRadius: 8,
          padding: '10px 14px',
          marginBottom: 12,
        }}
      >
        <Space direction="vertical" size={6} style={{ width: '100%' }}>
          <Checkbox
            checked={autoGrantPermissions}
            onChange={(e) => handleCheckboxChange('grant', e.target.checked)}
          >
            配对成功后自动补齐无障碍 / 输入法 / 免弹窗投屏 / 电池白名单权限
          </Checkbox>
          <Checkbox
            checked={autoSwitchTcpip5555}
            onChange={(e) => handleCheckboxChange('tcpip', e.target.checked)}
          >
            自动切换 tcpip 5555（断 Wi-Fi 走 4G/5G 也能随时远程投屏）
          </Checkbox>
          {sessionOptionsChanged && activeTab === 'qr' && session?.status === 'waiting_scan' && (
            <div style={{ fontSize: 12, color: '#d97706', paddingLeft: 24 }}>
              自动化选项已变更，
              <Button
                type="link"
                size="small"
                style={{ padding: 0, height: 'auto', fontSize: 12 }}
                onClick={() => startQrSession()}
              >
                点击刷新二维码立即生效
              </Button>
            </div>
          )}
        </Space>
      </div>

      <Tabs
        activeKey={activeTab}
        onChange={(k) => setActiveTab(k as 'qr' | 'code')}
        items={[
          {
            key: 'qr',
            label: (
              <Space size={6}>
                <QrcodeOutlined />
                <span>二维码扫码配对（推荐）</span>
              </Space>
            ),
            children: (
              <div>
                <Row gutter={[16, 16]} align="middle">
                  <Col xs={24} md={10}>
                    <div
                      style={{
                        border: '1px solid #e2e8f0',
                        borderRadius: 10,
                        padding: 16,
                        background: '#ffffff',
                        textAlign: 'center',
                      }}
                    >
                      {creatingQr ? (
                        <div
                          style={{
                            height: 204,
                            display: 'flex',
                            flexDirection: 'column',
                            alignItems: 'center',
                            justifyContent: 'center',
                            gap: 10,
                          }}
                        >
                          <Spin />
                          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                            正在下发手机 mDNS 监听并生成二维码...
                          </Typography.Text>
                        </div>
                      ) : session?.qrContent ? (
                        <div style={{ position: 'relative', display: 'inline-block' }}>
                          <div
                            style={{
                              opacity:
                                session.status === 'expired' || session.status === 'failed'
                                  ? 0.2
                                  : 1,
                              transition: 'opacity 0.2s',
                            }}
                          >
                            <QRCodeSVG
                              value={session.qrContent}
                              size={204}
                              level="M"
                              includeMargin
                            />
                          </div>
                          {(session.status === 'expired' || session.status === 'failed') && (
                            <div
                              style={{
                                position: 'absolute',
                                inset: 0,
                                display: 'flex',
                                flexDirection: 'column',
                                alignItems: 'center',
                                justifyContent: 'center',
                                gap: 8,
                              }}
                            >
                              <Tag color="error">
                                {session.status === 'expired' ? '二维码已过期' : '配对失败'}
                              </Tag>
                              <Button
                                type="primary"
                                size="small"
                                icon={<ReloadOutlined />}
                                onClick={() => startQrSession()}
                              >
                                刷新二维码
                              </Button>
                            </div>
                          )}
                        </div>
                      ) : (
                        <div
                          style={{
                            height: 204,
                            display: 'flex',
                            flexDirection: 'column',
                            alignItems: 'center',
                            justifyContent: 'center',
                            gap: 10,
                          }}
                        >
                          <WarningOutlined style={{ fontSize: 28, color: '#d97706' }} />
                          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                            {qrError || '尚未生成配对二维码'}
                          </Typography.Text>
                          <Button
                            size="small"
                            type="primary"
                            icon={<ReloadOutlined />}
                            onClick={() => startQrSession()}
                          >
                            重试生成
                          </Button>
                        </div>
                      )}

                      <div style={{ marginTop: 10 }}>
                        {session && ACTIVE_STATUSES.has(session.status) ? (
                          <Space size={6}>
                            <Badge status="processing" />
                            <Typography.Text style={{ fontSize: 12 }}>
                              {session.status === 'waiting_scan'
                                ? `等待扫码 · 剩余 ${remainingSec} 秒`
                                : '配对执行中，请勿关闭无线调试...'}
                            </Typography.Text>
                          </Space>
                        ) : session?.status === 'ready' ? (
                          <Tag color="success" icon={<CheckCircleOutlined />}>
                            配对与配置已全部完成
                          </Tag>
                        ) : null}
                      </div>

                      <Divider style={{ margin: '10px 0' }} />

                      <Space wrap size={8} style={{ justifyContent: 'center' }}>
                        <Button
                          size="small"
                          icon={<ReloadOutlined />}
                          loading={creatingQr}
                          onClick={() => startQrSession()}
                        >
                          刷新二维码
                        </Button>
                        <Button
                          size="small"
                          icon={<MobileOutlined />}
                          loading={openingSettings}
                          onClick={handleOpenPhoneSettings}
                        >
                          远程打开手机开发者选项
                        </Button>
                      </Space>
                    </div>
                  </Col>

                  <Col xs={24} md={14}>
                    <Steps
                      direction="vertical"
                      size="small"
                      current={qrStepCurrent}
                      status={qrStepStatus}
                      items={[
                        {
                          title: '等待手机扫码',
                          description:
                            '在手机打开「开发者选项 → 无线调试 → 使用二维码配对设备」对准左侧二维码',
                          icon:
                            session?.status === 'waiting_scan' ? (
                              <SyncOutlined spin />
                            ) : undefined,
                        },
                        {
                          title: 'SPAKE2+ 配对',
                          description:
                            '手机捕获本机配对端口后，云端通过反向隧道完成 TLS 1.3 + SPAKE2+ 证书交换',
                          icon: session?.status === 'pairing' ? <SyncOutlined spin /> : undefined,
                        },
                        {
                          title: '自动补授管控权限',
                          description: autoGrantPermissions
                            ? '自动授予无障碍、输入法、免弹窗投屏与省电白名单权限'
                            : '已取消勾选，将跳过自动补权',
                          icon:
                            session?.status === 'granting_permissions' ? (
                              <SyncOutlined spin />
                            ) : undefined,
                        },
                        {
                          title: '切换持久 5555 端口',
                          description: autoSwitchTcpip5555
                            ? '发送 tcpip:5555 保持持久化，断 Wi-Fi 走 4G/5G 也可随时远控'
                            : '保持当前无线调试 TLS 动态端口连接',
                          icon:
                            session?.status === 'switching_tcpip' ? (
                              <SyncOutlined spin />
                            ) : undefined,
                        },
                      ]}
                    />

                    {session && (
                      <div
                        style={{
                          marginTop: 8,
                          padding: '8px 10px',
                          borderRadius: 6,
                          background:
                            session.status === 'failed' || session.status === 'expired'
                              ? '#fef2f2'
                              : '#f8fafc',
                          border: `1px solid ${
                            session.status === 'failed' || session.status === 'expired'
                              ? '#fecaca'
                              : '#e2e8f0'
                          }`,
                          fontSize: 12,
                        }}
                      >
                        <div style={{ color: '#334155', fontWeight: 500 }}>
                          当前状态：{session.message || session.status}
                        </div>
                        {(session.pairingPort || session.connectPort || session.finalAdbPort) && (
                          <Space wrap size={6} style={{ marginTop: 6 }}>
                            {session.pairingPort ? (
                              <Tag className="pm-mono" style={{ marginInlineEnd: 0 }}>
                                配对端口: {session.pairingPort}
                              </Tag>
                            ) : null}
                            {session.connectPort ? (
                              <Tag className="pm-mono" style={{ marginInlineEnd: 0 }}>
                                TLS 端口: {session.connectPort}
                              </Tag>
                            ) : null}
                            {session.finalAdbPort ? (
                              <Tag color="green" className="pm-mono" style={{ marginInlineEnd: 0 }}>
                                最终端口: {session.finalAdbPort}
                              </Tag>
                            ) : null}
                          </Space>
                        )}
                      </div>
                    )}
                  </Col>
                </Row>

                {qrError && !session && (
                  <Alert
                    type="error"
                    showIcon
                    style={{ marginTop: 12 }}
                    message="创建二维码配对会话失败"
                    description={qrError}
                  />
                )}

                {renderResultFeedback()}
              </div>
            ),
          },
          {
            key: 'code',
            label: (
              <Space size={6}>
                <KeyOutlined />
                <span>6 位配对码配对</span>
              </Space>
            ),
            children: (
              <div>
                <Alert
                  type="info"
                  showIcon
                  style={{ marginBottom: 14 }}
                  message="如何在手机获取配对端口与 6 位配对码？"
                  description={
                    <Space wrap size={6}>
                      <span>
                        在手机进入「开发者选项 → 无线调试 → 使用配对码配对设备」，查看弹窗中的
                        「IP 地址和端口」后半段端口号与 6 位数字配对码并填入下方（保持该弹窗不关闭）。
                      </span>
                      <Button
                        size="small"
                        type="link"
                        icon={<MobileOutlined />}
                        loading={openingSettings}
                        style={{ padding: 0, height: 'auto' }}
                        onClick={handleOpenPhoneSettings}
                      >
                        远程打开手机开发者选项
                      </Button>
                    </Space>
                  }
                />

                <Form form={codeForm} layout="vertical">
                  <Row gutter={16}>
                    <Col xs={24} sm={8}>
                      <Form.Item
                        name="pairingPort"
                        label="配对端口"
                        rules={[
                          { required: true, message: '请输入配对端口' },
                          {
                            type: 'number',
                            min: 1,
                            max: 65535,
                            message: '端口范围为 1~65535',
                          },
                        ]}
                      >
                        <InputNumber
                          style={{ width: '100%' }}
                          min={1}
                          max={65535}
                          placeholder="如 37891"
                        />
                      </Form.Item>
                    </Col>
                    <Col xs={24} sm={8}>
                      <Form.Item
                        name="pairingCode"
                        label="6 位配对码"
                        rules={[
                          { required: true, message: '请输入 6 位数字配对码' },
                          {
                            pattern: /^\d{6}$/,
                            message: '请输入 6 位纯数字配对码',
                          },
                        ]}
                      >
                        <Input
                          maxLength={6}
                          placeholder="6 位数字，如 482910"
                          className="pm-mono"
                        />
                      </Form.Item>
                    </Col>
                    <Col xs={24} sm={8}>
                      <Form.Item
                        name="connectPort"
                        label="无线调试主端口（可选）"
                        tooltip="即「无线调试」主页面「IP 地址和端口」显示的端口；留空将自动通过手机 mDNS 发现"
                      >
                        <InputNumber
                          style={{ width: '100%' }}
                          min={1}
                          max={65535}
                          placeholder="留空自动发现"
                        />
                      </Form.Item>
                    </Col>
                  </Row>

                  <Button
                    type="primary"
                    icon={<KeyOutlined />}
                    loading={codePairing}
                    onClick={handlePairByCode}
                  >
                    立即配对
                  </Button>
                </Form>

                {codeError && (
                  <Alert
                    type="error"
                    showIcon
                    style={{ marginTop: 12 }}
                    message="6 位配对码配对失败"
                    description={codeError}
                  />
                )}

                {renderResultFeedback()}
              </div>
            ),
          },
        ]}
      />
    </Modal>
  );
};

export default WirelessAdbPairModal;
