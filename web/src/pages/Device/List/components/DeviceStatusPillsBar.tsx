import { ClearOutlined, StarFilled } from '@ant-design/icons';
import React from 'react';
import './DeviceStatusPillsBar.less';

export type DeviceStatusPillKey =
  | 'all_active'
  | 'online'
  | 'offline'
  | 'cellular'
  | 'quota_exceeded'
  | 'low_battery'
  | 'remote_ready'
  | 'ungrouped'
  | 'starred'
  | 'disabled';

export interface DeviceStatusPillsBarProps {
  summary?: API.DeviceListSummary | null;
  loading?: boolean;
  starredCount: number;
  activePill: DeviceStatusPillKey | null;
  hasActiveFilters: boolean;
  onSelectPill: (key: DeviceStatusPillKey) => void;
  onClearFilters: () => void;
  extraTag?: React.ReactNode;
}

interface PillDefinition {
  key: DeviceStatusPillKey;
  label: string;
  count: number;
  dotColor?: string;
  variant?: 'default' | 'danger' | 'warning' | 'star';
  icon?: React.ReactNode;
}

const DeviceStatusPillsBar: React.FC<DeviceStatusPillsBarProps> = ({
  summary,
  loading,
  starredCount,
  activePill,
  hasActiveFilters,
  onSelectPill,
  onClearFilters,
  extraTag,
}) => {
  const quotaExceeded = summary?.quotaExceeded ?? 0;
  const lowBattery = summary?.lowBattery ?? 0;

  const pills: PillDefinition[] = [
    {
      key: 'all_active',
      label: '全部在役',
      count: summary?.totalActive ?? 0,
    },
    {
      key: 'online',
      label: '在线',
      count: summary?.online ?? 0,
      dotColor: '#22c55e',
    },
    {
      key: 'offline',
      label: '离线',
      count: summary?.offline ?? 0,
      dotColor: '#94a3b8',
    },
    {
      key: 'cellular',
      label: '4G 就绪',
      count: summary?.cellularReady ?? 0,
      dotColor: '#06b6d4',
    },
    {
      key: 'quota_exceeded',
      label: '超额熔断',
      count: quotaExceeded,
      variant: quotaExceeded > 0 ? 'danger' : 'default',
      dotColor: quotaExceeded > 0 ? '#ef4444' : undefined,
    },
    {
      key: 'low_battery',
      label: '低电量 ≤20%',
      count: lowBattery,
      variant: lowBattery > 0 ? 'warning' : 'default',
      dotColor: lowBattery > 0 ? '#f97316' : undefined,
    },
    {
      key: 'remote_ready',
      label: '远控就绪',
      count: summary?.remoteReady ?? 0,
      dotColor: '#6366f1',
    },
    {
      key: 'ungrouped',
      label: '未分组',
      count: summary?.ungrouped ?? 0,
    },
    {
      key: 'starred',
      label: '星标常用',
      count: starredCount,
      variant: 'star',
      icon: <StarFilled style={{ fontSize: 12 }} aria-hidden="true" />,
    },
    {
      key: 'disabled',
      label: '已停用',
      count: summary?.disabled ?? 0,
    },
  ];

  return (
    <div
      className="pm-device-pills-bar"
      role="toolbar"
      aria-label="设备状态统计与一键快捷筛选"
      aria-busy={loading || undefined}
    >
      <div className="pm-device-pills-group">
        {pills.map((pill) => {
          const isActive = activePill === pill.key;
          const classes = [
            'pm-device-pill-btn',
            isActive ? 'is-active' : '',
            pill.variant === 'danger' ? 'is-danger-alert' : '',
            pill.variant === 'warning' ? 'is-warning-alert' : '',
            pill.variant === 'star' ? 'is-star' : '',
          ]
            .filter(Boolean)
            .join(' ');

          return (
            <button
              key={pill.key}
              type="button"
              className={classes}
              aria-pressed={isActive}
              onClick={() => onSelectPill(pill.key)}
            >
              {pill.icon}
              {!pill.icon && pill.dotColor && (
                <span
                  className="pm-device-pill-dot"
                  style={{ background: isActive ? '#ffffff' : pill.dotColor }}
                  aria-hidden="true"
                />
              )}
              <span>{pill.label}</span>
              <span className="pm-device-pill-count">
                {loading && !summary && pill.key !== 'starred' ? '…' : pill.count}
              </span>
            </button>
          );
        })}
      </div>

      {(hasActiveFilters || extraTag) && (
        <div className="pm-device-pills-actions">
          {extraTag}
          {hasActiveFilters && (
            <button
              type="button"
              className="pm-device-pill-clear-btn"
              onClick={onClearFilters}
              aria-label="清空全部筛选条件"
            >
              <ClearOutlined aria-hidden="true" />
              <span>清空筛选</span>
            </button>
          )}
        </div>
      )}
    </div>
  );
};

export default DeviceStatusPillsBar;
