import {
  AndroidOutlined,
  AppstoreOutlined,
  BugOutlined,
  CameraOutlined,
  CheckCircleOutlined,
  CloseCircleOutlined,
  CloudOutlined,
  CodeOutlined,
  CopyOutlined,
  DeleteOutlined,
  DesktopOutlined,
  DisconnectOutlined,
  FolderOpenOutlined,
  GlobalOutlined,
  InfoCircleOutlined,
  KeyOutlined,
  PlusOutlined,
  QrcodeOutlined,
  RocketOutlined,
  SafetyCertificateOutlined,
  SafetyOutlined,
  ToolOutlined,
  UploadOutlined,
  UsbOutlined,
  WarningOutlined,
} from '@ant-design/icons';
import {
  ModalForm,
  PageContainer,
  ProCard,
  ProFormDigit,
  ProFormSelect,
  ProFormSwitch,
  ProFormText,
  ProTable,
} from '@ant-design/pro-components';
import type { ActionType, ProColumns } from '@ant-design/pro-components';
import { history, useSearchParams } from '@umijs/max';
import {
  Alert,
  Badge,
  Button,
  Checkbox,
  Col,
  Collapse,
  Divider,
  Form,
  Input,
  Popconfirm,
  Radio,
  Result,
  Row,
  Select,
  Space,
  Steps,
  Tabs,
  Tag,
  Timeline,
  Typography,
  Upload,
  message,
} from 'antd';
import { QRCodeSVG } from 'qrcode.react';
import React, { useEffect, useMemo, useRef, useState } from 'react';
import OsBadge from '@/components/Device/OsBadge';
import PhoneProbeModal, {
  isLoopbackHostname,
  isLoopbackUrl,
} from '@/components/Network/PhoneProbeModal';
import BootstrapApkPanel, {
  dedupServerUrls,
  parseMultilineServerUrls,
} from '@/components/Ota/BootstrapApkPanel';
import AdbToolboxView from '@/components/WebAdb/AdbToolboxView';
import ApkInstallView from '@/components/WebAdb/ApkInstallView';
import AppManagerView from '@/components/WebAdb/AppManagerView';
import DeviceInfoView from '@/components/WebAdb/DeviceInfoView';
import FileManagerView from '@/components/WebAdb/FileManagerView';
import LogcatView from '@/components/WebAdb/LogcatView';
import ScrcpyView from '@/components/WebAdb/ScrcpyView';
import ScreenshotView from '@/components/WebAdb/ScreenshotView';
import ShellView from '@/components/WebAdb/ShellView';
import { useResponsiveLayout } from '@/hooks/useResponsiveLayout';
import { useWebAdb } from '@/hooks/useWebAdb';
import { syncDeviceFromUsb } from '@/services/device';
import { listDeviceGroups } from '@/services/deviceGroup';
import {
  createEnrollmentToken,
  deleteEnrollmentToken,
  generateEnterpriseQr,
  listEnrollmentTokens,
  updateEnrollmentToken,
} from '@/services/enrollment';
import { getKeystoreInfo, getOtaStorageConfig, listApkReleases } from '@/services/ota';
import { getNetworkSummary } from '@/services/system';
import { copyText, formatTime } from '@/utils/format';
import { collectDeviceInfo } from '@/utils/webadb/deviceInfoCollector';
import type { UsbDeviceInfo } from '@/utils/webadb/parsers';
import { runUsbProvisionWorkflow, type ProvisionStepLog } from '@/utils/webadb/provisioner';

type ProvisionTabKey = 'usb-provision' | 'usb-tools' | 'bootstrap-apk' | 'qr' | 'tokens';

function resolveInitialTab(raw: string | null): ProvisionTabKey {
  if (
    raw === 'usb-tools' ||
    raw === 'bootstrap-apk' ||
    raw === 'qr' ||
    raw === 'tokens' ||
    raw === 'usb-provision'
  ) {
    return raw;
  }
  return 'usb-provision';
}

function getBrowserNonLoopbackOrigin(): string {
  if (typeof window === 'undefined') return '';
  return isLoopbackHostname(window.location.hostname) ? '' : window.location.origin;
}

