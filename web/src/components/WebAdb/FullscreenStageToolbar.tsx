import {
  DownOutlined,
  FullscreenExitOutlined,
  StopOutlined,
  UpOutlined,
  VideoCameraOutlined,
} from '@ant-design/icons';
import { Badge, Button, Tooltip } from 'antd';
import React, { useState } from 'react';
import { formatRecordDuration } from '@/hooks/useCanvasRecorder';
import { formatBytes } from '@/utils/format';

export interface FullscreenToolbarAction {
  key: string;
  label: string;
  tooltip?: string;
  icon: React.ReactNode;
  disabled?: boolean;
  onClick: () => void;
}

export interface FullscreenToolbarRecorder {
  supported: boolean;
  recording: boolean;
  durationSec: number;
  bytesRecorded: number;
  fileExt: string;
  disabled?: boolean;
  disabledReason?: string;
  onStart: () => void;
  onStop: () => void;
}

export interface FullscreenStageToolbarProps {
  /** 通道与当前运行态描述 */
  channelLabel: string;
  /** 状态指示点类型 */
  status?: 'processing' | 'success' | 'default';
  /** 实时分辨率文案，如 "1080×2400" */
  resolution?: string;
  /** 实时帧率 */
  fps?: number;
  /** 解码器标识 */
  decoderName?: string;
  /** 高频物理按键与操作列表 */
  actions: FullscreenToolbarAction[];
  /** 浏览器画布本地录屏控制 */
  recorder?: FullscreenToolbarRecorder;
  /** 退出全屏回调 */
  onExitFullscreen: () => void;
  /** 顶层全屏弹层容器（透传给 Tooltip，防止原生全屏下浮层被遮挡） */
  getPopupContainer?: (triggerNode: HTMLElement) => HTMLElement;
  /** 初始是否折叠 */
  defaultCollapsed?: boolean;
}

