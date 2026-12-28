import { Tooltip } from 'antd';
import React from 'react';

export type OsFamilyKey =
  | 'HyperOS'
  | 'MIUI'
  | 'HarmonyOS'
  | 'EMUI'
  | 'MagicOS'
  | 'ColorOS'
  | 'RealmeUI'
  | 'OxygenOS'
  | 'OriginOS'
  | 'FuntouchOS'
  | 'OneUI'
  | 'Flyme'
  | 'MyOS'
  | 'RedMagicOS'
  | 'ZUI'
  | 'Android';

interface OsVisualMeta {
  family: OsFamilyKey;
  shortLabel: string;
  fullName: string;
  lightBg: string;
  lightBorder: string;
  lightText: string;
  lightIcon: string;
  darkBg: string;
  darkBorder: string;
  darkText: string;
  darkIcon: string;
}

const OS_META_MAP: Record<OsFamilyKey, OsVisualMeta> = {
  HyperOS: {
    family: 'HyperOS',
    shortLabel: 'HyperOS',
    fullName: 'Xiaomi HyperOS (澎湃 OS)',
    lightBg: '#eff6ff',
    lightBorder: '#bfdbfe',
    lightText: '#1d4ed8',
    lightIcon: '#2563eb',
    darkBg: 'rgba(37, 99, 235, 0.28)',
    darkBorder: 'rgba(96, 165, 250, 0.45)',
    darkText: '#bfdbfe',
    darkIcon: '#60a5fa',
  },
  MIUI: {
    family: 'MIUI',
    shortLabel: 'MIUI',
    fullName: 'Xiaomi MIUI',
    lightBg: '#fff7ed',
    lightBorder: '#fed7aa',
    lightText: '#c2410c',
    lightIcon: '#ea580c',
    darkBg: 'rgba(234, 88, 12, 0.26)',
    darkBorder: 'rgba(251, 146, 60, 0.45)',
    darkText: '#fed7aa',
    darkIcon: '#fb923c',
  },
  HarmonyOS: {
    family: 'HarmonyOS',
    shortLabel: 'HarmonyOS',
    fullName: 'HUAWEI HarmonyOS (鸿蒙)',
    lightBg: '#f0f9ff',
    lightBorder: '#bae6fd',
    lightText: '#0369a1',
    lightIcon: '#0284c7',
    darkBg: 'rgba(2, 132, 199, 0.28)',
    darkBorder: 'rgba(56, 189, 248, 0.48)',
    darkText: '#bae6fd',
    darkIcon: '#38bdf8',
  },
  EMUI: {
    family: 'EMUI',
    shortLabel: 'EMUI',
    fullName: 'HUAWEI EMUI',
    lightBg: '#f0f9ff',
    lightBorder: '#bae6fd',
    lightText: '#075985',
    lightIcon: '#0369a1',
    darkBg: 'rgba(3, 105, 161, 0.28)',
    darkBorder: 'rgba(56, 189, 248, 0.42)',
    darkText: '#bae6fd',
    darkIcon: '#38bdf8',
  },
  MagicOS: {
    family: 'MagicOS',
    shortLabel: 'MagicOS',
    fullName: 'HONOR MagicOS',
    lightBg: '#ecfeff',
    lightBorder: '#a5f3fc',
    lightText: '#0e7490',
    lightIcon: '#0891b2',
    darkBg: 'rgba(8, 145, 178, 0.28)',
    darkBorder: 'rgba(34, 211, 238, 0.45)',
    darkText: '#a5f3fc',
    darkIcon: '#22d3ee',
  },
  ColorOS: {
    family: 'ColorOS',
    shortLabel: 'ColorOS',
    fullName: 'OPPO / OnePlus ColorOS',
    lightBg: '#ecfdf5',
    lightBorder: '#a7f3d0',
    lightText: '#047857',
    lightIcon: '#059669',
    darkBg: 'rgba(5, 150, 105, 0.26)',
    darkBorder: 'rgba(52, 211, 153, 0.45)',
    darkText: '#a7f3d0',
    darkIcon: '#34d399',
  },
  RealmeUI: {
    family: 'RealmeUI',
    shortLabel: 'Realme UI',
    fullName: 'realme UI',
    lightBg: '#fefce8',
    lightBorder: '#fde047',
    lightText: '#a16207',
    lightIcon: '#ca8a04',
    darkBg: 'rgba(202, 138, 4, 0.26)',
    darkBorder: 'rgba(250, 204, 21, 0.45)',
    darkText: '#fef08a',
    darkIcon: '#facc15',
  },
  OxygenOS: {
    family: 'OxygenOS',
    shortLabel: 'OxygenOS',
    fullName: 'OnePlus OxygenOS',
    lightBg: '#fef2f2',
    lightBorder: '#fecaca',
    lightText: '#b91c1c',
    lightIcon: '#dc2626',
    darkBg: 'rgba(220, 38, 38, 0.26)',
    darkBorder: 'rgba(248, 113, 113, 0.45)',
    darkText: '#fecaca',
    darkIcon: '#f87171',
  },
  OriginOS: {
    family: 'OriginOS',
    shortLabel: 'OriginOS',
    fullName: 'vivo / iQOO OriginOS',
    lightBg: '#eef2ff',
    lightBorder: '#c7d2fe',
    lightText: '#4338ca',
    lightIcon: '#4f46e5',
    darkBg: 'rgba(79, 70, 229, 0.28)',
    darkBorder: 'rgba(129, 140, 248, 0.46)',
    darkText: '#c7d2fe',
    darkIcon: '#818cf8',
  },
  FuntouchOS: {
    family: 'FuntouchOS',
    shortLabel: 'Funtouch',
    fullName: 'vivo Funtouch OS',
    lightBg: '#eff6ff',
    lightBorder: '#bfdbfe',
    lightText: '#1d4ed8',
    lightIcon: '#2563eb',
    darkBg: 'rgba(37, 99, 235, 0.26)',
    darkBorder: 'rgba(96, 165, 250, 0.42)',
    darkText: '#bfdbfe',
    darkIcon: '#60a5fa',
  },
  OneUI: {
    family: 'OneUI',
    shortLabel: 'One UI',
    fullName: 'Samsung One UI',
    lightBg: '#eff6ff',
    lightBorder: '#bfdbfe',
    lightText: '#1e40af',
    lightIcon: '#1d4ed8',
    darkBg: 'rgba(29, 78, 216, 0.30)',
    darkBorder: 'rgba(96, 165, 250, 0.48)',
    darkText: '#bfdbfe',
    darkIcon: '#60a5fa',
  },
  Flyme: {
    family: 'Flyme',
    shortLabel: 'Flyme',
    fullName: 'MEIZU Flyme',
    lightBg: '#f0f9ff',
    lightBorder: '#bae6fd',
    lightText: '#0369a1',
    lightIcon: '#0ea5e9',
    darkBg: 'rgba(14, 165, 233, 0.26)',
    darkBorder: 'rgba(56, 189, 248, 0.45)',
    darkText: '#bae6fd',
    darkIcon: '#38bdf8',
  },
  MyOS: {
    family: 'MyOS',
    shortLabel: 'MyOS',
    fullName: 'ZTE / nubia MyOS',
    lightBg: '#f0f9ff',
    lightBorder: '#bae6fd',
    lightText: '#0369a1',
    lightIcon: '#0284c7',
    darkBg: 'rgba(2, 132, 199, 0.26)',
    darkBorder: 'rgba(56, 189, 248, 0.42)',
    darkText: '#bae6fd',
    darkIcon: '#38bdf8',
  },
  RedMagicOS: {
    family: 'RedMagicOS',
    shortLabel: 'RedMagic',
    fullName: 'REDMAGIC OS',
    lightBg: '#fff1f2',
    lightBorder: '#fecdd3',
    lightText: '#be123c',
    lightIcon: '#e11d48',
    darkBg: 'rgba(225, 29, 72, 0.28)',
    darkBorder: 'rgba(251, 113, 133, 0.46)',
    darkText: '#fecdd3',
    darkIcon: '#fb7185',
  },
  ZUI: {
    family: 'ZUI',
    shortLabel: 'ZUI',
    fullName: 'Lenovo / Moto ZUI',
    lightBg: '#f1f5f9',
    lightBorder: '#cbd5e1',
    lightText: '#334155',
    lightIcon: '#475569',
    darkBg: 'rgba(100, 116, 139, 0.30)',
    darkBorder: 'rgba(148, 163, 184, 0.46)',
    darkText: '#e2e8f0',
    darkIcon: '#cbd5e1',
  },
  Android: {
    family: 'Android',
    shortLabel: 'Android',
    fullName: 'Android 原生系统',
    lightBg: '#f0fdf4',
    lightBorder: '#bbf7d0',
    lightText: '#15803d',
    lightIcon: '#16a34a',
    darkBg: 'rgba(22, 163, 74, 0.26)',
    darkBorder: 'rgba(74, 222, 128, 0.44)',
    darkText: '#bbf7d0',
    darkIcon: '#4ade80',
  },
};

