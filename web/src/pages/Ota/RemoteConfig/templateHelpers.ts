export const KEY_NOTIFICATION_TITLE = 'notification.titleTemplate';
export const KEY_NOTIFICATION_BODY = 'notification.bodyTemplate';
export const KEY_NOTIFICATION_SUBTEXT = 'notification.subTextTemplate';
export const KEY_NOTIFICATION_CHANNEL = 'notification.channelName';
export const KEY_LOCKED_SCREEN_CONFIG = 'ui.lockedScreenConfig';

export const DEFAULT_LOCKED_SCREEN_DESCRIPTION =
  'Android 客户端未解锁界面展示策略 JSON（支持预设模式、自定义标题与多行动态公告、业务档案分字段开关、可选开放板块与底部解锁按钮显隐；留空沿用默认标准业务档案模式）';

export interface VariableToken {
  token: string;
  label: string;
  sample: string;
}

export const DYNAMIC_VARIABLES: VariableToken[] = [
  { token: '{deviceName}', label: '设备名', sample: '华东直播专机-01' },
  { token: '{groupName}', label: '分组名', sample: '华东直播组' },
  { token: '{assetCode}', label: '手机编号', sample: 'PM-2026-088' },
  { token: '{ownerName}', label: '归属人', sample: '张敏' },
  { token: '{wechatAccount}', label: '微信号', sample: 'wx_sales_01' },
  { token: '{phoneNumber}', label: '手机号', sample: '13800138000' },
  { token: '{remark}', label: '备注说明', sample: '抖音1号直播间主力机' },
  { token: '{todayTraffic}', label: '今日流量', sample: '128.5 MB' },
  { token: '{mode}', label: '托管模式', sample: '企业专机' },
  { token: '{status}', label: '连接状态', sample: '在线已连接' },
  { token: '{network}', label: '网络状态', sample: '5G 蜂窝就绪' },
  { token: '{publicIp}', label: '公网出口 IP', sample: '112.64.18.92' },
  { token: '{version}', label: '客户端版本', sample: 'v2.5.0' },
];

export function buildPreviewTemplateVars(options?: {
  groupName?: string;
  emptyAssetCode?: boolean;
  emptyOwnerName?: boolean;
}): Record<string, string> {
  return {
    '{deviceName}': '华东直播专机-01',
    '{groupName}': options?.groupName || '华东直播组',
    '{assetCode}': options?.emptyAssetCode ? '' : 'PM-2026-088',
    '{ownerName}': options?.emptyOwnerName ? '' : '张敏',
    '{wechatAccount}': 'wx_sales_01',
    '{phoneNumber}': '13800138000',
    '{remark}': '抖音1号直播间主力机',
    '{todayTraffic}': '128.5 MB',
    '{mode}': '企业专机',
    '{status}': '在线已连接',
    '{network}': '5G 蜂窝就绪',
    '{publicIp}': '112.64.18.92',
    '{version}': 'v2.5.0',
  };
}

const EMPTY_SENTINEL = '\uE000';
const EMPTY_BRACKETS_REGEX = /[([（【]\s*\uE000\s*[)\]）】]/g;
const BOTH_SIDES_SEP_REGEX = /(\s*[·|—–/\-,，]\s*)\uE000(?:\s*[·|—–/\-,，]\s*)+/g;
const LEADING_OR_AFTER_COLON_SEP_REGEX = /(^|[:：\s])\uE000(?:\s*[·|—–/\-,，]\s*)+/g;
const TRAILING_OR_BEFORE_SPACE_SEP_REGEX = /(?:\s*[·|—–/\-,，]\s*)+\uE000($|\s)/g;
const MULTI_SPACE_REGEX = /[ \t]{2,}/g;

