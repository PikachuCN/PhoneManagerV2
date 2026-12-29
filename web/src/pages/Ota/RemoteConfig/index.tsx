import {
  AndroidOutlined,
  BellOutlined,
  CheckCircleOutlined,
  DashboardOutlined,
  DeleteOutlined,
  DownOutlined,
  EyeInvisibleOutlined,
  GlobalOutlined,
  LockOutlined,
  PlusOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
  SaveOutlined,
  ThunderboltOutlined,
  WifiOutlined,
} from '@ant-design/icons';
import {
  PageContainer,
  ProCard,
  ProFormDependency,
  ProFormSelect,
  ProFormText,
  ProFormTextArea,
  ProTable,
} from '@ant-design/pro-components';
import type { ActionType, ProColumns } from '@ant-design/pro-components';
import {
  Alert,
  Button,
  Col,
  Divider,
  Input,
  InputNumber,
  Popconfirm,
  Row,
  Segmented,
  Select,
  Space,
  Switch,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd';
import type { InputRef } from 'antd';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { WorkspaceModalForm } from '@/components/Layout/WorkspaceModal';
import { isLoopbackUrl } from '@/components/Network/PhoneProbeModal';
import {
  isLanOrPrivateUrl,
  isValidHttpServerUrl,
  parseMultilineServerUrls,
} from '@/components/Ota/BootstrapApkPanel';
import { listDeviceGroups } from '@/services/deviceGroup';
import {
  batchSaveRemoteConfigs,
  deleteRemoteConfig,
  getRemoteConfigCatalog,
  listRemoteConfigs,
  saveRemoteConfig,
} from '@/services/remoteConfig';
import { formatTime } from '@/utils/format';
import LockedScreenConfigCard from './LockedScreenConfigCard';
import {
  DEFAULT_LOCKED_SCREEN_CONFIG,
  DYNAMIC_VARIABLES,
  KEY_LOCKED_SCREEN_CONFIG,
  KEY_NOTIFICATION_BODY,
  KEY_NOTIFICATION_CHANNEL,
  KEY_NOTIFICATION_SUBTEXT,
  KEY_NOTIFICATION_TITLE,
  buildPreviewTemplateVars,
  formatLockedScreenSummary,
  renderTemplate,
} from './templateHelpers';

const KEY_OPS_PWD_REQUIRED = 'security.opsPasswordRequired';
const KEY_OPS_PWD_HASH = 'security.opsPasswordHash';
const KEY_KEEPALIVE_MODE = 'keepalive.mode';
const KEY_TUNNEL_CELLULAR_FAILOVER = 'keepalive.tunnelCellularFailover';
const KEY_DAILY_QUOTA_MB = 'traffic.dailyQuotaMb';
const KEY_MONTHLY_QUOTA_MB = 'traffic.monthlyQuotaMb';
const KEY_AUTO_CIRCUIT_BREAK = 'traffic.autoCircuitBreak';
const KEY_QUOTA_METRIC = 'traffic.quotaMetric';
const KEY_UI_SHOW_PUBLIC_IP = 'ui.showPublicIp';
const KEY_UI_SHOW_PROXY_PORT = 'ui.showProxyPort';
const KEY_UI_SHOW_HARDWARE_IDS = 'ui.showHardwareIds';
const KEY_SERVER_URLS = 'server.urls';
const KEY_SERVER_PREFER_LAN = 'server.preferLan';

const POLICY_KEYS = [
  KEY_OPS_PWD_REQUIRED,
  KEY_OPS_PWD_HASH,
  KEY_KEEPALIVE_MODE,
  KEY_TUNNEL_CELLULAR_FAILOVER,
  KEY_DAILY_QUOTA_MB,
  KEY_MONTHLY_QUOTA_MB,
  KEY_AUTO_CIRCUIT_BREAK,
  KEY_QUOTA_METRIC,
  KEY_UI_SHOW_PUBLIC_IP,
  KEY_UI_SHOW_PROXY_PORT,
  KEY_UI_SHOW_HARDWARE_IDS,
  KEY_SERVER_URLS,
  KEY_SERVER_PREFER_LAN,
] as const;

type KeepaliveMode = 'smart' | 'aggressive' | 'standard';
type QuotaMetric = 'cellular_and_proxy' | 'agent_total';

const DEFAULT_POLICY_CFG = {
  opsPasswordRequired: false,
  keepaliveMode: 'smart' as KeepaliveMode,
  tunnelCellularFailover: true,
  dailyQuotaMb: 0,
  monthlyQuotaMb: 0,
  autoCircuitBreak: true,
  quotaMetric: 'cellular_and_proxy' as QuotaMetric,
  showPublicIp: true,
  showProxyPort: true,
  showHardwareIds: true,
  serverUrlsText: '',
  serverPreferLan: true,
};

function parseBoolConfig(raw: string | undefined, fallback: boolean): boolean {
  if (raw == null || raw.trim() === '') return fallback;
  const lowered = raw.trim().toLowerCase();
  if (['true', '1', 'yes', 'on'].includes(lowered)) return true;
  if (['false', '0', 'no', 'off'].includes(lowered)) return false;
  return fallback;
}

function parseIntConfig(raw: string | undefined, fallback: number): number {
  if (raw == null || raw.trim() === '') return fallback;
  const n = Number(raw.trim());
  return Number.isFinite(n) && n >= 0 ? Math.floor(n) : fallback;
}

const DEFAULT_NOTIFICATION_CFG = {
  titleTemplate: 'PhoneManager · {mode}',
  bodyTemplate: '{status} · {network}',
  subTextTemplate: '',
  channelName: 'PhoneManager 企业托管服务',
};

interface NotificationPreset {
  key: string;
  label: string;
  titleTemplate: string;
  bodyTemplate: string;
  subTextTemplate: string;
  channelName: string;
}

const NOTIFICATION_PRESETS: NotificationPreset[] = [
  {
    key: 'brand_device',
    label: '企业品牌 + 本机名',
    titleTemplate: '星辰企业托管 · {deviceName}',
    bodyTemplate: '{groupName} · {status} · {network}',
    subTextTemplate: '企业托管',
    channelName: '企业设备托管服务',
  },
  {
    key: 'group_device_asset',
    label: '分组 + 本机名 + 资产号',
    titleTemplate: '{groupName} · {deviceName} · {assetCode}',
    bodyTemplate: '{mode} · {status} · {network} · {publicIp}',
    subTextTemplate: '',
    channelName: 'PhoneManager 资产监控服务',
  },
  {
    key: 'owner_wechat_traffic',
    label: '归属人 + 微信号 + 今日流量',
    titleTemplate: '{assetCode} · {ownerName} · {wechatAccount}',
    bodyTemplate: '{status} · 今日 {todayTraffic} · {network}',
    subTextTemplate: '{groupName}',
    channelName: 'PhoneManager 业务手机托管',
  },
  {
    key: 'classic',
    label: '默认经典样式',
    titleTemplate: DEFAULT_NOTIFICATION_CFG.titleTemplate,
    bodyTemplate: DEFAULT_NOTIFICATION_CFG.bodyTemplate,
    subTextTemplate: DEFAULT_NOTIFICATION_CFG.subTextTemplate,
    channelName: DEFAULT_NOTIFICATION_CFG.channelName,
  },
];

function formatRemotePushToast(
  prefix: string,
  res?: Pick<API.RemoteConfigBatchResult, 'pushedOnline' | 'totalOnline'>,
): string {
  const pushed = res?.pushedOnline ?? 0;
  const total = res?.totalOnline ?? 0;
  if (total > pushed) {
    return `${prefix}，已实时推送至 ${pushed}/${total} 台在线设备（离线设备重连后自动同步）`;
  }
  return `${prefix}，已实时推送至 ${pushed} 台在线设备（离线设备重连后自动同步）`;
}

const RemoteConfigPage: React.FC = () => {
  const actionRef = useRef<ActionType>();
  const titleInputRef = useRef<InputRef>(null);
  const bodyInputRef = useRef<InputRef>(null);
  const subTextInputRef = useRef<InputRef>(null);

  const [groups, setGroups] = useState<API.DeviceGroup[]>([]);
  const [catalog, setCatalog] = useState<API.RemoteConfigCatalogItem[]>([]);
  const [scopeGroupId, setScopeGroupId] = useState<number>(0);

  // 下方表格新增/编辑弹窗
  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<Partial<API.RemoteConfigItem> | null>(null);
  const [editLoadingId, setEditLoadingId] = useState<number | null>(null);

  // 顶部通知栏可视化编辑器状态
  const [titleTemplate, setTitleTemplate] = useState(DEFAULT_NOTIFICATION_CFG.titleTemplate);
  const [bodyTemplate, setBodyTemplate] = useState(DEFAULT_NOTIFICATION_CFG.bodyTemplate);
  const [subTextTemplate, setSubTextTemplate] = useState(DEFAULT_NOTIFICATION_CFG.subTextTemplate);
  const [channelName, setChannelName] = useState(DEFAULT_NOTIFICATION_CFG.channelName);
  const [activeField, setActiveField] = useState<'title' | 'body' | 'subText'>('title');
  const [previewTheme, setPreviewTheme] = useState<'light' | 'dark'>('light');
  const [simulateEmptyAsset, setSimulateEmptyAsset] = useState(false);
  const [notifSaving, setNotifSaving] = useState(false);
  const [notifResetting, setNotifResetting] = useState(false);
  const [notifLoading, setNotifLoading] = useState(false);
  const [scopeNotifRecords, setScopeNotifRecords] = useState<Record<string, API.RemoteConfigItem>>({});

  // 未解锁界面策略配置状态
  const [lockedScreenRaw, setLockedScreenRaw] = useState<string>('');
  const [hasLockedScreenOverride, setHasLockedScreenOverride] = useState<boolean>(false);

  // 客户端安全、息屏保活、流量默认限额与敏感项显隐面板状态
  const [opsPasswordRequired, setOpsPasswordRequired] = useState<boolean>(
    DEFAULT_POLICY_CFG.opsPasswordRequired,
  );
  const [opsPasswordInput, setOpsPasswordInput] = useState<string>('');
  const [hasEffectiveOpsPassword, setHasEffectiveOpsPassword] = useState<boolean>(false);
  const [hasScopeOpsPassword, setHasScopeOpsPassword] = useState<boolean>(false);
  const [keepaliveMode, setKeepaliveMode] = useState<KeepaliveMode>(DEFAULT_POLICY_CFG.keepaliveMode);
  const [tunnelCellularFailover, setTunnelCellularFailover] = useState<boolean>(
    DEFAULT_POLICY_CFG.tunnelCellularFailover,
  );
  const [dailyQuotaMb, setDailyQuotaMb] = useState<number>(DEFAULT_POLICY_CFG.dailyQuotaMb);
  const [monthlyQuotaMb, setMonthlyQuotaMb] = useState<number>(DEFAULT_POLICY_CFG.monthlyQuotaMb);
  const [autoCircuitBreak, setAutoCircuitBreak] = useState<boolean>(
    DEFAULT_POLICY_CFG.autoCircuitBreak,
  );
  const [quotaMetric, setQuotaMetric] = useState<QuotaMetric>(DEFAULT_POLICY_CFG.quotaMetric);
  const [showPublicIp, setShowPublicIp] = useState<boolean>(DEFAULT_POLICY_CFG.showPublicIp);
  const [showProxyPort, setShowProxyPort] = useState<boolean>(DEFAULT_POLICY_CFG.showProxyPort);
  const [showHardwareIds, setShowHardwareIds] = useState<boolean>(
    DEFAULT_POLICY_CFG.showHardwareIds,
  );
  const [serverUrlsText, setServerUrlsText] = useState<string>(DEFAULT_POLICY_CFG.serverUrlsText);
  const [serverPreferLan, setServerPreferLan] = useState<boolean>(
    DEFAULT_POLICY_CFG.serverPreferLan,
  );
  const [policySaving, setPolicySaving] = useState(false);
  const [policyResetting, setPolicyResetting] = useState(false);
  const [clearingOpsPwd, setClearingOpsPwd] = useState(false);
  const [scopePolicyRecords, setScopePolicyRecords] = useState<
    Record<string, API.RemoteConfigItem>
  >({});

  useEffect(() => {
    Promise.all([
      listDeviceGroups().catch(() => []),
      getRemoteConfigCatalog().catch(() => []),
    ]).then(([g, c]) => {
      setGroups(Array.isArray(g) ? g : []);
      setCatalog(Array.isArray(c) ? c : []);
    });
  }, []);

  const catalogMap = useMemo(() => new Map(catalog.map((c) => [c.key, c])), [catalog]);
  const groupNameMap = useMemo(() => new Map(groups.map((g) => [g.id, g.name])), [groups]);

  // 根据当前作用域加载顶部可视化编辑器的生效文案（分组继承全局默认）
  const loadNotificationEditorState = useCallback(async (targetGroupId: number) => {
    setNotifLoading(true);
    try {
      const [globalList, groupList] = await Promise.all([
        listRemoteConfigs({ groupId: 0 }).catch(() => []),
        targetGroupId > 0 ? listRemoteConfigs({ groupId: targetGroupId }).catch(() => []) : Promise.resolve([]),
      ]);
      const globalMap = new Map<string, API.RemoteConfigItem>(
        (Array.isArray(globalList) ? globalList : []).map((item) => [item.cfgKey, item]),
      );
      const groupMap = new Map<string, API.RemoteConfigItem>(
        (Array.isArray(groupList) ? groupList : []).map((item) => [item.cfgKey, item]),
      );
      const currentMap = targetGroupId > 0 ? groupMap : globalMap;

      const pickVal = (key: string, builtInDefault: string) =>
        currentMap.get(key)?.value ?? globalMap.get(key)?.value ?? builtInDefault;

      setTitleTemplate(pickVal(KEY_NOTIFICATION_TITLE, DEFAULT_NOTIFICATION_CFG.titleTemplate));
      setBodyTemplate(pickVal(KEY_NOTIFICATION_BODY, DEFAULT_NOTIFICATION_CFG.bodyTemplate));
      setSubTextTemplate(pickVal(KEY_NOTIFICATION_SUBTEXT, DEFAULT_NOTIFICATION_CFG.subTextTemplate));
      setChannelName(pickVal(KEY_NOTIFICATION_CHANNEL, DEFAULT_NOTIFICATION_CFG.channelName));

      const recObj: Record<string, API.RemoteConfigItem> = {};
      [
        KEY_NOTIFICATION_TITLE,
        KEY_NOTIFICATION_BODY,
        KEY_NOTIFICATION_SUBTEXT,
        KEY_NOTIFICATION_CHANNEL,
      ].forEach((k) => {
        const hit = currentMap.get(k);
        if (hit) recObj[k] = hit;
      });
      setScopeNotifRecords(recObj);

      // 同步加载未解锁界面策略配置
      setLockedScreenRaw(pickVal(KEY_LOCKED_SCREEN_CONFIG, ''));
      setHasLockedScreenOverride(
        Boolean(targetGroupId > 0 && groupMap.has(KEY_LOCKED_SCREEN_CONFIG)),
      );

      // 同步加载客户端安全、息屏保活、流量默认限额与敏感项显隐面板配置
      const pickPolicyVal = (key: string) =>
        currentMap.has(key) ? currentMap.get(key)?.value : globalMap.get(key)?.value;

      setOpsPasswordRequired(
        parseBoolConfig(pickPolicyVal(KEY_OPS_PWD_REQUIRED), DEFAULT_POLICY_CFG.opsPasswordRequired),
      );
      const effectivePwdHash = String(pickPolicyVal(KEY_OPS_PWD_HASH) ?? '').trim();
      const scopePwdHash = String(currentMap.get(KEY_OPS_PWD_HASH)?.value ?? '').trim();
      setHasEffectiveOpsPassword(Boolean(effectivePwdHash));
      setHasScopeOpsPassword(Boolean(scopePwdHash));
      setOpsPasswordInput('');

      const rawMode = String(pickPolicyVal(KEY_KEEPALIVE_MODE) ?? '').trim();
      setKeepaliveMode(
        rawMode === 'aggressive' || rawMode === 'standard' || rawMode === 'smart'
          ? rawMode
          : DEFAULT_POLICY_CFG.keepaliveMode,
      );
      setTunnelCellularFailover(
        parseBoolConfig(
          pickPolicyVal(KEY_TUNNEL_CELLULAR_FAILOVER),
          DEFAULT_POLICY_CFG.tunnelCellularFailover,
        ),
      );
      setDailyQuotaMb(
        parseIntConfig(pickPolicyVal(KEY_DAILY_QUOTA_MB), DEFAULT_POLICY_CFG.dailyQuotaMb),
      );
      setMonthlyQuotaMb(
        parseIntConfig(pickPolicyVal(KEY_MONTHLY_QUOTA_MB), DEFAULT_POLICY_CFG.monthlyQuotaMb),
      );
      setAutoCircuitBreak(
        parseBoolConfig(pickPolicyVal(KEY_AUTO_CIRCUIT_BREAK), DEFAULT_POLICY_CFG.autoCircuitBreak),
      );
      const rawMetric = String(pickPolicyVal(KEY_QUOTA_METRIC) ?? '').trim();
      setQuotaMetric(
        rawMetric === 'agent_total' || rawMetric === 'cellular_and_proxy'
          ? rawMetric
          : DEFAULT_POLICY_CFG.quotaMetric,
      );
      setShowPublicIp(
        parseBoolConfig(pickPolicyVal(KEY_UI_SHOW_PUBLIC_IP), DEFAULT_POLICY_CFG.showPublicIp),
      );
      setShowProxyPort(
        parseBoolConfig(pickPolicyVal(KEY_UI_SHOW_PROXY_PORT), DEFAULT_POLICY_CFG.showProxyPort),
      );
      setShowHardwareIds(
        parseBoolConfig(
          pickPolicyVal(KEY_UI_SHOW_HARDWARE_IDS),
          DEFAULT_POLICY_CFG.showHardwareIds,
        ),
      );
      const rawServerUrls = String(pickPolicyVal(KEY_SERVER_URLS) ?? '').trim();
      setServerUrlsText(
        rawServerUrls ? parseMultilineServerUrls(rawServerUrls).join('\n') : '',
      );
      setServerPreferLan(
        parseBoolConfig(
          pickPolicyVal(KEY_SERVER_PREFER_LAN),
          DEFAULT_POLICY_CFG.serverPreferLan,
        ),
      );

      const policyRecObj: Record<string, API.RemoteConfigItem> = {};
      POLICY_KEYS.forEach((k) => {
        const hit = currentMap.get(k);
        if (hit) policyRecObj[k] = hit;
      });
      setScopePolicyRecords(policyRecObj);
    } finally {
      setNotifLoading(false);
    }
  }, []);

  useEffect(() => {
    loadNotificationEditorState(scopeGroupId);
  }, [scopeGroupId, loadNotificationEditorState]);

  const handleInsertVariable = (token: string) => {
    const fieldMap = {
      title: { text: titleTemplate, setter: setTitleTemplate, ref: titleInputRef },
      body: { text: bodyTemplate, setter: setBodyTemplate, ref: bodyInputRef },
      subText: { text: subTextTemplate, setter: setSubTextTemplate, ref: subTextInputRef },
    } as const;
    const { text: currentText, setter, ref } = fieldMap[activeField];
    const inputEl = ref.current?.input;

    if (inputEl && typeof inputEl.selectionStart === 'number' && typeof inputEl.selectionEnd === 'number') {
      const start = inputEl.selectionStart;
      const end = inputEl.selectionEnd;
      const next = `${currentText.slice(0, start)}${token}${currentText.slice(end)}`;
      setter(next);
      window.setTimeout(() => {
        inputEl.focus();
        const cursor = start + token.length;
        inputEl.setSelectionRange(cursor, cursor);
      }, 0);
    } else {
      const sep = currentText.trim() ? ' · ' : '';
      setter(`${currentText}${sep}${token}`);
      window.setTimeout(() => ref.current?.focus(), 0);
    }
  };

  const applyPreset = (preset: NotificationPreset) => {
    setTitleTemplate(preset.titleTemplate);
    setBodyTemplate(preset.bodyTemplate);
    setSubTextTemplate(preset.subTextTemplate);
    setChannelName(preset.channelName);
    message.info(`已填充「${preset.label}」模板，点击「保存并热下发」即可实时推送`);
  };

  const handleSaveNotificationTemplates = async () => {
    if (!titleTemplate.trim() || !bodyTemplate.trim() || !channelName.trim()) {
      message.warning('第一行标题、第二行正文与系统通知渠道名称均不能为空');
      return;
    }
    setNotifSaving(true);
    try {
      const items: { key: string; value: string; fallbackDesc: string }[] = [
        {
          key: KEY_NOTIFICATION_TITLE,
          value: titleTemplate.trim(),
          fallbackDesc: '下拉通知栏第一行标题模板（支持动态变量）',
        },
        {
          key: KEY_NOTIFICATION_BODY,
          value: bodyTemplate.trim(),
          fallbackDesc: '下拉通知栏第二行正文模板（支持动态变量）',
        },
        {
          key: KEY_NOTIFICATION_SUBTEXT,
          value: subTextTemplate.trim(),
          fallbackDesc: 'Android 通知卡片顶部可选副标题头标模板（支持动态变量，留空不显示）',
        },
        {
          key: KEY_NOTIFICATION_CHANNEL,
          value: channelName.trim(),
          fallbackDesc: 'Android 系统常驻通知渠道显示名称',
        },
      ];

      const res = await batchSaveRemoteConfigs({
        groupId: scopeGroupId,
        items: items.map((item) => {
          const existing = scopeNotifRecords[item.key];
          const meta = catalogMap.get(item.key);
          return {
            cfgKey: item.key,
            value: item.value,
            valueType: 'string',
            description: existing?.description || meta?.description || item.fallbackDesc,
          };
        }),
      });
      const prefix =
        scopeGroupId > 0
          ? `已保存分组「${groupNameMap.get(scopeGroupId) || `#${scopeGroupId}`}」的通知栏覆盖文案`
          : '已保存全局默认通知栏文案';
      message.success(formatRemotePushToast(prefix, res));
      await loadNotificationEditorState(scopeGroupId);
      actionRef.current?.reload();
    } finally {
      setNotifSaving(false);
    }
  };

  const handleResetNotificationDefaults = async () => {
    setNotifResetting(true);
    try {
      if (scopeGroupId > 0) {
        const keysToDelete = [
          KEY_NOTIFICATION_TITLE,
          KEY_NOTIFICATION_BODY,
          KEY_NOTIFICATION_SUBTEXT,
          KEY_NOTIFICATION_CHANNEL,
        ].filter((k) => Boolean(scopeNotifRecords[k]));
        if (keysToDelete.length > 0) {
          const res = await batchSaveRemoteConfigs({
            groupId: scopeGroupId,
            items: [],
            deleteKeys: keysToDelete,
          });
          message.success(
            formatRemotePushToast('已清除当前分组的通知栏覆盖配置并恢复继承全局默认', res),
          );
        } else {
          message.info('当前分组未设置独立覆盖，已处于继承全局默认状态');
        }
      } else {
        const res = await batchSaveRemoteConfigs({
          groupId: 0,
          items: [
            {
              cfgKey: KEY_NOTIFICATION_TITLE,
              value: DEFAULT_NOTIFICATION_CFG.titleTemplate,
              valueType: 'string',
              description:
                catalogMap.get(KEY_NOTIFICATION_TITLE)?.description || '下拉通知栏第一行标题模板',
            },
            {
              cfgKey: KEY_NOTIFICATION_BODY,
              value: DEFAULT_NOTIFICATION_CFG.bodyTemplate,
              valueType: 'string',
              description:
                catalogMap.get(KEY_NOTIFICATION_BODY)?.description || '下拉通知栏第二行正文模板',
            },
            {
              cfgKey: KEY_NOTIFICATION_SUBTEXT,
              value: DEFAULT_NOTIFICATION_CFG.subTextTemplate,
              valueType: 'string',
              description:
                catalogMap.get(KEY_NOTIFICATION_SUBTEXT)?.description ||
                'Android 通知卡片顶部可选副标题头标模板（留空不显示）',
            },
            {
              cfgKey: KEY_NOTIFICATION_CHANNEL,
              value: DEFAULT_NOTIFICATION_CFG.channelName,
              valueType: 'string',
              description:
                catalogMap.get(KEY_NOTIFICATION_CHANNEL)?.description ||
                'Android 系统通知渠道名称',
            },
          ],
        });
        message.success(formatRemotePushToast('全局通知栏文案已恢复为默认经典样式', res));
      }
      await loadNotificationEditorState(scopeGroupId);
      actionRef.current?.reload();
    } finally {
      setNotifResetting(false);
    }
  };

  const parsedPolicyServerUrls = useMemo(
    () => parseMultilineServerUrls(serverUrlsText),
    [serverUrlsText],
  );

  const handleSaveClientPolicies = async () => {
    const newPlainPwd = opsPasswordInput.trim();
    if (opsPasswordRequired && !hasEffectiveOpsPassword && !newPlainPwd) {
      message.warning('启用客户端管理员密码锁前，请先输入一个新的管理员密码');
      return;
    }

    const invalidServerUrl = parsedPolicyServerUrls.find((u) => !isValidHttpServerUrl(u));
    if (invalidServerUrl) {
      message.warning(`多服务器地址格式无效（必须以 http:// 或 https:// 开头）：${invalidServerUrl}`);
      return;
    }
    if (parsedPolicyServerUrls.some((u) => isLoopbackUrl(u))) {
      message.warning('多服务器地址不能包含 localhost / 127.0.0.1 回环地址，请移除后再热下发');
      return;
    }

    setPolicySaving(true);
    try {
      const items: { key: string; value: string; valueType: string; fallbackDesc: string }[] = [
        {
          key: KEY_OPS_PWD_REQUIRED,
          value: opsPasswordRequired ? 'true' : 'false',
          valueType: 'bool',
          fallbackDesc: '客户端管理员密码锁（详情页与运维诊断解锁）是否启用',
        },
        {
          key: KEY_KEEPALIVE_MODE,
          value: keepaliveMode,
          valueType: 'string',
          fallbackDesc: 'Android 息屏保活模式（smart / aggressive / standard）',
        },
        {
          key: KEY_TUNNEL_CELLULAR_FAILOVER,
          value: tunnelCellularFailover ? 'true' : 'false',
          valueType: 'bool',
          fallbackDesc: 'Wi-Fi 息屏断流时管控隧道自动切 4G/5G 蜂窝容灾',
        },
        {
          key: KEY_DAILY_QUOTA_MB,
          value: String(Math.max(0, Math.floor(dailyQuotaMb || 0))),
          valueType: 'int',
          fallbackDesc: '全局/分组默认单机日流量限额（MB，0=不限）',
        },
        {
          key: KEY_MONTHLY_QUOTA_MB,
          value: String(Math.max(0, Math.floor(monthlyQuotaMb || 0))),
          valueType: 'int',
          fallbackDesc: '全局/分组默认单机月流量限额（MB，0=不限）',
        },
        {
          key: KEY_AUTO_CIRCUIT_BREAK,
          value: autoCircuitBreak ? 'true' : 'false',
          valueType: 'bool',
          fallbackDesc: '达到日/月流量限额时自动熔断 4G 代理转发（保留轻量心跳）',
        },
        {
          key: KEY_QUOTA_METRIC,
          value: quotaMetric,
          valueType: 'string',
          fallbackDesc: '流量配额计量口径（cellular_and_proxy / agent_total）',
        },
        {
          key: KEY_UI_SHOW_PUBLIC_IP,
          value: showPublicIp ? 'true' : 'false',
          valueType: 'bool',
          fallbackDesc: '手机端首页是否展示 4G 公网出口 IP',
        },
        {
          key: KEY_UI_SHOW_PROXY_PORT,
          value: showProxyPort ? 'true' : 'false',
          valueType: 'bool',
          fallbackDesc: '手机端首页是否展示专属 4G 代理端口',
        },
        {
          key: KEY_UI_SHOW_HARDWARE_IDS,
          value: showHardwareIds ? 'true' : 'false',
          valueType: 'bool',
          fallbackDesc: '手机端首页是否展示 IMEI / SN / UUID 硬件标识',
        },
        {
          key: KEY_SERVER_PREFER_LAN,
          value: serverPreferLan ? 'true' : 'false',
          valueType: 'bool',
          fallbackDesc: '多服务器地址是否优先连接内网并在回到公司 Wi-Fi 空闲时自动回切',
        },
      ];

      if (parsedPolicyServerUrls.length > 0 || scopePolicyRecords[KEY_SERVER_URLS]) {
        items.push({
          key: KEY_SERVER_URLS,
          value: parsedPolicyServerUrls.join('\n'),
          valueType: 'string',
          fallbackDesc: '多服务器接入地址列表（换行或逗号分隔，支持内外网自动切换与热更新）',
        });
      }

      if (newPlainPwd) {
        items.push({
          key: KEY_OPS_PWD_HASH,
          value: newPlainPwd,
          valueType: 'string',
          fallbackDesc: '客户端管理员密码（详情页与运维诊断解锁）加盐 SHA-256 哈希（服务端自动转换，不存明文）',
        });
      }

      const res = await batchSaveRemoteConfigs({
        groupId: scopeGroupId,
        items: items.map((item) => {
          const existing = scopePolicyRecords[item.key];
          const meta = catalogMap.get(item.key);
          return {
            cfgKey: item.key,
            value: item.value,
            valueType: item.valueType,
            description: existing?.description || meta?.description || item.fallbackDesc,
          };
        }),
      });
      setOpsPasswordInput('');
      const prefix =
        scopeGroupId > 0
          ? `已保存分组「${groupNameMap.get(scopeGroupId) || `#${scopeGroupId}`}」的安全、保活、流量与多服务器策略`
          : '已保存全局默认安全、保活、流量、敏感项显隐与多服务器策略';
      message.success(formatRemotePushToast(prefix, res));
      await loadNotificationEditorState(scopeGroupId);
      actionRef.current?.reload();
    } finally {
      setPolicySaving(false);
    }
  };

  const handleClearOpsPassword = async () => {
    setClearingOpsPwd(true);
    try {
      const existing = scopePolicyRecords[KEY_OPS_PWD_HASH];
      const meta = catalogMap.get(KEY_OPS_PWD_HASH);
      const res = await batchSaveRemoteConfigs({
        groupId: scopeGroupId,
        items: [
          {
            cfgKey: KEY_OPS_PWD_HASH,
            value: '',
            valueType: 'string',
            description:
              existing?.description ||
              meta?.description ||
              '客户端管理员密码（详情页与运维诊断解锁）加盐 SHA-256 哈希（服务端自动转换，不存明文）',
          },
        ],
      });
      setOpsPasswordInput('');
      const prefix =
        scopeGroupId > 0
          ? '已清除当前分组的客户端管理员密码（如需恢复继承全局请点击恢复默认）'
          : '已清除全局客户端管理员密码';
      message.success(formatRemotePushToast(prefix, res));
      await loadNotificationEditorState(scopeGroupId);
      actionRef.current?.reload();
    } finally {
      setClearingOpsPwd(false);
    }
  };

  const handleResetClientPolicies = async () => {
    setPolicyResetting(true);
    try {
      if (scopeGroupId > 0) {
        const keysToDelete = POLICY_KEYS.filter((k) => Boolean(scopePolicyRecords[k]));
        if (keysToDelete.length > 0) {
          const res = await batchSaveRemoteConfigs({
            groupId: scopeGroupId,
            items: [],
            deleteKeys: keysToDelete,
          });
          message.success(
            formatRemotePushToast('已清除当前分组的安全/保活/流量/多服务器独立覆盖并恢复继承全局默认', res),
          );
        } else {
          message.info('当前分组未设置独立覆盖，已处于继承全局默认状态');
        }
      } else {
        const resetItems: { key: string; value: string; valueType: string; fallbackDesc: string }[] = [
          {
            key: KEY_OPS_PWD_REQUIRED,
            value: 'false',
            valueType: 'bool',
            fallbackDesc: '客户端管理员密码锁（详情页与运维诊断解锁）是否启用',
          },
          {
            key: KEY_KEEPALIVE_MODE,
            value: DEFAULT_POLICY_CFG.keepaliveMode,
            valueType: 'string',
            fallbackDesc: 'Android 息屏保活模式（smart / aggressive / standard）',
          },
          {
            key: KEY_TUNNEL_CELLULAR_FAILOVER,
            value: 'true',
            valueType: 'bool',
            fallbackDesc: 'Wi-Fi 息屏断流时管控隧道自动切 4G/5G 容灾',
          },
          {
            key: KEY_DAILY_QUOTA_MB,
            value: '0',
            valueType: 'int',
            fallbackDesc: '全局默认单机日流量限额（MB，0=不限）',
          },
          {
            key: KEY_MONTHLY_QUOTA_MB,
            value: '0',
            valueType: 'int',
            fallbackDesc: '全局默认单机月流量限额（MB，0=不限）',
          },
          {
            key: KEY_AUTO_CIRCUIT_BREAK,
            value: 'true',
            valueType: 'bool',
            fallbackDesc: '达到日/月流量限额时自动熔断 4G 代理转发',
          },
          {
            key: KEY_QUOTA_METRIC,
            value: DEFAULT_POLICY_CFG.quotaMetric,
            valueType: 'string',
            fallbackDesc: '流量配额计量口径（cellular_and_proxy / agent_total）',
          },
          {
            key: KEY_UI_SHOW_PUBLIC_IP,
            value: 'true',
            valueType: 'bool',
            fallbackDesc: '手机端首页是否展示 4G 公网出口 IP',
          },
          {
            key: KEY_UI_SHOW_PROXY_PORT,
            value: 'true',
            valueType: 'bool',
            fallbackDesc: '手机端首页是否展示专属 4G 代理端口',
          },
          {
            key: KEY_UI_SHOW_HARDWARE_IDS,
            value: 'true',
            valueType: 'bool',
            fallbackDesc: '手机端首页是否展示 IMEI / SN / UUID 硬件标识',
          },
          {
            key: KEY_SERVER_PREFER_LAN,
            value: 'true',
            valueType: 'bool',
            fallbackDesc: '多服务器地址是否优先连接内网并在回到公司 Wi-Fi 空闲时自动回切',
          },
        ];
        if (scopePolicyRecords[KEY_SERVER_URLS]) {
          resetItems.push({
            key: KEY_SERVER_URLS,
            value: '',
            valueType: 'string',
            fallbackDesc: '多服务器接入地址列表（换行或逗号分隔，支持内外网自动切换与热更新）',
          });
        }
        const res = await batchSaveRemoteConfigs({
          groupId: 0,
          items: resetItems.map((item) => {
            const existing = scopePolicyRecords[item.key];
            const meta = catalogMap.get(item.key);
            return {
              cfgKey: item.key,
              value: item.value,
              valueType: item.valueType,
              description: existing?.description || meta?.description || item.fallbackDesc,
            };
          }),
        });
        message.success(
          formatRemotePushToast('全局安全、保活、流量默认限额、敏感项显隐与多服务器策略已恢复默认值', res),
        );
      }
      await loadNotificationEditorState(scopeGroupId);
      actionRef.current?.reload();
    } finally {
      setPolicyResetting(false);
    }
  };

  const handleOpenEditModal = async (row: API.RemoteConfigItem) => {
    setEditLoadingId(row.id);
    let latest = row;
    try {
      const freshList = await listRemoteConfigs({ groupId: row.groupId });
      if (Array.isArray(freshList)) {
        const hit = freshList.find((i) => i.id === row.id);
        if (hit) latest = hit;
      }
    } catch {
      // fallback to row
    } finally {
      setEditLoadingId(null);
    }
    if (latest.cfgKey === KEY_OPS_PWD_HASH || latest.cfgKey === 'security.opsPassword') {
      setEditing({ ...latest, value: '' });
    } else if (latest.cfgKey === KEY_LOCKED_SCREEN_CONFIG && latest.value?.trim()) {
      const summary = formatLockedScreenSummary(latest.value);
      setEditing({ ...latest, value: summary.isValidJson ? summary.prettyJson : latest.value });
    } else {
      setEditing(latest);
    }
    setModalOpen(true);
  };

  // 实时预览渲染
  const previewVars = useMemo(() => {
    const selectedGroupName =
      scopeGroupId > 0 ? groupNameMap.get(scopeGroupId) || `分组 #${scopeGroupId}` : '华东直播组';
    return buildPreviewTemplateVars({
      groupName: selectedGroupName,
      emptyAssetCode: simulateEmptyAsset,
    });
  }, [scopeGroupId, groupNameMap, simulateEmptyAsset]);

  const renderedTitle = useMemo(
    () => renderTemplate(titleTemplate, previewVars, 'PhoneManager · 企业专机'),
    [titleTemplate, previewVars],
  );
  const renderedBody = useMemo(
    () => renderTemplate(bodyTemplate, previewVars, '在线已连接 · 5G 蜂窝就绪'),
    [bodyTemplate, previewVars],
  );
  const renderedSubText = useMemo(
    () => renderTemplate(subTextTemplate, previewVars, ''),
    [subTextTemplate, previewVars],
  );
  const renderedChannel = useMemo(
    () => channelName.trim() || DEFAULT_NOTIFICATION_CFG.channelName,
    [channelName],
  );

  const hasGroupOverride =
    scopeGroupId > 0 && Object.keys(scopeNotifRecords).length > 0;
  const hasGroupPolicyOverride =
    scopeGroupId > 0 && Object.keys(scopePolicyRecords).length > 0;
  const isDarkPreview = previewTheme === 'dark';

  const columns: ProColumns<API.RemoteConfigItem>[] = [
    {
      title: '配置键 (cfgKey)',
      dataIndex: 'cfgKey',
      width: 230,
      render: (_, r) => {
        const meta = catalogMap.get(r.cfgKey);
        return (
          <div style={{ minWidth: 0 }}>
            <Typography.Text
              strong
              className="pm-mono pm-nowrap-code"
              ellipsis={{ tooltip: r.cfgKey }}
              style={{ display: 'block', maxWidth: '100%' }}
            >
              {r.cfgKey}
            </Typography.Text>
            <div style={{ marginTop: 2 }}>
              {meta?.wiredSince ? (
                <Tag color="green" icon={<CheckCircleOutlined />} style={{ marginInlineEnd: 0 }}>
                  已接通 v{meta.wiredSince}
                </Tag>
              ) : (
                <Tag style={{ marginInlineEnd: 0 }}>自定义键</Tag>
              )}
            </div>
          </div>
        );
      },
    },
    {
      title: '作用域',
      width: 88,
      render: (_, r) =>
        r.groupId > 0 ? (
          <Tag color="blue" style={{ marginInlineEnd: 0 }}>
            {groupNameMap.get(r.groupId) || `分组 #${r.groupId}`}
          </Tag>
        ) : (
          <Tag color="purple" style={{ marginInlineEnd: 0 }}>
            全局默认
          </Tag>
        ),
    },
    {
      title: '配置值',
      dataIndex: 'value',
      width: 210,
      render: (_, r) => {
        const text = String(r.value ?? '');
        if (r.cfgKey === KEY_OPS_PWD_HASH || r.cfgKey === 'security.opsPassword') {
          return text.trim() ? (
            <Tag color="green" icon={<LockOutlined />} style={{ marginInlineEnd: 0 }}>
              已加密配置 (SHA-256)
            </Tag>
          ) : (
            <Tag color="default" style={{ marginInlineEnd: 0 }}>
              未设置
            </Tag>
          );
        }
        if (r.cfgKey === KEY_LOCKED_SCREEN_CONFIG) {
          const summary = formatLockedScreenSummary(text);
          if (summary.isEmpty) {
            return (
              <Tag color="default" style={{ marginInlineEnd: 0 }}>
                默认（标准业务档案）
              </Tag>
            );
          }
          return (
            <Tooltip
              overlayStyle={{ maxWidth: 480 }}
              title={
                <pre
                  style={{
                    margin: 0,
                    fontSize: 11,
                    whiteSpace: 'pre-wrap',
                    maxHeight: 360,
                    overflow: 'auto',
                  }}
                >
                  {summary.prettyJson}
                </pre>
              }
            >
              <Space size={[4, 4]} wrap>
                <Tag
                  color={summary.isValidJson ? 'blue' : 'error'}
                  style={{ marginInlineEnd: 0 }}
                >
                  {summary.isValidJson ? summary.presetLabel : 'JSON 格式异常'}
                </Tag>
                {summary.noticeEnabled && (
                  <Tag color="cyan" style={{ marginInlineEnd: 0 }}>
                    含公告
                  </Tag>
                )}
                {summary.unlockHidden && (
                  <Tag color="warning" style={{ marginInlineEnd: 0 }}>
                    隐藏解锁键
                  </Tag>
                )}
              </Space>
            </Tooltip>
          );
        }
        return (
          <Tooltip title={text}>
            <span style={{ display: 'inline-block', maxWidth: 186, verticalAlign: 'middle' }}>
              <Tag className="pm-mono pm-tag-ellipsis" style={{ maxWidth: 186, marginInlineEnd: 0 }}>
                {text}
              </Tag>
            </span>
          </Tooltip>
        );
      },
    },
    {
      title: '类型',
      dataIndex: 'valueType',
      width: 64,
      render: (_, r) => <Tag style={{ marginInlineEnd: 0 }}>{String(r.valueType || 'string')}</Tag>,
    },
    {
      title: '说明',
      dataIndex: 'description',
      width: 146,
      ellipsis: true,
      render: (_, r) => r.description || catalogMap.get(r.cfgKey)?.description || '-',
    },
    {
      title: '更新时间',
      dataIndex: 'updatedAt',
      width: 138,
      render: (_, r) => (
        <span style={{ whiteSpace: 'nowrap' }}>{formatTime(r.updatedAt, 'YYYY-MM-DD HH:mm')}</span>
      ),
    },
    {
      title: '操作',
      valueType: 'option',
      width: 108,
      render: (_, r) => [
        <Space key="actions" size={2} style={{ whiteSpace: 'nowrap' }}>
          <Button
            type="link"
            size="small"
            style={{ paddingInline: 2 }}
            loading={editLoadingId === r.id}
            onClick={() => handleOpenEditModal(r)}
          >
            修改
          </Button>
          <Popconfirm
            title="确认删除该配置项？"
            onConfirm={async () => {
              await deleteRemoteConfig(r.id);
              message.success('配置已删除');
              actionRef.current?.reload();
              loadNotificationEditorState(scopeGroupId);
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

  return (
    <PageContainer
      title="Agent 远程配置与通知栏热下发"
      subTitle="可视化定制 Android 下拉通知栏文案与未解锁界面展示策略，并管理安全、保活、流量限额与敏感项显隐；保存后经 Smux 反向隧道实时热推至在线手机"
    >
      {/* 顶部核心卡片：Agent 下拉通知栏文案与企业品牌可视化编辑器 */}
      <ProCard
        bordered
        loading={notifLoading && !titleTemplate}
        style={{
          marginBottom: 16,
          background: 'linear-gradient(135deg, #ffffff 0%, #f8fafc 100%)',
          borderColor: '#cbd5e1',
        }}
        headStyle={{ flexWrap: 'wrap', gap: 8 }}
        title={
          <Space wrap size={8}>
            <BellOutlined style={{ color: '#1677ff', fontSize: 18 }} />
            <span style={{ fontWeight: 600 }}>Agent 下拉通知栏文案与企业品牌可视化编辑器</span>
            {scopeGroupId > 0 ? (
              hasGroupOverride ? (
                <Tag color="blue" style={{ marginInlineEnd: 0 }}>
                  分组独立覆盖：{groupNameMap.get(scopeGroupId) || `分组 #${scopeGroupId}`}
                </Tag>
              ) : (
                <Tag color="default" style={{ marginInlineEnd: 0 }}>
                  当前分组继承全局默认（保存后生效独立覆盖）
                </Tag>
              )
            ) : (
              <Tag color="purple" style={{ marginInlineEnd: 0 }}>
                全局默认作用域 (Group 0)
              </Tag>
            )}
          </Space>
        }
        extra={
          <Space wrap size={8}>
            <Select
              style={{ width: 'min(220px, 100%)' }}
              value={scopeGroupId}
              onChange={setScopeGroupId}
              options={[
                { label: '全局默认配置 (Group 0)', value: 0 },
                ...groups.map((g) => ({ label: `分组覆盖: ${g.name}`, value: g.id })),
              ]}
            />
            <Popconfirm
              title={
                scopeGroupId > 0
                  ? '确认清除该分组的独立通知栏覆盖并恢复继承全局默认？'
                  : '确认将全局通知栏两行文案恢复为默认经典样式？'
              }
              onConfirm={handleResetNotificationDefaults}
            >
              <Button icon={<ReloadOutlined />} loading={notifResetting}>
                恢复默认
              </Button>
            </Popconfirm>
            <Button
              type="primary"
              icon={<SaveOutlined />}
              loading={notifSaving}
              onClick={handleSaveNotificationTemplates}
            >
              保存并热下发
            </Button>
          </Space>
        }
      >
        <Row gutter={[24, 20]} align="top">
          {/* 左侧：模板编辑 + 快捷预设 + 动态变量点击插入 */}
          <Col xs={24} lg={14}>
            <Space direction="vertical" size={14} style={{ width: '100%' }}>
              {/* 快捷样式预设 */}
              <div
                style={{
                  background: '#f1f5f9',
                  border: '1px solid #e2e8f0',
                  borderRadius: 8,
                  padding: '8px 12px',
                }}
              >
                <Space wrap size={8} align="center">
                  <Typography.Text strong style={{ fontSize: 12, color: '#334155' }}>
                    快捷样式预设：
                  </Typography.Text>
                  {NOTIFICATION_PRESETS.map((preset) => (
                    <Button key={preset.key} size="small" onClick={() => applyPreset(preset)}>
                      {preset.label}
                    </Button>
                  ))}
                </Space>
              </div>

              {/* 四项模板输入框 */}
              <div>
                <div
                  style={{
                    display: 'flex',
                    justifyContent: 'space-between',
                    marginBottom: 4,
                    fontSize: 13,
                  }}
                >
                  <span>
                    <b>第一行标题模板</b>{' '}
                    <Typography.Text code className="pm-mono" style={{ fontSize: 11 }}>
                      {KEY_NOTIFICATION_TITLE}
                    </Typography.Text>
                  </span>
                  {activeField === 'title' && (
                    <Tag color="processing" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                      当前插入目标
                    </Tag>
                  )}
                </div>
                <Input
                  ref={titleInputRef}
                  value={titleTemplate}
                  onFocus={() => setActiveField('title')}
                  onChange={(e) => setTitleTemplate(e.target.value)}
                  placeholder="例如：星辰科技 · {deviceName}"
                  maxLength={120}
                />
              </div>

              <div>
                <div
                  style={{
                    display: 'flex',
                    justifyContent: 'space-between',
                    marginBottom: 4,
                    fontSize: 13,
                  }}
                >
                  <span>
                    <b>第二行正文模板</b>{' '}
                    <Typography.Text code className="pm-mono" style={{ fontSize: 11 }}>
                      {KEY_NOTIFICATION_BODY}
                    </Typography.Text>
                  </span>
                  {activeField === 'body' && (
                    <Tag color="processing" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                      当前插入目标
                    </Tag>
                  )}
                </div>
                <Input
                  ref={bodyInputRef}
                  value={bodyTemplate}
                  onFocus={() => setActiveField('body')}
                  onChange={(e) => setBodyTemplate(e.target.value)}
                  placeholder="例如：{groupName} · {status} · {network}"
                  maxLength={160}
                />
              </div>

              <div>
                <div
                  style={{
                    display: 'flex',
                    justifyContent: 'space-between',
                    marginBottom: 4,
                    fontSize: 13,
                  }}
                >
                  <span>
                    <b>顶部头标副文本模板（可选）</b>{' '}
                    <Typography.Text code className="pm-mono" style={{ fontSize: 11 }}>
                      {KEY_NOTIFICATION_SUBTEXT}
                    </Typography.Text>
                    <Typography.Text type="secondary" style={{ fontSize: 12, marginLeft: 8 }}>
                      （显示于通知卡片顶部应用名右侧，留空不显示）
                    </Typography.Text>
                  </span>
                  {activeField === 'subText' && (
                    <Tag color="processing" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                      当前插入目标
                    </Tag>
                  )}
                </div>
                <Input
                  ref={subTextInputRef}
                  value={subTextTemplate}
                  onFocus={() => setActiveField('subText')}
                  onChange={(e) => setSubTextTemplate(e.target.value)}
                  placeholder="可选，留空不显示；例如：{groupName} 或 企业托管"
                  maxLength={80}
                />
              </div>

              <div>
                <div style={{ marginBottom: 4, fontSize: 13 }}>
                  <b>系统通知渠道名称</b>{' '}
                  <Typography.Text code className="pm-mono" style={{ fontSize: 11 }}>
                    {KEY_NOTIFICATION_CHANNEL}
                  </Typography.Text>
                  <Typography.Text type="secondary" style={{ fontSize: 12, marginLeft: 8 }}>
                    （控制 Android 系统「应用通知设置」中的渠道分类名称）
                  </Typography.Text>
                </div>
                <Input
                  value={channelName}
                  onChange={(e) => setChannelName(e.target.value)}
                  placeholder="PhoneManager 企业托管服务"
                  maxLength={60}
                />
              </div>

              {/* 点击即插入的动态变量标签 */}
              <div
                style={{
                  background: '#ffffff',
                  border: '1px dashed #cbd5e1',
                  borderRadius: 8,
                  padding: '10px 12px',
                }}
              >
                <div style={{ fontSize: 12, color: '#475569', marginBottom: 8 }}>
                  点击下方动态变量标签，立即插入到当前焦点框（
                  <b>
                    {activeField === 'title'
                      ? '第一行标题'
                      : activeField === 'body'
                      ? '第二行正文'
                      : '顶部头标副文本'}
                  </b>
                  ）光标处；当设备资产号或分组为空时客户端将自动折叠多余分隔符：
                </div>
                <Space wrap size={[6, 8]}>
                  {DYNAMIC_VARIABLES.map((v) => (
                    <Tooltip
                      key={v.token}
                      title={`点击插入 ${v.token}（示例值：${v.sample}）`}
                    >
                      <Tag
                        color="blue"
                        className="pm-mono"
                        style={{
                          cursor: 'pointer',
                          userSelect: 'none',
                          marginInlineEnd: 0,
                          padding: '2px 8px',
                        }}
                        onMouseDown={(e) => e.preventDefault()}
                        onClick={() => handleInsertVariable(v.token)}
                      >
                        {v.token}{' '}
                        <span style={{ fontFamily: 'sans-serif', opacity: 0.85 }}>{v.label}</span>
                      </Tag>
                    </Tooltip>
                  ))}
                </Space>
              </div>
            </Space>
          </Col>

          {/* 右侧：Android 下拉通知栏仿真预览卡片 */}
          <Col xs={24} lg={10}>
            <div
              style={{
                borderRadius: 16,
                padding: 16,
                background: isDarkPreview
                  ? 'linear-gradient(160deg, #0f172a 0%, #1e293b 100%)'
                  : 'linear-gradient(160deg, #e2e8f0 0%, #cbd5e1 100%)',
                border: `1px solid ${isDarkPreview ? '#334155' : '#cbd5e1'}`,
                boxShadow: 'inset 0 1px 0 rgba(255,255,255,0.2)',
              }}
            >
              {/* 顶部控制条：亮暗主题 + 空资产号折叠测试 */}
              <div
                style={{
                  display: 'flex',
                  justifyContent: 'space-between',
                  alignItems: 'center',
                  flexWrap: 'wrap',
                  gap: 8,
                  marginBottom: 12,
                }}
              >
                <Typography.Text
                  strong
                  style={{
                    fontSize: 12,
                    color: isDarkPreview ? '#e2e8f0' : '#334155',
                  }}
                >
                  Android 下拉通知栏仿真预览
                </Typography.Text>
                <Segmented
                  size="small"
                  value={previewTheme}
                  onChange={(v) => setPreviewTheme(v as 'light' | 'dark')}
                  options={[
                    { label: '浅色', value: 'light' },
                    { label: '深色', value: 'dark' },
                  ]}
                />
              </div>

              {/* 模拟 Android 顶部状态栏 */}
              <div
                style={{
                  display: 'flex',
                  justifyContent: 'space-between',
                  alignItems: 'center',
                  fontSize: 11,
                  fontWeight: 600,
                  color: isDarkPreview ? '#cbd5e1' : '#334155',
                  padding: '0 6px 8px',
                }}
              >
                <span>14:32</span>
                <Space size={8}>
                  <span>5G</span>
                  <WifiOutlined />
                  <span>96%</span>
                </Space>
              </div>

              {/* 仿真 Material You 常驻通知卡片 */}
              <div
                style={{
                  background: isDarkPreview ? '#1f2937' : '#ffffff',
                  color: isDarkPreview ? '#f8fafc' : '#0f172a',
                  borderRadius: 20,
                  padding: '14px 16px',
                  boxShadow: isDarkPreview
                    ? '0 8px 24px rgba(0,0,0,0.45)'
                    : '0 8px 24px rgba(15,23,42,0.12)',
                  border: `1px solid ${isDarkPreview ? 'rgba(148,163,184,0.18)' : 'rgba(15,23,42,0.06)'}`,
                }}
              >
                <div
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    marginBottom: 8,
                  }}
                >
                  <Space size={8}>
                    <span
                      style={{
                        width: 22,
                        height: 22,
                        borderRadius: '50%',
                        background: 'linear-gradient(135deg, #2563eb 0%, #7c3aed 100%)',
                        color: '#fff',
                        display: 'inline-flex',
                        alignItems: 'center',
                        justifyContent: 'center',
                        fontSize: 12,
                      }}
                    >
                      <AndroidOutlined />
                    </span>
                    <span
                      style={{
                        fontSize: 12,
                        color: isDarkPreview ? '#e2e8f0' : '#334155',
                        fontWeight: 600,
                      }}
                    >
                      PhoneManager
                    </span>
                    {renderedSubText && (
                      <span
                        style={{
                          fontSize: 12,
                          color: isDarkPreview ? '#cbd5e1' : '#475569',
                          fontWeight: 500,
                        }}
                      >
                        · {renderedSubText}
                      </span>
                    )}
                    <span style={{ fontSize: 11, color: isDarkPreview ? '#64748b' : '#94a3b8' }}>
                      · 现在
                    </span>
                  </Space>
                  <span
                    style={{
                      width: 20,
                      height: 20,
                      borderRadius: '50%',
                      background: isDarkPreview ? 'rgba(255,255,255,0.08)' : '#f1f5f9',
                      display: 'inline-flex',
                      alignItems: 'center',
                      justifyContent: 'center',
                      fontSize: 10,
                      color: isDarkPreview ? '#94a3b8' : '#64748b',
                    }}
                  >
                    <DownOutlined />
                  </span>
                </div>

                {/* 第一行标题 */}
                <div
                  style={{
                    fontSize: 15,
                    fontWeight: 600,
                    lineHeight: 1.4,
                    color: isDarkPreview ? '#f8fafc' : '#0f172a',
                    wordBreak: 'break-word',
                  }}
                >
                  {renderedTitle}
                </div>

                {/* 第二行正文 */}
                <div
                  style={{
                    fontSize: 13,
                    lineHeight: 1.45,
                    marginTop: 4,
                    color: isDarkPreview ? '#cbd5e1' : '#475569',
                    wordBreak: 'break-word',
                  }}
                >
                  {renderedBody}
                </div>
              </div>

              <div
                style={{
                  marginTop: 10,
                  fontSize: 11.5,
                  color: isDarkPreview ? '#cbd5e1' : '#475569',
                  background: isDarkPreview ? 'rgba(15,23,42,0.45)' : 'rgba(255,255,255,0.65)',
                  borderRadius: 8,
                  padding: '6px 10px',
                }}
              >
                系统通知渠道设置名：<b>{renderedChannel}</b>（仅用于 Android
                系统「应用通知设置」中的渠道分类；卡片顶部应用名旁的短标由{' '}
                <code className="pm-mono">subTextTemplate</code> 控制）
              </div>

              <Divider
                style={{
                  margin: '12px 0 10px',
                  borderColor: isDarkPreview ? 'rgba(148,163,184,0.2)' : 'rgba(15,23,42,0.08)',
                }}
              />

              {/* 空资产号分隔符折叠测试开关 */}
              <div
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  gap: 8,
                  fontSize: 12,
                  color: isDarkPreview ? '#cbd5e1' : '#334155',
                }}
              >
                <span>模拟资产号为空（验证多余分隔符自动折叠）</span>
                <Switch
                  size="small"
                  checked={simulateEmptyAsset}
                  onChange={setSimulateEmptyAsset}
                />
              </div>
              <div
                style={{
                  marginTop: 6,
                  fontSize: 11,
                  color: isDarkPreview ? '#94a3b8' : '#64748b',
                }}
              >
                注：保存文案或修改设备名称、资产号、归属人、分组后，服务端将通过 Smux 反向隧道实时热推，在线手机 1 秒内刷新通知栏。
              </div>
            </div>
          </Col>
        </Row>
      </ProCard>

      {/* 第二核心卡片：Agent 未解锁界面（极简锁定模式）展示策略配置与手机预览 */}
      <LockedScreenConfigCard
        scopeGroupId={scopeGroupId}
        groups={groups}
        groupNameMap={groupNameMap}
        currentRawJson={lockedScreenRaw}
        hasScopeOverride={hasLockedScreenOverride}
        globalShowPublicIp={showPublicIp}
        globalShowProxyPort={showProxyPort}
        globalShowHardwareIds={showHardwareIds}
        loading={notifLoading}
        description={catalogMap.get(KEY_LOCKED_SCREEN_CONFIG)?.description}
        onScopeChange={setScopeGroupId}
        onSaved={async () => {
          await loadNotificationEditorState(scopeGroupId);
          actionRef.current?.reload();
        }}
      />

      {/* 第三核心卡片：客户端安全、息屏保活、流量默认限额与敏感项显隐 */}
      <ProCard
        bordered
        loading={notifLoading && Object.keys(scopePolicyRecords).length === 0 && !titleTemplate}
        style={{
          marginBottom: 16,
          background: 'linear-gradient(135deg, #ffffff 0%, #f8fafc 100%)',
          borderColor: '#cbd5e1',
        }}
        headStyle={{ flexWrap: 'wrap', gap: 8 }}
        title={
          <Space wrap size={8}>
            <SafetyCertificateOutlined style={{ color: '#0284c7', fontSize: 18 }} />
            <span style={{ fontWeight: 600 }}>
              客户端安全、息屏保活、流量默认限额与敏感项显隐
            </span>
            {scopeGroupId > 0 ? (
              hasGroupPolicyOverride ? (
                <Tag color="blue" style={{ marginInlineEnd: 0 }}>
                  分组独立覆盖：{groupNameMap.get(scopeGroupId) || `分组 #${scopeGroupId}`}
                </Tag>
              ) : (
                <Tag color="default" style={{ marginInlineEnd: 0 }}>
                  当前分组继承全局默认（保存后生效独立覆盖）
                </Tag>
              )
            ) : (
              <Tag color="purple" style={{ marginInlineEnd: 0 }}>
                全局默认作用域 (Group 0)
              </Tag>
            )}
          </Space>
        }
        extra={
          <Space wrap size={8}>
            <Select
              style={{ width: 'min(220px, 100%)' }}
              value={scopeGroupId}
              onChange={setScopeGroupId}
              options={[
                { label: '全局默认配置 (Group 0)', value: 0 },
                ...groups.map((g) => ({ label: `分组覆盖: ${g.name}`, value: g.id })),
              ]}
            />
            <Popconfirm
              title={
                scopeGroupId > 0
                  ? '确认清除该分组的安全/保活/流量/多服务器独立覆盖并恢复继承全局默认？'
                  : '确认将全局保活、流量默认限额、敏感项显隐与多服务器地址恢复为系统默认？（已设管理员密码不会被清空）'
              }
              onConfirm={handleResetClientPolicies}
            >
              <Button icon={<ReloadOutlined />} loading={policyResetting}>
                恢复默认
              </Button>
            </Popconfirm>
            <Button
              type="primary"
              icon={<SaveOutlined />}
              loading={policySaving}
              onClick={handleSaveClientPolicies}
            >
              保存并热下发
            </Button>
          </Space>
        }
      >
        <Row gutter={[16, 16]}>
          {/* 1. 客户端管理员密码（详情页与运维诊断解锁） */}
          <Col xs={24} lg={12}>
            <div
              style={{
                height: '100%',
                border: '1px solid #e2e8f0',
                borderRadius: 10,
                padding: '14px 16px',
                background: '#ffffff',
              }}
            >
              <div
                style={{
                  display: 'flex',
                  justifyContent: 'space-between',
                  alignItems: 'center',
                  flexWrap: 'wrap',
                  gap: 8,
                  marginBottom: 12,
                }}
              >
                <Space size={6}>
                  <LockOutlined style={{ color: '#2563eb' }} />
                  <Typography.Text strong>客户端管理员密码（详情页与运维诊断解锁）</Typography.Text>
                </Space>
                {hasEffectiveOpsPassword ? (
                  <Tag color="green" icon={<CheckCircleOutlined />} style={{ marginInlineEnd: 0 }}>
                    {scopeGroupId > 0 && !hasScopeOpsPassword
                      ? '继承全局加密密码 (SHA-256)'
                      : '已设置加密密码 (SHA-256)'}
                  </Tag>
                ) : (
                  <Tag color={opsPasswordRequired ? 'warning' : 'default'} style={{ marginInlineEnd: 0 }}>
                    未设置密码
                  </Tag>
                )}
              </div>

              <Space direction="vertical" size={12} style={{ width: '100%' }}>
                <div
                  style={{
                    display: 'flex',
                    justifyContent: 'space-between',
                    alignItems: 'center',
                    gap: 12,
                  }}
                >
                  <div>
                    <div style={{ fontSize: 13, fontWeight: 500 }}>启用客户端管理员密码锁</div>
                    <div style={{ fontSize: 12, color: '#64748b' }}>
                      Agent 默认以极简模式启动（展示状态卡与业务归属档案，隐藏流量、硬件/IP、健康检查与运维诊断）；输入管理员密码后解锁完整详情与运维诊断，离开应用或息屏 3 分钟自动回锁
                    </div>
                  </div>
                  <Switch checked={opsPasswordRequired} onChange={setOpsPasswordRequired} />
                </div>

                <div>
                  <div style={{ fontSize: 12, color: '#475569', marginBottom: 6 }}>
                    设置 / 重置客户端管理员密码（留空保留原密码；保存时服务端自动加盐 SHA-256 加密，绝不落盘明文；生成预配置 APK 时也可自动内置该哈希）：
                  </div>
                  <Space.Compact style={{ width: '100%' }}>
                    <Input.Password
                      value={opsPasswordInput}
                      onChange={(e) => setOpsPasswordInput(e.target.value)}
                      placeholder={
                        hasEffectiveOpsPassword
                          ? '留空保留当前密码，或输入新管理员密码覆盖'
                          : '请输入新管理员密码（建议 6 位以上）'
                      }
                      autoComplete="new-password"
                    />
                    {hasEffectiveOpsPassword && (
                      <Popconfirm
                        title="确认清除当前作用域的客户端管理员密码？"
                        description="清除后该作用域下管理员密码哈希将置空，客户端解锁详情页与运维诊断将不再要求输入密码。"
                        onConfirm={handleClearOpsPassword}
                      >
                        <Button danger loading={clearingOpsPwd}>
                          清除密码
                        </Button>
                      </Popconfirm>
                    )}
                  </Space.Compact>
                </div>
              </Space>
            </div>
          </Col>

          {/* 2. 息屏不断连保活与双网容灾 */}
          <Col xs={24} lg={12}>
            <div
              style={{
                height: '100%',
                border: '1px solid #e2e8f0',
                borderRadius: 10,
                padding: '14px 16px',
                background: '#ffffff',
              }}
            >
              <div style={{ marginBottom: 12 }}>
                <Space size={6}>
                  <ThunderboltOutlined style={{ color: '#d97706' }} />
                  <Typography.Text strong>息屏不断连保活与双网容灾</Typography.Text>
                </Space>
              </div>

              <Space direction="vertical" size={12} style={{ width: '100%' }}>
                <div>
                  <div style={{ fontSize: 12, color: '#475569', marginBottom: 6 }}>
                    息屏保活模式{' '}
                    <Typography.Text code className="pm-mono" style={{ fontSize: 11 }}>
                      {KEY_KEEPALIVE_MODE}
                    </Typography.Text>
                  </div>
                  <Select
                    style={{ width: '100%' }}
                    value={keepaliveMode}
                    onChange={(v) => setKeepaliveMode(v as KeepaliveMode)}
                    options={[
                      {
                        label: '智能息屏防杀 (smart) — 推荐，充电或国产严苛 ROM 自动强化',
                        value: 'smart',
                      },
                      {
                        label: '全天候强力 (aggressive) — 常驻零音量防杀与最高保活等级',
                        value: 'aggressive',
                      },
                      {
                        label: '标准省电 (standard) — 仅 WakeLock + WifiLock + 底层双探活',
                        value: 'standard',
                      },
                    ]}
                  />
                </div>

                <div
                  style={{
                    display: 'flex',
                    justifyContent: 'space-between',
                    alignItems: 'center',
                    gap: 12,
                  }}
                >
                  <div>
                    <div style={{ fontSize: 13, fontWeight: 500 }}>
                      Wi-Fi 息屏断流自动切 4G 容灾保在线
                    </div>
                    <div style={{ fontSize: 12, color: '#64748b' }}>
                      默认网络连败后管控隧道自动借用蜂窝网卡维持在线，亮屏 Wi-Fi 恢复后平滑迁回
                    </div>
                  </div>
                  <Switch
                    checked={tunnelCellularFailover}
                    onChange={setTunnelCellularFailover}
                  />
                </div>
              </Space>
            </div>
          </Col>

          {/* 3. 默认日/月流量限额与自动熔断 */}
          <Col xs={24} lg={12}>
            <div
              style={{
                height: '100%',
                border: '1px solid #e2e8f0',
                borderRadius: 10,
                padding: '14px 16px',
                background: '#ffffff',
              }}
            >
              <div style={{ marginBottom: 12 }}>
                <Space size={6}>
                  <DashboardOutlined style={{ color: '#0284c7' }} />
                  <Typography.Text strong>默认日 / 月流量限额与自动熔断</Typography.Text>
                </Space>
              </div>

              <Space direction="vertical" size={12} style={{ width: '100%' }}>
                <Row gutter={12}>
                  <Col xs={24} sm={12}>
                    <div style={{ fontSize: 12, color: '#475569', marginBottom: 6 }}>
                      默认日流量上限 (0=不限)
                    </div>
                    <InputNumber
                      style={{ width: '100%' }}
                      min={0}
                      precision={0}
                      addonAfter="MB"
                      value={dailyQuotaMb}
                      onChange={(v) => setDailyQuotaMb(typeof v === 'number' ? v : 0)}
                    />
                  </Col>
                  <Col xs={24} sm={12}>
                    <div style={{ fontSize: 12, color: '#475569', marginBottom: 6 }}>
                      默认月流量上限 (0=不限)
                    </div>
                    <InputNumber
                      style={{ width: '100%' }}
                      min={0}
                      precision={0}
                      addonAfter="MB"
                      value={monthlyQuotaMb}
                      onChange={(v) => setMonthlyQuotaMb(typeof v === 'number' ? v : 0)}
                    />
                  </Col>
                </Row>

                <div>
                  <div style={{ fontSize: 12, color: '#475569', marginBottom: 6 }}>
                    配额计量口径{' '}
                    <Typography.Text code className="pm-mono" style={{ fontSize: 11 }}>
                      {KEY_QUOTA_METRIC}
                    </Typography.Text>
                  </div>
                  <Select
                    style={{ width: '100%' }}
                    value={quotaMetric}
                    onChange={(v) => setQuotaMetric(v as QuotaMetric)}
                    options={[
                      {
                        label: '蜂窝与 4G 代理流量 (cellular_and_proxy) — 推荐，防 SIM 超流',
                        value: 'cellular_and_proxy',
                      },
                      {
                        label: 'Agent 进程全量流量 (agent_total) — 含 Wi-Fi 管控与 OTA',
                        value: 'agent_total',
                      },
                    ]}
                  />
                </div>

                <div
                  style={{
                    display: 'flex',
                    justifyContent: 'space-between',
                    alignItems: 'center',
                    gap: 12,
                  }}
                >
                  <div>
                    <div style={{ fontSize: 13, fontWeight: 500 }}>超额自动熔断 4G 代理转发</div>
                    <div style={{ fontSize: 12, color: '#64748b' }}>
                      达 100% 时双端暂停代理与蜂窝 OTA，保留低频管控心跳防失联
                    </div>
                  </div>
                  <Switch checked={autoCircuitBreak} onChange={setAutoCircuitBreak} />
                </div>
              </Space>
            </div>
          </Col>

          {/* 4. 客户端敏感项显隐 */}
          <Col xs={24} lg={12}>
            <div
              style={{
                height: '100%',
                border: '1px solid #e2e8f0',
                borderRadius: 10,
                padding: '14px 16px',
                background: '#ffffff',
              }}
            >
              <div style={{ marginBottom: 12 }}>
                <Space size={6}>
                  <EyeInvisibleOutlined style={{ color: '#7c3aed' }} />
                  <Typography.Text strong>手机端敏感信息显隐控制</Typography.Text>
                </Space>
              </div>

              <Space direction="vertical" size={14} style={{ width: '100%' }}>
                <div
                  style={{
                    display: 'flex',
                    justifyContent: 'space-between',
                    alignItems: 'center',
                    gap: 12,
                  }}
                >
                  <div>
                    <div style={{ fontSize: 13, fontWeight: 500 }}>显示 4G 公网出口 IP</div>
                    <div style={{ fontSize: 12, color: '#64748b' }}>
                      控制手机端本机看板是否展示公网 IP 及归属地（<code>{KEY_UI_SHOW_PUBLIC_IP}</code>）
                    </div>
                  </div>
                  <Switch checked={showPublicIp} onChange={setShowPublicIp} />
                </div>

                <div
                  style={{
                    display: 'flex',
                    justifyContent: 'space-between',
                    alignItems: 'center',
                    gap: 12,
                  }}
                >
                  <div>
                    <div style={{ fontSize: 13, fontWeight: 500 }}>显示专属 4G 代理端口</div>
                    <div style={{ fontSize: 12, color: '#64748b' }}>
                      控制业务档案卡是否展示专属 SOCKS5/HTTP 端口号（<code>{KEY_UI_SHOW_PROXY_PORT}</code>）
                    </div>
                  </div>
                  <Switch checked={showProxyPort} onChange={setShowProxyPort} />
                </div>

                <div
                  style={{
                    display: 'flex',
                    justifyContent: 'space-between',
                    alignItems: 'center',
                    gap: 12,
                  }}
                >
                  <div>
                    <div style={{ fontSize: 13, fontWeight: 500 }}>显示 IMEI / SN / UUID 硬件标识</div>
                    <div style={{ fontSize: 12, color: '#64748b' }}>
                      关闭后隐藏底层硬件指纹行，降低现场设备标识泄露风险（<code>{KEY_UI_SHOW_HARDWARE_IDS}</code>）
                    </div>
                  </div>
                  <Switch checked={showHardwareIds} onChange={setShowHardwareIds} />
                </div>
              </Space>
            </div>
          </Col>

          {/* 5. 多服务器地址热更新（内网优先） */}
          <Col xs={24}>
            <div
              style={{
                border: '1px solid #e2e8f0',
                borderRadius: 10,
                padding: '14px 16px',
                background: '#ffffff',
              }}
            >
              <div
                style={{
                  display: 'flex',
                  justifyContent: 'space-between',
                  alignItems: 'center',
                  flexWrap: 'wrap',
                  gap: 8,
                  marginBottom: 12,
                }}
              >
                <Space size={6}>
                  <GlobalOutlined style={{ color: '#0284c7' }} />
                  <Typography.Text strong>多服务器地址热更新（内网优先）</Typography.Text>
                </Space>
                <Space size={4} wrap>
                  <Typography.Text code className="pm-mono" style={{ fontSize: 11 }}>
                    {KEY_SERVER_URLS}
                  </Typography.Text>
                  <Typography.Text code className="pm-mono" style={{ fontSize: 11 }}>
                    {KEY_SERVER_PREFER_LAN}
                  </Typography.Text>
                </Space>
              </div>

              <Row gutter={[16, 12]} align="top">
                <Col xs={24} lg={14}>
                  <div style={{ fontSize: 12, color: '#475569', marginBottom: 6 }}>
                    多服务器接入地址列表（每行一个，建议将公司内网地址排在前面，留空则沿用手机本地/预配置包地址）：
                  </div>
                  <Input.TextArea
                    rows={3}
                    className="pm-mono"
                    value={serverUrlsText}
                    onChange={(e) => setServerUrlsText(e.target.value)}
                    placeholder={`http://192.168.1.100:5000\nhttps://pm.yourcompany.com`}
                  />
                  {parsedPolicyServerUrls.length > 0 && (
                    <div style={{ marginTop: 8 }}>
                      <Space wrap size={[6, 6]}>
                        {parsedPolicyServerUrls.map((u, idx) => {
                          const loopback = isLoopbackUrl(u);
                          const invalid = !isValidHttpServerUrl(u);
                          const lan = !loopback && !invalid && isLanOrPrivateUrl(u);
                          return (
                            <Tag
                              key={`${u}-${idx}`}
                              color={
                                loopback || invalid ? 'error' : lan ? 'blue' : 'green'
                              }
                              style={{ marginInlineEnd: 0, fontSize: 11 }}
                            >
                              #{idx + 1}{' '}
                              {loopback
                                ? '回环禁止'
                                : invalid
                                ? '格式无效'
                                : lan
                                ? '内网'
                                : '公网'}{' '}
                              {u}
                            </Tag>
                          );
                        })}
                      </Space>
                    </div>
                  )}
                </Col>

                <Col xs={24} lg={10}>
                  <Space direction="vertical" size={12} style={{ width: '100%' }}>
                    <div
                      style={{
                        display: 'flex',
                        justifyContent: 'space-between',
                        alignItems: 'center',
                        gap: 12,
                        background: '#f8fafc',
                        border: '1px solid #e2e8f0',
                        borderRadius: 8,
                        padding: '10px 12px',
                      }}
                    >
                      <div>
                        <div style={{ fontSize: 13, fontWeight: 500 }}>
                          优先连接内网并在回到公司 Wi-Fi 空闲时自动回切
                        </div>
                        <div style={{ fontSize: 12, color: '#64748b' }}>
                          内网 1.8s 短超时优先探测，外网切公网备用；回公司 Wi-Fi 且无活跃代理流时自动平滑迁回内网
                        </div>
                      </div>
                      <Switch checked={serverPreferLan} onChange={setServerPreferLan} />
                    </div>
                    <Alert
                      type="info"
                      showIcon
                      message="安全熔断兜底：若误配无效地址导致全部候选节点连续 5 次连接失败，客户端会自动回退至上一个已验证连通的服务器地址，不会造成失联。"
                    />
                  </Space>
                </Col>
              </Row>
            </div>
          </Col>
        </Row>
      </ProCard>

      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 16 }}
        message="目录校验：带有「已接通」绿色徽章的配置键已被 Android Agent v2 原生解析，保存后立即经 Smux 反向隧道热推送至在线手机（包含通知栏模板与头标副文本、未解锁界面展示策略、管理员密码锁、多服务器地址、息屏保活、流量限额与敏感项显隐）。"
      />

      <ProTable<API.RemoteConfigItem>
        headerTitle="远程配置明细"
        actionRef={actionRef}
        rowKey="id"
        search={false}
        tableLayout="fixed"
        scroll={{ x: 960 }}
        params={{ groupId: scopeGroupId }}
        toolBarRender={() => [
          <Select
            key="scope"
            style={{ width: 'min(220px, 100%)' }}
            value={scopeGroupId}
            onChange={setScopeGroupId}
            options={[
              { label: '全局默认配置 (Group 0)', value: 0 },
              ...groups.map((g) => ({ label: `分组覆盖: ${g.name}`, value: g.id })),
            ]}
          />,
          <Button
            key="add"
            type="primary"
            icon={<PlusOutlined />}
            onClick={() => {
              setEditing({ groupId: scopeGroupId });
              setModalOpen(true);
            }}
          >
            新增 / 覆盖配置项
          </Button>,
        ]}
        request={async () => {
          const list = await listRemoteConfigs({ groupId: scopeGroupId });
          const arr = Array.isArray(list) ? [...list] : [];
          arr.sort((a, b) => b.id - a.id);
          return { data: arr, success: true };
        }}
        columns={columns}
        pagination={false}
      />

      <WorkspaceModalForm
        title={editing?.id ? `编辑配置项 — ${editing.cfgKey}` : '新增 / 覆盖远程配置'}
        open={modalOpen}
        onOpenChange={(nextOpen) => {
          setModalOpen(nextOpen);
          if (!nextOpen) {
            setEditing(null);
          }
        }}
        initialValues={editing || undefined}
        modalProps={{ destroyOnClose: true }}
        defaultWidth="min(680px, 94vw)"
        allowFullscreen
        onFinish={async (values) => {
          const meta = catalogMap.get(values.cfgKey);
          const isPasswordKey =
            values.cfgKey === KEY_OPS_PWD_HASH || values.cfgKey === 'security.opsPassword';
          let finalValue = isPasswordKey
            ? String(values.value ?? '').trim()
            : String(values.value ?? '');
          if (values.cfgKey === KEY_LOCKED_SCREEN_CONFIG && finalValue.trim()) {
            try {
              finalValue = JSON.stringify(JSON.parse(finalValue));
            } catch {
              // validated by form rule
            }
          }
          await saveRemoteConfig({
            id: editing?.id,
            groupId: values.groupId || 0,
            cfgKey: values.cfgKey,
            value: finalValue,
            valueType: values.valueType || meta?.valueType || 'string',
            description: values.description || meta?.description,
          });
          message.success('远程配置已保存，已触发在线设备实时热推送');
          setModalOpen(false);
          setEditing(null);
          actionRef.current?.reload();
          loadNotificationEditorState(scopeGroupId);
          return true;
        }}
      >
        <ProFormSelect
          name="groupId"
          label="作用域"
          disabled={!!editing?.id}
          options={[
            { label: '全局默认 (Group 0)', value: 0 },
            ...groups.map((g) => ({ label: `${g.name} (${g.code})`, value: g.id })),
          ]}
        />
        {catalog.length > 0 && !editing?.id ? (
          <ProFormSelect
            name="cfgKey"
            label="选择内置配置目录键"
            showSearch
            rules={[{ required: true }]}
            options={catalog.map((c) => ({
              label: `${c.key} — ${c.description} [已接通 v${c.wiredSince}]`,
              value: c.key,
            }))}
          />
        ) : (
          <ProFormText
            name="cfgKey"
            label="配置键 (cfgKey)"
            rules={[{ required: true }]}
            disabled={!!editing?.id}
          />
        )}
        <ProFormDependency name={['cfgKey']}>
          {({ cfgKey }) => {
            const activeKey = cfgKey || editing?.cfgKey;
            const isPasswordKey =
              activeKey === KEY_OPS_PWD_HASH || activeKey === 'security.opsPassword';
            if (isPasswordKey) {
              return (
                <ProFormText.Password
                  name="value"
                  label="新客户端管理员密码（明文输入，自动 SHA-256 加盐加密）"
                  placeholder="请输入新客户端管理员密码（此处不反显原加密哈希）"
                  extra="为防止密钥泄漏，此处不回显原密码哈希；如需清除密码请使用上方「客户端管理员密码」卡片中的清除按钮。"
                  rules={[{ required: true, whitespace: true, message: '请输入新客户端管理员密码' }]}
                />
              );
            }
            if (activeKey === KEY_SERVER_URLS) {
              return (
                <ProFormTextArea
                  name="value"
                  label="多服务器地址列表（每行或逗号分隔）"
                  fieldProps={{
                    rows: 3,
                    placeholder: 'http://192.168.1.100:5000\nhttps://pm.yourcompany.com',
                  }}
                />
              );
            }
            if (activeKey === KEY_LOCKED_SCREEN_CONFIG) {
              return (
                <ProFormTextArea
                  name="value"
                  label="未解锁界面展示策略 JSON（留空沿用默认标准业务档案）"
                  fieldProps={{
                    rows: 8,
                    className: 'pm-mono',
                    placeholder: JSON.stringify(DEFAULT_LOCKED_SCREEN_CONFIG, null, 2),
                  }}
                  extra="建议使用上方「Agent 未解锁界面展示策略配置」可视化编辑器修改；直接编辑 JSON 时必须为合法 JSON 对象（或留空）。"
                  rules={[
                    {
                      validator: async (_: unknown, val: unknown) => {
                        const s = String(val ?? '').trim();
                        if (!s) return;
                        try {
                          const parsed = JSON.parse(s);
                          if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
                            throw new Error('not object');
                          }
                        } catch {
                          throw new Error('请输入合法的 JSON 对象（或留空使用默认策略）');
                        }
                      },
                    },
                  ]}
                />
              );
            }
            if (activeKey === KEY_NOTIFICATION_SUBTEXT) {
              return (
                <ProFormText
                  name="value"
                  label="顶部头标副文本模板（可选，留空不显示）"
                  placeholder="例如：{groupName} 或 企业托管"
                />
              );
            }
            return <ProFormText name="value" label="配置值" rules={[{ required: true }]} />;
          }}
        </ProFormDependency>
        <ProFormSelect
          name="valueType"
          label="值类型"
          placeholder="留空按内置目录自动识别"
          options={[
            { label: 'string', value: 'string' },
            { label: 'int', value: 'int' },
            { label: 'bool', value: 'bool' },
            { label: 'json', value: 'json' },
          ]}
        />
        <ProFormTextArea name="description" label="说明" />
      </WorkspaceModalForm>
    </PageContainer>
  );
};

export default RemoteConfigPage;