export const OS_FAMILY_OPTIONS: { label: string; value: OsFamilyKey }[] = [
  { label: 'HyperOS（小米澎湃）', value: 'HyperOS' },
  { label: 'MIUI（小米）', value: 'MIUI' },
  { label: 'HarmonyOS（华为鸿蒙）', value: 'HarmonyOS' },
  { label: 'EMUI（华为）', value: 'EMUI' },
  { label: 'MagicOS（荣耀）', value: 'MagicOS' },
  { label: 'ColorOS（OPPO / 一加）', value: 'ColorOS' },
  { label: 'Realme UI（真我）', value: 'RealmeUI' },
  { label: 'OxygenOS（一加海外）', value: 'OxygenOS' },
  { label: 'OriginOS（vivo / iQOO）', value: 'OriginOS' },
  { label: 'Funtouch OS（vivo）', value: 'FuntouchOS' },
  { label: 'One UI（三星）', value: 'OneUI' },
  { label: 'Flyme（魅族）', value: 'Flyme' },
  { label: 'MyOS（中兴 / 努比亚）', value: 'MyOS' },
  { label: 'REDMAGIC OS（红魔）', value: 'RedMagicOS' },
  { label: 'ZUI（联想 / 摩托）', value: 'ZUI' },
  { label: 'Android（原生 / 未识别）', value: 'Android' },
];