function collapseEmptySentinels(input: string): string {
  let current = input;
  for (let i = 0; i < 8; i += 1) {
    let next = current.replace(EMPTY_BRACKETS_REGEX, EMPTY_SENTINEL);
    next = next.replace(BOTH_SIDES_SEP_REGEX, '$1');
    next = next.replace(LEADING_OR_AFTER_COLON_SEP_REGEX, '$1');
    next = next.replace(TRAILING_OR_BEFORE_SPACE_SEP_REGEX, '$1');
    if (next === current) break;
    current = next;
  }
  return current.split(EMPTY_SENTINEL).join('');
}

/**
 * 与 Android 端 NotificationTemplateRenderer.render 保持一致的单行模板渲染与空变量分隔符智能折叠算法
 */
export function renderTemplate(
  template: string | undefined | null,
  vars: Record<string, string>,
  fallback = '',
): string {
  const raw = (template || '').trim();
  if (!raw) return fallback;

  let rendered = raw;
  Object.entries(vars).forEach(([token, value]) => {
    if (rendered.includes(token)) {
      const cleanedVal = (value || '').trim();
      rendered = rendered.split(token).join(cleanedVal || EMPTY_SENTINEL);
    }
  });

  if (rendered.includes(EMPTY_SENTINEL)) {
    rendered = collapseEmptySentinels(rendered);
  }

  const cleaned = rendered.replace(MULTI_SPACE_REGEX, ' ').trim();
  return cleaned || fallback;
}

/**
 * 与 Android 端 NotificationTemplateRenderer.renderMultiline 保持一致的多行模板渲染：
 * 逐行替换变量并折叠空分隔符；保留刻意留空的分隔空行，移除因占位符全部为空而变空的行，并裁剪首尾空白。
 */
export function renderMultilineTemplate(
  template: string | undefined | null,
  vars: Record<string, string>,
  fallback = '',
): string {
  const raw = template || '';
  if (!raw.trim()) return fallback;

  const lines = raw.split(/\r?\n/);
  const renderedLines: string[] = [];
  for (const line of lines) {
    if (line.trim() === '') {
      if (renderedLines.length > 0 && renderedLines[renderedLines.length - 1] !== '') {
        renderedLines.push('');
      }
      continue;
    }
    const rendered = renderTemplate(line, vars, '');
    if (rendered) {
      renderedLines.push(rendered);
    }
  }
  while (renderedLines.length > 0 && renderedLines[renderedLines.length - 1] === '') {
    renderedLines.pop();
  }

  const joined = renderedLines.join('\n').trim();
  return joined || fallback;
}

export type LockedNoticeTone = 'info' | 'warn' | 'danger' | 'neutral';

export type LockedScreenPresetId =
  | 'standard_profile'
  | 'minimal_stealth'
  | 'staff_self_check'
  | 'readonly_dashboard';

export interface LockedScreenConfig {
  preset: string;
  header: {
    titleTemplate: string;
    subtitleTemplate: string;
    showAssetCode: boolean;
    showOnlineStatus: boolean;
    showModeBadge: boolean;
    showServerInfo: boolean;
  };
  notice: {
    enabled: boolean;
    title: string;
    bodyTemplate: string;
    tone: LockedNoticeTone;
  };
  profile: {
    enabled: boolean;
    showOwner: boolean;
    showWechat: boolean;
    showGroup: boolean;
    showProxyPort: boolean;
    showPhoneNumber: boolean;
    showRemark: boolean;
    showCustomFields: boolean;
  };
  sections: {
    showOtaBanner: boolean;
    showTrafficCard: boolean;
    showTelemetryCard: boolean;
    showHealthCard: boolean;
  };
  footer: {
    showVersion: boolean;
    showUnlockButton: boolean;
  };
}

export const DEFAULT_LOCKED_SCREEN_CONFIG: LockedScreenConfig = {
  preset: 'standard_profile',
  header: {
    titleTemplate: '',
    subtitleTemplate: '',
    showAssetCode: true,
    showOnlineStatus: true,
    showModeBadge: false,
    showServerInfo: false,
  },
  notice: {
    enabled: false,
    title: '',
    bodyTemplate: '',
    tone: 'info',
  },
  profile: {
    enabled: true,
    showOwner: true,
    showWechat: true,
    showGroup: true,
    showProxyPort: true,
    showPhoneNumber: false,
    showRemark: true,
    showCustomFields: true,
  },
  sections: {
    showOtaBanner: true,
    showTrafficCard: false,
    showTelemetryCard: false,
    showHealthCard: false,
  },
  footer: {
    showVersion: true,
    showUnlockButton: true,
  },
};

