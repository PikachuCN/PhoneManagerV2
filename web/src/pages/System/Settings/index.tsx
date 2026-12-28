import {
  ApiOutlined,
  CheckCircleOutlined,
  ClearOutlined,
  CompassOutlined,
  DatabaseOutlined,
  DeleteOutlined,
  EnvironmentOutlined,
  GlobalOutlined,
  InfoCircleOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
  SaveOutlined,
  ThunderboltOutlined,
  UndoOutlined,
} from '@ant-design/icons';
import { PageContainer, ProCard } from '@ant-design/pro-components';
import { history, useModel, useSearchParams } from '@umijs/max';
import {
  Alert,
  Button,
  Checkbox,
  Col,
  Divider,
  Form,
  Input,
  InputNumber,
  Popconfirm,
  Row,
  Space,
  Spin,
  Switch,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd';
import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { getBootstrapStatus } from '@/services/auth';
import {
  getSystemSettings,
  getSystemVersion,
  resetSystemSettings,
  runRetentionCleanupNow,
  testAMapGeocode,
  updateSystemSettings,
} from '@/services/system';
import { formatTime } from '@/utils/format';

type SettingsTabKey = 'site' | 'map' | 'auth' | 'retention';

const VALID_TABS: SettingsTabKey[] = ['site', 'map', 'auth', 'retention'];

function normalizeTab(raw: string | null): SettingsTabKey {
  if (raw && (VALID_TABS as string[]).includes(raw)) {
    return raw as SettingsTabKey;
  }
  return 'site';
}

function formatSourceText(source?: string): string {
  if (!source || source === 'default') return '系统默认';
  if (source.startsWith('env:')) return `环境变量 ${source.slice(4)}`;
  if (source === 'config.yaml') return 'config.yaml';
  if (source === 'setup.yaml') return 'setup.yaml';
  if (source === 'database') return '后台数据库';
  return source;
}

function getSourceTagColor(source?: string): string {
  if (!source || source === 'default') return 'default';
  if (source.startsWith('env:')) return 'purple';
  if (source === 'config.yaml') return 'cyan';
  if (source === 'setup.yaml') return 'geekblue';
  if (source === 'database') return 'blue';
  return 'default';
}

interface FieldLabelProps {
  title: string;
  fieldKey: string;
  fieldsMeta?: Record<string, API.SettingFieldMeta>;
  extraTag?: React.ReactNode;
}

const FieldLabel: React.FC<FieldLabelProps> = ({ title, fieldKey, fieldsMeta, extraTag }) => {
  const meta = fieldsMeta?.[fieldKey];
  const source = meta?.source;
  const hasNonDefaultSource = Boolean(source && source !== 'default');
  const isOverridden = Boolean(meta?.overridden);

  const tooltipLines: string[] = [];
  if (meta) {
    tooltipLines.push(`启动基线来源：${formatSourceText(source)}`);
    if (meta.baseline !== undefined && meta.baseline !== '') {
      tooltipLines.push(`基线初始值：${meta.baseline}`);
    }
    if (isOverridden) {
      tooltipLines.push('当前值已在管理后台保存并覆盖启动基线（点击「恢复本板块初始默认值」可还原）');
    }
  }

  return (
    <Space size={6} wrap style={{ rowGap: 2 }}>
      <span>{title}</span>
      {extraTag}
      {isOverridden && (
        <Tooltip title={tooltipLines.join('；')}>
          <Tag color="blue" style={{ marginInlineEnd: 0, fontSize: 11, lineHeight: '18px' }}>
            后台已覆盖
          </Tag>
        </Tooltip>
      )}
      {hasNonDefaultSource && (
        <Tooltip title={tooltipLines.join('；')}>
          <Tag
            color={getSourceTagColor(source)}
            style={{ marginInlineEnd: 0, fontSize: 11, lineHeight: '18px' }}
          >
            {formatSourceText(source)}
          </Tag>
        </Tooltip>
      )}
    </Space>
  );
};

function deriveRpFromUrl(rawUrl?: string): { rpId: string; rpOrigin: string } | null {
  const trimmed = (rawUrl || '').trim();
  if (!trimmed) return null;
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
      return null;
    }
    return {
      rpId: parsed.hostname,
      rpOrigin: parsed.origin,
    };
  } catch {
    return null;
  }
}

interface MapFormValues {
  amapEnabled: boolean;
  amapWebJsKey: string;
  amapSecurityJsCode?: string;
  clearAmapSecurityJsCode?: boolean;
  amapRestKey?: string;
  clearAmapRestKey?: boolean;
  defaultCenterLng: number;
  defaultCenterLat: number;
  defaultZoom: number;
}