export const OS_FAMILY_VALUE_ENUM: Record<string, { text: string }> = OS_FAMILY_OPTIONS.reduce(
  (acc, item) => {
    acc[item.value] = { text: item.label };
    return acc;
  },
  {} as Record<string, { text: string }>,
);

export function normalizeOsFamily(osName?: string | null): OsFamilyKey {
  const raw = (osName || '').trim();
  if (!raw) return 'Android';
  const compact = raw.toLowerCase().replace(/[\s_-]+/g, '');
  if (compact.includes('hyperos')) return 'HyperOS';
  if (compact.includes('miui')) return 'MIUI';
  if (compact.includes('harmony') || compact === 'ohos') return 'HarmonyOS';
  if (compact.includes('emui') || compact.includes('emotionui')) return 'EMUI';
  if (compact.includes('magicos') || compact === 'magicui') return 'MagicOS';
  if (compact.includes('realme')) return 'RealmeUI';
  if (compact.includes('oxygen')) return 'OxygenOS';
  if (compact.includes('coloros') || compact.includes('oplus')) return 'ColorOS';
  if (compact.includes('originos')) return 'OriginOS';
  if (compact.includes('funtouch')) return 'FuntouchOS';
  if (compact.includes('oneui')) return 'OneUI';
  if (compact.includes('flyme')) return 'Flyme';
  if (compact.includes('redmagic')) return 'RedMagicOS';
  if (compact.includes('myos')) return 'MyOS';
  if (compact === 'zui' || compact.includes('zui')) return 'ZUI';
  return 'Android';
}