export interface LockedScreenPresetDefinition {
  id: LockedScreenPresetId;
  label: string;
  shortLabel: string;
  description: string;
  config: LockedScreenConfig;
}

export const LOCKED_SCREEN_PRESETS: LockedScreenPresetDefinition[] = [
  {
    id: 'standard_profile',
    label: '标准业务档案（默认）',
    shortLabel: '标准业务档案',
    description: '展示设备状态卡、业务归属档案与底部解锁入口，兼顾日常识别与极简整洁',
    config: cloneLockedScreenConfig(DEFAULT_LOCKED_SCREEN_CONFIG),
  },
  {
    id: 'minimal_stealth',
    label: '极简隐身公告',
    shortLabel: '极简隐身公告',
    description: '隐藏业务档案与显式解锁按钮，仅展示企业自定义标题与使用公告（连点图标 5 次隐藏解锁）',
    config: {
      preset: 'minimal_stealth',
      header: {
        titleTemplate: '企业终端托管服务',
        subtitleTemplate: '{groupName} · {assetCode}',
        showAssetCode: false,
        showOnlineStatus: true,
        showModeBadge: false,
        showServerInfo: false,
      },
      notice: {
        enabled: true,
        title: '设备使用说明',
        bodyTemplate:
          '本机为公司业务专机，归属：{ownerName}（{assetCode}）\n请勿私自卸载受管服务或拔出 SIM 卡，故障请联系 IT 支持。',
        tone: 'info',
      },
      profile: {
        enabled: false,
        showOwner: true,
        showWechat: true,
        showGroup: true,
        showProxyPort: true,
        showPhoneNumber: false,
        showRemark: true,
        showCustomFields: true,
      },
      sections: {
        showOtaBanner: true,
        showTrafficCard: false,
        showTelemetryCard: false,
        showHealthCard: false,
      },
      footer: {
        showVersion: false,
        showUnlockButton: false,
      },
    },
  },
  {
    id: 'staff_self_check',
    label: '员工协作自检',
    shortLabel: '员工协作自检',
    description: '开放完整业务档案、流量配额与权限自检引导，方便持机员工自助维护保活与检查更新',
    config: {
      preset: 'staff_self_check',
      header: {
        titleTemplate: '',
        subtitleTemplate: '',
        showAssetCode: true,
        showOnlineStatus: true,
        showModeBadge: false,
        showServerInfo: false,
      },
      notice: {
        enabled: false,
        title: '',
        bodyTemplate: '',
        tone: 'info',
      },
      profile: {
        enabled: true,
        showOwner: true,
        showWechat: true,
        showGroup: true,
        showProxyPort: true,
        showPhoneNumber: true,
        showRemark: true,
        showCustomFields: true,
      },
      sections: {
        showOtaBanner: true,
        showTrafficCard: true,
        showTelemetryCard: false,
        showHealthCard: true,
      },
      footer: {
        showVersion: true,
        showUnlockButton: true,
      },
    },
  },
  {
    id: 'readonly_dashboard',
    label: '全只读看板',
    shortLabel: '全只读看板',
    description: '未解锁即展示全部只读信息卡片（含流量、硬件看板与自检），但运维诊断与解绑仍受密码保护',
    config: {
      preset: 'readonly_dashboard',
      header: {
        titleTemplate: '',
        subtitleTemplate: '',
        showAssetCode: true,
        showOnlineStatus: true,
        showModeBadge: true,
        showServerInfo: false,
      },
      notice: {
        enabled: false,
        title: '',
        bodyTemplate: '',
        tone: 'info',
      },
      profile: {
        enabled: true,
        showOwner: true,
        showWechat: true,
        showGroup: true,
        showProxyPort: true,
        showPhoneNumber: true,
        showRemark: true,
        showCustomFields: true,
      },
      sections: {
        showOtaBanner: true,
        showTrafficCard: true,
        showTelemetryCard: true,
        showHealthCard: true,
      },
      footer: {
        showVersion: true,
        showUnlockButton: true,
      },
    },
  },
];

