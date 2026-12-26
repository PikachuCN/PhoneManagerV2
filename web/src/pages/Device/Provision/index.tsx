import {
  CameraOutlined,
  CheckCircleOutlined,
  CodeOutlined,
  CopyOutlined,
  DeleteOutlined,
  DesktopOutlined,
  DisconnectOutlined,
  FolderOpenOutlined,
  PlusOutlined,
  QrcodeOutlined,
  RocketOutlined,
  SafetyCertificateOutlined,
  UploadOutlined,
  UsbOutlined,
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
import {
  Alert,
  Button,
  Checkbox,
  Col,
  Divider,
  Form,
  Input,
  Popconfirm,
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
import React, { useEffect, useRef, useState } from 'react';
import ApkInstallView from '@/components/WebAdb/ApkInstallView';
import DeviceInfoView from '@/components/WebAdb/DeviceInfoView';
import FileManagerView from '@/components/WebAdb/FileManagerView';
import ScrcpyView from '@/components/WebAdb/ScrcpyView';
import ScreenshotView from '@/components/WebAdb/ScreenshotView';
import ShellView from '@/components/WebAdb/ShellView';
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
import { listApkReleases } from '@/services/ota';
import { copyText, formatTime } from '@/utils/format';
import { runUsbProvisionWorkflow, type ProvisionStepLog } from '@/utils/webadb/provisioner';

const ProvisionPage: React.FC = () => {
  const webAdb = useWebAdb();
  const tokenActionRef = useRef<ActionType>();
  const [groups, setGroups] = useState<API.DeviceGroup[]>([]);
  const [tokens, setTokens] = useState<API.EnrollmentToken[]>([]);
  const [releases, setReleases] = useState<API.ApkRelease[]>([]);

  // USB 配机配置
  const [serverUrl, setServerUrl] = useState(
    typeof window !== 'undefined' ? window.location.origin : 'http://127.0.0.1:5000',
  );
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

  // 企业二维码生成器状态
  const [qrForm] = Form.useForm();
  const [qrLoading, setQrLoading] = useState(false);
  const [qrResult, setQrResult] = useState<API.EnterpriseQrResult | null>(null);

  // 注册口令弹窗
  const [tokenModalOpen, setTokenModalOpen] = useState(false);

  const loadMeta = async () => {
    const [gList, tList, rList] = await Promise.all([
      listDeviceGroups().catch(() => []),
      listEnrollmentTokens().catch(() => []),
      listApkReleases().catch(() => []),
    ]);
    const gArr = Array.isArray(gList) ? gList : [];
    const tArr = Array.isArray(tList) ? tList : [];
    const rArr = Array.isArray(rList) ? rList : [];
    setGroups(gArr);
    setTokens(tArr);
    setReleases(rArr);
    if (!selectedToken && tArr.length > 0) {
      const active = tArr.find((t) => t.enabled) || tArr[0];
      setSelectedToken(active.token);
      qrForm.setFieldsValue({
        serverUrl: window.location.origin,
        enrollmentToken: active.token,
        wifiSecurityType: 'WPA',
      });
    }
  };

  useEffect(() => {
    loadMeta();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const activeRelease = releases.find((r) => r.isActive && r.channel === 'stable') || releases[0];

  const handleRunUsbProvision = async () => {
    if (!webAdb.adb) {
      message.warning('请先通过 WebUSB 连接安卓手机');
      return;
    }
    if (!serverUrl.trim() || !selectedToken.trim()) {
      message.warning('请填写服务端地址与注册口令');
      return;
    }
    setProvisioning(true);
    setStepLogs([]);
    try {
      await runUsbProvisionWorkflow(
        webAdb.adb,
        {
          serverUrl: serverUrl.trim(),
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
    setQrLoading(true);
    try {
      const res = await generateEnterpriseQr({
        serverUrl: values.serverUrl,
        enrollmentToken: values.enrollmentToken,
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
    { title: '名称', dataIndex: 'name', width: 150 },
    {
      title: '注册口令 (Token)',
      dataIndex: 'token',
      render: (_, r) => (
        <Space size={4}>
          <Typography.Text code>{r.token}</Typography.Text>
          <Button type="link" size="small" icon={<CopyOutlined />} onClick={() => copyText(r.token)} />
        </Space>
      ),
    },
    {
      title: '默认分组',
      dataIndex: 'groupName',
      width: 120,
      render: (_, r) => (r.groupName ? <Tag color="blue">{r.groupName}</Tag> : '不指定'),
    },
    {
      title: '已用 / 限额',
      width: 110,
      render: (_, r) => `${r.usedCount} / ${r.maxUses > 0 ? r.maxUses : '不限'}`,
    },
    {
      title: '状态',
      dataIndex: 'enabled',
      width: 90,
      render: (_, r) => (r.enabled ? <Tag color="green">启用</Tag> : <Tag>停用</Tag>),
    },
    {
      title: '过期时间',
      dataIndex: 'expiresAt',
      width: 165,
      render: (_, r) => (r.expiresAt ? formatTime(r.expiresAt) : '永久有效'),
    },
    {
      title: '操作',
      valueType: 'option',
      width: 130,
      render: (_, r) => [
        <Button
          key="toggle"
          type="link"
          size="small"
          onClick={async () => {
            await updateEnrollmentToken(r.id, { enabled: !r.enabled });
            message.success(r.enabled ? '已停用口令' : '已启用口令');
            tokenActionRef.current?.reload();
            loadMeta();
          }}
        >
          {r.enabled ? '停用' : '启用'}
        </Button>,
        <Popconfirm
          key="del"
          title="确认删除该注册口令？"
          onConfirm={async () => {
            await deleteEnrollmentToken(r.id);
            message.success('已删除');
            tokenActionRef.current?.reload();
            loadMeta();
          }}
        >
          <Button type="link" size="small" danger icon={<DeleteOutlined />}>
            删除
          </Button>
        </Popconfirm>,
      ],
    },
  ];

  return (
    <PageContainer
      title="新机入库与企业模式配机中心"
      subTitle="支持数据线 USB WebADB 一键配机（可选开启 Device Owner）与新购手机开箱零接触二维码配机双通道"
    >
      <Tabs
        type="card"
        defaultActiveKey="usb"
        items={[
          {
            key: 'usb',
            label: (
              <Space size={6}>
                <UsbOutlined />
                <span>数据线 USB WebADB 一键配机工作台</span>
              </Space>
            ),
            children: (
              <Row gutter={[16, 16]}>
                <Col span={24}>
                  <ProCard bordered>
                    {!webAdb.supported || !webAdb.secure ? (
                      <Result
                        status="warning"
                        title={!webAdb.supported ? '浏览器不支持 WebUSB' : '需要 HTTPS 或 localhost 环境'}
                        subTitle="请使用 Chrome / Edge 浏览器通过 HTTPS 或 localhost 打开管理后台以启用 USB WebADB 配机。"
                      />
                    ) : !webAdb.connected ? (
                      <div style={{ textAlign: 'center', padding: '28px 16px' }}>
                        <UsbOutlined style={{ fontSize: 52, color: '#1677ff', marginBottom: 12 }} />
                        <Typography.Title level={4} style={{ margin: '0 0 8px' }}>
                          连接 USB 数据线开始一键配机
                        </Typography.Title>
                        <Typography.Paragraph type="secondary">
                          请开启手机「开发者选项 → USB 调试」，用数据线连接电脑后点击下方按钮，并在手机弹窗点击「一律允许」。
                        </Typography.Paragraph>
                        <Button
                          type="primary"
                          size="large"
                          icon={<UsbOutlined />}
                          loading={webAdb.connecting}
                          onClick={webAdb.connect}
                        >
                          选择并连接 USB 手机
                        </Button>
                        {webAdb.error && (
                          <Alert
                            type="error"
                            showIcon
                            style={{ maxWidth: 520, margin: '16px auto 0', textAlign: 'left' }}
                            message={webAdb.error}
                          />
                        )}
                      </div>
                    ) : (
                      <Space wrap style={{ width: '100%', justifyContent: 'space-between' }}>
                        <Space>
                          <CheckCircleOutlined style={{ color: '#16a34a', fontSize: 18 }} />
                          <span>已通过 USB 连接设备:</span>
                          <Tag color="blue">{webAdb.deviceName}</Tag>
                          <Tag className="pm-mono">{webAdb.deviceSerial}</Tag>
                        </Space>
                        <Button danger icon={<DisconnectOutlined />} onClick={webAdb.disconnect}>
                          断开 USB 连接
                        </Button>
                      </Space>
                    )}
                  </ProCard>
                </Col>

                {webAdb.connected && webAdb.adb && (
                  <>
                    <Col xs={24} lg={10}>
                      <ProCard
                        title={
                          <Space>
                            <RocketOutlined style={{ color: '#1677ff' }} />
                            <span>一键配机参数与执行</span>
                          </Space>
                        }
                        bordered
                      >
                        <Form layout="vertical" size="middle">
                          <Form.Item label="服务端接入地址 (Agent 连接此地址)">
                            <Input
                              value={serverUrl}
                              onChange={(e) => setServerUrl(e.target.value)}
                              placeholder="https://pm.yourcompany.com"
                            />
                          </Form.Item>
                          <Form.Item label="首次注册口令 (Enrollment Token)">
                            <Select
                              showSearch
                              value={selectedToken}
                              onChange={setSelectedToken}
                              placeholder="选择或输入注册口令"
                              options={tokens.map((t) => ({
                                label: `${t.name} (${t.token})`,
                                value: t.token,
                              }))}
                            />
                          </Form.Item>
                          <Row gutter={12}>
                            <Col span={12}>
                              <Form.Item label="入库分组">
                                <Select
                                  allowClear
                                  placeholder="可选"
                                  value={usbGroupId}
                                  onChange={setUsbGroupId}
                                  options={groups.map((g) => ({ label: g.name, value: g.id }))}
                                />
                              </Form.Item>
                            </Col>
                            <Col span={12}>
                              <Form.Item label="自定义设备名">
                                <Input
                                  placeholder="留空自动取品牌型号"
                                  value={usbDeviceName}
                                  onChange={(e) => setUsbDeviceName(e.target.value)}
                                />
                              </Form.Item>
                            </Col>
                          </Row>

                          <Divider style={{ margin: '8px 0 12px' }} />

                          <Space direction="vertical" size={8} style={{ width: '100%', marginBottom: 14 }}>
                            <Checkbox
                              checked={installAgentApk}
                              onChange={(e) => setInstallAgentApk(e.target.checked)}
                            >
                              推送安装最新 Agent APK
                              {activeRelease && (
                                <Tag color="blue" style={{ marginLeft: 6 }}>
                                  v{activeRelease.versionName}
                                </Tag>
                              )}
                            </Checkbox>
                            {installAgentApk && (
                              <Upload
                                accept=".apk"
                                maxCount={1}
                                beforeUpload={(f) => {
                                  setLocalApkFile(f);
                                  return false;
                                }}
                                onRemove={() => setLocalApkFile(null)}
                              >
                                <Button size="small" icon={<UploadOutlined />}>
                                  {localApkFile
                                    ? `使用本地 APK: ${localApkFile.name}`
                                    : '可选：改用本地 APK 文件'}
                                </Button>
                              </Upload>
                            )}
                            <Checkbox
                              checked={enableEnterpriseMode}
                              onChange={(e) => setEnableEnterpriseMode(e.target.checked)}
                            >
                              <Space size={4}>
                                <SafetyCertificateOutlined style={{ color: '#7c3aed' }} />
                                <b>启用企业模式 (Device Owner)</b>
                              </Space>
                              <div style={{ fontSize: 12, color: '#64748b', marginLeft: 24 }}>
                                仅新机/未登录账号手机可激活；解锁防卸载、真静默 OTA 与系统级合规管控
                              </div>
                            </Checkbox>
                            <Checkbox
                              checked={grantPermissions}
                              onChange={(e) => setGrantPermissions(e.target.checked)}
                            >
                              自动授予电话/定位/通知权限并加入电池优化白名单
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

                        {stepLogs.length > 0 && (
                          <div style={{ marginTop: 18 }}>
                            <Divider orientation="left" plain>
                              执行进度
                            </Divider>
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
                                  <div style={{ fontSize: 12 }}>
                                    <b>{l.step}</b>
                                    <div style={{ color: '#64748b' }}>{l.detail}</div>
                                  </div>
                                ),
                              }))}
                            />
                          </div>
                        )}
                      </ProCard>
                    </Col>

                    <Col xs={24} lg={14}>
                      <ProCard title="本地 USB WebADB 调试工具箱" bordered>
                        <Tabs
                          defaultActiveKey="info"
                          items={[
                            {
                              key: 'info',
                              label: '硬件与 Agent 信息',
                              children: (
                                <DeviceInfoView
                                  adb={webAdb.adb}
                                  onSyncToServer={async (info) => {
                                    await syncDeviceFromUsb({
                                      deviceUuid: info.deviceUUID,
                                      brand: info.brand,
                                      manufacturer: info.manufacturer,
                                      model: info.model,
                                      cpuModel: info.cpuInfo,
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
                              children: <ScrcpyView adb={webAdb.adb} />,
                            },
                            {
                              key: 'shell',
                              label: (
                                <Space size={4}>
                                  <CodeOutlined />
                                  <span>Shell</span>
                                </Space>
                              ),
                              children: <ShellView adb={webAdb.adb} />,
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
                              key: 'screenshot',
                              label: (
                                <Space size={4}>
                                  <CameraOutlined />
                                  <span>截屏</span>
                                </Space>
                              ),
                              children: <ScreenshotView adb={webAdb.adb} />,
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
                          ]}
                        />
                      </ProCard>
                    </Col>
                  </>
                )}
              </Row>
            ),
          },
          {
            key: 'qr',
            label: (
              <Space size={6}>
                <QrcodeOutlined />
                <span>开箱零接触企业二维码 & 注册口令管理</span>
              </Space>
            ),
            children: (
              <Row gutter={[16, 16]}>
                <Col xs={24} lg={12}>
                  <ProCard title="Android Enterprise 零接触配机二维码生成器" bordered>
                    <Steps
                      size="small"
                      direction="horizontal"
                      current={3}
                      style={{ marginBottom: 18 }}
                      items={[
                        { title: '新机开机欢迎页', description: '空白处连续快速点击 6 下' },
                        { title: '扫码自动连 WiFi', description: '对准右侧二维码扫描' },
                        { title: '自动装包激活 DO', description: '零触碰自动绑定入库' },
                      ]}
                    />

                    <Form
                      form={qrForm}
                      layout="vertical"
                      initialValues={{
                        serverUrl: typeof window !== 'undefined' ? window.location.origin : '',
                        wifiSecurityType: 'WPA',
                      }}
                      onFinish={handleGenerateQr}
                    >
                      <Row gutter={12}>
                        <Col span={12}>
                          <Form.Item
                            name="serverUrl"
                            label="服务端公网 / 局域网地址"
                            rules={[{ required: true, message: '请输入服务端地址' }]}
                          >
                            <Input placeholder="https://pm.company.com" />
                          </Form.Item>
                        </Col>
                        <Col span={12}>
                          <Form.Item
                            name="enrollmentToken"
                            label="绑定注册口令"
                            rules={[{ required: true, message: '请选择注册口令' }]}
                          >
                            <Select
                              options={tokens.map((t) => ({
                                label: `${t.name} (${t.token})`,
                                value: t.token,
                              }))}
                            />
                          </Form.Item>
                        </Col>
                        <Col span={12}>
                          <Form.Item name="groupId" label="目标设备分组">
                            <Select
                              allowClear
                              placeholder="按口令默认分组"
                              options={groups.map((g) => ({ label: g.name, value: g.id }))}
                            />
                          </Form.Item>
                        </Col>
                        <Col span={12}>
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
                        <Col span={12}>
                          <Form.Item name="wifiSsid" label="配机 WiFi 名称 (SSID)">
                            <Input placeholder="例如: Company-Ops-5G" />
                          </Form.Item>
                        </Col>
                        <Col span={12}>
                          <Form.Item name="wifiPassword" label="WiFi 密码">
                            <Input.Password placeholder="可选（开放网络留空）" />
                          </Form.Item>
                        </Col>
                        <Col span={12}>
                          <Form.Item
                            name="signatureChecksum"
                            label="APK 签名校验值 (SIGNATURE_CHECKSUM，可选)"
                            tooltip="留空则自动读取当前生效 APK 的签名校验值；可通过 scripts/generate-keystore 获取"
                          >
                            <Input className="pm-mono" placeholder="URL-safe Base64 SHA-256（可选覆盖）" />
                          </Form.Item>
                        </Col>
                        <Col span={12}>
                          <Form.Item
                            name="downloadUrl"
                            label="APK 下载地址 (可选覆盖)"
                            tooltip="留空则自动使用服务端当前 stable 生效版本下载链接"
                          >
                            <Input placeholder="留空自动使用 /api/v1/agent/apk-download/:id" />
                          </Form.Item>
                        </Col>
                      </Row>

                      <Button type="primary" htmlType="submit" icon={<QrcodeOutlined />} loading={qrLoading} block>
                        生成 Android Enterprise 配机二维码
                      </Button>
                    </Form>
                  </ProCard>
                </Col>

                <Col xs={24} lg={12}>
                  <ProCard title="扫码配机预览" bordered style={{ height: '100%' }}>
                    {qrResult ? (
                      <div style={{ textAlign: 'center' }}>
                        <div
                          style={{
                            display: 'inline-block',
                            padding: 18,
                            background: '#fff',
                            border: '1px solid #e2e8f0',
                            borderRadius: 12,
                            boxShadow: '0 6px 20px rgba(15, 23, 42, 0.06)',
                          }}
                        >
                          <QRCodeSVG value={qrResult.qrJson} size={240} level="M" />
                        </div>
                        <div style={{ marginTop: 14 }}>
                          <Alert
                            type="success"
                            showIcon
                            message="新机或恢复出厂设置后，在语言选择欢迎界面空白处连续点击 6 次即可唤起扫码器！"
                          />
                        </div>
                        <div style={{ marginTop: 12, textAlign: 'left' }}>
                          <Space style={{ marginBottom: 6 }}>
                            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                              Provisioning Payload JSON:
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
                              padding: 10,
                              borderRadius: 6,
                              fontSize: 11,
                              maxHeight: 150,
                              overflow: 'auto',
                            }}
                          >
                            {qrResult.qrJson}
                          </pre>
                        </div>
                      </div>
                    ) : (
                      <div style={{ textAlign: 'center', padding: '72px 24px', color: '#94a3b8' }}>
                        <QrcodeOutlined style={{ fontSize: 48, marginBottom: 12 }} />
                        <div>在左侧填写 WiFi 与注册口令后点击生成标准企业配机二维码</div>
                      </div>
                    )}
                  </ProCard>
                </Col>

                <Col span={24}>
                  <ProTable<API.EnrollmentToken>
                    headerTitle="首次接入注册口令管理 (Enrollment Tokens)"
                    actionRef={tokenActionRef}
                    rowKey="id"
                    search={false}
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
                </Col>
              </Row>
            ),
          },
        ]}
      />

      <ModalForm
        title="新建首次接入注册口令"
        open={tokenModalOpen}
        onOpenChange={setTokenModalOpen}
        width={520}
        modalProps={{ destroyOnClose: true }}
        initialValues={{ maxUses: 100, enabled: true }}
        onFinish={async (values) => {
          await createEnrollmentToken(values);
          message.success('注册口令已创建');
          setTokenModalOpen(false);
          tokenActionRef.current?.reload();
          loadMeta();
          return true;
        }}
      >
        <ProFormText name="name" label="口令名称" rules={[{ required: true }]} placeholder="如：华东直播组新机入库口令" />
        <ProFormSelect
          name="groupId"
          label="默认绑定分组"
          options={groups.map((g) => ({ label: g.name, value: g.id }))}
        />
        <ProFormDigit name="maxUses" label="最大可用次数 (0 为不限)" min={0} />
        <ProFormSwitch name="enabled" label="立即启用" />
        <ProFormText name="remark" label="备注" />
      </ModalForm>
    </PageContainer>
  );
};

export default ProvisionPage;