const ProvisionPage: React.FC = () => {
  const { viewportWidth } = useResponsiveLayout();
  const [searchParams, setSearchParams] = useSearchParams();
  const [activeTab, setActiveTab] = useState<ProvisionTabKey>(() =>
    resolveInitialTab(searchParams.get('tab')),
  );

  const webAdb = useWebAdb();
  const tokenActionRef = useRef<ActionType>();
  const [groups, setGroups] = useState<API.DeviceGroup[]>([]);
  const [tokens, setTokens] = useState<API.EnrollmentToken[]>([]);
  const [releases, setReleases] = useState<API.ApkRelease[]>([]);
  const [keystore, setKeystore] = useState<API.KeystoreInfo | null>(null);
  const [storageCfg, setStorageCfg] = useState<API.OtaStorageConfig | null>(null);
  const [netSummary, setNetSummary] = useState<API.NetworkSummary | null>(null);
  const [probeModalOpen, setProbeModalOpen] = useState(false);
  const [probeTargetUrl, setProbeTargetUrl] = useState<string | undefined>(undefined);

  // USB 配机配置（严禁默认带入 localhost / 127.0.0.1）
  const [serverUrl, setServerUrl] = useState<string>(() => getBrowserNonLoopbackOrigin());
  const [usbBackupUrlsText, setUsbBackupUrlsText] = useState('');
  const [selectedToken, setSelectedToken] = useState('');
  const [usbGroupId, setUsbGroupId] = useState<number | undefined>();
  const [usbDeviceName, setUsbDeviceName] = useState('');
  const [installAgentApk, setInstallAgentApk] = useState(true);
  const [localApkFile, setLocalApkFile] = useState<File | null>(null);
  const [enableEnterpriseMode, setEnableEnterpriseMode] = useState(false);
  const [grantPermissions, setGrantPermissions] = useState(true);
  const [enableAccessibility, setEnableAccessibility] = useState(true);
  const [enableTcpip5555, setEnableTcpip5555] = useState(true);
  const [provisioning, setProvisioning] = useState(false);
  const [stepLogs, setStepLogs] = useState<ProvisionStepLog[]>([]);
  const [usbDetectedInfo, setUsbDetectedInfo] = useState<UsbDeviceInfo | null>(null);
  const [usbToolTab, setUsbToolTab] = useState<string>('info');
  const [usbAppFilterPkg, setUsbAppFilterPkg] = useState<string>('');

  // 企业二维码生成器状态
  const [qrForm] = Form.useForm();
  const qrServerUrl = Form.useWatch('serverUrl', qrForm) as string | undefined;
  const qrBackupServerUrls = Form.useWatch('backupServerUrls', qrForm) as string | undefined;
  const [qrLoading, setQrLoading] = useState(false);
  const [qrResult, setQrResult] = useState<API.EnterpriseQrResult | null>(null);

  // 注册口令弹窗
  const [tokenModalOpen, setTokenModalOpen] = useState(false);

  const accessibleUrlList = useMemo(() => {
    const seen = new Set<string>();
    const out: string[] = [];
    const push = (u?: string) => {
      const s = (u || '').trim().replace(/\/+$/, '');
      if (!s || isLoopbackUrl(s) || seen.has(s)) return;
      seen.add(s);
      out.push(s);
    };
    push(netSummary?.recommendedUrl);
    (netSummary?.accessibleUrls || []).forEach(push);
    return out;
  }, [netSummary]);

  const preferredServerUrl = useMemo(() => {
    const browserOnLoopback =
      typeof window !== 'undefined' && isLoopbackHostname(window.location.hostname);
    const recUrl =
      netSummary?.recommendedUrl && !isLoopbackUrl(netSummary.recommendedUrl)
        ? netSummary.recommendedUrl
        : '';
    if (browserOnLoopback) {
      return recUrl;
    }
    return getBrowserNonLoopbackOrigin() || recUrl;
  }, [netSummary?.recommendedUrl]);

  const searchString = searchParams.toString();
  const localWebAdbUrl = useMemo(() => {
    if (typeof window === 'undefined') return '';
    const base = (
      netSummary?.localDebugUrl ||
      (netSummary?.listen?.port && (netSummary.listen.bindsAll || netSummary.listen.isLoopback)
        ? `http://localhost:${netSummary.listen.port}`
        : `http://localhost:${window.location.port || '5000'}`)
    ).replace(/\/+$/, '');
    const query = searchString ? `?${searchString}` : '';
    return `${base}${window.location.pathname}${query}${window.location.hash}`;
  }, [
    netSummary?.localDebugUrl,
    netSummary?.listen?.port,
    netSummary?.listen?.bindsAll,
    netSummary?.listen?.isLoopback,
    searchString,
  ]);

  const loadMeta = async () => {
    const [gList, tList, rList, nSummary, ksInfo, stgCfg] = await Promise.all([
      listDeviceGroups().catch(() => []),
      listEnrollmentTokens().catch(() => []),
      listApkReleases().catch(() => []),
      getNetworkSummary(true).catch(() => null),
      getKeystoreInfo().catch(() => null),
      getOtaStorageConfig().catch(() => null),
    ]);
    const gArr = Array.isArray(gList) ? gList : [];
    const tArr = Array.isArray(tList) ? tList : [];
    const rArr = Array.isArray(rList) ? rList : [];
    setGroups(gArr);
    setTokens(tArr);
    setReleases(rArr);
    if (nSummary) {
      setNetSummary(nSummary);
    }
    if (ksInfo) {
      setKeystore(ksInfo);
    }
    if (stgCfg) {
      setStorageCfg(stgCfg);
    }

    const browserOnLoopback =
      typeof window !== 'undefined' && isLoopbackHostname(window.location.hostname);
    const recUrl =
      nSummary?.recommendedUrl && !isLoopbackUrl(nSummary.recommendedUrl)
        ? nSummary.recommendedUrl
        : '';
    const defaultUrl = browserOnLoopback ? recUrl : getBrowserNonLoopbackOrigin() || recUrl;

    if (defaultUrl) {
      setServerUrl((prev) => (!prev.trim() || isLoopbackUrl(prev) ? defaultUrl : prev));
      const existingQrUrl = qrForm.getFieldValue('serverUrl');
      if (!existingQrUrl || isLoopbackUrl(existingQrUrl)) {
        qrForm.setFieldValue('serverUrl', defaultUrl);
      }
    }

    if (!selectedToken && tArr.length > 0) {
      const active = tArr.find((t) => t.enabled) || tArr[0];
      setSelectedToken(active.token);
      const nextFields: Record<string, any> = {
        enrollmentToken: active.token,
        wifiSecurityType: 'WPA',
        downloadSource: 'auto',
      };
      const existingQrUrl = qrForm.getFieldValue('serverUrl');
      if (defaultUrl && (!existingQrUrl || isLoopbackUrl(existingQrUrl))) {
        nextFields.serverUrl = defaultUrl;
      }
      qrForm.setFieldsValue(nextFields);
    }
  };

  useEffect(() => {
    loadMeta();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // USB 连接后自动采集一次基础硬件/ROM 信息以便在顶部硬件卡展示系统版本微徽标
  useEffect(() => {
    if (!webAdb.connected || !webAdb.adb) {
      setUsbDetectedInfo(null);
      setUsbAppFilterPkg('');
      return;
    }
    let cancelled = false;
    collectDeviceInfo(webAdb.adb)
      .then((info) => {
        if (!cancelled) setUsbDetectedInfo(info);
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [webAdb.connected, webAdb.adb]);

  // 切换到企业二维码 Tab 时，若表单地址为空或为回环地址则自动回填推荐可达地址
  useEffect(() => {
    if (activeTab === 'qr' && preferredServerUrl) {
      const current = qrForm.getFieldValue('serverUrl');
      if (!current || isLoopbackUrl(current)) {
        qrForm.setFieldValue('serverUrl', preferredServerUrl);
      }
    }
  }, [activeTab, preferredServerUrl, qrForm]);

  const handleTabChange = (key: string) => {
    const next = resolveInitialTab(key);
    setActiveTab(next);
    setSearchParams(next === 'usb-provision' ? {} : { tab: next }, { replace: true });
  };

  const activeRelease =
    releases.find((r) => r.isActive && r.channel === 'stable' && r.isAgentPackage !== false) ||
    releases.find((r) => r.isAgentPackage !== false) ||
    releases[0];
  const activeReleaseSigMatched = Boolean(
    keystore?.configured &&
      activeRelease &&
      (typeof activeRelease.signatureMatched === 'boolean'
        ? activeRelease.signatureMatched
        : Boolean(
            keystore.signatureChecksum &&
              activeRelease.signatureChecksum &&
              keystore.signatureChecksum === activeRelease.signatureChecksum,
          )),
  );
  const cloudReadyForQr = Boolean(
    storageCfg?.enabled &&
      activeRelease &&
      (activeRelease.cloudSyncStatus === 'synced' || Boolean(activeRelease.externalDownloadUrl)),
  );
  const enabledTokenCount = tokens.filter((t) => t.enabled).length;

  const usbBackupUrls = useMemo(
    () => parseMultilineServerUrls(usbBackupUrlsText),
    [usbBackupUrlsText],
  );
  const usbBackupHasLoopback = useMemo(
    () => usbBackupUrls.some((u) => isLoopbackUrl(u)),
    [usbBackupUrls],
  );
  const qrBackupHasLoopback = useMemo(
    () => parseMultilineServerUrls(qrBackupServerUrls || '').some((u) => isLoopbackUrl(u)),
    [qrBackupServerUrls],
  );

  const handleRunUsbProvision = async () => {
    if (!webAdb.adb) {
      message.warning('请先通过 WebUSB 连接安卓手机');
      return;
    }
    if (!serverUrl.trim() || !selectedToken.trim()) {
      message.warning('请填写服务端地址与注册口令');
      return;
    }
    const combinedServerUrls = dedupServerUrls([serverUrl.trim(), ...usbBackupUrls]);
    setProvisioning(true);
    setStepLogs([]);
    try {
      const result = await runUsbProvisionWorkflow(
        webAdb.adb,
        {
          serverUrl: serverUrl.trim(),
          serverUrls: combinedServerUrls.length > 1 ? combinedServerUrls : undefined,
          enrollmentToken: selectedToken.trim(),
          groupId: usbGroupId,
          deviceName: usbDeviceName.trim() || undefined,
          installAgentApk,
          apkDownloadUrl: activeRelease
            ? `/api/v1/agent/apk-download/${activeRelease.id}`
            : undefined,
          localApkFile,
          enableEnterpriseMode,
          grantPermissions,
          enableAccessibility,
          enableTcpip5555,
        },
        (entry) => {
          setStepLogs((prev) => {
            const idx = prev.findIndex((p) => p.step === entry.step);
            if (idx >= 0) {
              const copy = [...prev];
              copy[idx] = entry;
              return copy;
            }
            return [...prev, entry];
          });
        },
      );
      if (result?.deviceInfo) {
        setUsbDetectedInfo(result.deviceInfo);
      }
      message.success('USB 一键配机与入库全部完成！');
    } catch (e: any) {
      setStepLogs((prev) => [
        ...prev,
        { step: '执行中断', status: 'error', detail: e?.message || String(e) },
      ]);
      message.error('配机过程出错: ' + (e?.message || e));
    } finally {
      setProvisioning(false);
    }
  };

  const handleGenerateQr = async (values: any) => {
    const extraUrls = parseMultilineServerUrls(values.backupServerUrls || '');
    const combinedServerUrls = dedupServerUrls([values.serverUrl || '', ...extraUrls]);
    setQrLoading(true);
    try {
      const res = await generateEnterpriseQr({
        serverUrl: values.serverUrl,
        serverUrls: combinedServerUrls.length > 1 ? combinedServerUrls : undefined,
        enrollmentToken: values.enrollmentToken,
        downloadSource: values.downloadSource || 'auto',
        wifiSsid: values.wifiSsid,
        wifiPassword: values.wifiPassword,
        wifiSecurityType: values.wifiSecurityType || 'WPA',
        downloadUrl: values.downloadUrl || undefined,
        signatureChecksum: values.signatureChecksum || undefined,
      });
      setQrResult(res);
      message.success('Android Enterprise 零接触配机二维码已生成');
    } finally {
      setQrLoading(false);
    }
  };

  const tokenColumns: ProColumns<API.EnrollmentToken>[] = [
    { title: '名称', dataIndex: 'name', width: 112, ellipsis: true },
    {
      title: '注册口令 (Token)',
      dataIndex: 'token',
      width: 210,
      render: (_, r) => (
        <Space size={2} style={{ whiteSpace: 'nowrap', maxWidth: '100%' }}>
          <Typography.Text
            code
            className="pm-nowrap-code"
            ellipsis={{ tooltip: r.token }}
            style={{ maxWidth: 162, display: 'inline-block', verticalAlign: 'middle', fontSize: 12 }}
          >
            {r.token}
          </Typography.Text>
          <Button
            type="link"
            size="small"
            style={{ padding: '0 2px' }}
            icon={<CopyOutlined />}
            onClick={() => copyText(r.token)}
          />
        </Space>
      ),
    },
    {
      title: '默认分组',
      dataIndex: 'groupName',
      width: 84,
      ellipsis: true,
      render: (_, r) =>
        r.groupName ? (
          <Tag color="blue" className="pm-tag-ellipsis" style={{ maxWidth: 68, marginInlineEnd: 0 }}>
            {r.groupName}
          </Tag>
        ) : (
          '不指定'
        ),
    },
    {
      title: '已用/限额',
      width: 84,
      render: (_, r) => (
        <span style={{ whiteSpace: 'nowrap' }}>
          {r.usedCount} / {r.maxUses > 0 ? r.maxUses : '不限'}
        </span>
      ),
    },
    {
      title: '状态',
      dataIndex: 'enabled',
      width: 60,
      render: (_, r) =>
        r.enabled ? (
          <Tag color="green" style={{ marginInlineEnd: 0 }}>
            启用
          </Tag>
        ) : (
          <Tag style={{ marginInlineEnd: 0 }}>停用</Tag>
        ),
    },
    {
      title: '过期时间',
      dataIndex: 'expiresAt',
      width: 132,
      render: (_, r) => (
        <span style={{ whiteSpace: 'nowrap' }}>
          {r.expiresAt ? formatTime(r.expiresAt, 'YYYY-MM-DD HH:mm') : '永久有效'}
        </span>
      ),
    },
    {
      title: '备注',
      dataIndex: 'remark',
      width: 86,
      ellipsis: true,
    },
    {
      title: '操作',
      valueType: 'option',
      width: 120,
      render: (_, r) => [
        <Space key="ops" size={2}>
          <Button
            type="link"
            size="small"
            style={{ paddingInline: 2 }}
            onClick={async () => {
              await updateEnrollmentToken(r.id, { enabled: !r.enabled });
              message.success(r.enabled ? '已停用口令' : '已启用口令');
              tokenActionRef.current?.reload();
              loadMeta();
            }}
          >
            {r.enabled ? '停用' : '启用'}
          </Button>
          <Popconfirm
            title="确认删除该注册口令？"
            onConfirm={async () => {
              await deleteEnrollmentToken(r.id);
              message.success('已删除');
              tokenActionRef.current?.reload();
              loadMeta();
            }}
          >
            <Button type="link" size="small" danger style={{ paddingInline: 2 }} icon={<DeleteOutlined />}>
              删除
            </Button>
          </Popconfirm>
        </Space>,
      ],
    },
  ];

  const openPhoneProbe = (candidateUrl?: string) => {
    const clean =
      candidateUrl && !isLoopbackUrl(candidateUrl)
        ? candidateUrl.trim()
        : netSummary?.recommendedUrl;
    setProbeTargetUrl(clean || undefined);
    setProbeModalOpen(true);
  };

  // USB 一键配机 & 零接触企业二维码共用的紧凑网络可达性快捷条
  const renderNetworkReachabilityBar = (mode: 'usb' | 'qr') => {
    const currentUrl = mode === 'usb' ? serverUrl : qrServerUrl || '';
    const applyUrl = (url: string) => {
      if (mode === 'usb') {
        setServerUrl(url);
      } else {
        qrForm.setFieldValue('serverUrl', url);
      }
    };
    const fwStatus = netSummary?.firewall?.overallStatus;
    const loopbackEntered = isLoopbackUrl(currentUrl);

    return (
      <div
        style={{
          background: '#f8fafc',
          border: '1px solid #e2e8f0',
          borderRadius: 10,
          padding: '10px 14px',
          marginBottom: 16,
        }}
      >
        <div
          style={{
            display: 'flex',
            justifyContent: 'space-between',
            alignItems: 'center',
            flexWrap: 'wrap',
            gap: 10,
          }}
        >
          <Space wrap size={8}>
            <GlobalOutlined style={{ color: '#1677ff' }} />
            <Typography.Text strong style={{ fontSize: 13 }}>
              网络可达性快捷条
            </Typography.Text>

            {accessibleUrlList.length > 0 ? (
              <Select
                size="small"
                style={{ minWidth: 220, maxWidth: '100%' }}
                placeholder="快选服务端推荐接入地址"
                value={accessibleUrlList.includes(currentUrl.trim()) ? currentUrl.trim() : undefined}
                onChange={applyUrl}
                options={accessibleUrlList.map((u) => ({
                  value: u,
                  label: (
                    <Space size={6}>
                      <span className="pm-mono">{u}</span>
                      {u === netSummary?.recommendedUrl && <Tag color="gold">★ 推荐</Tag>}
                    </Space>
                  ),
                }))}
              />
            ) : (
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                {netSummary ? '未检测到非回环局域网地址' : '正在检测服务端可达地址...'}
              </Typography.Text>
            )}

            {fwStatus === 'ok' && (
              <Tag color="success" icon={<SafetyOutlined />} style={{ marginInlineEnd: 0 }}>
                防火墙已放行
              </Tag>
            )}
            {fwStatus === 'blocked' && (
              <Space size={4}>
                <Tag color="error" icon={<WarningOutlined />} style={{ marginInlineEnd: 0 }}>
                  防火墙拦截入站
                </Tag>
                <Button
                  type="link"
                  size="small"
                  danger
                  style={{ padding: 0, height: 'auto' }}
                  onClick={() => history.push('/system/server')}
                >
                  前往放行 →
                </Button>
              </Space>
            )}
            {fwStatus === 'warning' && (
              <Space size={4}>
                <Tag color="warning" icon={<WarningOutlined />} style={{ marginInlineEnd: 0 }}>
                  防火墙存在风险
                </Tag>
                <Button
                  type="link"
                  size="small"
                  style={{ padding: 0, height: 'auto' }}
                  onClick={() => history.push('/system/server')}
                >
                  前往排查 →
                </Button>
              </Space>
            )}
            {fwStatus === 'unknown' && (
              <Space size={4}>
                <Tag icon={<SafetyOutlined />} style={{ marginInlineEnd: 0 }}>
                  防火墙状态未知
                </Tag>
                <Button
                  type="link"
                  size="small"
                  style={{ padding: 0, height: 'auto' }}
                  onClick={() => history.push('/system/server')}
                >
                  诊断中心 →
                </Button>
              </Space>
            )}
          </Space>

          <Button
            size="small"
            type="primary"
            ghost
            icon={<QrcodeOutlined />}
            onClick={() => openPhoneProbe(currentUrl)}
          >
            手机扫码先测连通性
          </Button>
        </div>

        {loopbackEntered && (
          <Alert
            type="error"
            showIcon
            banner
            style={{ marginTop: 10, borderRadius: 6 }}
            message={
              <Space wrap size={8}>
                <span>
                  此处「服务端接入地址」是下发给手机 Agent 连接的，手机无法通过 localhost 访问电脑；你可以保持电脑浏览器停留在 localhost 使用 WebADB，但此处请填写真实局域网 / 公网地址！
                </span>
                {netSummary?.recommendedUrl && !isLoopbackUrl(netSummary.recommendedUrl) && (
                  <Button
                    type="link"
                    size="small"
                    danger
                    style={{ padding: 0, height: 'auto', fontWeight: 600 }}
                    onClick={() => applyUrl(netSummary.recommendedUrl)}
                  >
                    一键改用推荐地址 ({netSummary.recommendedUrl})
                  </Button>
                )}
              </Space>
            }
          />
        )}
      </div>
    );
  };

  // 前两个 USB Tab 共用的连接状态卡片（切换 Tab 不断连）
  const renderSharedUsbConnectionCard = (scene: 'provision' | 'tools') => (
    <ProCard bordered style={{ marginBottom: 16 }}>
      {!webAdb.secure ? (
        <Result
          status="warning"
          title="需要 HTTPS 或 localhost 环境以启用 USB WebADB"
          subTitle={
            <span>
              浏览器 WebUSB 安全策略仅允许在 <b>HTTPS</b> 或本机{' '}
              <Typography.Text code>localhost</Typography.Text> 下调用 USB 接口。若您在服务端本机操作配机，请点击下方按钮改用{' '}
              <Typography.Text code>localhost</Typography.Text> 打开（下发给手机的接入地址仍会自动填充局域网 / 公网地址，互不冲突）；若在其它电脑访问，请为后台配置 HTTPS。
            </span>
          }
          extra={
            localWebAdbUrl ? (
              <Space wrap>
                <Button
                  type="primary"
                  icon={<UsbOutlined />}
                  onClick={() => {
                    window.location.href = localWebAdbUrl;
                  }}
                >
                  本机改用 localhost 打开以启用 WebADB
                </Button>
                <Button
                  icon={<CopyOutlined />}
                  onClick={() => copyText(localWebAdbUrl, '已复制 localhost 地址')}
                >
                  复制 localhost 地址
                </Button>
              </Space>
            ) : null
          }
        />
      ) : !webAdb.supported ? (
        <Result
          status="warning"
          title="浏览器不支持 WebUSB"
          subTitle="请使用 Chrome / Edge 浏览器通过 HTTPS 或 localhost 打开管理后台以启用 USB WebADB 配机与调试。"
        />
      ) : !webAdb.connected ? (
        <div style={{ textAlign: 'center', padding: '28px 16px' }}>
          <UsbOutlined style={{ fontSize: 52, color: '#1677ff', marginBottom: 12 }} />
          <Typography.Title level={4} style={{ margin: '0 0 8px' }}>
            {scene === 'provision'
              ? '连接 USB 数据线开始一键配机'
              : '连接 USB 数据线开启本地 WebADB 调试工具箱'}
          </Typography.Title>
          <Typography.Paragraph type="secondary" style={{ maxWidth: 600, margin: '0 auto 18px' }}>
            请开启手机「开发者选项 → USB 调试」，用数据线连接电脑后点击下方按钮，并在手机弹窗点击「一律允许」。连接后可在「USB 一键配机」与「USB 调试工具箱」之间无缝切换不断连。
          </Typography.Paragraph>
          <Space wrap size={10} style={{ justifyContent: 'center' }}>
            <Button
              type="primary"
              size="large"
              icon={<UsbOutlined />}
              loading={webAdb.connecting}
              onClick={webAdb.connect}
            >
              {webAdb.connecting ? '正在握手连接...' : '选择并连接 USB 手机'}
            </Button>
            {webAdb.connecting && (
              <Button
                size="large"
                danger
                icon={<CloseCircleOutlined />}
                onClick={webAdb.cancelConnect}
              >
                取消连接
              </Button>
            )}
          </Space>

          {webAdb.connecting && webAdb.stageHint && (
            <div
              style={{
                maxWidth: 640,
                margin: '16px auto 0',
                padding: '10px 14px',
                borderRadius: 8,
                background: webAdb.stage === 'waiting_auth' ? '#f0fdf4' : '#f8fafc',
                border: `1px solid ${webAdb.stage === 'waiting_auth' ? '#bbf7d0' : '#e2e8f0'}`,
                textAlign: 'left',
              }}
            >
              <Space align="start" size={8}>
                <Badge
                  status={webAdb.stage === 'waiting_auth' ? 'success' : 'processing'}
                  style={{ marginTop: 2 }}
                />
                <div style={{ fontSize: 13 }}>
                  <Tag
                    color={webAdb.stage === 'waiting_auth' ? 'green' : 'processing'}
                    style={{ marginInlineEnd: 6 }}
                  >
                    {webAdb.stage === 'selecting'
                      ? '选择设备'
                      : webAdb.stage === 'opening'
                      ? '打开接口'
                      : webAdb.stage === 'waiting_cnxn'
                      ? '等待 ADB 握手'
                      : webAdb.stage === 'waiting_auth'
                      ? '等待手机确认授权'
                      : '连接中'}
                  </Tag>
                  <span style={{ color: '#334155' }}>{webAdb.stageHint}</span>
                </div>
              </Space>
            </div>
          )}

          {webAdb.hyperOsChargeOnlyWarning && (
            <Alert
              type="warning"
              showIcon
              style={{ maxWidth: 640, margin: '14px auto 0', textAlign: 'left' }}
              message="HyperOS 3.0 / 小米手机超过 4 秒未响应 ADB 握手（3 步排查清单）"
              description={
                <div style={{ fontSize: 12, lineHeight: 1.7 }}>
                  <div>
                    <b>① 切换 USB 模式：</b>
                    解锁手机并下拉通知栏，将 USB 用途切换为<b>「传输文件 (MTP)」</b>
                    （或在开发者选项开启<b>「仅充电模式下允许 ADB 调试」</b>）。
                    <Typography.Text type="success">
                      后台正在每 2.5 秒自动重发握手，切换完成后会自动接通无需重选！
                    </Typography.Text>
                  </div>
                  <div>
                    <b>② 开启「USB 安装」：</b>
                    在开发者选项打开<b>「USB 安装」</b>，避免推送 Agent APK 被系统拦截。
                  </div>
                  <div>
                    <b>③ 开启「USB 调试（安全设置）」：</b>
                    在开发者选项打开<b>「USB 调试（安全设置）」</b>，允许自动授予无障碍与免弹窗投屏权限。
                  </div>
                </div>
              }
            />
          )}

          {webAdb.error && (
            <Alert
              type="error"
              showIcon
              style={{ maxWidth: 640, margin: '16px auto 0', textAlign: 'left' }}
              message={webAdb.error}
            />
          )}

          <div style={{ maxWidth: 640, margin: '18px auto 0', textAlign: 'left' }}>
            <Collapse
              ghost
              size="small"
              items={[
                {
                  key: 'hyperos-tips',
                  label: (
                    <Space size={6} style={{ fontSize: 12, color: '#475569' }}>
                      <InfoCircleOutlined style={{ color: '#1677ff' }} />
                      <span>小米 HyperOS / 国产手机配机提示（3 项必开开关与常见排查）</span>
                    </Space>
                  ),
                  children: (
                    <div
                      style={{
                        fontSize: 12,
                        color: '#475569',
                        lineHeight: 1.75,
                        background: '#f8fafc',
                        borderRadius: 8,
                        padding: '10px 12px',
                        border: '1px solid #e2e8f0',
                      }}
                    >
                      <div>
                        1. <b>仅充电默认丢包：</b>
                        HyperOS 插线默认「仅充电」，浏览器能选到设备但手机会静默丢弃握手，请下拉通知栏切为
                        <b>「传输文件 (MTP)」</b>或开启<b>「仅充电模式下允许 ADB 调试」</b>。
                      </div>
                      <div>
                        2. <b>APK 推送被拒：</b>
                        请在开发者选项同时打开<b>「USB 安装」</b>，弹窗时点击「继续安装」。
                      </div>
                      <div>
                        3. <b>自动赋权 / 无障碍受阻：</b>
                        请打开<b>「USB 调试（安全设置）」</b>；若本机运行了{' '}
                        <Typography.Text code>adb.exe</Typography.Text> 或手机助手，请先执行{' '}
                        <Typography.Text code>adb kill-server</Typography.Text> 释放端口占用。
                      </div>
                    </div>
                  ),
                },
              ]}
            />

            <div style={{ textAlign: 'center', marginTop: 6 }}>
              <Button
                type="link"
                size="small"
                icon={<QrcodeOutlined />}
                onClick={() => handleTabChange('bootstrap-apk')}
              >
                USB 数据线受限？先「预配置 APK 直装」上线，再通过无线调试二维码远程一键补权
              </Button>
            </div>
          </div>
        </div>
      ) : (
        <Space wrap style={{ width: '100%', justifyContent: 'space-between' }}>
          <Space wrap size={8}>
            <CheckCircleOutlined style={{ color: '#16a34a', fontSize: 18 }} />
            <span style={{ fontWeight: 500 }}>已通过 USB 连接设备：</span>
            <Tag color="blue" style={{ marginInlineEnd: 0 }}>
              {webAdb.deviceName}
            </Tag>
            <Tag className="pm-mono" style={{ marginInlineEnd: 0 }}>
              {webAdb.deviceSerial}
            </Tag>
            {usbDetectedInfo && (
              <OsBadge
                size="sm"
                osName={usbDetectedInfo.osName}
                osVersion={usbDetectedInfo.osVersion}
                osBuild={usbDetectedInfo.osBuild}
                androidVersion={usbDetectedInfo.androidVersion}
                sdkInt={usbDetectedInfo.sdkVersion ? Number(usbDetectedInfo.sdkVersion) : undefined}
              />
            )}
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              （与「{scene === 'provision' ? 'USB 调试工具箱' : 'USB 一键配机'}」共享当前连接）
            </Typography.Text>
          </Space>
          <Space wrap>
            <Button
              icon={scene === 'provision' ? <ToolOutlined /> : <RocketOutlined />}
              onClick={() =>
                handleTabChange(scene === 'provision' ? 'usb-tools' : 'usb-provision')
              }
            >
              {scene === 'provision' ? '前往调试工具箱' : '返回一键配机'}
            </Button>
            <Button danger icon={<DisconnectOutlined />} onClick={webAdb.disconnect}>
              断开 USB 连接
            </Button>
          </Space>
        </Space>
      )}
    </ProCard>
  );

  return (
    <PageContainer
      title="新机入库与企业模式配机中心"
      subTitle="拆分为 USB 一键配机、USB 调试工具箱、预配置 APK 直装、零接触企业二维码与注册口令管理五个独立工作区，宽屏操作更清晰"
    >
      <Tabs
        type="card"
        activeKey={activeTab}
        onChange={handleTabChange}
        items={[
          {
            key: 'usb-provision',
            label: (
              <Space size={6}>
                <RocketOutlined />
                <span>USB 一键配机</span>
                {webAdb.connected && <Badge status="success" />}
              </Space>
            ),
            children: (
              <div>
                {renderSharedUsbConnectionCard('provision')}
                {renderNetworkReachabilityBar('usb')}

                {webAdb.connected && webAdb.adb && (
                  <Row gutter={[20, 20]}>
                    <Col xs={24} xl={14}>
                      <ProCard
                        title={
                          <Space>
                            <RocketOutlined style={{ color: '#1677ff' }} />
                            <span>一键配机参数与自动化选项</span>
                          </Space>
                        }
                        bordered
                      >
                        <Form layout="vertical" size="middle">
                          <Row gutter={16}>
                            <Col xs={24} md={12}>
                              <Form.Item
                                label="服务端接入地址 (Agent 连接此地址)"
                                validateStatus={isLoopbackUrl(serverUrl) ? 'error' : undefined}
                                help={
                                  isLoopbackUrl(serverUrl)
                                    ? '手机 Agent 无法通过 localhost 连接电脑；浏览器可保持在 localhost 使用 WebADB，但此处请填写真实局域网 / 公网地址'
                                    : undefined
                                }
                              >
                                <Input
                                  value={serverUrl}
                                  onChange={(e) => setServerUrl(e.target.value)}
                                  placeholder="http://192.168.x.x:5000 或 https://pm.yourcompany.com"
                                />
                              </Form.Item>
                            </Col>
                            <Col xs={24} md={12}>
                              <Form.Item
                                label={
                                  <Space wrap size={4} style={{ width: '100%', justifyContent: 'space-between' }}>
                                    <span>首次注册口令 (Enrollment Token)</span>
                                    <Button
                                      type="link"
                                      size="small"
                                      icon={<PlusOutlined />}
                                      style={{ padding: 0, height: 'auto' }}
                                      onClick={() => setTokenModalOpen(true)}
                                    >
                                      新建口令
                                    </Button>
                                  </Space>
                                }
                              >
                                <Select
                                  showSearch
                                  value={selectedToken}
                                  onChange={setSelectedToken}
                                  placeholder="选择或搜索注册口令"
                                  options={tokens.map((t) => ({
                                    label: `${t.name} (${t.token})`,
                                    value: t.token,
                                  }))}
                                />
                              </Form.Item>
                            </Col>
                            <Col xs={24} md={12}>
                              <Form.Item label="入库分组">
                                <Select
                                  allowClear
                                  placeholder="可选（留空按口令默认分组）"
                                  value={usbGroupId}
                                  onChange={setUsbGroupId}
                                  options={groups.map((g) => ({ label: g.name, value: g.id }))}
                                />
                              </Form.Item>
                            </Col>
                            <Col xs={24} md={12}>
                              <Form.Item label="自定义设备名">
                                <Input
                                  placeholder="留空自动取品牌型号"
                                  value={usbDeviceName}
                                  onChange={(e) => setUsbDeviceName(e.target.value)}
                                />
                              </Form.Item>
                            </Col>
                            <Col span={24}>
                              <Form.Item
                                label={
                                  <Space wrap size={6} style={{ width: '100%', justifyContent: 'space-between' }}>
                                    <span>备用服务器地址（可选，多地址内网优先自动切换）</span>
                                    {accessibleUrlList.length > 1 && (
                                      <Button
                                        type="link"
                                        size="small"
                                        style={{ padding: 0, height: 'auto' }}
                                        onClick={() => {
                                          const others = accessibleUrlList.filter(
                                            (u) => u !== serverUrl.trim().replace(/\/+$/, ''),
                                          );
                                          if (others.length > 0) {
                                            setUsbBackupUrlsText(others.join('\n'));
                                          }
                                        }}
                                      >
                                        填入其他探测地址
                                      </Button>
                                    )}
                                  </Space>
                                }
                                validateStatus={usbBackupHasLoopback ? 'error' : undefined}
                                help={
                                  usbBackupHasLoopback
                                    ? '备用地址中包含 localhost / 127.0.0.1 回环地址，手机无法访问，请移除'
                                    : '每行或逗号分隔填入公网/内网备用地址（如 https://pm.yourcompany.com），将随广播一并写入 Agent'
                                }
                              >
                                <Input.TextArea
                                  rows={2}
                                  value={usbBackupUrlsText}
                                  onChange={(e) => setUsbBackupUrlsText(e.target.value)}
                                  placeholder="可选：留空仅使用上方主地址；填写后与主地址共同写入多服务器列表"
                                />
                              </Form.Item>
                            </Col>
                          </Row>

                          <div
                            style={{
                              background: '#f8fafc',
                              border: '1px solid #e2e8f0',
                              borderRadius: 10,
                              padding: '14px 16px',
                              marginBottom: 18,
                            }}
                          >
                            <div
                              style={{
                                fontSize: 13,
                                fontWeight: 600,
                                color: '#334155',
                                marginBottom: 10,
                              }}
                            >
                              自动化执行项
                            </div>
                            <Space direction="vertical" size={10} style={{ width: '100%' }}>
                              <div>
                                <Checkbox
                                  checked={installAgentApk}
                                  onChange={(e) => setInstallAgentApk(e.target.checked)}
                                >
                                  推送安装最新 Agent APK
                                  {activeRelease && (
                                    <Tag color="blue" style={{ marginLeft: 8 }}>
                                      v{activeRelease.versionName}
                                    </Tag>
                                  )}
                                </Checkbox>
                                {installAgentApk && (
                                  <div style={{ marginTop: 8, marginLeft: 24, maxWidth: 'calc(100% - 24px)' }}>
                                    <Upload
                                      accept=".apk"
                                      maxCount={1}
                                      beforeUpload={(f) => {
                                        setLocalApkFile(f);
                                        return false;
                                      }}
                                      onRemove={() => setLocalApkFile(null)}
                                    >
                                      <Button
                                        size="small"
                                        icon={<UploadOutlined />}
                                        style={{ maxWidth: '100%', display: 'inline-flex', alignItems: 'center' }}
                                      >
                                        <span
                                          title={
                                            localApkFile
                                              ? `使用本地 APK: ${localApkFile.name}`
                                              : undefined
                                          }
                                          style={{
                                            display: 'inline-block',
                                            maxWidth: 'min(360px, 68vw)',
                                            overflow: 'hidden',
                                            textOverflow: 'ellipsis',
                                            whiteSpace: 'nowrap',
                                          }}
                                        >
                                          {localApkFile
                                            ? `使用本地 APK: ${localApkFile.name}`
                                            : '可选：改用本地 APK 文件覆盖'}
                                        </span>
                                      </Button>
                                    </Upload>
                                  </div>
                                )}
                              </div>

                              <Checkbox
                                checked={enableEnterpriseMode}
                                onChange={(e) => setEnableEnterpriseMode(e.target.checked)}
                              >
                                <Space size={4}>
                                  <SafetyCertificateOutlined style={{ color: '#7c3aed' }} />
                                  <b>启用企业模式 (Device Owner)</b>
                                </Space>
                                <div style={{ fontSize: 12, color: '#64748b', marginLeft: 24 }}>
                                  仅新机/未登录系统账号手机可激活；解锁防卸载、真静默 OTA 与系统级合规管控
                                </div>
                              </Checkbox>

                              <Checkbox
                                checked={grantPermissions}
                                onChange={(e) => setGrantPermissions(e.target.checked)}
                              >
                                自动授予电话 / 定位 / 通知权限、电池白名单与防风控输入法自动切换权限
                              </Checkbox>

                              <Checkbox
                                checked={enableAccessibility}
                                onChange={(e) => setEnableAccessibility(e.target.checked)}
                              >
                                自动开启无障碍管控服务 (AgentAccessibilityService)
                              </Checkbox>

                              <Checkbox
                                checked={enableTcpip5555}
                                onChange={(e) => setEnableTcpip5555(e.target.checked)}
                              >
                                自动执行 adb tcpip 5555（启用远程 WebADB / Scrcpy）
                              </Checkbox>
                            </Space>
                          </div>

                          <Button
                            type="primary"
                            size="large"
                            block
                            icon={<RocketOutlined />}
                            loading={provisioning}
                            onClick={handleRunUsbProvision}
                          >
                            开始一键配机并同步入库
                          </Button>
                        </Form>
                      </ProCard>
                    </Col>

                    <Col xs={24} xl={10}>
                      <ProCard
                        title="执行进度与配机说明"
                        bordered
                        style={{ height: '100%' }}
                        extra={
                          stepLogs.length > 0 && !provisioning ? (
                            <Button size="small" type="link" onClick={() => setStepLogs([])}>
                              清空记录
                            </Button>
                          ) : null
                        }
                      >
                        {stepLogs.length > 0 ? (
                          <Timeline
                            items={stepLogs.map((l) => ({
                              color:
                                l.status === 'success'
                                  ? 'green'
                                  : l.status === 'error'
                                  ? 'red'
                                  : l.status === 'warning'
                                  ? 'orange'
                                  : 'blue',
                              children: (
                                <div style={{ fontSize: 13 }}>
                                  <b>{l.step}</b>
                                  <div style={{ color: '#64748b', fontSize: 12, marginTop: 2 }}>
                                    {l.detail}
                                  </div>
                                </div>
                              ),
                            }))}
                          />
                        ) : (
                          <div>
                            <Alert
                              type="info"
                              showIcon
                              style={{ marginBottom: 16 }}
                              message="等待执行一键配机"
                              description="确认左侧参数后点击「开始一键配机并同步入库」，此处将实时追踪每个步骤状态。"
                            />
                            <Steps
                              direction="vertical"
                              size="small"
                              current={-1}
                              items={[
                                { title: '1. 安装 Agent APK', description: '推送服务端生效版本或本地自定义包' },
                                { title: '2. 注入服务器与口令', description: '通过广播静默写入服务端地址与注册口令' },
                                { title: '3. 权限与保活配置', description: '自动授权运行时权限、无障碍与电池白名单' },
                                { title: '4. 可选激活 Device Owner', description: '开启企业专机防卸载与静默 OTA 能力' },
                                { title: '5. 采集硬件并入库', description: '自动提取 IMEI/SN/机型并同步到设备台账' },
                              ]}
                            />
                          </div>
                        )}
                      </ProCard>
                    </Col>
                  </Row>
                )}
              </div>
            ),
          },
          {
            key: 'usb-tools',
            label: (
              <Space size={6}>
                <ToolOutlined />
                <span>USB 调试工具箱</span>
                {webAdb.connected && <Badge status="success" />}
              </Space>
            ),
            children: (
              <div>
                {renderSharedUsbConnectionCard('tools')}

                {webAdb.connected && webAdb.adb && (
                  <ProCard title="本地 USB WebADB 全宽调试工具箱" bordered>
                    <Tabs
                      activeKey={usbToolTab}
                      onChange={setUsbToolTab}
                      destroyInactiveTabPane={false}
                      items={[
                        {
                          key: 'info',
                          label: (
                            <Space size={4}>
                              <InfoCircleOutlined />
                              <span>硬件与 Agent 信息</span>
                            </Space>
                          ),
                          children: (
                            <DeviceInfoView
                              adb={webAdb.adb}
                              onInfoLoaded={(info) => setUsbDetectedInfo(info)}
                              onSyncToServer={async (info) => {
                                await syncDeviceFromUsb({
                                  deviceUuid: info.deviceUUID,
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
                              }}
                            />
                          ),
                        },
                        {
                          key: 'scrcpy',
                          label: (
                            <Space size={4}>
                              <DesktopOutlined />
                              <span>Scrcpy 投屏</span>
                            </Space>
                          ),
                          children: (
                            <ScrcpyView
                              adb={webAdb.adb}
                              deviceName={webAdb.deviceName || webAdb.deviceSerial || 'usb_device'}
                              onNavigateToPackage={(pkg) => {
                                setUsbAppFilterPkg(pkg);
                                setUsbToolTab('apps');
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
                              adb={webAdb.adb}
                              initialFilterPackage={usbAppFilterPkg}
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
                              adb={webAdb.adb}
                              isRemote={false}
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
                          children: <FileManagerView adb={webAdb.adb} />,
                        },
                        {
                          key: 'apk',
                          label: (
                            <Space size={4}>
                              <UploadOutlined />
                              <span>安装 APK</span>
                            </Space>
                          ),
                          children: <ApkInstallView adb={webAdb.adb} />,
                        },
                        {
                          key: 'shell',
                          label: (
                            <Space size={4}>
                              <CodeOutlined />
                              <span>Shell 终端</span>
                            </Space>
                          ),
                          children: <ShellView adb={webAdb.adb} />,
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
                              adb={webAdb.adb}
                              deviceName={webAdb.deviceName || webAdb.deviceSerial || 'usb_device'}
                            />
                          ),
                        },
                        {
                          key: 'screenshot',
                          label: (
                            <Space size={4}>
                              <CameraOutlined />
                              <span>截屏</span>
                            </Space>
                          ),
                          children: <ScreenshotView adb={webAdb.adb} />,
                        },
                      ]}
                    />
                  </ProCard>
                )}
              </div>
            ),
          },
          {
            key: 'bootstrap-apk',
            label: (
              <Space size={6}>
                <AndroidOutlined />
                <span>预配置 APK 直装</span>
              </Space>
            ),
            children: <BootstrapApkPanel />,
          },
          {
            key: 'qr',
            label: (
              <Space size={6}>
                <QrcodeOutlined />
                <span>零接触企业二维码</span>
              </Space>
            ),
            children: (
              <Row gutter={[20, 20]}>
                <Col span={24}>
                  <ProCard bordered bodyStyle={{ paddingBlock: 12 }}>
                    <Steps
                      size="small"
                      responsive={false}
                      direction={viewportWidth < 800 ? 'vertical' : 'horizontal'}
                      current={3}
                      items={[
                        { title: '1. 新机开机欢迎页', description: '在语言选择界面空白处连续快速点击 6 下' },
                        { title: '2. 扫码自动连 WiFi', description: '唤起系统扫码器后扫描下方企业配机二维码' },
                        { title: '3. 自动装包激活 DO', description: '自动下载 Agent、激活 Device Owner 并绑定入库' },
                      ]}
                    />
                  </ProCard>
                </Col>

                <Col span={24}>{renderNetworkReachabilityBar('qr')}</Col>

                <Col xs={24} xl={14}>
                  <ProCard title="Android Enterprise 零接触配机参数" bordered>
                    {/* 当前企业统一签名 SIGNATURE_CHECKSUM 就绪状态条 */}
                    <div
                      style={{
                        background: activeReleaseSigMatched ? '#f0fdf4' : '#fffbeb',
                        border: `1px solid ${activeReleaseSigMatched ? '#bbf7d0' : '#fde68a'}`,
                        borderRadius: 10,
                        padding: '10px 14px',
                        marginBottom: 16,
                      }}
                    >
                      <Space wrap style={{ width: '100%', justifyContent: 'space-between' }} size={8}>
                        <Space wrap size={6}>
                          <SafetyCertificateOutlined
                            style={{
                              color: activeReleaseSigMatched ? '#16a34a' : '#d97706',
                              fontSize: 16,
                            }}
                          />
                          <Typography.Text strong style={{ fontSize: 13 }}>
                            企业统一签名 SIGNATURE_CHECKSUM 状态：
                          </Typography.Text>
                          {activeReleaseSigMatched ? (
                            <Tag color="success" style={{ marginInlineEnd: 0 }}>
                              已就绪 · v{activeRelease?.versionName} 签名一致
                            </Tag>
                          ) : keystore?.configured && activeRelease ? (
                            <Tag color="warning" style={{ marginInlineEnd: 0 }}>
                              当前生效包 v{activeRelease.versionName} 与企业密钥不一致
                            </Tag>
                          ) : keystore?.configured ? (
                            <Tag color="blue" style={{ marginInlineEnd: 0 }}>
                              密钥已托管 · 尚未同步生效 Agent APK
                            </Tag>
                          ) : (
                            <Tag color="warning" style={{ marginInlineEnd: 0 }}>
                              企业签名尚未就绪
                            </Tag>
                          )}
                        </Space>
                        {!activeReleaseSigMatched && (
                          <Button
                            type="link"
                            size="small"
                            style={{ padding: 0, height: 'auto' }}
                            onClick={() => history.push('/ota/releases')}
                          >
                            前往 OTA 版本中心重签 →
                          </Button>
                        )}
                      </Space>
                      {(keystore?.signatureChecksum || activeRelease?.signatureChecksum) && (
                        <div style={{ marginTop: 6, fontSize: 12, color: '#475569' }}>
                          当前指纹：
                          <Typography.Text
                            copyable
                            code
                            className="pm-mono"
                            style={{ fontSize: 11, wordBreak: 'break-all' }}
                          >
                            {keystore?.signatureChecksum || activeRelease?.signatureChecksum}
                          </Typography.Text>
                        </div>
                      )}
                    </div>

                    <Form
                      form={qrForm}
                      layout="vertical"
                      initialValues={{
                        ...(preferredServerUrl ? { serverUrl: preferredServerUrl } : {}),
                        wifiSecurityType: 'WPA',
                        downloadSource: 'auto',
                      }}
                      onFinish={handleGenerateQr}
                    >
                      <Row gutter={16}>
                        <Col xs={24} md={12}>
                          <Form.Item
                            name="serverUrl"
                            label="服务端公网 / 局域网地址"
                            rules={[{ required: true, message: '请输入服务端地址' }]}
                            validateStatus={isLoopbackUrl(qrServerUrl) ? 'error' : undefined}
                            help={
                              isLoopbackUrl(qrServerUrl)
                                ? '禁止填写 localhost / 127.0.0.1，新机扫码后将无法下载 Agent 或注册上线'
                                : undefined
                            }
                          >
                            <Input placeholder="http://192.168.x.x:5000 或 https://pm.company.com" />
                          </Form.Item>
                        </Col>
                        <Col xs={24} md={12}>
                          <Form.Item
                            name="enrollmentToken"
                            label={
                              <Space wrap size={4} style={{ width: '100%', justifyContent: 'space-between' }}>
                                <span>绑定注册口令</span>
                                <Button
                                  type="link"
                                  size="small"
                                  icon={<PlusOutlined />}
                                  style={{ padding: 0, height: 'auto' }}
                                  onClick={() => setTokenModalOpen(true)}
                                >
                                  新建口令
                                </Button>
                              </Space>
                            }
                            rules={[{ required: true, message: '请选择注册口令' }]}
                          >
                            <Select
                              showSearch
                              placeholder="选择注册口令"
                              options={tokens.map((t) => ({
                                label: `${t.name} (${t.token})`,
                                value: t.token,
                              }))}
                            />
                          </Form.Item>
                        </Col>
                        <Col xs={24} md={12}>
                          <Form.Item name="groupId" label="目标设备分组">
                            <Select
                              allowClear
                              placeholder="按口令默认分组"
                              options={groups.map((g) => ({ label: g.name, value: g.id }))}
                            />
                          </Form.Item>
                        </Col>
                        <Col xs={24} md={12}>
                          <Form.Item name="wifiSecurityType" label="WiFi 加密方式">
                            <Select
                              options={[
                                { label: 'WPA / WPA2 / WPA3', value: 'WPA' },
                                { label: 'WEP', value: 'WEP' },
                                { label: '开放无密码 (NONE)', value: 'NONE' },
                              ]}
                            />
                          </Form.Item>
                        </Col>
                        <Col xs={24} md={12}>
                          <Form.Item name="wifiSsid" label="配机 WiFi 名称 (SSID)">
                            <Input placeholder="例如: Company-Ops-5G" />
                          </Form.Item>
                        </Col>
                        <Col xs={24} md={12}>
                          <Form.Item name="wifiPassword" label="WiFi 密码">
                            <Input.Password placeholder="可选（开放网络留空）" />
                          </Form.Item>
                        </Col>
                        <Col span={24}>
                          <Form.Item
                            name="backupServerUrls"
                            label={
                              <Space wrap size={6} style={{ width: '100%', justifyContent: 'space-between' }}>
                                <span>备用服务器地址（可选，写入企业二维码实现内外网切换）</span>
                                {accessibleUrlList.length > 1 && (
                                  <Button
                                    type="link"
                                    size="small"
                                    style={{ padding: 0, height: 'auto' }}
                                    onClick={() => {
                                      const primary = (qrForm.getFieldValue('serverUrl') || '')
                                        .trim()
                                        .replace(/\/+$/, '');
                                      const others = accessibleUrlList.filter((u) => u !== primary);
                                      if (others.length > 0) {
                                        qrForm.setFieldValue('backupServerUrls', others.join('\n'));
                                      }
                                    }}
                                  >
                                    填入其他探测地址
                                  </Button>
                                )}
                              </Space>
                            }
                            validateStatus={qrBackupHasLoopback ? 'error' : undefined}
                            help={
                              qrBackupHasLoopback
                                ? '备用地址中包含 localhost / 127.0.0.1 回环地址，手机无法访问，请移除'
                                : '每行或逗号分隔填入公网/内网备用地址，与主地址一起注入 PROVISIONING_ADMIN_EXTRAS_BUNDLE 的 serverUrls'
                            }
                          >
                            <Input.TextArea
                              rows={2}
                              placeholder="可选：如 https://pm.yourcompany.com（留空仅下发上方主地址）"
                            />
                          </Form.Item>
                        </Col>
                        <Col span={24}>
                          <Form.Item
                            name="downloadSource"
                            label={
                              <Space size={6}>
                                <CloudOutlined style={{ color: '#0284c7' }} />
                                <span>APK 下载源策略</span>
                                {cloudReadyForQr ? (
                                  <Tag color="green" style={{ marginInlineEnd: 0 }}>
                                    云存储 OSS/R2 已就绪
                                  </Tag>
                                ) : (
                                  <Tag style={{ marginInlineEnd: 0 }}>
                                    当前未同步云存储（自动回退本地直连）
                                  </Tag>
                                )}
                              </Space>
                            }
                          >
                            <Radio.Group style={{ width: '100%' }}>
                              <Space direction="vertical" size={8} style={{ width: '100%' }}>
                                <Radio value="auto">
                                  <b>自动优选 OSS/R2 云存储加速</b>
                                  <Typography.Text type="secondary" style={{ fontSize: 12, marginLeft: 8 }}>
                                    已同步云端时走高速 CDN/预签名下载，否则自动回退服务端直连
                                  </Typography.Text>
                                </Radio>
                                <Radio value="local">
                                  <b>强制使用本地服务端直连（内网推荐）</b>
                                  <Typography.Text type="secondary" style={{ fontSize: 12, marginLeft: 8 }}>
                                    无外网或纯局域网配机室推荐，直接从当前服务器拉取重签包
                                  </Typography.Text>
                                </Radio>
                              </Space>
                            </Radio.Group>
                          </Form.Item>
                        </Col>
                      </Row>

                      <Collapse
                        size="small"
                        style={{ marginBottom: 18, background: '#f8fafc' }}
                        items={[
                          {
                            key: 'advanced',
                            label: '高级覆写选项（签名校验值 / 自定义 APK 下载地址，通常留空自动读取）',
                            children: (
                              <Row gutter={16}>
                                <Col xs={24} md={12}>
                                  <Form.Item
                                    name="signatureChecksum"
                                    label="APK 签名校验值 (SIGNATURE_CHECKSUM)"
                                    tooltip="留空则自动读取当前生效 APK 的签名校验值；可通过 scripts/generate-keystore 获取"
                                    style={{ marginBottom: 0 }}
                                  >
                                    <Input
                                      className="pm-mono"
                                      placeholder="URL-safe Base64 SHA-256（可选覆盖）"
                                    />
                                  </Form.Item>
                                </Col>
                                <Col xs={24} md={12}>
                                  <Form.Item
                                    name="downloadUrl"
                                    label="自定义 APK 下载地址"
                                    tooltip="留空则自动使用服务端当前 stable 生效版本下载链接"
                                    style={{ marginBottom: 0 }}
                                  >
                                    <Input placeholder="留空自动使用 /api/v1/agent/apk-download/:id" />
                                  </Form.Item>
                                </Col>
                              </Row>
                            ),
                          },
                        ]}
                      />

                      <Button
                        type="primary"
                        size="large"
                        htmlType="submit"
                        icon={<QrcodeOutlined />}
                        loading={qrLoading}
                        block
                      >
                        生成 Android Enterprise 配机二维码
                      </Button>
                    </Form>
                  </ProCard>
                </Col>

                <Col xs={24} xl={10}>
                  <ProCard title="扫码配机预览" bordered style={{ height: '100%' }}>
                    {qrResult ? (
                      <div style={{ textAlign: 'center' }}>
                        <div
                          style={{
                            display: 'inline-block',
                            maxWidth: '100%',
                            padding: 20,
                            background: '#fff',
                            border: '1px solid #e2e8f0',
                            borderRadius: 14,
                            boxShadow: '0 6px 20px rgba(15, 23, 42, 0.06)',
                          }}
                        >
                          <QRCodeSVG
                            value={qrResult.qrJson}
                            size={252}
                            level="M"
                            style={{ maxWidth: '100%', height: 'auto', display: 'block' }}
                          />
                        </div>
                        <div style={{ marginTop: 14 }}>
                          <Alert
                            type="success"
                            showIcon
                            message="新机或恢复出厂设置后，在语言选择欢迎界面空白处连续点击 6 次即可唤起扫码器！"
                          />
                        </div>
                        <div
                          style={{
                            marginTop: 12,
                            textAlign: 'left',
                            background: '#f8fafc',
                            border: '1px solid #e2e8f0',
                            borderRadius: 8,
                            padding: '10px 12px',
                            fontSize: 12,
                          }}
                        >
                          <Space wrap size={6} style={{ marginBottom: 6 }}>
                            <Typography.Text strong>实际生效下载源：</Typography.Text>
                            {qrResult.downloadSourceUsed === 'cloud' ? (
                              <Tag color="green" icon={<CloudOutlined />} style={{ marginInlineEnd: 0 }}>
                                OSS/R2 云存储加速
                              </Tag>
                            ) : qrResult.downloadSourceUsed === 'custom' ? (
                              <Tag color="purple" style={{ marginInlineEnd: 0 }}>
                                自定义外部链接
                              </Tag>
                            ) : (
                              <Tag color="blue" style={{ marginInlineEnd: 0 }}>
                                本地服务端直连
                              </Tag>
                            )}
                            {qrResult.signatureMatched === true ? (
                              <Tag
                                color="success"
                                icon={<SafetyCertificateOutlined />}
                                style={{ marginInlineEnd: 0 }}
                              >
                                企业签名校验一致
                              </Tag>
                            ) : qrResult.signatureMatched === false ? (
                              <Tag color="warning" style={{ marginInlineEnd: 0 }}>
                                签名与托管密钥不一致
                              </Tag>
                            ) : null}
                          </Space>
                          {qrResult.downloadUrl && (
                            <div style={{ marginBottom: 4 }}>
                              <span style={{ color: '#64748b' }}>二维码内 APK 地址：</span>
                              <Typography.Text
                                copyable
                                code
                                className="pm-mono"
                                style={{ fontSize: 11, wordBreak: 'break-all' }}
                              >
                                {qrResult.downloadUrl}
                              </Typography.Text>
                            </div>
                          )}
                          {qrResult.cloudDownloadUrl &&
                            qrResult.cloudDownloadUrl !== qrResult.downloadUrl && (
                              <div style={{ marginBottom: 4 }}>
                                <span style={{ color: '#64748b' }}>可用云端加速地址：</span>
                                <Typography.Text
                                  copyable
                                  code
                                  className="pm-mono"
                                  style={{ fontSize: 11, wordBreak: 'break-all' }}
                                >
                                  {qrResult.cloudDownloadUrl}
                                </Typography.Text>
                              </div>
                            )}
                          {qrResult.localDownloadUrl &&
                            qrResult.localDownloadUrl !== qrResult.downloadUrl && (
                              <div style={{ marginBottom: 4 }}>
                                <span style={{ color: '#64748b' }}>内网本地兜底地址：</span>
                                <Typography.Text
                                  copyable
                                  code
                                  className="pm-mono"
                                  style={{ fontSize: 11, wordBreak: 'break-all' }}
                                >
                                  {qrResult.localDownloadUrl}
                                </Typography.Text>
                              </div>
                            )}
                          {qrResult.signatureChecksum && (
                            <div>
                              <span style={{ color: '#64748b' }}>SIGNATURE_CHECKSUM：</span>
                              <Typography.Text
                                copyable
                                code
                                className="pm-mono"
                                style={{ fontSize: 11, wordBreak: 'break-all' }}
                              >
                                {qrResult.signatureChecksum}
                              </Typography.Text>
                            </div>
                          )}
                        </div>
                        <Divider style={{ margin: '14px 0 10px' }} />
                        <div style={{ textAlign: 'left' }}>
                          <Space style={{ marginBottom: 6, width: '100%', justifyContent: 'space-between' }}>
                            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                              Provisioning Payload JSON
                            </Typography.Text>
                            <Button
                              size="small"
                              icon={<CopyOutlined />}
                              onClick={() => copyText(qrResult.qrJson, '已复制配机 JSON')}
                            >
                              复制 JSON
                            </Button>
                          </Space>
                          <pre
                            className="pm-mono"
                            style={{
                              background: '#f8fafc',
                              border: '1px solid #e2e8f0',
                              padding: 10,
                              borderRadius: 8,
                              fontSize: 11,
                              maxHeight: 160,
                              overflow: 'auto',
                              margin: 0,
                            }}
                          >
                            {qrResult.qrJson}
                          </pre>
                        </div>
                      </div>
                    ) : (
                      <div style={{ textAlign: 'center', padding: '80px 24px', color: '#94a3b8' }}>
                        <QrcodeOutlined style={{ fontSize: 52, marginBottom: 14 }} />
                        <div>在左侧填写 WiFi 与注册口令后点击生成标准企业配机二维码</div>
                      </div>
                    )}
                  </ProCard>
                </Col>
              </Row>
            ),
          },
          {
            key: 'tokens',
            label: (
              <Space size={6}>
                <KeyOutlined />
                <span>注册口令管理</span>
                <Tag color="blue" style={{ marginInlineEnd: 0, fontSize: 11, lineHeight: '16px' }}>
                  {enabledTokenCount}
                </Tag>
              </Space>
            ),
            children: (
              <ProTable<API.EnrollmentToken>
                headerTitle="首次接入注册口令管理 (Enrollment Tokens)"
                actionRef={tokenActionRef}
                rowKey="id"
                search={false}
                tableLayout="fixed"
                scroll={{ x: 900 }}
                toolBarRender={() => [
                  <Button
                    key="new"
                    type="primary"
                    icon={<PlusOutlined />}
                    onClick={() => setTokenModalOpen(true)}
                  >
                    新建注册口令
                  </Button>,
                ]}
                request={async () => {
                  const list = await listEnrollmentTokens();
                  const arr = Array.isArray(list) ? list : [];
                  setTokens(arr);
                  return { data: arr, success: true };
                }}
                columns={tokenColumns}
                pagination={false}
              />
            ),
          },
        ]}
      />

      <ModalForm
        title="新建首次接入注册口令"
        open={tokenModalOpen}
        onOpenChange={setTokenModalOpen}
        width="min(520px, 94vw)"
        modalProps={{ destroyOnClose: true, centered: true }}
        initialValues={{ maxUses: 100, enabled: true }}
        onFinish={async (values) => {
          const created = await createEnrollmentToken(values);
          message.success('注册口令已创建');
          setTokenModalOpen(false);
          tokenActionRef.current?.reload();
          await loadMeta();
          if (created?.token) {
            if (activeTab === 'usb-provision' || !selectedToken) {
              setSelectedToken(created.token);
            }
            if (activeTab === 'qr' || !qrForm.getFieldValue('enrollmentToken')) {
              qrForm.setFieldValue('enrollmentToken', created.token);
            }
          }
          return true;
        }}
      >
        <ProFormText
          name="name"
          label="口令名称"
          rules={[{ required: true }]}
          placeholder="如：华东直播组新机入库口令"
        />
        <ProFormSelect
          name="groupId"
          label="默认绑定分组"
          options={groups.map((g) => ({ label: g.name, value: g.id }))}
        />
        <ProFormDigit name="maxUses" label="最大可用次数 (0 为不限)" min={0} />
        <ProFormSwitch name="enabled" label="立即启用" />
        <ProFormText name="remark" label="备注" />
      </ModalForm>

      <PhoneProbeModal
        open={probeModalOpen}
        onClose={() => setProbeModalOpen(false)}
        accessibleUrls={netSummary?.accessibleUrls || []}
        defaultUrl={probeTargetUrl || netSummary?.recommendedUrl}
        firewallStatus={netSummary?.firewall?.overallStatus}
      />
    </PageContainer>
  );
};

export default ProvisionPage;