const OsBrandSvg: React.FC<{ family: OsFamilyKey; color: string; size: number }> = ({
  family,
  color,
  size,
}) => {
  const commonProps = {
    width: size,
    height: size,
    viewBox: '0 0 16 16',
    fill: 'none',
    'aria-hidden': true as const,
    style: { flexShrink: 0, display: 'block' },
  };

  switch (family) {
    case 'HyperOS':
      // 澎湃星环：双层星轨圆环 + 中心光点
      return (
        <svg {...commonProps}>
          <circle cx="8" cy="8" r="6" stroke={color} strokeWidth="1.5" opacity="0.9" />
          <circle cx="8" cy="8" r="3" stroke={color} strokeWidth="1.35" opacity="0.65" />
          <circle cx="8" cy="8" r="1.25" fill={color} />
          <circle cx="12.6" cy="4.2" r="1.1" fill={color} />
        </svg>
      );
    case 'MIUI':
      // 小米圆角方框 M 几何标
      return (
        <svg {...commonProps}>
          <rect x="1.8" y="1.8" width="12.4" height="12.4" rx="3.4" stroke={color} strokeWidth="1.5" />
          <path
            d="M4.6 11V5.8h4.2c1.1 0 1.6.5 1.6 1.6V11M7.3 11V8M11.6 11V5.8"
            stroke={color}
            strokeWidth="1.35"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </svg>
      );
    case 'HarmonyOS':
      // 鸿蒙环 + 底部光条
      return (
        <svg {...commonProps}>
          <circle cx="8" cy="7.1" r="4.6" stroke={color} strokeWidth="1.8" />
          <path d="M5.2 13.6h5.6" stroke={color} strokeWidth="1.7" strokeLinecap="round" />
        </svg>
      );
    case 'EMUI':
      // 华为花瓣/三叶几何标
      return (
        <svg {...commonProps}>
          <path
            d="M8 2.4c1.4 2.1 1.4 4.5 0 6.2-1.4-1.7-1.4-4.1 0-6.2Z"
            fill={color}
          />
          <path
            d="M3.2 5.4c2.3.5 4.2 2 4.6 4.1-2.1-.3-4-1.8-4.6-4.1Z"
            fill={color}
            opacity="0.82"
          />
          <path
            d="M12.8 5.4c-2.3.5-4.2 2-4.6 4.1 2.1-.3 4-1.8 4.6-4.1Z"
            fill={color}
            opacity="0.82"
          />
          <path d="M5.2 12.6h5.6" stroke={color} strokeWidth="1.5" strokeLinecap="round" />
        </svg>
      );
    case 'MagicOS':
      // 荣耀星芒菱光
      return (
        <svg {...commonProps}>
          <path
            d="M8 1.6 9.7 6.3 14.4 8 9.7 9.7 8 14.4 6.3 9.7 1.6 8 6.3 6.3 8 1.6Z"
            fill={color}
          />
        </svg>
      );
    case 'ColorOS':
      // ColorOS 活力彩环圆角几何
      return (
        <svg {...commonProps}>
          <rect x="2.2" y="2.2" width="11.6" height="11.6" rx="5.8" stroke={color} strokeWidth="1.7" />
          <circle cx="8" cy="8" r="2.6" fill={color} opacity="0.88" />
        </svg>
      );
    case 'RealmeUI':
      // 真我闪电方标
      return (
        <svg {...commonProps}>
          <rect x="2" y="2" width="12" height="12" rx="3" stroke={color} strokeWidth="1.5" />
          <path d="M8.9 4.3 5.7 8.4h2.2l-.8 3.3 3.2-4.1H8.1l.8-3.3Z" fill={color} />
        </svg>
      );
    case 'OxygenOS':
      // 一加红框十字氧标
      return (
        <svg {...commonProps}>
          <path
            d="M10.2 2.4H3.4a1 1 0 0 0-1 1v9.2a1 1 0 0 0 1 1h9.2a1 1 0 0 0 1-1V6.2"
            stroke={color}
            strokeWidth="1.5"
            strokeLinecap="round"
          />
          <path d="M12.2 2v3.6M10.4 3.8H14" stroke={color} strokeWidth="1.5" strokeLinecap="round" />
          <path d="M7.6 10.6V5.6l-1.5 1" stroke={color} strokeWidth="1.45" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      );
    case 'OriginOS':
      // OriginOS 原子网格立方块
      return (
        <svg {...commonProps}>
          <rect x="2.2" y="2.2" width="5" height="5" rx="1.4" fill={color} />
          <rect x="8.8" y="2.2" width="5" height="5" rx="2.5" stroke={color} strokeWidth="1.5" />
          <rect x="2.2" y="8.8" width="5" height="5" rx="2.5" stroke={color} strokeWidth="1.5" />
          <rect x="8.8" y="8.8" width="5" height="5" rx="1.4" fill={color} opacity="0.72" />
        </svg>
      );
    case 'FuntouchOS':
      // Funtouch 动感曲线
      return (
        <svg {...commonProps}>
          <circle cx="8" cy="8" r="5.8" stroke={color} strokeWidth="1.5" />
          <path d="M5.2 6.6 8 10.6l2.8-4" stroke={color} strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      );
    case 'OneUI':
      // 三星 One UI 圆润星轨胶囊
      return (
        <svg {...commonProps}>
          <rect x="2" y="3.2" width="12" height="9.6" rx="4.8" stroke={color} strokeWidth="1.6" />
          <circle cx="6.2" cy="8" r="1.5" fill={color} />
          <path d="M9.6 6.2v3.6" stroke={color} strokeWidth="1.6" strokeLinecap="round" />
        </svg>
      );
    case 'Flyme':
      // Flyme 云朵/气球意象
      return (
        <svg {...commonProps}>
          <path
            d="M5.3 11.8h6a2.5 2.5 0 0 0 .4-4.96A3.7 3.7 0 0 0 4.6 6a2.9 2.9 0 0 0 .7 5.8Z"
            stroke={color}
            strokeWidth="1.5"
            strokeLinejoin="round"
          />
        </svg>
      );
    case 'MyOS':
      // MyOS 双环交错
      return (
        <svg {...commonProps}>
          <circle cx="6.2" cy="8" r="3.8" stroke={color} strokeWidth="1.5" />
          <circle cx="9.8" cy="8" r="3.8" stroke={color} strokeWidth="1.5" opacity="0.75" />
        </svg>
      );
    case 'RedMagicOS':
      // 红魔锋锐六边形电竞徽标
      return (
        <svg {...commonProps}>
          <path
            d="M8 1.8 13.4 4.9v6.2L8 14.2 2.6 11.1V4.9L8 1.8Z"
            stroke={color}
            strokeWidth="1.5"
            strokeLinejoin="round"
          />
          <path d="M5.8 6.4 8 9.8l2.2-3.4" stroke={color} strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      );
    case 'ZUI':
      // ZUI 极简 Z 折线
      return (
        <svg {...commonProps}>
          <rect x="2" y="2" width="12" height="12" rx="3" stroke={color} strokeWidth="1.5" />
          <path d="M5.2 5.4h5.6l-5.6 5.2h5.6" stroke={color} strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      );
    case 'Android':
    default:
      // 经典 Android 机器人头部矢量轮廓
      return (
        <svg {...commonProps}>
          <path d="M5.2 4.1 3.9 2.2M10.8 4.1 12.1 2.2" stroke={color} strokeWidth="1.35" strokeLinecap="round" />
          <path
            d="M2.6 10.6a5.4 5.4 0 0 1 10.8 0v1.1a.8.8 0 0 1-.8.8H3.4a.8.8 0 0 1-.8-.8v-1.1Z"
            fill={color}
            opacity="0.92"
          />
          <circle cx="6.1" cy="8.4" r="0.8" fill="#ffffff" />
          <circle cx="9.9" cy="8.4" r="0.8" fill="#ffffff" />
        </svg>
      );
  }
};

