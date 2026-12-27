import {
  AndroidOutlined,
  BellOutlined,
  CheckCircleOutlined,
  DeleteOutlined,
  DownOutlined,
  PlusOutlined,
  ReloadOutlined,
  SaveOutlined,
  WifiOutlined,
} from '@ant-design/icons';
import {
  PageContainer,
  ProCard,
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
import { listDeviceGroups } from '@/services/deviceGroup';
import {
  deleteRemoteConfig,
  getRemoteConfigCatalog,
  listRemoteConfigs,
  saveRemoteConfig,
} from '@/services/remoteConfig';
import { formatTime } from '@/utils/format';

const KEY_TITLE = 'notification.titleTemplate';
const KEY_BODY = 'notification.bodyTemplate';
const KEY_CHANNEL = 'notification.channelName';

const DEFAULT_NOTIFICATION_CFG = {
  titleTemplate: 'PhoneManager · {mode}',
  bodyTemplate: '{status} · {network}',
  channelName: 'PhoneManager 企业托管服务',
};

interface NotificationPreset {
  key: string;
  label: string;
  titleTemplate: string;
  bodyTemplate: string;
  channelName: string;
}

const NOTIFICATION_PRESETS: NotificationPreset[] = [
  {
    key: 'brand_device',
    label: '企业品牌 + 本机名',
    titleTemplate: '星辰企业托管 · {deviceName}',
    bodyTemplate: '{groupName} · {status} · {network}',
    channelName: '企业设备托管服务',
  },
  {
    key: 'group_device_asset',
    label: '分组 + 本机名 + 资产号',
    titleTemplate: '{groupName} · {deviceName} · {assetCode}',
    bodyTemplate: '{mode} · {status} · {network} · {publicIp}',
    channelName: 'PhoneManager 资产监控服务',
  },
  {
    key: 'classic',
    label: '默认经典样式',
    titleTemplate: DEFAULT_NOTIFICATION_CFG.titleTemplate,
    bodyTemplate: DEFAULT_NOTIFICATION_CFG.bodyTemplate,
    channelName: DEFAULT_NOTIFICATION_CFG.channelName,
  },
];

interface VariableToken {
  token: string;
  label: string;
  sample: string;
}

const DYNAMIC_VARIABLES: VariableToken[] = [
  { token: '{deviceName}', label: '设备名', sample: '华东直播专机-01' },
  { token: '{groupName}', label: '分组名', sample: '华东直播组' },
  { token: '{assetCode}', label: '资产号', sample: 'PM-2026-088' },
  { token: '{mode}', label: '托管模式', sample: '企业专机' },
  { token: '{status}', label: '连接状态', sample: '在线已连接' },
  { token: '{network}', label: '网络状态', sample: '5G 蜂窝就绪' },
  { token: '{publicIp}', label: '公网出口 IP', sample: '112.64.18.92' },
  { token: '{version}', label: '客户端版本', sample: 'v2.1.0' },
];

/**
 * 与 Android 端 NotificationTemplateRenderer 保持一致的模板渲染与空变量分隔符智能折叠算法
 */
function renderNotificationTemplate(
  template: string,
  vars: Record<string, string>,
  fallback: string,
): string {
  const raw = (template || '').trim();
  if (!raw) return fallback;

  let out = raw;
  Object.entries(vars).forEach(([key, val]) => {
    out = out.split(key).join(val);
  });

  // 折叠连续分隔符及空变量留下的多余首尾分隔符（· / - / | / / / 、），保留非空值内部的连字符（如 PM-2026-088）
  out = out
    .replace(/\s*([·|—])\s*(?:[·|—/\-]\s*)+/g, ' $1 ')
    .replace(/\s+([/\-])\s+(?:[·|—/\-]\s+)+/g, ' $1 ')
    .replace(/\s{2,}/g, ' ')
    .replace(/^[\s·|/\-—、,，]+/, '')
    .replace(/[\s·|/\-—、,，]+$/, '')
    .trim();

  return out || fallback;
}

const RemoteConfigPage: React.FC = () => {
  const actionRef = useRef<ActionType>();
  const titleInputRef = useRef<InputRef>(null);
  const bodyInputRef = useRef<InputRef>(null);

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
  const [channelName, setChannelName] = useState(DEFAULT_NOTIFICATION_CFG.channelName);
  const [activeField, setActiveField] = useState<'title' | 'body'>('title');
  const [previewTheme, setPreviewTheme] = useState<'light' | 'dark'>('light');
  const [simulateEmptyAsset, setSimulateEmptyAsset] = useState(false);
  const [notifSaving, setNotifSaving] = useState(false);
  const [notifResetting, setNotifResetting] = useState(false);
  const [notifLoading, setNotifLoading] = useState(false);
  const [scopeNotifRecords, setScopeNotifRecords] = useState<Record<string, API.RemoteConfigItem>>({});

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

      setTitleTemplate(pickVal(KEY_TITLE, DEFAULT_NOTIFICATION_CFG.titleTemplate));
      setBodyTemplate(pickVal(KEY_BODY, DEFAULT_NOTIFICATION_CFG.bodyTemplate));
      setChannelName(pickVal(KEY_CHANNEL, DEFAULT_NOTIFICATION_CFG.channelName));

      const recObj: Record<string, API.RemoteConfigItem> = {};
      [KEY_TITLE, KEY_BODY, KEY_CHANNEL].forEach((k) => {
        const hit = currentMap.get(k);
        if (hit) recObj[k] = hit;
      });
      setScopeNotifRecords(recObj);
    } finally {
      setNotifLoading(false);
    }
  }, []);

  useEffect(() => {
    loadNotificationEditorState(scopeGroupId);
  }, [scopeGroupId, loadNotificationEditorState]);

  const handleInsertVariable = (token: string) => {
    const isTitle = activeField === 'title';
    const currentText = isTitle ? titleTemplate : bodyTemplate;
    const setter = isTitle ? setTitleTemplate : setBodyTemplate;
    const ref = isTitle ? titleInputRef : bodyInputRef;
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
    setChannelName(preset.channelName);
    message.info(`已填充「${preset.label}」模板，点击「保存并热下发」即可生效`);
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
          key: KEY_TITLE,
          value: titleTemplate.trim(),
          fallbackDesc: '下拉通知栏第一行标题模板（支持动态变量）',
        },
        {
          key: KEY_BODY,
          value: bodyTemplate.trim(),
          fallbackDesc: '下拉通知栏第二行正文模板（支持动态变量）',
        },
        {
          key: KEY_CHANNEL,
          value: channelName.trim(),
          fallbackDesc: 'Android 系统常驻通知渠道显示名称',
        },
      ];

      await Promise.all(
        items.map((item) => {
          const existing = scopeNotifRecords[item.key];
          const meta = catalogMap.get(item.key);
          return saveRemoteConfig({
            id: existing?.id,
            groupId: scopeGroupId,
            cfgKey: item.key,
            value: item.value,
            valueType: 'string',
            description: existing?.description || meta?.description || item.fallbackDesc,
          });
        }),
      );
      message.success(
        scopeGroupId > 0
          ? `已保存分组「${groupNameMap.get(scopeGroupId) || `#${scopeGroupId}`}」的通知栏覆盖文案，将在下一次心跳热下发`
          : '已保存全局默认通知栏文案，全网在线手机将在下一次心跳热下发并即时刷新',
      );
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
        // 分组作用域：删除分组级覆盖，回退继承全局默认
        const idsToDelete = [KEY_TITLE, KEY_BODY, KEY_CHANNEL]
          .map((k) => scopeNotifRecords[k]?.id)
          .filter((id): id is number => Boolean(id));
        if (idsToDelete.length > 0) {
          await Promise.all(idsToDelete.map((id) => deleteRemoteConfig(id)));
          message.success('已清除当前分组的通知栏覆盖配置，恢复继承全局默认样式');
        } else {
          message.info('当前分组未设置独立覆盖，已处于继承全局默认状态');
        }
      } else {
        // 全局作用域：写回默认经典样式
        await Promise.all([
          saveRemoteConfig({
            id: scopeNotifRecords[KEY_TITLE]?.id,
            groupId: 0,
            cfgKey: KEY_TITLE,
            value: DEFAULT_NOTIFICATION_CFG.titleTemplate,
            valueType: 'string',
            description: catalogMap.get(KEY_TITLE)?.description || '下拉通知栏第一行标题模板',
          }),
          saveRemoteConfig({
            id: scopeNotifRecords[KEY_BODY]?.id,
            groupId: 0,
            cfgKey: KEY_BODY,
            value: DEFAULT_NOTIFICATION_CFG.bodyTemplate,
            valueType: 'string',
            description: catalogMap.get(KEY_BODY)?.description || '下拉通知栏第二行正文模板',
          }),
          saveRemoteConfig({
            id: scopeNotifRecords[KEY_CHANNEL]?.id,
            groupId: 0,
            cfgKey: KEY_CHANNEL,
            value: DEFAULT_NOTIFICATION_CFG.channelName,
            valueType: 'string',
            description: catalogMap.get(KEY_CHANNEL)?.description || 'Android 系统通知渠道名称',
          }),
        ]);
        message.success('全局通知栏文案已恢复为默认经典样式');
      }
      await loadNotificationEditorState(scopeGroupId);
      actionRef.current?.reload();
    } finally {
      setNotifResetting(false);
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
    setEditing(latest);
    setModalOpen(true);
  };

  // 实时预览渲染
  const previewVars = useMemo(() => {
    const selectedGroupName =
      scopeGroupId > 0 ? groupNameMap.get(scopeGroupId) || `分组 #${scopeGroupId}` : '华东直播组';
    return {
      '{deviceName}': '华东直播专机-01',
      '{groupName}': selectedGroupName,
      '{assetCode}': simulateEmptyAsset ? '' : 'PM-2026-088',
      '{mode}': '企业专机',
      '{status}': '在线已连接',
      '{network}': '5G 蜂窝就绪',
      '{publicIp}': '112.64.18.92',
      '{version}': 'v2.1.0',
    };
  }, [scopeGroupId, groupNameMap, simulateEmptyAsset]);

  const renderedTitle = useMemo(
    () => renderNotificationTemplate(titleTemplate, previewVars, 'PhoneManager · 企业专机'),
    [titleTemplate, previewVars],
  );
  const renderedBody = useMemo(
    () => renderNotificationTemplate(bodyTemplate, previewVars, '在线已连接 · 5G 蜂窝就绪'),
    [bodyTemplate, previewVars],
  );
  const renderedChannel = useMemo(
    () => channelName.trim() || DEFAULT_NOTIFICATION_CFG.channelName,
    [channelName],
  );

  const hasGroupOverride =
    scopeGroupId > 0 && Object.keys(scopeNotifRecords).length > 0;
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
      width: 146,
      render: (_, r) => {
        const text = String(r.value ?? '');
        return (
          <Tooltip title={text}>
            <span style={{ display: 'inline-block', maxWidth: 126, verticalAlign: 'middle' }}>
              <Tag className="pm-mono pm-tag-ellipsis" style={{ maxWidth: 126, marginInlineEnd: 0 }}>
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
      subTitle="可视化定制 Android 下拉通知栏企业品牌与两行动态文案，并管理蜂窝出网策略、心跳节拍、日志级别等全局/分组覆盖配置，下一次心跳即时生效"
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

              {/* 三项模板输入框 */}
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
                      {KEY_TITLE}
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
                      {KEY_BODY}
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
                <div style={{ marginBottom: 4, fontSize: 13 }}>
                  <b>系统通知渠道名称</b>{' '}
                  <Typography.Text code className="pm-mono" style={{ fontSize: 11 }}>
                    {KEY_CHANNEL}
                  </Typography.Text>
                  <Typography.Text type="secondary" style={{ fontSize: 12, marginLeft: 8 }}>
                    （显示于 Android 系统通知设置与渠道头标）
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
                  <b>{activeField === 'title' ? '第一行标题' : '第二行正文'}</b>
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
                        color: isDarkPreview ? '#cbd5e1' : '#475569',
                        fontWeight: 500,
                      }}
                    >
                      {renderedChannel}
                    </span>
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
                注：后台修改设备名称、资产号或分组后，手机将在下一次心跳同步新元信息并即时刷新上方两行文案。
              </div>
            </div>
          </Col>
        </Row>
      </ProCard>

      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 16 }}
        message="目录校验：带有「已接通」绿色徽章的配置键已被 Android Agent v2 原生解析并随心跳实时热下发（包含 notification.titleTemplate / notification.bodyTemplate / notification.channelName）。"
      />

      <ProTable<API.RemoteConfigItem>
        headerTitle="远程配置明细"
        actionRef={actionRef}
        rowKey="id"
        search={false}
        tableLayout="fixed"
        scroll={{ x: 920 }}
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
              setEditing({ groupId: scopeGroupId, valueType: 'string' });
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
        onOpenChange={setModalOpen}
        initialValues={editing || undefined}
        defaultWidth="min(680px, 94vw)"
        allowFullscreen
        onFinish={async (values) => {
          const meta = catalogMap.get(values.cfgKey);
          await saveRemoteConfig({
            id: editing?.id,
            groupId: values.groupId || 0,
            cfgKey: values.cfgKey,
            value: values.value,
            valueType: values.valueType || meta?.valueType || 'string',
            description: values.description || meta?.description,
          });
          message.success('远程配置已保存，将随下一次心跳热下发至设备');
          setModalOpen(false);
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
        <ProFormText name="value" label="配置值" rules={[{ required: true }]} />
        <ProFormSelect
          name="valueType"
          label="值类型"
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