export const LOCKED_SCREEN_PRESET_LABEL_MAP: Record<string, string> = {
  standard_profile: '标准业务档案',
  minimal_stealth: '极简隐身公告',
  staff_self_check: '员工协作自检',
  readonly_dashboard: '全只读看板',
  custom: '自定义策略',
};

export const NOTICE_TONE_STYLES: Record<
  LockedNoticeTone,
  { label: string; bg: string; border: string; titleColor: string; bodyColor: string }
> = {
  info: {
    label: '信息蓝',
    bg: '#EFF6FF',
    border: '#BFDBFE',
    titleColor: '#1E3A8A',
    bodyColor: '#334155',
  },
  warn: {
    label: '提示黄',
    bg: '#FFFBEB',
    border: '#FDE68A',
    titleColor: '#92400E',
    bodyColor: '#78350F',
  },
  danger: {
    label: '警示红',
    bg: '#FEF2F2',
    border: '#FCA5A5',
    titleColor: '#B91C1C',
    bodyColor: '#991B1B',
  },
  neutral: {
    label: '素雅灰',
    bg: '#F8FAFC',
    border: '#CBD5E1',
    titleColor: '#1E293B',
    bodyColor: '#475569',
  },
};

export function cloneLockedScreenConfig(cfg: LockedScreenConfig): LockedScreenConfig {
  return {
    preset: cfg.preset,
    header: { ...cfg.header },
    notice: { ...cfg.notice },
    profile: { ...cfg.profile },
    sections: { ...cfg.sections },
    footer: { ...cfg.footer },
  };
}

function normalizeTone(raw: unknown): LockedNoticeTone {
  if (raw === 'info' || raw === 'warn' || raw === 'danger' || raw === 'neutral') {
    return raw;
  }
  return 'info';
}

function readBool(obj: Record<string, unknown> | undefined, key: string, fallback: boolean): boolean {
  if (!obj || typeof obj[key] !== 'boolean') return fallback;
  return obj[key] as boolean;
}

function readStr(obj: Record<string, unknown> | undefined, key: string, fallback: string): string {
  if (!obj || typeof obj[key] !== 'string') return fallback;
  return obj[key] as string;
}

function asObj(val: unknown): Record<string, unknown> | undefined {
  if (val && typeof val === 'object' && !Array.isArray(val)) {
    return val as Record<string, unknown>;
  }
  return undefined;
}