const SystemSettingsPage: React.FC = () => {
  const { setInitialState } = useModel('@@initialState');
  const [searchParams, setSearchParams] = useSearchParams();
  const activeTab = normalizeTab(searchParams.get('tab'));

  const [siteForm] = Form.useForm<API.SystemSettingsSite>();
  const [mapForm] = Form.useForm<MapFormValues>();
  const [authForm] = Form.useForm<API.SystemSettingsAuth>();
  const [retentionForm] = Form.useForm<API.SystemSettingsRetention>();

  const clearSecurityJsCode = Form.useWatch('clearAmapSecurityJsCode', mapForm);
  const clearRestKey = Form.useWatch('clearAmapRestKey', mapForm);

  const [settings, setSettings] = useState<API.SystemSettingsResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [savingSection, setSavingSection] = useState<SettingsTabKey | ''>('');
  const [resettingSection, setResettingSection] = useState<SettingsTabKey | ''>('');
  const [testingAmap, setTestingAmap] = useState(false);
  const [amapTestResult, setAmapTestResult] = useState<API.AMapTestResult | null>(null);
  const [runningRetention, setRunningRetention] = useState(false);
  const [purgeStats, setPurgeStats] = useState<API.PurgeStats | null>(null);

  const syncFormsFromResponse = useCallback(
    (data: API.SystemSettingsResponse) => {
      setSettings(data);
      siteForm.setFieldsValue({
        siteName: data.site?.siteName ?? 'PhoneManager v2',
        siteSubtitle: data.site?.siteSubtitle ?? '企业级业务手机管控与 4G 代理平台',
        siteFooter: data.site?.siteFooter ?? 'PhoneManager v2 企业级业务手机管理平台',
        loginShowApkDownload: data.site?.loginShowApkDownload ?? true,
        externalUrl: data.site?.externalUrl ?? '',
        socks5PublicHost: data.site?.socks5PublicHost ?? '',
        socks5StickyTtlSeconds: data.site?.socks5StickyTtlSeconds ?? 600,
      });
      mapForm.setFieldsValue({
        amapEnabled: data.map?.amapEnabled ?? true,
        amapWebJsKey: data.map?.amapWebJsKey ?? '',
        amapSecurityJsCode: '',
        clearAmapSecurityJsCode: false,
        amapRestKey: '',
        clearAmapRestKey: false,
        defaultCenterLng: data.map?.defaultCenterLng ?? 114.3,
        defaultCenterLat: data.map?.defaultCenterLat ?? 30.6,
        defaultZoom: data.map?.defaultZoom ?? 5,
      });
      authForm.setFieldsValue({
        jwtExpireHours: data.auth?.jwtExpireHours ?? 24,
        rpId: data.auth?.rpId ?? '',
        rpOrigin: data.auth?.rpOrigin ?? '',
        rpDisplayName: data.auth?.rpDisplayName ?? 'PhoneManager v2',
      });
      retentionForm.setFieldsValue({
        autoCleanupEnabled: data.retention?.autoCleanupEnabled ?? true,
        statusHistoryDays: data.retention?.statusHistoryDays ?? 30,
        deviceLogDays: data.retention?.deviceLogDays ?? 14,
        proxyLogDays: data.retention?.proxyLogDays ?? 30,
        auditLogDays: data.retention?.auditLogDays ?? 180,
        openApiLogDays: data.retention?.openApiLogDays ?? 30,
        recordingDays: data.retention?.recordingDays ?? 30,
        alertHistoryDays: data.retention?.alertHistoryDays ?? 90,
        appEventDays: data.retention?.appEventDays ?? 90,
      });
    },
    [authForm, mapForm, retentionForm, siteForm],
  );

  const loadSettings = useCallback(async () => {
    setLoading(true);
    try {
      const res = await getSystemSettings();
      syncFormsFromResponse(res);
    } finally {
      setLoading(false);
    }
  }, [syncFormsFromResponse]);

  useEffect(() => {
    loadSettings();
  }, [loadSettings]);

  const refreshGlobalBranding = useCallback(async () => {
    const [bootstrapRes, versionRes] = await Promise.allSettled([
      getBootstrapStatus(),
      getSystemVersion(true),
    ]);
    const nextBootstrap = bootstrapRes.status === 'fulfilled' ? bootstrapRes.value : undefined;
    const nextVersion = versionRes.status === 'fulfilled' ? versionRes.value : undefined;
    await setInitialState((prev) => ({
      ...prev,
      bootstrapStatus: nextBootstrap ?? prev?.bootstrapStatus,
      versionInfo: nextVersion ?? prev?.versionInfo,
    }));
  }, [setInitialState]);

  const handleTabChange = (nextKey: string) => {
    const valid = normalizeTab(nextKey);
    setSearchParams({ tab: valid }, { replace: true });
  };

  const handleSaveSite = async () => {
    const values = await siteForm.validateFields();
    setSavingSection('site');
    try {
      const updated = await updateSystemSettings({
        site: {
          siteName: (values.siteName || '').trim(),
          siteSubtitle: (values.siteSubtitle || '').trim(),
          siteFooter: (values.siteFooter || '').trim(),
          loginShowApkDownload: Boolean(values.loginShowApkDownload),
          externalUrl: (values.externalUrl || '').trim(),
          socks5PublicHost: (values.socks5PublicHost || '').trim(),
          socks5StickyTtlSeconds: Number(values.socks5StickyTtlSeconds ?? 600),
        },
      });
      syncFormsFromResponse(updated);
      await refreshGlobalBranding();
      message.success('站点与接入设置已保存并实时生效');
    } finally {
      setSavingSection('');
    }
  };

  const handleSaveMap = async () => {
    const values = await mapForm.validateFields();
    setSavingSection('map');
    try {
      const mapPayload: NonNullable<API.SystemSettingsUpdatePayload['map']> = {
        amapEnabled: Boolean(values.amapEnabled),
        amapWebJsKey: (values.amapWebJsKey || '').trim(),
        defaultCenterLng: Number(values.defaultCenterLng ?? 114.3),
        defaultCenterLat: Number(values.defaultCenterLat ?? 30.6),
        defaultZoom: Number(values.defaultZoom ?? 5),
      };
      if (values.clearAmapSecurityJsCode) {
        mapPayload.clearAmapSecurityJsCode = true;
      } else if (values.amapSecurityJsCode?.trim()) {
        mapPayload.amapSecurityJsCode = values.amapSecurityJsCode.trim();
      }
      if (values.clearAmapRestKey) {
        mapPayload.clearAmapRestKey = true;
      } else if (values.amapRestKey?.trim()) {
        mapPayload.amapRestKey = values.amapRestKey.trim();
      }
      const updated = await updateSystemSettings({ map: mapPayload });
      syncFormsFromResponse(updated);
      message.success('地图与定位配置已保存并热生效');
    } finally {
      setSavingSection('');
    }
  };

  const handleSaveAuth = async () => {
    const values = await authForm.validateFields();
    setSavingSection('auth');
    try {
      const updated = await updateSystemSettings({
        auth: {
          jwtExpireHours: Number(values.jwtExpireHours ?? 24),
          rpId: (values.rpId || '').trim(),
          rpOrigin: (values.rpOrigin || '').trim(),
          rpDisplayName: (values.rpDisplayName || '').trim(),
        },
      });
      syncFormsFromResponse(updated);
      message.success('认证与安全配置已保存，Passkey 与 JWT 策略已热重载');
    } finally {
      setSavingSection('');
    }
  };

  const handleSaveRetention = async () => {
    const values = await retentionForm.validateFields();
    setSavingSection('retention');
    try {
      const updated = await updateSystemSettings({
        retention: {
          autoCleanupEnabled: Boolean(values.autoCleanupEnabled),
          statusHistoryDays: Number(values.statusHistoryDays ?? 30),
          deviceLogDays: Number(values.deviceLogDays ?? 14),
          proxyLogDays: Number(values.proxyLogDays ?? 30),
          auditLogDays: Number(values.auditLogDays ?? 180),
          openApiLogDays: Number(values.openApiLogDays ?? 30),
          recordingDays: Number(values.recordingDays ?? 30),
          alertHistoryDays: Number(values.alertHistoryDays ?? 90),
          appEventDays: Number(values.appEventDays ?? 90),
        },
      });
      syncFormsFromResponse(updated);
      message.success('数据保留策略已保存并实时生效');
    } finally {
      setSavingSection('');
    }
  };

  const handleResetSection = async (section: SettingsTabKey) => {
    setResettingSection(section);
    try {
      const updated = await resetSystemSettings({ section });
      syncFormsFromResponse(updated);
      if (section === 'site') {
        await refreshGlobalBranding();
      }
      if (section === 'map') {
        setAmapTestResult(null);
      }
      message.success('已恢复本板块为启动初始默认值');
    } finally {
      setResettingSection('');
    }
  };

  const handleTestAmap = async () => {
    const rawKey = (mapForm.getFieldValue('amapRestKey') || '').trim();
    const isClearing = Boolean(mapForm.getFieldValue('clearAmapRestKey'));
    if (isClearing && !rawKey) {
      message.warning('当前已勾选清空逆地理编码 Key，请先取消勾选或输入新的待测 Key');
      return;
    }
    if (!rawKey && !settings?.map?.hasAmapRestKey) {
      message.warning('请先输入高德 Web 服务逆地理编码 Key 后再测试');
      return;
    }

    const lngVal = mapForm.getFieldValue('defaultCenterLng');
    const latVal = mapForm.getFieldValue('defaultCenterLat');
    setTestingAmap(true);
    try {
      const res = await testAMapGeocode({
        amapRestKey: rawKey || undefined,
        lng: typeof lngVal === 'number' && Number.isFinite(lngVal) ? lngVal : undefined,
        lat: typeof latVal === 'number' && Number.isFinite(latVal) ? latVal : undefined,
      });
      setAmapTestResult(res);
      if (res.ok) {
        message.success(`逆地理编码连通正常（耗时 ${res.latencyMs} ms）`);
      } else {
        message.error(res.error || '高德逆地理编码测试失败');
      }
    } catch (err: any) {
      setAmapTestResult({
        ok: false,
        latencyMs: 0,
        error: err?.message || '请求高德逆地理编码测试接口失败',
      });
    } finally {
      setTestingAmap(false);
    }
  };

  const handleDeriveRp = () => {
    const candidate =
      (siteForm.getFieldValue('externalUrl') || '').trim() ||
      (settings?.site?.externalUrl || '').trim() ||
      (settings?.meta?.recommendedExternalUrl || '').trim() ||
      window.location.origin;

    const derived = deriveRpFromUrl(candidate);
    if (!derived) {
      message.warning('无法从外部访问地址解析合法的 http(s) URL，请先在「站点与接入」中检查外部访问地址');
      return;
    }
    const currentDisplay = (authForm.getFieldValue('rpDisplayName') || '').trim();
    const fallbackDisplay =
      (siteForm.getFieldValue('siteName') || '').trim() ||
      settings?.site?.siteName ||
      'PhoneManager v2';

    authForm.setFieldsValue({
      rpId: derived.rpId,
      rpOrigin: derived.rpOrigin,
      ...(currentDisplay ? {} : { rpDisplayName: fallbackDisplay }),
    });
    message.success(`已从 ${candidate} 推导 RPID (${derived.rpId}) 与 Origin (${derived.rpOrigin})`);
  };

  const handleRunRetentionNow = async () => {
    setRunningRetention(true);
    try {
      const stats = await runRetentionCleanupNow();
      setPurgeStats(stats);
      const total =
        (stats?.statusSnapshots ?? 0) +
        (stats?.deviceLogs ?? 0) +
        (stats?.appEvents ?? 0) +
        (stats?.proxyLogs ?? 0) +
        (stats?.alertHistories ?? 0) +
        (stats?.auditLogs ?? 0) +
        (stats?.openApiLogs ?? 0) +
        (stats?.recordings ?? 0);
      message.success(`过期数据清理完成，本次共释放 ${total} 条记录`);
    } finally {
      setRunningRetention(false);
    }
  };

  const fieldsMeta = settings?.meta?.fields;
  const totalPurgedRows = useMemo(() => {
    if (!purgeStats) return 0;
    return (
      (purgeStats.statusSnapshots ?? 0) +
      (purgeStats.deviceLogs ?? 0) +
      (purgeStats.appEvents ?? 0) +
      (purgeStats.proxyLogs ?? 0) +
      (purgeStats.alertHistories ?? 0) +
      (purgeStats.auditLogs ?? 0) +
      (purgeStats.openApiLogs ?? 0) +
      (purgeStats.recordings ?? 0)
    );
  }, [purgeStats]);

  const tabItems = [
    {
      key: 'site',
      label: (
        <Space size={6}>
          <GlobalOutlined />
          <span>站点与接入</span>
        </Space>
      ),
      children: (
        <div style={{ paddingTop: 4 }}>
          <Alert
            type="info"
            showIcon
            style={{ marginBottom: 18 }}
            message="品牌文案与接入地址修改后将在进程内立即生效；若服务器存在 data/setup.yaml，将同步原子回写相关接入参数。"
          />
          <Form form={siteForm} layout="vertical">
            <Row gutter={[20, 4]}>
              <Col xs={24} md={12}>
                <Form.Item
                  name="siteName"
                  label={
                    <FieldLabel
                      title="平台显示名称"
                      fieldKey="site.siteName"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  rules={[{ required: true, message: '请输入平台显示名称' }]}
                  extra="显示于管理后台左上角、浏览器标签页与登录页主标题"
                >
                  <Input placeholder="PhoneManager v2" maxLength={64} allowClear />
                </Form.Item>
              </Col>

              <Col xs={24} md={12}>
                <Form.Item
                  name="siteSubtitle"
                  label={
                    <FieldLabel
                      title="登录页副标题"
                      fieldKey="site.siteSubtitle"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  extra="显示于登录卡片主标题下方"
                >
                  <Input placeholder="企业级业务手机管控与 4G 代理平台" maxLength={120} allowClear />
                </Form.Item>
              </Col>

              <Col xs={24} md={12}>
                <Form.Item
                  name="siteFooter"
                  label={
                    <FieldLabel
                      title="页脚版权文案"
                      fieldKey="site.siteFooter"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  extra="显示于管理后台页面底部（系统会自动拼接当前版本号）"
                >
                  <Input placeholder="PhoneManager v2 企业级业务手机管理平台" maxLength={160} allowClear />
                </Form.Item>
              </Col>

              <Col xs={24} md={12}>
                <Form.Item
                  name="loginShowApkDownload"
                  valuePropName="checked"
                  label={
                    <FieldLabel
                      title="登录页显示 Android 客户端下载入口"
                      fieldKey="site.loginShowApkDownload"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  extra="关闭后登录页将隐藏底部最新客户端 APK 快捷下载横幅"
                >
                  <Switch checkedChildren="显示" unCheckedChildren="隐藏" />
                </Form.Item>
              </Col>

              <Col xs={24} md={12}>
                <Form.Item
                  label={
                    <FieldLabel
                      title="外部访问地址 (ExternalURL)"
                      fieldKey="site.externalUrl"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  extra={
                    <span>
                      用于生成新机配机二维码、OTA 升级包下载链接与设备回连地址
                      {settings?.meta?.recommendedExternalUrl ? (
                        <>
                          ；系统探测推荐：
                          <Typography.Text code>{settings.meta.recommendedExternalUrl}</Typography.Text>
                        </>
                      ) : null}
                    </span>
                  }
                >
                  <Space.Compact style={{ width: '100%' }}>
                    <Form.Item
                      name="externalUrl"
                      noStyle
                      rules={[
                        {
                          validator: async (_, val) => {
                            const v = (val || '').trim();
                            if (!v) return;
                            try {
                              const parsed = new URL(v);
                              if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
                                throw new Error('协议必须为 http:// 或 https://');
                              }
                            } catch {
                              throw new Error('请输入合法的 http:// 或 https:// 地址');
                            }
                          },
                        },
                      ]}
                    >
                      <Input placeholder="例如 http://192.168.1.100:5000 或 https://pm.example.com" />
                    </Form.Item>
                    <Tooltip
                      title={
                        settings?.meta?.recommendedExternalUrl
                          ? `填入 ${settings.meta.recommendedExternalUrl}`
                          : '服务端暂未检测到推荐局域网地址'
                      }
                    >
                      <Button
                        disabled={!settings?.meta?.recommendedExternalUrl}
                        onClick={() => {
                          if (settings?.meta?.recommendedExternalUrl) {
                            siteForm.setFieldValue('externalUrl', settings.meta.recommendedExternalUrl);
                            message.info(`已填入推荐地址：${settings.meta.recommendedExternalUrl}`);
                          }
                        }}
                      >
                        填入推荐地址
                      </Button>
                    </Tooltip>
                  </Space.Compact>
                </Form.Item>
              </Col>

              <Col xs={24} md={12}>
                <Form.Item
                  label={
                    <FieldLabel
                      title="SOCKS5 对外展示主机"
                      fieldKey="site.socks5PublicHost"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  extra={
                    <span>
                      在「代理中转站」页面一键复制代理地址时使用的主机 IP 或域名
                      {settings?.meta?.recommendedSocks5Host ? (
                        <>
                          ；系统探测推荐：
                          <Typography.Text code>{settings.meta.recommendedSocks5Host}</Typography.Text>
                        </>
                      ) : null}
                    </span>
                  }
                >
                  <Space.Compact style={{ width: '100%' }}>
                    <Form.Item name="socks5PublicHost" noStyle>
                      <Input placeholder="留空自动使用服务端检测主机，如 192.168.1.100 或 proxy.example.com" />
                    </Form.Item>
                    <Tooltip
                      title={
                        settings?.meta?.recommendedSocks5Host
                          ? `填入 ${settings.meta.recommendedSocks5Host}`
                          : '服务端暂未检测到推荐主机'
                      }
                    >
                      <Button
                        disabled={!settings?.meta?.recommendedSocks5Host}
                        onClick={() => {
                          if (settings?.meta?.recommendedSocks5Host) {
                            siteForm.setFieldValue('socks5PublicHost', settings.meta.recommendedSocks5Host);
                            message.info(`已填入推荐主机：${settings.meta.recommendedSocks5Host}`);
                          }
                        }}
                      >
                        填入推荐主机
                      </Button>
                    </Tooltip>
                  </Space.Compact>
                </Form.Item>
              </Col>

              <Col xs={24} md={12}>
                <Form.Item
                  name="socks5StickyTtlSeconds"
                  label={
                    <FieldLabel
                      title="SOCKS5 分组粘性会话默认时长"
                      fieldKey="site.socks5StickyTtlSeconds"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  rules={[
                    { required: true, message: '请输入粘性会话时长' },
                    { type: 'number', min: 10, max: 86400, message: '范围需在 10 ~ 86400 秒之间' },
                  ]}
                  extra="同一 sessionId 粘性出口在多机池中绑定单台手机的默认保持时间（秒），保存后立即热更新路由器"
                >
                  <InputNumber min={10} max={86400} precision={0} addonAfter="秒" style={{ width: '100%' }} />
                </Form.Item>
              </Col>
            </Row>

            <Divider style={{ margin: '12px 0 16px' }} />
            <Space wrap>
              <Button
                type="primary"
                icon={<SaveOutlined />}
                loading={savingSection === 'site'}
                onClick={handleSaveSite}
              >
                保存当前设置
              </Button>
              <Popconfirm
                title="确认恢复「站点与接入」为启动初始默认值？"
                description="将清除后台对该板块的覆盖保存，回退到环境变量 / 配置文件 / 系统默认值。"
                okText="确认恢复"
                cancelText="取消"
                onConfirm={() => handleResetSection('site')}
              >
                <Button icon={<UndoOutlined />} loading={resettingSection === 'site'}>
                  恢复本板块初始默认值
                </Button>
              </Popconfirm>
            </Space>
          </Form>
        </div>
      ),
    },
    {
      key: 'map',
      label: (
        <Space size={6}>
          <EnvironmentOutlined />
          <span>地图与定位</span>
        </Space>
      ),
      children: (
        <div style={{ paddingTop: 4 }}>
          <Alert
            type="info"
            showIcon
            style={{ marginBottom: 18 }}
            message="高德安全密钥服务端代理保护（零前端泄露）"
            description="遵循高德 JS API 2.0 安全规范，浏览器端仅加载公开的 Web 端 JS API Key；安全密钥 (securityJsCode) 与 Web 服务逆地理编码 Key 均在服务端加密/脱敏存储，绝不回传前端明文。地图瓦片与样式请求自动经由内置 /api/v1/amap/_AMapService 代理在服务端注入 jscode 转发，无需额外修改外部 Nginx 配置。"
          />
          <Form form={mapForm} layout="vertical">
            <Row gutter={[20, 4]}>
              <Col xs={24} md={12}>
                <Form.Item
                  name="amapEnabled"
                  valuePropName="checked"
                  label={
                    <FieldLabel
                      title="默认开启高德矢量底图"
                      fieldKey="map.amapEnabled"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  extra="开启且已配置 Web 端 JS API Key 时，设备地图页默认渲染高德底图；关闭后默认使用离线坐标分布图（仍可手动切换）"
                >
                  <Switch checkedChildren="开启" unCheckedChildren="关闭" />
                </Form.Item>
              </Col>

              <Col xs={24} md={12}>
                <Form.Item
                  name="amapWebJsKey"
                  label={
                    <FieldLabel
                      title="高德 Web 端 (JS API 2.0) Key"
                      fieldKey="map.amapWebJsKey"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  extra="高德开放平台应用下创建的「Web 端 (JS API)」类型 Key，用于所有管理员浏览器渲染交互式底图"
                >
                  <Input placeholder="输入高德 Web 端 JS API Key" allowClear autoComplete="off" />
                </Form.Item>
              </Col>

              <Col xs={24} md={12}>
                <Form.Item
                  label={
                    <FieldLabel
                      title="高德 JS API 安全密钥 (securityJsCode)"
                      fieldKey="map.amapSecurityJsCode"
                      fieldsMeta={fieldsMeta}
                      extraTag={
                        settings?.map?.hasAmapSecurityJsCode ? (
                          <Tag
                            color="green"
                            icon={<CheckCircleOutlined />}
                            style={{ marginInlineEnd: 0, fontSize: 11, lineHeight: '18px' }}
                          >
                            已配置 · /_AMapService 安全代理已启用
                          </Tag>
                        ) : (
                          <Tag style={{ marginInlineEnd: 0, fontSize: 11, lineHeight: '18px' }}>
                            未配置
                          </Tag>
                        )
                      }
                    />
                  }
                  extra="高德 JS API 2.0 配套安全密钥，通过服务端 /api/v1/amap/_AMapService 代理自动附加，不暴露给浏览器"
                >
                  <Space direction="vertical" size={8} style={{ width: '100%' }}>
                    <Form.Item name="amapSecurityJsCode" noStyle>
                      <Input.Password
                        disabled={Boolean(clearSecurityJsCode)}
                        autoComplete="new-password"
                        placeholder={
                          settings?.map?.hasAmapSecurityJsCode
                            ? '已保存安全密钥，留空表示保留原密钥不变'
                            : '输入高德 JS API 2.0 对应的安全密钥 (securityJsCode)'
                        }
                      />
                    </Form.Item>
                    {settings?.map?.hasAmapSecurityJsCode && (
                      <Form.Item name="clearAmapSecurityJsCode" valuePropName="checked" noStyle>
                        <Checkbox
                          onChange={(e) => {
                            if (e.target.checked) {
                              mapForm.setFieldValue('amapSecurityJsCode', '');
                            }
                          }}
                        >
                          <Typography.Text type="danger" style={{ fontSize: 12 }}>
                            清空已存安全密钥
                          </Typography.Text>
                        </Checkbox>
                      </Form.Item>
                    )}
                  </Space>
                </Form.Item>
              </Col>

              <Col xs={24} md={12}>
                <Form.Item
                  label={
                    <FieldLabel
                      title="高德 Web 服务逆地理编码 Key (REST Key)"
                      fieldKey="map.amapRestKey"
                      fieldsMeta={fieldsMeta}
                      extraTag={
                        settings?.map?.hasAmapRestKey ? (
                          <Tag
                            color="green"
                            icon={<CheckCircleOutlined />}
                            style={{ marginInlineEnd: 0, fontSize: 11, lineHeight: '18px' }}
                          >
                            已配置
                          </Tag>
                        ) : (
                          <Tag style={{ marginInlineEnd: 0, fontSize: 11, lineHeight: '18px' }}>
                            未配置
                          </Tag>
                        )
                      }
                    />
                  }
                  extra="高德「Web 服务」类型 Key（注意与 JS API Key 区分），供 Go 服务端将设备上报的 GPS 坐标自动解析为省市区详细街道地址"
                >
                  <Space direction="vertical" size={8} style={{ width: '100%' }}>
                    <Form.Item name="amapRestKey" noStyle>
                      <Input.Password
                        disabled={Boolean(clearRestKey)}
                        autoComplete="new-password"
                        placeholder={
                          settings?.map?.hasAmapRestKey
                            ? '已保存逆地理编码 Key，留空表示保留原密钥不变'
                            : '输入高德 Web 服务 Key（用于后端坐标逆地理编码）'
                        }
                      />
                    </Form.Item>
                    <Space wrap size={12} style={{ justifyContent: 'space-between', width: '100%' }}>
                      {settings?.map?.hasAmapRestKey ? (
                        <Form.Item name="clearAmapRestKey" valuePropName="checked" noStyle>
                          <Checkbox
                            onChange={(e) => {
                              if (e.target.checked) {
                                mapForm.setFieldValue('amapRestKey', '');
                              }
                            }}
                          >
                            <Typography.Text type="danger" style={{ fontSize: 12 }}>
                              清空已存逆地理编码 Key
                            </Typography.Text>
                          </Checkbox>
                        </Form.Item>
                      ) : (
                        <span />
                      )}
                      <Button
                        size="small"
                        icon={<ThunderboltOutlined />}
                        loading={testingAmap}
                        onClick={handleTestAmap}
                      >
                        测试逆地理编码连通性
                      </Button>
                    </Space>
                  </Space>
                </Form.Item>
              </Col>

              {amapTestResult && (
                <Col span={24} style={{ marginBottom: 12 }}>
                  <Alert
                    showIcon
                    closable
                    onClose={() => setAmapTestResult(null)}
                    type={amapTestResult.ok ? 'success' : 'error'}
                    message={
                      amapTestResult.ok
                        ? `逆地理编码连通性测试成功（延迟 ${amapTestResult.latencyMs} ms）`
                        : `逆地理编码连通性测试失败${amapTestResult.latencyMs ? `（耗时 ${amapTestResult.latencyMs} ms）` : ''}`
                    }
                    description={
                      amapTestResult.ok ? (
                        <div style={{ fontSize: 12, lineHeight: 1.7 }}>
                          <div>
                            解析地址：
                            <Typography.Text strong>
                              {amapTestResult.formattedAddress || '（高德未返回格式化地址）'}
                            </Typography.Text>
                          </div>
                          <div>
                            行政区划：
                            {[amapTestResult.province, amapTestResult.city, amapTestResult.district]
                              .filter(Boolean)
                              .join(' / ') || '-'}
                            {typeof amapTestResult.lng === 'number' &&
                            typeof amapTestResult.lat === 'number'
                              ? ` · 测试坐标：${amapTestResult.lng.toFixed(6)}, ${amapTestResult.lat.toFixed(6)}`
                              : ''}
                          </div>
                        </div>
                      ) : (
                        <div style={{ fontSize: 12 }}>
                          {amapTestResult.error || '请确认所填写 Key 为高德「Web 服务」类型且未受白名单拦截'}
                        </div>
                      )
                    }
                  />
                </Col>
              )}

              <Col xs={24} md={8}>
                <Form.Item
                  name="defaultCenterLng"
                  label={
                    <FieldLabel
                      title="默认地图中心经度"
                      fieldKey="map.defaultCenterLng"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  rules={[
                    { required: true, message: '请输入默认中心经度' },
                    { type: 'number', min: -180, max: 180, message: '经度范围 -180 ~ 180' },
                  ]}
                  extra="无定位设备时的默认视野中心经度（默认 114.3）"
                >
                  <InputNumber min={-180} max={180} step={0.01} precision={6} style={{ width: '100%' }} />
                </Form.Item>
              </Col>

              <Col xs={24} md={8}>
                <Form.Item
                  name="defaultCenterLat"
                  label={
                    <FieldLabel
                      title="默认地图中心纬度"
                      fieldKey="map.defaultCenterLat"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  rules={[
                    { required: true, message: '请输入默认中心纬度' },
                    { type: 'number', min: -90, max: 90, message: '纬度范围 -90 ~ 90' },
                  ]}
                  extra="无定位设备时的默认视野中心纬度（默认 30.6）"
                >
                  <InputNumber min={-90} max={90} step={0.01} precision={6} style={{ width: '100%' }} />
                </Form.Item>
              </Col>

              <Col xs={24} md={8}>
                <Form.Item
                  name="defaultZoom"
                  label={
                    <FieldLabel
                      title="默认缩放级别"
                      fieldKey="map.defaultZoom"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  rules={[
                    { required: true, message: '请输入默认缩放级别' },
                    { type: 'number', min: 3, max: 20, message: '缩放级别范围 3 ~ 20' },
                  ]}
                  extra="高德地图默认缩放等级（推荐 4 ~ 12，全国视图为 5）"
                >
                  <InputNumber min={3} max={20} precision={0} style={{ width: '100%' }} />
                </Form.Item>
              </Col>
            </Row>

            <Divider style={{ margin: '12px 0 16px' }} />
            <Space wrap>
              <Button
                type="primary"
                icon={<SaveOutlined />}
                loading={savingSection === 'map'}
                onClick={handleSaveMap}
              >
                保存当前设置
              </Button>
              <Popconfirm
                title="确认恢复「地图与定位」为启动初始默认值？"
                description="将恢复高德密钥、底图开关与默认视角为环境变量 / 配置文件 / 系统默认值。"
                okText="确认恢复"
                cancelText="取消"
                onConfirm={() => handleResetSection('map')}
              >
                <Button icon={<UndoOutlined />} loading={resettingSection === 'map'}>
                  恢复本板块初始默认值
                </Button>
              </Popconfirm>
              <Button icon={<CompassOutlined />} onClick={() => history.push('/devices/map')}>
                前往设备地图查看
              </Button>
            </Space>
          </Form>
        </div>
      ),
    },
    {
      key: 'auth',
      label: (
        <Space size={6}>
          <SafetyCertificateOutlined />
          <span>认证与安全</span>
        </Space>
      ),
      children: (
        <div style={{ paddingTop: 4 }}>
          <Alert
            type="info"
            showIcon
            style={{ marginBottom: 18 }}
            message="热重载说明：保存后 JWT 令牌有效期与 Passkey (WebAuthn) 服务实例将在进程内自动热重载，无需重启服务端。"
            description="注意：若更改了 RPID 或 RPOrigin（例如从局域网 IP 迁移至正式 HTTPS 域名），旧域名下注册的 Passkey 凭证在浏览器侧将无法匹配新域名，用户需在新域名重新绑定通行密钥。"
          />
          <Form form={authForm} layout="vertical">
            <Row gutter={[20, 4]}>
              <Col xs={24} md={12}>
                <Form.Item
                  name="jwtExpireHours"
                  label={
                    <FieldLabel
                      title="JWT 登录令牌有效时长"
                      fieldKey="auth.jwtExpireHours"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  rules={[
                    { required: true, message: '请输入 JWT 有效时长' },
                    { type: 'number', min: 1, max: 720, message: '有效时长范围需在 1 ~ 720 小时之间' },
                  ]}
                  extra="范围 1 ~ 720 小时（最长 30 天），对之后新签发的管理员登录会话立即生效"
                >
                  <InputNumber min={1} max={720} precision={0} addonAfter="小时" style={{ width: '100%' }} />
                </Form.Item>
              </Col>

              <Col xs={24} md={12}>
                <Form.Item
                  name="rpDisplayName"
                  label={
                    <FieldLabel
                      title="Passkey 依赖方展示名称 (RPDisplayName)"
                      fieldKey="auth.rpDisplayName"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  extra="浏览器/系统弹出生物识别或硬件密钥弹窗时展示的应用名称"
                >
                  <Input placeholder="PhoneManager v2" maxLength={64} allowClear />
                </Form.Item>
              </Col>

              <Col xs={24} md={12}>
                <Form.Item
                  name="rpId"
                  label={
                    <FieldLabel
                      title="Passkey 依赖方域名 (RPID)"
                      fieldKey="auth.rpId"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  extra="须与浏览器访问域名或其主域一致（不含协议与端口），如 pm.example.com 或 localhost"
                >
                  <Input placeholder="例如 pm.example.com 或 localhost" allowClear />
                </Form.Item>
              </Col>

              <Col xs={24} md={12}>
                <Form.Item
                  name="rpOrigin"
                  label={
                    <FieldLabel
                      title="Passkey 允许来源 (RPOrigin)"
                      fieldKey="auth.rpOrigin"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  rules={[
                    {
                      validator: async (_, val) => {
                        const v = (val || '').trim();
                        if (!v) return;
                        try {
                          const parsed = new URL(v);
                          if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
                            throw new Error('协议必须为 http:// 或 https://');
                          }
                        } catch {
                          throw new Error('请输入合法的 Origin（如 https://pm.example.com）');
                        }
                      },
                    },
                  ]}
                  extra="须包含完整协议与端口（不含尾部斜杠），如 https://pm.example.com"
                >
                  <Input placeholder="例如 https://pm.example.com" allowClear />
                </Form.Item>
              </Col>
            </Row>

            <div style={{ marginBottom: 16 }}>
              <Button icon={<ApiOutlined />} onClick={handleDeriveRp}>
                根据外部访问地址一键推导 RPID 与 Origin
              </Button>
            </div>

            <Divider style={{ margin: '12px 0 16px' }} />
            <Space wrap>
              <Button
                type="primary"
                icon={<SaveOutlined />}
                loading={savingSection === 'auth'}
                onClick={handleSaveAuth}
              >
                保存当前设置
              </Button>
              <Popconfirm
                title="确认恢复「认证与安全」为启动初始默认值？"
                description="将恢复 JWT 有效时长与 Passkey 配置并立即热重载。"
                okText="确认恢复"
                cancelText="取消"
                onConfirm={() => handleResetSection('auth')}
              >
                <Button icon={<UndoOutlined />} loading={resettingSection === 'auth'}>
                  恢复本板块初始默认值
                </Button>
              </Popconfirm>
            </Space>
          </Form>
        </div>
      ),
    },
    {
      key: 'retention',
      label: (
        <Space size={6}>
          <DatabaseOutlined />
          <span>数据保留策略</span>
        </Space>
      ),
      children: (
        <div style={{ paddingTop: 4 }}>
          <Alert
            type="info"
            showIcon
            style={{ marginBottom: 18 }}
            message="后台调度器每 6 小时按下方天数自动清理过期历史数据（仅清理时序快照、日志与录屏，绝不删除设备主档、代理账号及权限配置）。"
            description="任意分项设为 0 天表示「永久保留，不参与自动清理」；关闭总开关后将暂停全部定时自动清理任务。"
          />
          <Form form={retentionForm} layout="vertical">
            <Row gutter={[20, 4]}>
              <Col span={24}>
                <Form.Item
                  name="autoCleanupEnabled"
                  valuePropName="checked"
                  label={
                    <FieldLabel
                      title="启用定时自动过期清理总开关"
                      fieldKey="retention.autoCleanupEnabled"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                >
                  <Switch checkedChildren="已启用自动清理" unCheckedChildren="已暂停自动清理" />
                </Form.Item>
              </Col>

              <Col xs={24} md={12}>
                <Form.Item
                  name="statusHistoryDays"
                  label={
                    <FieldLabel
                      title="设备状态时序快照保留天数"
                      fieldKey="retention.statusHistoryDays"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  rules={[{ required: true, message: '请输入保留天数（0 表示不自动清理）' }]}
                  extra="电量、内存、信号与温度历史曲线（DeviceStatusSnapshot），0 表示不自动清理"
                >
                  <InputNumber min={0} max={3650} precision={0} addonAfter="天" style={{ width: '100%' }} />
                </Form.Item>
              </Col>

              <Col xs={24} md={12}>
                <Form.Item
                  name="deviceLogDays"
                  label={
                    <FieldLabel
                      title="设备客户端日志保留天数"
                      fieldKey="retention.deviceLogDays"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  rules={[{ required: true, message: '请输入保留天数（0 表示不自动清理）' }]}
                  extra="Android Agent 上报运行日志（DeviceLog），0 表示不自动清理"
                >
                  <InputNumber min={0} max={3650} precision={0} addonAfter="天" style={{ width: '100%' }} />
                </Form.Item>
              </Col>

              <Col xs={24} md={12}>
                <Form.Item
                  name="proxyLogDays"
                  label={
                    <FieldLabel
                      title="SOCKS5 代理访问日志保留天数"
                      fieldKey="retention.proxyLogDays"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  rules={[{ required: true, message: '请输入保留天数（0 表示不自动清理）' }]}
                  extra="代理转发连接记录（ProxyAccessLog），0 表示不自动清理"
                >
                  <InputNumber min={0} max={3650} precision={0} addonAfter="天" style={{ width: '100%' }} />
                </Form.Item>
              </Col>

              <Col xs={24} md={12}>
                <Form.Item
                  name="auditLogDays"
                  label={
                    <FieldLabel
                      title="操作审计日志保留天数"
                      fieldKey="retention.auditLogDays"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  rules={[{ required: true, message: '请输入保留天数（0 表示不自动清理）' }]}
                  extra="管理后台全量操作审计记录（SysAuditLog），0 表示不自动清理"
                >
                  <InputNumber min={0} max={3650} precision={0} addonAfter="天" style={{ width: '100%' }} />
                </Form.Item>
              </Col>

              <Col xs={24} md={12}>
                <Form.Item
                  name="openApiLogDays"
                  label={
                    <FieldLabel
                      title="OpenAPI 调用日志保留天数"
                      fieldKey="retention.openApiLogDays"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  rules={[{ required: true, message: '请输入保留天数（0 表示不自动清理）' }]}
                  extra="外部开放接口请求日志（OpenApiLog），0 表示不自动清理"
                >
                  <InputNumber min={0} max={3650} precision={0} addonAfter="天" style={{ width: '100%' }} />
                </Form.Item>
              </Col>

              <Col xs={24} md={12}>
                <Form.Item
                  name="recordingDays"
                  label={
                    <FieldLabel
                      title="远程录屏与视频文件保留天数"
                      fieldKey="retention.recordingDays"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  rules={[{ required: true, message: '请输入保留天数（0 表示不自动清理）' }]}
                  extra="自动同步删除过期录屏记录及本地 .mp4 文件（DeviceRecording），0 表示不自动清理"
                >
                  <InputNumber min={0} max={3650} precision={0} addonAfter="天" style={{ width: '100%' }} />
                </Form.Item>
              </Col>

              <Col xs={24} md={12}>
                <Form.Item
                  name="alertHistoryDays"
                  label={
                    <FieldLabel
                      title="告警触发历史保留天数"
                      fieldKey="retention.alertHistoryDays"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  rules={[{ required: true, message: '请输入保留天数（0 表示不自动清理）' }]}
                  extra="历史告警触发与确认记录（AlertHistory），0 表示不自动清理"
                >
                  <InputNumber min={0} max={3650} precision={0} addonAfter="天" style={{ width: '100%' }} />
                </Form.Item>
              </Col>

              <Col xs={24} md={12}>
                <Form.Item
                  name="appEventDays"
                  label={
                    <FieldLabel
                      title="应用变更事件保留天数"
                      fieldKey="retention.appEventDays"
                      fieldsMeta={fieldsMeta}
                    />
                  }
                  rules={[{ required: true, message: '请输入保留天数（0 表示不自动清理）' }]}
                  extra="设备应用安装、升级、卸载历史事件（DeviceAppEvent），0 表示不自动清理"
                >
                  <InputNumber min={0} max={3650} precision={0} addonAfter="天" style={{ width: '100%' }} />
                </Form.Item>
              </Col>
            </Row>

            <Divider style={{ margin: '12px 0 16px' }} />
            <Space wrap>
              <Button
                type="primary"
                icon={<SaveOutlined />}
                loading={savingSection === 'retention'}
                onClick={handleSaveRetention}
              >
                保存当前设置
              </Button>
              <Popconfirm
                title="确认恢复「数据保留策略」为启动初始默认值？"
                description="将还原各表自动清理天数与总开关为环境变量 / 配置文件 / 系统默认值。"
                okText="确认恢复"
                cancelText="取消"
                onConfirm={() => handleResetSection('retention')}
              >
                <Button icon={<UndoOutlined />} loading={resettingSection === 'retention'}>
                  恢复本板块初始默认值
                </Button>
              </Popconfirm>
            </Space>

            <Divider style={{ margin: '20px 0 16px' }} />
            <div
              style={{
                padding: '14px 16px',
                borderRadius: 8,
                background: '#fffbeb',
                border: '1px solid #fde68a',
              }}
            >
              <Space
                wrap
                style={{ width: '100%', justifyContent: 'space-between', alignItems: 'center' }}
              >
                <div>
                  <Typography.Text strong style={{ color: '#92400e' }}>
                    <ClearOutlined style={{ marginRight: 6 }} />
                    手动立即执行一次过期清理
                  </Typography.Text>
                  <div style={{ fontSize: 12, color: '#a16207', marginTop: 2 }}>
                    将按服务端当前已保存的保留天数立即清理各表超期记录（若刚修改了上方天数，请先点击「保存当前设置」）。
                  </div>
                </div>
                <Popconfirm
                  title="确认按当前保留策略立即清理过期数据？"
                  description="超期记录与过期本地录屏文件将被永久删除，无法恢复。"
                  okText="立即清理"
                  okButtonProps={{ danger: true }}
                  cancelText="取消"
                  onConfirm={handleRunRetentionNow}
                >
                  <Button danger icon={<DeleteOutlined />} loading={runningRetention}>
                    按当前保留策略立即清理过期数据
                  </Button>
                </Popconfirm>
              </Space>

              {purgeStats && (
                <Alert
                  style={{ marginTop: 12 }}
                  type="success"
                  showIcon
                  closable
                  onClose={() => setPurgeStats(null)}
                  message={`本次清理已完成，共删除 ${totalPurgedRows} 条过期记录`}
                  description={
                    <Space wrap size={[10, 6]} style={{ marginTop: 4 }}>
                      <Tag>状态快照：{purgeStats.statusSnapshots ?? 0} 条</Tag>
                      <Tag>设备日志：{purgeStats.deviceLogs ?? 0} 条</Tag>
                      <Tag>代理日志：{purgeStats.proxyLogs ?? 0} 条</Tag>
                      <Tag>审计日志：{purgeStats.auditLogs ?? 0} 条</Tag>
                      <Tag>OpenAPI 日志：{purgeStats.openApiLogs ?? 0} 条</Tag>
                      <Tag>录屏记录：{purgeStats.recordings ?? 0} 条</Tag>
                      <Tag>告警历史：{purgeStats.alertHistories ?? 0} 条</Tag>
                      <Tag>应用事件：{purgeStats.appEvents ?? 0} 条</Tag>
                    </Space>
                  }
                />
              )}
            </div>
          </Form>
        </div>
      ),
    },
  ];

  return (
    <PageContainer
      title="系统设置"
      subTitle="统一管理平台品牌与接入地址、高德地图全局密钥与安全代理、认证安全热重载及历史数据自动保留策略"
      extra={[
        settings?.meta?.setupFileSynced ? (
          <Tooltip key="synced" title="当前已关联 data/setup.yaml，保存相关字段时将自动原子回写">
            <Tag color="geekblue" icon={<InfoCircleOutlined />} style={{ marginInlineEnd: 0 }}>
              setup.yaml 联动
            </Tag>
          </Tooltip>
        ) : null,
        settings?.meta?.updatedAt ? (
          <Typography.Text key="updated" type="secondary" style={{ fontSize: 12 }}>
            最近保存：{formatTime(settings.meta.updatedAt)}
          </Typography.Text>
        ) : null,
        <Button key="reload" icon={<ReloadOutlined />} loading={loading} onClick={loadSettings}>
          刷新配置
        </Button>,
      ].filter(Boolean)}
    >
      <Spin spinning={loading}>
        <ProCard
          bordered
          tabs={{
            activeKey: activeTab,
            onChange: handleTabChange,
            destroyInactiveTabPane: false,
            items: tabItems,
          }}
        />
      </Spin>
    </PageContainer>
  );
};

export default SystemSettingsPage;