const FullscreenStageToolbar: React.FC<FullscreenStageToolbarProps> = ({
  channelLabel,
  status = 'default',
  resolution,
  fps,
  decoderName,
  actions,
  recorder,
  onExitFullscreen,
  getPopupContainer,
  defaultCollapsed = false,
}) => {
  const [collapsed, setCollapsed] = useState(defaultCollapsed);

  const stopStageEventPropagation = (e: React.SyntheticEvent) => {
    e.stopPropagation();
  };

  const renderRecorderControl = (compact: boolean) => {
    if (!recorder) {
      return null;
    }

    if (recorder.recording) {
      const tip = `正在录制本地画布（${formatBytes(recorder.bytesRecorded)} · .${recorder.fileExt}），点击停止并自动下载`;
      return (
        <Tooltip title={tip} placement="bottom" getPopupContainer={getPopupContainer}>
          <Button
            size="small"
            type="primary"
            danger
            className="pm-fs-hud-btn pm-fs-hud-btn-rec"
            aria-label="停止本地录屏并保存"
            icon={compact ? undefined : <StopOutlined />}
            onClick={recorder.onStop}
          >
            <span className="pm-rec-dot" style={{ width: 6, height: 6, background: '#fff' }} />
            <span className="pm-mono">{formatRecordDuration(recorder.durationSec)}</span>
          </Button>
        </Tooltip>
      );
    }

    if (compact) {
      return null;
    }

    const isDisabled = !recorder.supported || Boolean(recorder.disabled);
    const tip = recorder.disabledReason
      ? recorder.disabledReason
      : recorder.supported
      ? `在浏览器端即看即录当前画面直存本地电脑（.${recorder.fileExt}），零服务端磁盘占用`
      : '当前浏览器不支持 MediaRecorder 画布录屏';

    return (
      <Tooltip title={tip} placement="bottom" getPopupContainer={getPopupContainer}>
        <Button
          size="small"
          type="text"
          className="pm-fs-hud-btn"
          aria-label="开始本地录屏"
          icon={<VideoCameraOutlined />}
          disabled={isDisabled}
          onClick={recorder.onStart}
        >
          <span className="pm-fs-hud-btn-label">录屏</span>
        </Button>
      </Tooltip>
    );
  };

  return (
    <div
      className={`pm-fs-hud-anchor ${collapsed ? 'is-collapsed' : 'is-expanded'}`}
      onMouseDown={stopStageEventPropagation}
      onMouseUp={stopStageEventPropagation}
      onClick={stopStageEventPropagation}
      onContextMenu={stopStageEventPropagation}
    >
      <div
        role="toolbar"
        aria-label="全屏投屏悬浮控制条"
        className={`pm-fs-hud-bar ${collapsed ? 'is-collapsed' : 'is-expanded'}`}
      >
        {collapsed ? (
          <>
            {renderRecorderControl(true)}
            <Tooltip title="展开悬浮控制条" placement="bottom" getPopupContainer={getPopupContainer}>
              <Button
                size="small"
                type="text"
                className="pm-fs-hud-btn"
                aria-label="展开悬浮控制条"
                aria-expanded={false}
                icon={<DownOutlined />}
                onClick={() => setCollapsed(false)}
              />
            </Tooltip>
            <Tooltip title="退出全屏 (Esc)" placement="bottom" getPopupContainer={getPopupContainer}>
              <Button
                size="small"
                type="text"
                className="pm-fs-hud-btn pm-fs-hud-btn-exit"
                aria-label="退出全屏"
                icon={<FullscreenExitOutlined />}
                onClick={onExitFullscreen}
              />
            </Tooltip>
          </>
        ) : (
          <>
            {/* 实时状态信息区 */}
            <div className="pm-fs-hud-status">
              <Badge status={status} />
              <span className="pm-fs-hud-channel">{channelLabel}</span>
              {resolution && <span className="pm-fs-hud-chip pm-mono">{resolution}</span>}
              {typeof fps === 'number' && (
                <span className="pm-fs-hud-chip pm-fs-hud-chip-fps pm-mono">{fps} fps</span>
              )}
              {decoderName && (
                <span className="pm-fs-hud-chip pm-fs-hud-chip-decoder">{decoderName}</span>
              )}
            </div>

            {actions.length > 0 && <span className="pm-fs-hud-divider" aria-hidden="true" />}

            {/* 高频物理按键与操控区 */}
            {actions.length > 0 && (
              <div className="pm-fs-hud-actions">
                {actions.map((action) => (
                  <Tooltip
                    key={action.key}
                    title={action.tooltip || action.label}
                    placement="bottom"
                    getPopupContainer={getPopupContainer}
                  >
                    <Button
                      size="small"
                      type="text"
                      className="pm-fs-hud-btn"
                      aria-label={action.label}
                      icon={action.icon}
                      disabled={action.disabled}
                      onClick={action.onClick}
                    >
                      <span className="pm-fs-hud-btn-label">{action.label}</span>
                    </Button>
                  </Tooltip>
                ))}
              </div>
            )}

            <span className="pm-fs-hud-divider" aria-hidden="true" />

            {/* 录屏、折叠与退出全屏区 */}
            <div className="pm-fs-hud-tail">
              {renderRecorderControl(false)}
              <Tooltip title="收起悬浮控制条" placement="bottom" getPopupContainer={getPopupContainer}>
                <Button
                  size="small"
                  type="text"
                  className="pm-fs-hud-btn"
                  aria-label="收起悬浮控制条"
                  aria-expanded={true}
                  icon={<UpOutlined />}
                  onClick={() => setCollapsed(true)}
                />
              </Tooltip>
              <Tooltip title="退出全屏 (Esc)" placement="bottom" getPopupContainer={getPopupContainer}>
                <Button
                  size="small"
                  type="text"
                  className="pm-fs-hud-btn pm-fs-hud-btn-exit"
                  aria-label="退出全屏"
                  icon={<FullscreenExitOutlined />}
                  onClick={onExitFullscreen}
                >
                  <span className="pm-fs-hud-btn-label">退出全屏</span>
                </Button>
              </Tooltip>
            </div>
          </>
        )}
      </div>
    </div>
  );
};

export default FullscreenStageToolbar;