export interface OsBadgeProps {
  osName?: string | null;
  osVersion?: string | null;
  osBuild?: string | null;
  androidVersion?: string | null;
  sdkInt?: number | null;
  size?: 'xs' | 'sm' | 'md';
  theme?: 'light' | 'dark';
  active?: boolean;
  onClickFilter?: (osFamily: OsFamilyKey) => void;
  style?: React.CSSProperties;
}

const SIZE_CONFIG = {
  xs: {
    fontSize: 10.5,
    iconSize: 11,
    padding: '0px 5px',
    height: 18,
    gap: 3,
  },
  sm: {
    fontSize: 11.5,
    iconSize: 13,
    padding: '1px 7px',
    height: 22,
    gap: 4,
  },
  md: {
    fontSize: 12.5,
    iconSize: 14,
    padding: '2px 9px',
    height: 26,
    gap: 5,
  },
} as const;

const OsBadge: React.FC<OsBadgeProps> = ({
  osName,
  osVersion,
  osBuild,
  androidVersion,
  sdkInt,
  size = 'sm',
  theme = 'light',
  active = false,
  onClickFilter,
  style,
}) => {
  const family = normalizeOsFamily(osName);
  const meta = OS_META_MAP[family];
  const sz = SIZE_CONFIG[size];

  const cleanOsVer = (osVersion || '').trim();
  const cleanAndroidVer = (androidVersion || '').trim();
  const cleanBuild = (osBuild || '').trim();

  // 优雅回退：未上报 osName 的存量旧设备展示 Android ${androidVersion}
  const displayVersion = family === 'Android' ? cleanAndroidVer || cleanOsVer : cleanOsVer;
  const pillText = displayVersion ? `${meta.shortLabel} ${displayVersion}` : meta.shortLabel;

  const bg = theme === 'dark' ? meta.darkBg : meta.lightBg;
  const borderColor = active
    ? theme === 'dark'
      ? meta.darkIcon
      : meta.lightIcon
    : theme === 'dark'
    ? meta.darkBorder
    : meta.lightBorder;
  const textColor = theme === 'dark' ? meta.darkText : meta.lightText;
  const iconColor = theme === 'dark' ? meta.darkIcon : meta.lightIcon;

  const tooltipNode = (
    <div style={{ fontSize: 12, lineHeight: 1.55 }}>
      <div>
        <b>系统：</b>
        {meta.fullName}
        {displayVersion ? ` ${displayVersion}` : ''}
      </div>
      {cleanBuild && (
        <div>
          <b>固件：</b>
          <span className="pm-mono" style={{ wordBreak: 'break-all' }}>
            {cleanBuild}
          </span>
        </div>
      )}
      {(cleanAndroidVer || sdkInt) && (
        <div>
          <b>底层：</b>
          Android {cleanAndroidVer || '-'}
          {sdkInt ? ` (API ${sdkInt})` : ''}
        </div>
      )}
      {onClickFilter && (
        <div style={{ marginTop: 3, color: '#93c5fd', fontSize: 11 }}>
          点击按「{meta.shortLabel}」系统快速筛选
        </div>
      )}
    </div>
  );

  const sharedStyle: React.CSSProperties = {
    display: 'inline-flex',
    alignItems: 'center',
    gap: sz.gap,
    height: sz.height,
    padding: sz.padding,
    fontSize: sz.fontSize,
    lineHeight: 1,
    fontWeight: 500,
    borderRadius: 999,
    border: `1px solid ${borderColor}`,
    background: bg,
    color: textColor,
    maxWidth: '100%',
    minWidth: 0,
    verticalAlign: 'middle',
    boxSizing: 'border-box',
    boxShadow: active ? `0 0 0 1px ${borderColor}` : undefined,
    transition: 'border-color 0.15s ease, filter 0.15s ease',
    ...style,
  };

  const innerContent = (
    <>
      <OsBrandSvg family={family} color={iconColor} size={sz.iconSize} />
      <span
        style={{
          overflow: 'hidden',
          textOverflow: 'ellipsis',
          whiteSpace: 'nowrap',
          minWidth: 0,
        }}
      >
        {pillText}
      </span>
    </>
  );

  if (onClickFilter) {
    return (
      <Tooltip title={tooltipNode}>
        <button
          type="button"
          aria-label={`按 ${pillText} 系统筛选`}
          onClick={(e) => {
            e.stopPropagation();
            onClickFilter(family);
          }}
          style={{
            ...sharedStyle,
            cursor: 'pointer',
            outlineOffset: 1,
            fontFamily: 'inherit',
          }}
        >
          {innerContent}
        </button>
      </Tooltip>
    );
  }

  return (
    <Tooltip title={tooltipNode}>
      <span style={sharedStyle}>{innerContent}</span>
    </Tooltip>
  );
};

export default OsBadge;
