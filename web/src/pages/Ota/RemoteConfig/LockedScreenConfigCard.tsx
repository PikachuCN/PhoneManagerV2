import {
  AndroidOutlined,
  AppstoreOutlined,
  IdcardOutlined,
  InfoCircleOutlined,
  LockOutlined,
  MobileOutlined,
  NotificationOutlined,
  ReloadOutlined,
  SaveOutlined,
  WifiOutlined,
} from '@ant-design/icons';
import { ProCard } from '@ant-design/pro-components';
import {
  Alert,
  Button,
  Col,
  Collapse,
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
import React, { useEffect, useMemo, useRef, useState } from 'react';
import { batchSaveRemoteConfigs } from '@/services/remoteConfig';
import {
  DEFAULT_LOCKED_SCREEN_DESCRIPTION,
  DYNAMIC_VARIABLES,
  KEY_LOCKED_SCREEN_CONFIG,
  LOCKED_SCREEN_PRESETS,
  NOTICE_TONE_STYLES,
  buildPreviewTemplateVars,
  cloneLockedScreenConfig,
  detectMatchingPresetId,
  parseLockedScreenConfig,
  renderMultilineTemplate,
  renderTemplate,
} from './templateHelpers';
import type {
  LockedNoticeTone,
  LockedScreenConfig,
  LockedScreenPresetDefinition,
} from './templateHelpers';

export interface LockedScreenConfigCardProps {
  scopeGroupId: number;
  groups: API.DeviceGroup[];
  groupNameMap: Map<number, string>;
  currentRawJson: string;
  hasScopeOverride: boolean;
  globalShowPublicIp: boolean;
  globalShowProxyPort: boolean;
  globalShowHardwareIds: boolean;
  loading?: boolean;
  description?: string;
  onScopeChange: (groupId: number) => void;
  onSaved: () => Promise<void> | void;
}

function formatPushToast(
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

const LockedScreenConfigCard: React.FC<LockedScreenConfigCardProps> = ({
  scopeGroupId,
  groups,
  groupNameMap,
  currentRawJson,
  hasScopeOverride,
  globalShowPublicIp,
  globalShowProxyPort,
  globalShowHardwareIds,
  loading,
  description,
  onScopeChange,
  onSaved,
}) => {
  const headerTitleRef = useRef<InputRef>(null);
  const headerSubtitleRef = useRef<InputRef>(null);
  const noticeBodyRef = useRef<React.ElementRef<typeof Input.TextArea>>(null);

  const [config, setConfig] = useState<LockedScreenConfig>(() =>
    parseLockedScreenConfig(currentRawJson),
  );
  const [activeHeaderField, setActiveHeaderField] = useState<'title' | 'subtitle'>('title');
  const [simulateEmpty, setSimulateEmpty] = useState(false);
  const [saving, setSaving] = useState(false);
  const [resetting, setResetting] = useState(false);

  useEffect(() => {
    setConfig(parseLockedScreenConfig(currentRawJson));
  }, [currentRawJson, scopeGroupId]);

  const updateConfig = (updater: (prev: LockedScreenConfig) => LockedScreenConfig) => {
    setConfig((prev) => {
      const next = updater(prev);
      return {
        ...next,
        preset: detectMatchingPresetId(next),
      };
    });
  };

  const applyPreset = (preset: LockedScreenPresetDefinition) => {
    setConfig(cloneLockedScreenConfig(preset.config));
    message.info(`已应用「${preset.label}」预设，点击「保存并热下发」即可实时同步至在线手机`);
  };

  const insertHeaderVariable = (token: string) => {
    const isTitle = activeHeaderField === 'title';
    const currentText = isTitle ? config.header.titleTemplate : config.header.subtitleTemplate;
    const ref = isTitle ? headerTitleRef : headerSubtitleRef;
    const inputEl = ref.current?.input;

    const applyNext = (nextText: string, cursorPos?: number) => {
      updateConfig((prev) => ({
        ...prev,
        header: {
          ...prev.header,
          ...(isTitle ? { titleTemplate: nextText } : { subtitleTemplate: nextText }),
        },
      }));
      window.setTimeout(() => {
        if (inputEl && typeof cursorPos === 'number') {
          inputEl.focus();
          inputEl.setSelectionRange(cursorPos, cursorPos);
        } else {
          ref.current?.focus();
        }
      }, 0);
    };

    if (
      inputEl &&
      typeof inputEl.selectionStart === 'number' &&
      typeof inputEl.selectionEnd === 'number'
    ) {
      const start = inputEl.selectionStart;
      const end = inputEl.selectionEnd;
      applyNext(
        `${currentText.slice(0, start)}${token}${currentText.slice(end)}`,
        start + token.length,
      );
    } else {
      const sep = currentText.trim() ? ' · ' : '';
      applyNext(`${currentText}${sep}${token}`);
    }
  };

  const insertNoticeVariable = (token: string) => {
    const currentText = config.notice.bodyTemplate;
    const textAreaEl = noticeBodyRef.current?.resizableTextArea?.textArea;

    const applyNext = (nextText: string, cursorPos?: number) => {
      updateConfig((prev) => ({
        ...prev,
        notice: {
          ...prev.notice,
          bodyTemplate: nextText,
        },
      }));
      window.setTimeout(() => {
        if (textAreaEl && typeof cursorPos === 'number') {
          textAreaEl.focus();
          textAreaEl.setSelectionRange(cursorPos, cursorPos);
        } else {
          noticeBodyRef.current?.focus();
        }
      }, 0);
    };

    if (
      textAreaEl &&
      typeof textAreaEl.selectionStart === 'number' &&
      typeof textAreaEl.selectionEnd === 'number'
    ) {
      const start = textAreaEl.selectionStart;
      const end = textAreaEl.selectionEnd;
      applyNext(
        `${currentText.slice(0, start)}${token}${currentText.slice(end)}`,
        start + token.length,
      );
    } else {
      applyNext(`${currentText}${token}`);
    }
  };

  const handleSave = async () => {
    setSaving(true);
    try {
      const serialized = JSON.stringify(config);
      const res = await batchSaveRemoteConfigs({
        groupId: scopeGroupId,
        items: [
          {
            cfgKey: KEY_LOCKED_SCREEN_CONFIG,
            value: serialized,
            valueType: 'json',
            description: description || DEFAULT_LOCKED_SCREEN_DESCRIPTION,
          },
        ],
      });
      const scopeText =
        scopeGroupId > 0
          ? `已保存分组「${groupNameMap.get(scopeGroupId) || `#${scopeGroupId}`}」的未解锁界面策略`
          : '已保存全局未解锁界面策略';
      message.success(formatPushToast(scopeText, res));
      await onSaved();
    } finally {
      setSaving(false);
    }
  };

  const handleReset = async () => {
    setResetting(true);
    try {
      if (scopeGroupId > 0) {
        if (!hasScopeOverride) {
          message.info('当前分组未设置独立覆盖，已处于继承全局默认状态');
          return;
        }
        const res = await batchSaveRemoteConfigs({
          groupId: scopeGroupId,
          items: [],
          deleteKeys: [KEY_LOCKED_SCREEN_CONFIG],
        });
        message.success(
          formatPushToast('已清除当前分组的未解锁界面覆盖配置并恢复继承全局默认', res),
        );
      } else {
        const res = await batchSaveRemoteConfigs({
          groupId: 0,
          items: [
            {
              cfgKey: KEY_LOCKED_SCREEN_CONFIG,
              value: '',
              valueType: 'json',
              description: description || DEFAULT_LOCKED_SCREEN_DESCRIPTION,
            },
          ],
        });
        message.success(
          formatPushToast('全局未解锁界面策略已恢复为默认「标准业务档案」', res),
        );
      }
      await onSaved();
    } finally {
      setResetting(false);
    }
  };

  const selectedGroupName =
    scopeGroupId > 0 ? groupNameMap.get(scopeGroupId) || `分组 #${scopeGroupId}` : '华东直播组';

  const previewVars = useMemo(
    () =>
      buildPreviewTemplateVars({
        groupName: selectedGroupName,
        emptyAssetCode: simulateEmpty,
        emptyOwnerName: simulateEmpty,
      }),
    [selectedGroupName, simulateEmpty],
  );

  const renderedHeaderTitle = useMemo(() => {
    if (!config.header.titleTemplate.trim()) return '华东直播专机-01';
    return renderTemplate(config.header.titleTemplate, previewVars, '华东直播专机-01');
  }, [config.header.titleTemplate, previewVars]);

  const renderedHeaderSubtitle = useMemo(() => {
    if (!config.header.subtitleTemplate.trim()) return '';
    return renderTemplate(config.header.subtitleTemplate, previewVars, '');
  }, [config.header.subtitleTemplate, previewVars]);

  const renderedNoticeTitle = useMemo(
    () => renderTemplate(config.notice.title, previewVars, ''),
    [config.notice.title, previewVars],
  );

  const renderedNoticeBody = useMemo(
    () => renderMultilineTemplate(config.notice.bodyTemplate, previewVars, ''),
    [config.notice.bodyTemplate, previewVars],
  );

  const noticeToneStyle = NOTICE_TONE_STYLES[config.notice.tone] || NOTICE_TONE_STYLES.info;

  const profilePreviewRows = useMemo(() => {
    if (!config.profile.enabled) return [];
    const rows: Array<{
      key: string;
      label: string;
      value: string;
      highlight?: boolean;
    }> = [];
    if (config.profile.showOwner && !simulateEmpty) {
      rows.push({ key: 'owner', label: '归属人', value: '张敏' });
    }
    if (config.profile.showWechat) {
      rows.push({ key: 'wechat', label: '微信号/账号', value: 'wx_sales_01', highlight: true });
    }
    if (config.profile.showGroup) {
      rows.push({ key: 'group', label: '所属分组', value: selectedGroupName });
    }
    if (config.profile.showProxyPort && globalShowProxyPort) {
      rows.push({ key: 'proxyPort', label: '专属代理端口', value: ':18088', highlight: true });
    }
    if (config.profile.showPhoneNumber) {
      rows.push({ key: 'phone', label: '手机号码', value: '13800138000', highlight: true });
    }
    if (config.profile.showRemark) {
      rows.push({ key: 'remark', label: '备注说明', value: '抖音1号直播间主力机' });
    }
    if (config.profile.showCustomFields) {
      rows.push({ key: 'custom1', label: '直播间号', value: '1号主直播间' });
    }
    return rows;
  }, [config.profile, simulateEmpty, selectedGroupName, globalShowProxyPort]);

  const enabledProfileSubCount = useMemo(
    () =>
      [
        config.profile.showOwner,
        config.profile.showWechat,
        config.profile.showGroup,
        config.profile.showProxyPort,
        config.profile.showPhoneNumber,
        config.profile.showRemark,
        config.profile.showCustomFields,
      ].filter(Boolean).length,
    [config.profile],
  );

  const enabledSectionCount = useMemo(
    () =>
      [
        config.sections.showOtaBanner,
        config.sections.showTrafficCard,
        config.sections.showTelemetryCard,
        config.sections.showHealthCard,
      ].filter(Boolean).length,
    [config.sections],
  );

  const activePresetDef = useMemo(
    () => LOCKED_SCREEN_PRESETS.find((p) => p.id === config.preset),
    [config.preset],
  );

  const showNoticeCardInPreview =
    config.notice.enabled && Boolean(renderedNoticeTitle || renderedNoticeBody);

  return (
    <ProCard
      bordered
      loading={Boolean(loading) && groups.length === 0 && !currentRawJson}
      style={{
        marginBottom: 16,
        background: 'linear-gradient(135deg, #ffffff 0%, #f8fafc 100%)',
        borderColor: '#cbd5e1',
      }}
      headStyle={{ flexWrap: 'wrap', gap: 8 }}
      title={
        <Space wrap size={8}>
          <MobileOutlined style={{ color: '#2563eb', fontSize: 18 }} />
          <span style={{ fontWeight: 600 }}>Agent 未解锁界面（极简锁定模式）展示策略配置</span>
          {scopeGroupId > 0 ? (
            hasScopeOverride ? (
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
            onChange={onScopeChange}
            options={[
              { label: '全局默认配置 (Group 0)', value: 0 },
              ...groups.map((g) => ({ label: `分组覆盖: ${g.name}`, value: g.id })),
            ]}
          />
          <Popconfirm
            title={
              scopeGroupId > 0
                ? '确认清除当前分组的未解锁界面独立覆盖并恢复继承全局默认？'
                : '确认将全局未解锁界面策略恢复为默认「标准业务档案」模式？'
            }
            onConfirm={handleReset}
          >
            <Button icon={<ReloadOutlined />} loading={resetting}>
              恢复默认
            </Button>
          </Popconfirm>
          <Button
            type="primary"
            icon={<SaveOutlined />}
            loading={saving}
            onClick={handleSave}
          >
            保存并热下发
          </Button>
        </Space>
      }
    >
      <Row gutter={[24, 20]} align="top">
        {/* 左侧：预设与 5 组可视化配置 */}
        <Col xs={24} xl={14}>
          <Space direction="vertical" size={14} style={{ width: '100%' }}>
            {/* 一键场景预设 */}
            <div
              style={{
                background: '#f1f5f9',
                border: '1px solid #e2e8f0',
                borderRadius: 10,
                padding: '10px 12px',
              }}
            >
              <div
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  flexWrap: 'wrap',
                  gap: 8,
                  marginBottom: 8,
                }}
              >
                <Typography.Text strong style={{ fontSize: 12, color: '#334155' }}>
                  一键场景预设（配置键{' '}
                  <Typography.Text code className="pm-mono" style={{ fontSize: 11 }}>
                    {KEY_LOCKED_SCREEN_CONFIG}
                  </Typography.Text>
                  ）：
                </Typography.Text>
                <Tag
                  color={activePresetDef ? 'blue' : 'geekblue'}
                  style={{ marginInlineEnd: 0, fontSize: 11 }}
                >
                  当前：{activePresetDef ? activePresetDef.shortLabel : '自定义组合'}
                </Tag>
              </div>
              <Space wrap size={8}>
                {LOCKED_SCREEN_PRESETS.map((preset) => {
                  const isActive = config.preset === preset.id;
                  return (
                    <Tooltip key={preset.id} title={preset.description}>
                      <Button
                        size="small"
                        type={isActive ? 'primary' : 'default'}
                        ghost={isActive}
                        onClick={() => applyPreset(preset)}
                      >
                        {preset.label}
                      </Button>
                    </Tooltip>
                  );
                })}
              </Space>
              <div style={{ marginTop: 6, fontSize: 12, color: '#64748b' }}>
                {activePresetDef
                  ? activePresetDef.description
                  : '您已微调单项开关或模板文案，保存后将作为自定义未解锁展示策略下发。'}
              </div>
            </div>

            {/* 5 组结构化折叠面板 */}
            <Collapse
              defaultActiveKey={['header', 'notice', 'profile', 'sections', 'footer']}
              style={{ background: '#ffffff', borderRadius: 10 }}
              items={[
                {
                  key: 'header',
                  label: (
                    <Space size={6}>
                      <IdcardOutlined style={{ color: '#2563eb' }} />
                      <Typography.Text strong>1. 顶部状态卡定制</Typography.Text>
                    </Space>
                  ),
                  extra: (
                    <Tag style={{ marginInlineEnd: 0, fontSize: 11 }}>
                      {config.header.titleTemplate.trim() ? '自定义标题' : '默认设备名'}
                    </Tag>
                  ),
                  children: (
                    <Space direction="vertical" size={12} style={{ width: '100%' }}>
                      <Row gutter={[12, 12]}>
                        <Col xs={24} md={12}>
                          <div
                            style={{
                              display: 'flex',
                              justifyContent: 'space-between',
                              alignItems: 'center',
                              marginBottom: 4,
                              fontSize: 12,
                            }}
                          >
                            <Typography.Text strong style={{ fontSize: 12 }}>
                              主标题模板（留空显示设备名）
                            </Typography.Text>
                            {activeHeaderField === 'title' && (
                              <Tag color="processing" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                                当前插入目标
                              </Tag>
                            )}
                          </div>
                          <Input
                            ref={headerTitleRef}
                            value={config.header.titleTemplate}
                            onFocus={() => setActiveHeaderField('title')}
                            onChange={(e) =>
                              updateConfig((prev) => ({
                                ...prev,
                                header: { ...prev.header, titleTemplate: e.target.value },
                              }))
                            }
                            placeholder="留空默认显示设备名称，如：企业终端托管服务"
                            maxLength={80}
                          />
                        </Col>
                        <Col xs={24} md={12}>
                          <div
                            style={{
                              display: 'flex',
                              justifyContent: 'space-between',
                              alignItems: 'center',
                              marginBottom: 4,
                              fontSize: 12,
                            }}
                          >
                            <Typography.Text strong style={{ fontSize: 12 }}>
                              副标题模板（可选，留空不显示）
                            </Typography.Text>
                            {activeHeaderField === 'subtitle' && (
                              <Tag color="processing" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                                当前插入目标
                              </Tag>
                            )}
                          </div>
                          <Input
                            ref={headerSubtitleRef}
                            value={config.header.subtitleTemplate}
                            onFocus={() => setActiveHeaderField('subtitle')}
                            onChange={(e) =>
                              updateConfig((prev) => ({
                                ...prev,
                                header: { ...prev.header, subtitleTemplate: e.target.value },
                              }))
                            }
                            placeholder="如：{groupName} · {assetCode}"
                            maxLength={100}
                          />
                        </Col>
                      </Row>

                      <div
                        style={{
                          background: '#f8fafc',
                          border: '1px dashed #cbd5e1',
                          borderRadius: 8,
                          padding: '8px 10px',
                        }}
                      >
                        <div style={{ fontSize: 11.5, color: '#475569', marginBottom: 6 }}>
                          点击变量插入至顶部{' '}
                          <b>{activeHeaderField === 'title' ? '主标题模板' : '副标题模板'}</b>：
                        </div>
                        <Space wrap size={[4, 6]}>
                          {DYNAMIC_VARIABLES.map((v) => (
                            <Tooltip
                              key={`hdr-${v.token}`}
                              title={`插入 ${v.token}（示例：${v.sample}）`}
                            >
                              <Tag
                                color="blue"
                                className="pm-mono"
                                style={{
                                  cursor: 'pointer',
                                  userSelect: 'none',
                                  marginInlineEnd: 0,
                                  fontSize: 11,
                                  padding: '1px 6px',
                                }}
                                onMouseDown={(e) => e.preventDefault()}
                                onClick={() => insertHeaderVariable(v.token)}
                              >
                                {v.token}{' '}
                                <span style={{ fontFamily: 'sans-serif', opacity: 0.85 }}>
                                  {v.label}
                                </span>
                              </Tag>
                            </Tooltip>
                          ))}
                        </Space>
                      </div>

                      <Row gutter={[12, 10]}>
                        <Col xs={24} sm={12}>
                          <div
                            style={{
                              display: 'flex',
                              justifyContent: 'space-between',
                              alignItems: 'center',
                              padding: '6px 10px',
                              borderRadius: 8,
                              background: '#f8fafc',
                              border: '1px solid #eef2f6',
                            }}
                          >
                            <span style={{ fontSize: 13 }}>显示手机编号徽章</span>
                            <Switch
                              size="small"
                              checked={config.header.showAssetCode}
                              onChange={(checked) =>
                                updateConfig((prev) => ({
                                  ...prev,
                                  header: { ...prev.header, showAssetCode: checked },
                                }))
                              }
                            />
                          </div>
                        </Col>
                        <Col xs={24} sm={12}>
                          <div
                            style={{
                              display: 'flex',
                              justifyContent: 'space-between',
                              alignItems: 'center',
                              padding: '6px 10px',
                              borderRadius: 8,
                              background: '#f8fafc',
                              border: '1px solid #eef2f6',
                            }}
                          >
                            <span style={{ fontSize: 13 }}>显示在线状态栏</span>
                            <Switch
                              size="small"
                              checked={config.header.showOnlineStatus}
                              onChange={(checked) =>
                                updateConfig((prev) => ({
                                  ...prev,
                                  header: { ...prev.header, showOnlineStatus: checked },
                                }))
                              }
                            />
                          </div>
                        </Col>
                        <Col xs={24} sm={12}>
                          <div
                            style={{
                              display: 'flex',
                              justifyContent: 'space-between',
                              alignItems: 'center',
                              padding: '6px 10px',
                              borderRadius: 8,
                              background: '#f8fafc',
                              border: '1px solid #eef2f6',
                            }}
                          >
                            <span style={{ fontSize: 13 }}>显示托管模式徽章</span>
                            <Switch
                              size="small"
                              checked={config.header.showModeBadge}
                              onChange={(checked) =>
                                updateConfig((prev) => ({
                                  ...prev,
                                  header: { ...prev.header, showModeBadge: checked },
                                }))
                              }
                            />
                          </div>
                        </Col>
                        <Col xs={24} sm={12}>
                          <div
                            style={{
                              display: 'flex',
                              justifyContent: 'space-between',
                              alignItems: 'center',
                              padding: '6px 10px',
                              borderRadius: 8,
                              background: '#f8fafc',
                              border: '1px solid #eef2f6',
                            }}
                          >
                            <span style={{ fontSize: 13 }}>显示当前服务器地址</span>
                            <Switch
                              size="small"
                              checked={config.header.showServerInfo}
                              onChange={(checked) =>
                                updateConfig((prev) => ({
                                  ...prev,
                                  header: { ...prev.header, showServerInfo: checked },
                                }))
                              }
                            />
                          </div>
                        </Col>
                      </Row>
                    </Space>
                  ),
                },
                {
                  key: 'notice',
                  label: (
                    <Space size={6}>
                      <NotificationOutlined style={{ color: '#0284c7' }} />
                      <Typography.Text strong>2. 企业公告与自定义说明卡</Typography.Text>
                    </Space>
                  ),
                  extra: config.notice.enabled ? (
                    <Tag color="blue" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                      已开启 · {noticeToneStyle.label}
                    </Tag>
                  ) : (
                    <Tag style={{ marginInlineEnd: 0, fontSize: 11 }}>未开启</Tag>
                  ),
                  children: (
                    <Space direction="vertical" size={12} style={{ width: '100%' }}>
                      <div
                        style={{
                          display: 'flex',
                          justifyContent: 'space-between',
                          alignItems: 'center',
                          flexWrap: 'wrap',
                          gap: 10,
                        }}
                      >
                        <Space size={8}>
                          <Switch
                            checked={config.notice.enabled}
                            onChange={(checked) =>
                              updateConfig((prev) => ({
                                ...prev,
                                notice: { ...prev.notice, enabled: checked },
                              }))
                            }
                          />
                          <span style={{ fontSize: 13, fontWeight: 500 }}>
                            在未解锁首页展示企业公告 / 使用说明卡
                          </span>
                        </Space>
                        <Segmented
                          size="small"
                          value={config.notice.tone}
                          onChange={(val) =>
                            updateConfig((prev) => ({
                              ...prev,
                              notice: { ...prev.notice, tone: val as LockedNoticeTone },
                            }))
                          }
                          options={[
                            { label: '信息蓝', value: 'info' },
                            { label: '提示黄', value: 'warn' },
                            { label: '警示红', value: 'danger' },
                            { label: '素雅灰', value: 'neutral' },
                          ]}
                        />
                      </div>

                      <div style={{ opacity: config.notice.enabled ? 1 : 0.65 }}>
                        <div style={{ fontSize: 12, fontWeight: 500, marginBottom: 4 }}>
                          公告标题
                        </div>
                        <Input
                          value={config.notice.title}
                          onChange={(e) =>
                            updateConfig((prev) => ({
                              ...prev,
                              notice: { ...prev.notice, title: e.target.value },
                            }))
                          }
                          placeholder="例如：设备使用说明 / 资产合规提示"
                          maxLength={60}
                        />
                      </div>

                      <div style={{ opacity: config.notice.enabled ? 1 : 0.65 }}>
                        <div style={{ fontSize: 12, fontWeight: 500, marginBottom: 4 }}>
                          多行公告正文模板（支持换行与全部 13 个动态变量）
                        </div>
                        <Input.TextArea
                          ref={noticeBodyRef}
                          rows={3}
                          value={config.notice.bodyTemplate}
                          onChange={(e) =>
                            updateConfig((prev) => ({
                              ...prev,
                              notice: { ...prev.notice, bodyTemplate: e.target.value },
                            }))
                          }
                          placeholder={
                            '本机为公司业务专机，归属：{ownerName}（{assetCode}）\n请勿私自卸载受管服务或拔出 SIM 卡，故障请联系 IT 支持。'
                          }
                          maxLength={600}
                        />
                        <div
                          style={{
                            marginTop: 8,
                            background: '#f8fafc',
                            border: '1px dashed #cbd5e1',
                            borderRadius: 8,
                            padding: '8px 10px',
                          }}
                        >
                          <div style={{ fontSize: 11.5, color: '#475569', marginBottom: 6 }}>
                            点击动态变量插入至公告正文光标处（整行占位符全为空时自动折叠该行）：
                          </div>
                          <Space wrap size={[4, 6]}>
                            {DYNAMIC_VARIABLES.map((v) => (
                              <Tooltip
                                key={`ntc-${v.token}`}
                                title={`插入 ${v.token}（示例：${v.sample}）`}
                              >
                                <Tag
                                  color="cyan"
                                  className="pm-mono"
                                  style={{
                                    cursor: 'pointer',
                                    userSelect: 'none',
                                    marginInlineEnd: 0,
                                    fontSize: 11,
                                    padding: '1px 6px',
                                  }}
                                  onMouseDown={(e) => e.preventDefault()}
                                  onClick={() => insertNoticeVariable(v.token)}
                                >
                                  {v.token}{' '}
                                  <span style={{ fontFamily: 'sans-serif', opacity: 0.85 }}>
                                    {v.label}
                                  </span>
                                </Tag>
                              </Tooltip>
                            ))}
                          </Space>
                        </div>
                      </div>
                    </Space>
                  ),
                },
                {
                  key: 'profile',
                  label: (
                    <Space size={6}>
                      <InfoCircleOutlined style={{ color: '#0d9488' }} />
                      <Typography.Text strong>3. 业务归属档案显隐</Typography.Text>
                    </Space>
                  ),
                  extra: config.profile.enabled ? (
                    <Tag color="green" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                      已显示 ({enabledProfileSubCount}/7 项)
                    </Tag>
                  ) : (
                    <Tag style={{ marginInlineEnd: 0, fontSize: 11 }}>整卡隐藏</Tag>
                  ),
                  children: (
                    <Space direction="vertical" size={12} style={{ width: '100%' }}>
                      <div
                        style={{
                          display: 'flex',
                          justifyContent: 'space-between',
                          alignItems: 'center',
                          padding: '8px 12px',
                          borderRadius: 8,
                          background: '#f8fafc',
                          border: '1px solid #e2e8f0',
                        }}
                      >
                        <div>
                          <div style={{ fontSize: 13, fontWeight: 600 }}>
                            显示「业务归属档案」卡片
                          </div>
                          <div style={{ fontSize: 11.5, color: '#64748b' }}>
                            关闭后未解锁界面完全隐藏业务档案卡；开启后可按下方 7 项精确勾选展示字段
                          </div>
                        </div>
                        <Switch
                          checked={config.profile.enabled}
                          onChange={(checked) =>
                            updateConfig((prev) => ({
                              ...prev,
                              profile: { ...prev.profile, enabled: checked },
                            }))
                          }
                        />
                      </div>

                      <Row gutter={[12, 10]} style={{ opacity: config.profile.enabled ? 1 : 0.55 }}>
                        {[
                          { key: 'showOwner' as const, label: '归属人' },
                          { key: 'showWechat' as const, label: '微信号 / 业务账号' },
                          { key: 'showGroup' as const, label: '所属分组' },
                          {
                            key: 'showProxyPort' as const,
                            label: '专属代理端口',
                            linkageTag: !globalShowProxyPort
                              ? '全局敏感项已隐藏 (ui.showProxyPort=false)'
                              : undefined,
                          },
                          { key: 'showPhoneNumber' as const, label: '手机号码' },
                          { key: 'showRemark' as const, label: '备注说明' },
                          { key: 'showCustomFields' as const, label: '自定义扩展字段' },
                        ].map((item) => (
                          <Col xs={24} sm={12} key={item.key}>
                            <div
                              style={{
                                display: 'flex',
                                justifyContent: 'space-between',
                                alignItems: 'center',
                                gap: 8,
                                padding: '7px 10px',
                                borderRadius: 8,
                                background: '#ffffff',
                                border: '1px solid #eef2f6',
                              }}
                            >
                              <div style={{ minWidth: 0 }}>
                                <div style={{ fontSize: 13 }}>{item.label}</div>
                                {item.linkageTag && (
                                  <Tag
                                    color="warning"
                                    style={{ marginTop: 4, marginInlineEnd: 0, fontSize: 11 }}
                                  >
                                    {item.linkageTag}
                                  </Tag>
                                )}
                              </div>
                              <Switch
                                size="small"
                                disabled={!config.profile.enabled}
                                checked={config.profile[item.key]}
                                onChange={(checked) =>
                                  updateConfig((prev) => ({
                                    ...prev,
                                    profile: { ...prev.profile, [item.key]: checked },
                                  }))
                                }
                              />
                            </div>
                          </Col>
                        ))}
                      </Row>
                    </Space>
                  ),
                },
                {
                  key: 'sections',
                  label: (
                    <Space size={6}>
                      <AppstoreOutlined style={{ color: '#7c3aed' }} />
                      <Typography.Text strong>4. 可选开放只读板块</Typography.Text>
                    </Space>
                  ),
                  extra: (
                    <Tag color={enabledSectionCount > 1 ? 'purple' : 'default'} style={{ marginInlineEnd: 0, fontSize: 11 }}>
                      已开 {enabledSectionCount}/4 项
                    </Tag>
                  ),
                  children: (
                    <Space direction="vertical" size={10} style={{ width: '100%' }}>
                      <div
                        style={{
                          display: 'flex',
                          justifyContent: 'space-between',
                          alignItems: 'center',
                          gap: 12,
                          padding: '8px 12px',
                          borderRadius: 8,
                          border: '1px solid #eef2f6',
                        }}
                      >
                        <div>
                          <div style={{ fontSize: 13, fontWeight: 500 }}>流量监测与配额卡</div>
                          <div style={{ fontSize: 11.5, color: '#64748b' }}>
                            展示今日 / 本月已用流量、配额进度条与超额熔断状态
                          </div>
                        </div>
                        <Switch
                          size="small"
                          checked={config.sections.showTrafficCard}
                          onChange={(checked) =>
                            updateConfig((prev) => ({
                              ...prev,
                              sections: { ...prev.sections, showTrafficCard: checked },
                            }))
                          }
                        />
                      </div>

                      <div
                        style={{
                          display: 'flex',
                          justifyContent: 'space-between',
                          alignItems: 'center',
                          gap: 12,
                          padding: '8px 12px',
                          borderRadius: 8,
                          border: '1px solid #eef2f6',
                        }}
                      >
                        <div>
                          <Space wrap size={6}>
                            <span style={{ fontSize: 13, fontWeight: 500 }}>
                              本机网络与硬件看板
                            </span>
                            {!globalShowPublicIp && (
                              <Tag color="warning" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                                全局脱敏：公网 IP 已隐藏
                              </Tag>
                            )}
                            {!globalShowHardwareIds && (
                              <Tag color="warning" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                                全局脱敏：硬件 ID 已隐藏
                              </Tag>
                            )}
                          </Space>
                          <div style={{ fontSize: 11.5, color: '#64748b', marginTop: 2 }}>
                            展示机型、电量、内存、SIM 信号与网络信息（严格联动下方全局敏感项脱敏开关）
                          </div>
                        </div>
                        <Switch
                          size="small"
                          checked={config.sections.showTelemetryCard}
                          onChange={(checked) =>
                            updateConfig((prev) => ({
                              ...prev,
                              sections: { ...prev.sections, showTelemetryCard: checked },
                            }))
                          }
                        />
                      </div>

                      <div
                        style={{
                          display: 'flex',
                          justifyContent: 'space-between',
                          alignItems: 'center',
                          gap: 12,
                          padding: '8px 12px',
                          borderRadius: 8,
                          border: '1px solid #eef2f6',
                        }}
                      >
                        <div>
                          <div style={{ fontSize: 13, fontWeight: 500 }}>
                            运行环境与权限自检引导
                          </div>
                          <div style={{ fontSize: 11.5, color: '#64748b' }}>
                            方便持机员工自助开启电池白名单/无障碍/检查更新；未解锁态长按版本号仍强制密码验证
                          </div>
                        </div>
                        <Switch
                          size="small"
                          checked={config.sections.showHealthCard}
                          onChange={(checked) =>
                            updateConfig((prev) => ({
                              ...prev,
                              sections: { ...prev.sections, showHealthCard: checked },
                            }))
                          }
                        />
                      </div>

                      <div
                        style={{
                          display: 'flex',
                          justifyContent: 'space-between',
                          alignItems: 'center',
                          gap: 12,
                          padding: '8px 12px',
                          borderRadius: 8,
                          border: '1px solid #eef2f6',
                        }}
                      >
                        <div>
                          <div style={{ fontSize: 13, fontWeight: 500 }}>OTA 更新横幅</div>
                          <div style={{ fontSize: 11.5, color: '#64748b' }}>
                            当服务端下发新版本更新任务时，在顶部展示下载进度与「立即安装」入口
                          </div>
                        </div>
                        <Switch
                          size="small"
                          checked={config.sections.showOtaBanner}
                          onChange={(checked) =>
                            updateConfig((prev) => ({
                              ...prev,
                              sections: { ...prev.sections, showOtaBanner: checked },
                            }))
                          }
                        />
                      </div>
                    </Space>
                  ),
                },
                {
                  key: 'footer',
                  label: (
                    <Space size={6}>
                      <LockOutlined style={{ color: '#d97706' }} />
                      <Typography.Text strong>5. 底部版本号与管理员解锁入口</Typography.Text>
                    </Space>
                  ),
                  extra: !config.footer.showUnlockButton ? (
                    <Tag color="warning" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                      隐藏按钮（5 连击解锁）
                    </Tag>
                  ) : (
                    <Tag color="green" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                      显式解锁按钮
                    </Tag>
                  ),
                  children: (
                    <Space direction="vertical" size={12} style={{ width: '100%' }}>
                      <Row gutter={[12, 10]}>
                        <Col xs={24} sm={12}>
                          <div
                            style={{
                              display: 'flex',
                              justifyContent: 'space-between',
                              alignItems: 'center',
                              padding: '8px 12px',
                              borderRadius: 8,
                              background: '#f8fafc',
                              border: '1px solid #eef2f6',
                            }}
                          >
                            <span style={{ fontSize: 13 }}>显示底部版本号</span>
                            <Switch
                              size="small"
                              checked={config.footer.showVersion}
                              onChange={(checked) =>
                                updateConfig((prev) => ({
                                  ...prev,
                                  footer: { ...prev.footer, showVersion: checked },
                                }))
                              }
                            />
                          </div>
                        </Col>
                        <Col xs={24} sm={12}>
                          <div
                            style={{
                              display: 'flex',
                              justifyContent: 'space-between',
                              alignItems: 'center',
                              padding: '8px 12px',
                              borderRadius: 8,
                              background: '#f8fafc',
                              border: '1px solid #eef2f6',
                            }}
                          >
                            <span style={{ fontSize: 13 }}>显示「管理员解锁」按钮</span>
                            <Switch
                              size="small"
                              checked={config.footer.showUnlockButton}
                              onChange={(checked) =>
                                updateConfig((prev) => ({
                                  ...prev,
                                  footer: { ...prev.footer, showUnlockButton: checked },
                                }))
                              }
                            />
                          </div>
                        </Col>
                      </Row>

                      {!config.footer.showUnlockButton && (
                        <Alert
                          type="warning"
                          showIcon
                          message="隐藏显式按钮后，运维仍可通过连续点击顶部图标 5 次或长按顶部标题随时呼出密码解锁框"
                        />
                      )}
                    </Space>
                  ),
                },
              ]}
            />
          </Space>
        </Col>

        {/* 右侧：高保真 Android 手机未解锁界面实时仿真预览 */}
        <Col xs={24} xl={10}>
          <div style={{ position: 'sticky', top: 16 }}>
            <div
              style={{
                borderRadius: 28,
                padding: 10,
                background: 'linear-gradient(160deg, #1e293b 0%, #0f172a 100%)',
                boxShadow: '0 16px 36px rgba(15, 23, 42, 0.22)',
                border: '1px solid #334155',
                maxWidth: 380,
                margin: '0 auto',
              }}
            >
              {/* 顶部听筒与摄像头装饰 */}
              <div
                style={{
                  display: 'flex',
                  justifyContent: 'center',
                  alignItems: 'center',
                  gap: 8,
                  paddingBottom: 6,
                }}
              >
                <span
                  style={{
                    width: 44,
                    height: 4,
                    borderRadius: 99,
                    background: '#334155',
                    display: 'inline-block',
                  }}
                />
                <span
                  style={{
                    width: 7,
                    height: 7,
                    borderRadius: '50%',
                    background: '#334155',
                    display: 'inline-block',
                  }}
                />
              </div>

              {/* 手机内部画布（还原 activity_main.xml #F4F6FA） */}
              <div
                style={{
                  borderRadius: 20,
                  background: '#F4F6FA',
                  overflow: 'hidden',
                  border: '1px solid rgba(255,255,255,0.08)',
                }}
              >
                {/* 仿真 Android 状态栏 */}
                <div
                  style={{
                    display: 'flex',
                    justifyContent: 'space-between',
                    alignItems: 'center',
                    padding: '8px 16px 6px',
                    fontSize: 11,
                    fontWeight: 600,
                    color: '#334155',
                    background: '#F4F6FA',
                  }}
                >
                  <span>14:32</span>
                  <Space size={6}>
                    <span>5G</span>
                    <WifiOutlined />
                    <span>96%</span>
                  </Space>
                </div>

                {/* 可滚动视口 */}
                <div
                  style={{
                    padding: '6px 12px 14px',
                    maxHeight: 610,
                    overflowY: 'auto',
                    display: 'flex',
                    flexDirection: 'column',
                    gap: 10,
                  }}
                >
                  {/* 1. Header Status & Brand Identity Card */}
                  <div
                    style={{
                      background: '#FFFFFF',
                      border: '1px solid #E5EAF2',
                      borderRadius: 14,
                      padding: 13,
                    }}
                  >
                    <div style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
                      <Tooltip title="隐藏运维解锁手势：2.5 秒内连点 5 次或长按">
                        <div
                          style={{
                            width: 38,
                            height: 38,
                            borderRadius: 11,
                            flexShrink: 0,
                            background: 'linear-gradient(135deg, #2563eb 0%, #4f46e5 100%)',
                            color: '#ffffff',
                            display: 'flex',
                            alignItems: 'center',
                            justifyContent: 'center',
                            fontSize: 19,
                          }}
                        >
                          <AndroidOutlined />
                        </div>
                      </Tooltip>

                      <div style={{ flex: 1, minWidth: 0 }}>
                        <div
                          style={{
                            display: 'flex',
                            alignItems: 'center',
                            justifyContent: 'space-between',
                            gap: 6,
                          }}
                        >
                          <div
                            style={{
                              fontSize: 14,
                              fontWeight: 700,
                              color: '#111827',
                              overflow: 'hidden',
                              textOverflow: 'ellipsis',
                              whiteSpace: 'nowrap',
                            }}
                          >
                            {renderedHeaderTitle}
                          </div>
                          {config.header.showAssetCode && !simulateEmpty && (
                            <span
                              style={{
                                flexShrink: 0,
                                background: '#EFF6FF',
                                color: '#1D4ED8',
                                border: '1px solid #BFDBFE',
                                borderRadius: 99,
                                padding: '1px 7px',
                                fontSize: 10,
                                fontWeight: 700,
                              }}
                            >
                              PM-2026-088
                            </span>
                          )}
                        </div>
                        {renderedHeaderSubtitle && (
                          <div
                            style={{
                              marginTop: 2,
                              fontSize: 11,
                              color: '#6B7280',
                              overflow: 'hidden',
                              textOverflow: 'ellipsis',
                              whiteSpace: 'nowrap',
                            }}
                          >
                            {renderedHeaderSubtitle}
                          </div>
                        )}
                      </div>
                    </div>

                    {(config.header.showOnlineStatus || config.header.showModeBadge) && (
                      <>
                        <div
                          style={{
                            height: 1,
                            background: '#EEF2F6',
                            margin: '10px 0 8px',
                          }}
                        />
                        <div
                          style={{
                            display: 'flex',
                            alignItems: 'center',
                            gap: 6,
                          }}
                        >
                          {config.header.showOnlineStatus && (
                            <>
                              <span
                                style={{
                                  width: 8,
                                  height: 8,
                                  borderRadius: '50%',
                                  background: '#16A34A',
                                  display: 'inline-block',
                                  flexShrink: 0,
                                }}
                              />
                              <span
                                style={{
                                  fontSize: 11.5,
                                  fontWeight: 700,
                                  color: '#15803D',
                                  flex: 1,
                                }}
                              >
                                在线已连接
                              </span>
                            </>
                          )}
                          {config.header.showModeBadge && (
                            <span
                              style={{
                                background: '#F1F5F9',
                                color: '#475569',
                                borderRadius: 99,
                                padding: '1px 7px',
                                fontSize: 10,
                                fontWeight: 700,
                              }}
                            >
                              企业专机
                            </span>
                          )}
                        </div>
                      </>
                    )}

                    {config.header.showServerInfo && (
                      <div
                        style={{
                          marginTop: 7,
                          fontSize: 10.5,
                          color: '#64748B',
                          overflow: 'hidden',
                          textOverflow: 'ellipsis',
                          whiteSpace: 'nowrap',
                        }}
                      >
                        服务器：https://pm.company.com（内网优先）
                      </div>
                    )}
                  </div>

                  {/* 1.5 OTA Banner Sample */}
                  {config.sections.showOtaBanner && (
                    <div
                      style={{
                        background: '#EFF6FF',
                        border: '1px solid #BFDBFE',
                        borderRadius: 12,
                        padding: '9px 11px',
                      }}
                    >
                      <div
                        style={{
                          display: 'flex',
                          alignItems: 'center',
                          justifyContent: 'space-between',
                          gap: 6,
                        }}
                      >
                        <span style={{ fontSize: 12, fontWeight: 700, color: '#1E3A8A' }}>
                          客户端更新（存在任务时展示）
                        </span>
                        <span
                          style={{
                            background: '#DBEAFE',
                            color: '#1677FF',
                            borderRadius: 99,
                            padding: '1px 7px',
                            fontSize: 10,
                            fontWeight: 700,
                          }}
                        >
                          示例
                        </span>
                      </div>
                      <div style={{ marginTop: 4, fontSize: 11, color: '#334155' }}>
                        发现新版本 v2.5.1，下载完成后可直接点击安装
                      </div>
                      <div
                        style={{
                          marginTop: 6,
                          height: 4,
                          borderRadius: 99,
                          background: '#DBEAFE',
                          overflow: 'hidden',
                        }}
                      >
                        <div style={{ width: '58%', height: '100%', background: '#1677FF' }} />
                      </div>
                    </div>
                  )}

                  {/* 1.8 Enterprise Notice Card */}
                  {showNoticeCardInPreview && (
                    <div
                      style={{
                        background: noticeToneStyle.bg,
                        border: `1px solid ${noticeToneStyle.border}`,
                        borderRadius: 12,
                        padding: '11px 12px',
                      }}
                    >
                      {renderedNoticeTitle && (
                        <div
                          style={{
                            fontSize: 12.5,
                            fontWeight: 700,
                            color: noticeToneStyle.titleColor,
                            marginBottom: renderedNoticeBody ? 4 : 0,
                          }}
                        >
                          {renderedNoticeTitle}
                        </div>
                      )}
                      {renderedNoticeBody && (
                        <div
                          style={{
                            fontSize: 11.5,
                            lineHeight: 1.55,
                            color: noticeToneStyle.bodyColor,
                            whiteSpace: 'pre-line',
                            wordBreak: 'break-word',
                          }}
                        >
                          {renderedNoticeBody}
                        </div>
                      )}
                    </div>
                  )}

                  {config.notice.enabled && !showNoticeCardInPreview && (
                    <div
                      style={{
                        border: '1px dashed #cbd5e1',
                        borderRadius: 10,
                        padding: '8px 10px',
                        fontSize: 11,
                        color: '#94a3b8',
                        textAlign: 'center',
                      }}
                    >
                      公告卡已开启：请输入公告标题或正文内容以在手机端显示
                    </div>
                  )}

                  {/* 2. Business Profile Card */}
                  {config.profile.enabled && profilePreviewRows.length > 0 && (
                    <div
                      style={{
                        background: '#FFFFFF',
                        border: '1px solid #E5EAF2',
                        borderRadius: 14,
                        padding: '11px 13px 6px',
                      }}
                    >
                      <div
                        style={{
                          display: 'flex',
                          justifyContent: 'space-between',
                          alignItems: 'center',
                          marginBottom: 4,
                        }}
                      >
                        <span style={{ fontSize: 12.5, fontWeight: 700, color: '#111827' }}>
                          业务归属档案
                        </span>
                        <span style={{ fontSize: 10, color: '#94A3B8' }}>轻点复制关键项</span>
                      </div>
                      {profilePreviewRows.map((row, idx) => (
                        <div
                          key={row.key}
                          style={{
                            display: 'flex',
                            justifyContent: 'space-between',
                            alignItems: 'flex-start',
                            gap: 8,
                            padding: '6px 0',
                            borderTop: idx > 0 ? '1px solid #EEF2F6' : 'none',
                            fontSize: 11.5,
                          }}
                        >
                          <span style={{ color: '#6B7280', flexShrink: 0 }}>{row.label}</span>
                          <span
                            style={{
                              color: row.highlight ? '#1677FF' : '#111827',
                              fontWeight: row.highlight || row.key === 'owner' ? 600 : 400,
                              textAlign: 'right',
                              wordBreak: 'break-all',
                            }}
                          >
                            {row.value}
                          </span>
                        </div>
                      ))}
                    </div>
                  )}

                  {/* 3. Traffic Quota Preview Card */}
                  {config.sections.showTrafficCard && (
                    <div
                      style={{
                        background: '#FFFFFF',
                        border: '1px solid #E5EAF2',
                        borderRadius: 14,
                        padding: 12,
                      }}
                    >
                      <div
                        style={{
                          display: 'flex',
                          justifyContent: 'space-between',
                          alignItems: 'center',
                          marginBottom: 8,
                        }}
                      >
                        <span style={{ fontSize: 12.5, fontWeight: 700, color: '#111827' }}>
                          Agent 流量监测与配额保护
                        </span>
                        <span
                          style={{
                            background: '#DCFCE7',
                            color: '#15803D',
                            borderRadius: 99,
                            padding: '1px 7px',
                            fontSize: 10,
                            fontWeight: 700,
                          }}
                        >
                          流量正常
                        </span>
                      </div>
                      <div
                        style={{
                          display: 'flex',
                          justifyContent: 'space-between',
                          fontSize: 11,
                          marginBottom: 4,
                        }}
                      >
                        <span style={{ color: '#4B5563' }}>今日已用</span>
                        <span style={{ color: '#111827', fontWeight: 600 }}>128.5 MB / 500 MB</span>
                      </div>
                      <div
                        style={{
                          height: 5,
                          borderRadius: 99,
                          background: '#E2E8F0',
                          overflow: 'hidden',
                          marginBottom: 8,
                        }}
                      >
                        <div style={{ width: '26%', height: '100%', background: '#1677FF' }} />
                      </div>
                      <div
                        style={{
                          display: 'flex',
                          justifyContent: 'space-between',
                          fontSize: 11,
                          marginBottom: 4,
                        }}
                      >
                        <span style={{ color: '#4B5563' }}>本月已用</span>
                        <span style={{ color: '#111827', fontWeight: 600 }}>2.4 GB / 10 GB</span>
                      </div>
                      <div
                        style={{
                          height: 5,
                          borderRadius: 99,
                          background: '#E2E8F0',
                          overflow: 'hidden',
                        }}
                      >
                        <div style={{ width: '24%', height: '100%', background: '#1677FF' }} />
                      </div>
                    </div>
                  )}

                  {/* 4. Telemetry Preview Card */}
                  {config.sections.showTelemetryCard && (
                    <div
                      style={{
                        background: '#FFFFFF',
                        border: '1px solid #E5EAF2',
                        borderRadius: 14,
                        padding: 12,
                      }}
                    >
                      <div
                        style={{
                          display: 'flex',
                          justifyContent: 'space-between',
                          alignItems: 'center',
                          marginBottom: 8,
                        }}
                      >
                        <span style={{ fontSize: 12.5, fontWeight: 700, color: '#111827' }}>
                          本机硬件与网络实时看板
                        </span>
                        <span style={{ fontSize: 10, color: '#94A3B8' }}>实时监测</span>
                      </div>
                      <div
                        style={{
                          display: 'grid',
                          gridTemplateColumns: '1fr 1fr',
                          gap: 6,
                          marginBottom: 6,
                        }}
                      >
                        <div
                          style={{
                            background: '#F8FAFC',
                            border: '1px solid #EEF2F6',
                            borderRadius: 9,
                            padding: '7px 8px',
                          }}
                        >
                          <div style={{ fontSize: 10, color: '#64748B' }}>机型与系统</div>
                          <div style={{ fontSize: 11.5, fontWeight: 700, color: '#111827', marginTop: 2 }}>
                            Xiaomi 14
                          </div>
                          <div style={{ fontSize: 10, color: '#6B7280' }}>Android 15</div>
                        </div>
                        <div
                          style={{
                            background: '#F8FAFC',
                            border: '1px solid #EEF2F6',
                            borderRadius: 9,
                            padding: '7px 8px',
                          }}
                        >
                          <div style={{ fontSize: 10, color: '#64748B' }}>电量与温度</div>
                          <div style={{ fontSize: 11.5, fontWeight: 700, color: '#111827', marginTop: 2 }}>
                            96% 充电中
                          </div>
                          <div style={{ fontSize: 10, color: '#6B7280' }}>温度 32.1°C</div>
                        </div>
                      </div>
                      {globalShowPublicIp && (
                        <div
                          style={{
                            background: '#F8FAFC',
                            border: '1px solid #EEF2F6',
                            borderRadius: 9,
                            padding: '7px 8px',
                            marginBottom: 6,
                          }}
                        >
                          <div style={{ fontSize: 10, color: '#64748B' }}>4G 公网出口 IP 与归属地</div>
                          <div style={{ fontSize: 11.5, fontWeight: 700, color: '#111827', marginTop: 2 }}>
                            112.64.18.92 · 上海 电信
                          </div>
                        </div>
                      )}
                      <div
                        style={{
                          background: '#F8FAFC',
                          border: '1px solid #EEF2F6',
                          borderRadius: 9,
                          padding: '7px 8px',
                          marginBottom: globalShowHardwareIds ? 6 : 0,
                        }}
                      >
                        <div style={{ fontSize: 10, color: '#64748B' }}>Wi-Fi 与局域网 IP</div>
                        <div style={{ fontSize: 11.5, fontWeight: 700, color: '#111827', marginTop: 2 }}>
                          Corp-WiFi · 192.168.10.42
                        </div>
                      </div>
                      {globalShowHardwareIds && (
                        <div
                          style={{
                            background: '#F8FAFC',
                            border: '1px solid #EEF2F6',
                            borderRadius: 9,
                            padding: '7px 8px',
                          }}
                        >
                          <div style={{ fontSize: 10, color: '#64748B' }}>
                            硬件标识 (IMEI / SN / UUID)
                          </div>
                          <div style={{ fontSize: 10.5, color: '#1F2937', marginTop: 2 }}>
                            SN: X14CN8801 · UUID: pm-8f3a...
                          </div>
                        </div>
                      )}
                      {(!globalShowPublicIp || !globalShowHardwareIds) && (
                        <div style={{ marginTop: 6, fontSize: 10, color: '#94A3B8' }}>
                          已按全局隐私策略脱敏隐藏：
                          {[
                            !globalShowPublicIp ? '4G 公网 IP' : null,
                            !globalShowHardwareIds ? '硬件标识' : null,
                          ]
                            .filter(Boolean)
                            .join('、')}
                        </div>
                      )}
                    </div>
                  )}

                  {/* 5. Health Check Preview Card */}
                  {config.sections.showHealthCard && (
                    <div
                      style={{
                        background: '#FFFFFF',
                        border: '1px solid #E5EAF2',
                        borderRadius: 14,
                        padding: '11px 13px 6px',
                      }}
                    >
                      <div
                        style={{
                          fontSize: 12.5,
                          fontWeight: 700,
                          color: '#111827',
                          marginBottom: 4,
                        }}
                      >
                        托管健康度检查
                      </div>
                      {[
                        { label: '后台保活白名单', badge: '已开启', ok: true },
                        { label: '无障碍管控服务', badge: '已开启', ok: true },
                        { label: '4G/5G 代理网卡', badge: '已就绪', ok: true },
                        { label: '客户端版本 v2.5.0', badge: '检查更新', ok: false },
                      ].map((row, idx) => (
                        <div
                          key={row.label}
                          style={{
                            display: 'flex',
                            justifyContent: 'space-between',
                            alignItems: 'center',
                            padding: '6px 0',
                            borderTop: idx > 0 ? '1px solid #EEF2F6' : 'none',
                            fontSize: 11.5,
                          }}
                        >
                          <span style={{ color: '#111827' }}>{row.label}</span>
                          <span
                            style={{
                              background: row.ok ? '#DCFCE7' : '#EFF6FF',
                              color: row.ok ? '#15803D' : '#1677FF',
                              borderRadius: 99,
                              padding: '1px 7px',
                              fontSize: 10,
                              fontWeight: 700,
                            }}
                          >
                            {row.badge}
                          </span>
                        </div>
                      ))}
                    </div>
                  )}

                  {/* 6. Bottom Minimal Unlock Card */}
                  {config.footer.showVersion || config.footer.showUnlockButton ? (
                    <div
                      style={{
                        background: '#FFFFFF',
                        border: '1px solid #E5EAF2',
                        borderRadius: 14,
                        padding: '9px 12px',
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'space-between',
                        gap: 8,
                      }}
                    >
                      <span style={{ fontSize: 11.5, color: '#6B7280' }}>
                        {config.footer.showVersion ? 'v2.5.0' : ''}
                      </span>
                      {config.footer.showUnlockButton && (
                        <span
                          style={{
                            background: '#EFF6FF',
                            color: '#1677FF',
                            border: '1px solid #BFDBFE',
                            borderRadius: 9,
                            padding: '4px 10px',
                            fontSize: 11,
                            fontWeight: 700,
                          }}
                        >
                          管理员解锁
                        </span>
                      )}
                    </div>
                  ) : (
                    <div
                      style={{
                        border: '1px dashed #cbd5e1',
                        borderRadius: 12,
                        padding: '8px 10px',
                        fontSize: 11,
                        color: '#64748b',
                        textAlign: 'center',
                        background: 'rgba(255,255,255,0.65)',
                      }}
                    >
                      隐藏手势解锁生效中：连点图标 5 次或长按顶部标题
                    </div>
                  )}
                </div>
              </div>
            </div>

            <Divider style={{ margin: '12px 0 10px' }} />

            <div
              style={{
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'space-between',
                gap: 8,
                fontSize: 12,
                color: '#334155',
                maxWidth: 380,
                margin: '0 auto',
              }}
            >
              <span>模拟资产号/归属人为空（测试分隔符自动折叠）</span>
              <Switch size="small" checked={simulateEmpty} onChange={setSimulateEmpty} />
            </div>
            <div
              style={{
                marginTop: 6,
                fontSize: 11.5,
                color: '#64748b',
                maxWidth: 380,
                marginInline: 'auto',
              }}
            >
              预览严格还原 Android 原生未解锁界面布局；点击「保存并热下发」后，在线手机将在 1 秒内通过 Smux 反向隧道实时刷新。
            </div>
          </div>
        </Col>
      </Row>
    </ProCard>
  );
};

export default LockedScreenConfigCard;