export function parseLockedScreenConfig(raw?: string | null): LockedScreenConfig {
  const def = DEFAULT_LOCKED_SCREEN_CONFIG;
  if (!raw || !raw.trim()) {
    return cloneLockedScreenConfig(def);
  }
  try {
    const parsed = JSON.parse(raw);
    const root = asObj(parsed);
    if (!root) {
      return cloneLockedScreenConfig(def);
    }
    const header = asObj(root.header);
    const notice = asObj(root.notice);
    const profile = asObj(root.profile);
    const sections = asObj(root.sections);
    const footer = asObj(root.footer);

    return {
      preset: readStr(root, 'preset', def.preset) || def.preset,
      header: {
        titleTemplate: readStr(header, 'titleTemplate', def.header.titleTemplate),
        subtitleTemplate: readStr(header, 'subtitleTemplate', def.header.subtitleTemplate),
        showAssetCode: readBool(header, 'showAssetCode', def.header.showAssetCode),
        showOnlineStatus: readBool(header, 'showOnlineStatus', def.header.showOnlineStatus),
        showModeBadge: readBool(header, 'showModeBadge', def.header.showModeBadge),
        showServerInfo: readBool(header, 'showServerInfo', def.header.showServerInfo),
      },
      notice: {
        enabled: readBool(notice, 'enabled', def.notice.enabled),
        title: readStr(notice, 'title', def.notice.title),
        bodyTemplate: readStr(notice, 'bodyTemplate', def.notice.bodyTemplate),
        tone: normalizeTone(notice?.tone),
      },
      profile: {
        enabled: readBool(profile, 'enabled', def.profile.enabled),
        showOwner: readBool(profile, 'showOwner', def.profile.showOwner),
        showWechat: readBool(profile, 'showWechat', def.profile.showWechat),
        showGroup: readBool(profile, 'showGroup', def.profile.showGroup),
        showProxyPort: readBool(profile, 'showProxyPort', def.profile.showProxyPort),
        showPhoneNumber: readBool(profile, 'showPhoneNumber', def.profile.showPhoneNumber),
        showRemark: readBool(profile, 'showRemark', def.profile.showRemark),
        showCustomFields: readBool(profile, 'showCustomFields', def.profile.showCustomFields),
      },
      sections: {
        showOtaBanner: readBool(sections, 'showOtaBanner', def.sections.showOtaBanner),
        showTrafficCard: readBool(sections, 'showTrafficCard', def.sections.showTrafficCard),
        showTelemetryCard: readBool(sections, 'showTelemetryCard', def.sections.showTelemetryCard),
        showHealthCard: readBool(sections, 'showHealthCard', def.sections.showHealthCard),
      },
      footer: {
        showVersion: readBool(footer, 'showVersion', def.footer.showVersion),
        showUnlockButton: readBool(footer, 'showUnlockButton', def.footer.showUnlockButton),
      },
    };
  } catch {
    return cloneLockedScreenConfig(def);
  }
}

export function detectMatchingPresetId(cfg: LockedScreenConfig): string {
  const sameBody = (a: LockedScreenConfig, b: LockedScreenConfig) =>
    JSON.stringify({
      header: a.header,
      notice: a.notice,
      profile: a.profile,
      sections: a.sections,
      footer: a.footer,
    }) ===
    JSON.stringify({
      header: b.header,
      notice: b.notice,
      profile: b.profile,
      sections: b.sections,
      footer: b.footer,
    });

  const hit = LOCKED_SCREEN_PRESETS.find((p) => sameBody(cfg, p.config));
  return hit ? hit.id : 'custom';
}

export function formatLockedScreenSummary(raw?: string | null): {
  isEmpty: boolean;
  isValidJson: boolean;
  presetLabel: string;
  noticeEnabled: boolean;
  unlockHidden: boolean;
  profileEnabled: boolean;
  prettyJson: string;
} {
  const trimmed = (raw || '').trim();
  if (!trimmed) {
    return {
      isEmpty: true,
      isValidJson: true,
      presetLabel: '默认（标准业务档案）',
      noticeEnabled: false,
      unlockHidden: false,
      profileEnabled: true,
      prettyJson: JSON.stringify(DEFAULT_LOCKED_SCREEN_CONFIG, null, 2),
    };
  }

  let isValidJson = false;
  let prettyJson = trimmed;
  try {
    const parsed = JSON.parse(trimmed);
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      isValidJson = true;
      prettyJson = JSON.stringify(parsed, null, 2);
    }
  } catch {
    isValidJson = false;
  }

  const cfg = parseLockedScreenConfig(trimmed);
  const presetLabel =
    LOCKED_SCREEN_PRESET_LABEL_MAP[cfg.preset] ||
    LOCKED_SCREEN_PRESET_LABEL_MAP[detectMatchingPresetId(cfg)] ||
    '自定义策略';

  return {
    isEmpty: false,
    isValidJson,
    presetLabel,
    noticeEnabled: cfg.notice.enabled,
    unlockHidden: !cfg.footer.showUnlockButton,
    profileEnabled: cfg.profile.enabled,
    prettyJson,
  };
}
