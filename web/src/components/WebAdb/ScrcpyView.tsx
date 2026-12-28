import {
  AppstoreOutlined,
  FullscreenExitOutlined,
  FullscreenOutlined,
  HomeOutlined,
  PlayCircleOutlined,
  RetweetOutlined,
  RollbackOutlined,
  SendOutlined,
  SettingOutlined,
  SoundOutlined,
  StopOutlined,
  VideoCameraOutlined,
} from '@ant-design/icons';
import type { Adb } from '@yume-chan/adb';
import {
  Alert,
  Badge,
  Button,
  Divider,
  Input,
  Popover,
  Progress,
  Slider,
  Space,
  Spin,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { formatRecordDuration, useCanvasRecorder } from '@/hooks/useCanvasRecorder';
import { useResponsiveLayout } from '@/hooks/useResponsiveLayout';
import { useStageFullscreen } from '@/hooks/useStageFullscreen';
import { formatBytes } from '@/utils/format';
import {
  KeyCode,
  MotionAction,
  startScrcpy,
  type ScrcpyClientHandle,
} from '@/utils/webadb/scrcpyClient';
import FullscreenStageToolbar, {
  type FullscreenToolbarAction,
} from './FullscreenStageToolbar';

interface Props {
  adb: Adb;
  autoStart?: boolean;
  deviceName?: string;
}

const ScrcpyView: React.FC<Props> = ({ adb, autoStart = false, deviceName }) => {
  const { isNarrowScreen } = useResponsiveLayout();
  const stageRef = useRef<HTMLDivElement>(null);
  const stageBodyRef = useRef<HTMLDivElement>(null);
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const handleRef = useRef<ScrcpyClientHandle | null>(null);
  const mouseDownRef = useRef(false);

  const {
    isFullscreen,
    isCssFullscreen,
    toggleFullscreen,
    exitFullscreen,
    getPopupContainer,
  } = useStageFullscreen(stageRef);

  const recorder = useCanvasRecorder(
    canvasRef,
    deviceName ? `${deviceName}_scrcpy` : 'scrcpy',
  );
  const stopRecorderRef = useRef(recorder.stop);
  stopRecorderRef.current = recorder.stop;

  const [running, setRunning] = useState(false);
  const [starting, setStarting] = useState(false);
  const [pushProgress, setPushProgress] = useState(0);
  const [err, setErr] = useState('');
  const [deviceSize, setDeviceSize] = useState({ w: 0, h: 0 });
  const [stageBounds, setStageBounds] = useState({ w: 0, h: 0 });
  const [decoderName, setDecoderName] = useState('');
  const [controlEnabled, setControlEnabled] = useState(true);
  const [canvasKey, setCanvasKey] = useState(0);
  const [fps, setFps] = useState(0);
  const [quickText, setQuickText] = useState('');

  const [maxSize, setMaxSize] = useState(1080);
  const [maxFps, setMaxFps] = useState(60);
  const [bitrateMbps, setBitrateMbps] = useState(4);

  const stop = useCallback(async () => {
    stopRecorderRef.current();
    const h = handleRef.current;
    handleRef.current = null;
    if (h) {
      try {
        await h.close();
      } catch {}
    }
    setRunning(false);
    setFps(0);
    setCanvasKey((k) => k + 1);
  }, []);

  const start = useCallback(async () => {
    if (!canvasRef.current) return;
    setStarting(true);
    setErr('');
    setPushProgress(0);
    try {
      const h = await startScrcpy(
        adb,
        canvasRef.current,
        { maxSize, maxFps, videoBitRate: bitrateMbps * 1_000_000 },
        (pct) => setPushProgress(pct),
      );
      handleRef.current = h;
      setDeviceSize({ w: h.width, h: h.height });
      setDecoderName(h.decoderName);
      setControlEnabled(h.controlEnabled);
      h.onSizeChanged((w, hh) => setDeviceSize({ w, h: hh }));
      setRunning(true);
    } catch (e: any) {
      const msg = e?.message || String(e);
      setErr(msg);
      setCanvasKey((k) => k + 1);
      message.error('投屏启动失败');
    } finally {
      setStarting(false);
    }
  }, [adb, maxSize, maxFps, bitrateMbps]);

  useEffect(() => {
    if (autoStart) {
      start();
    }
    return () => {
      stop();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [adb]);

  useEffect(() => {
    const el = stageBodyRef.current;
    if (!el) return;
    const measure = () => {
      const rect = el.getBoundingClientRect();
      if (rect.width > 0 && rect.height > 0) {
        setStageBounds({ w: Math.floor(rect.width), h: Math.floor(rect.height) });
      }
    };
    measure();
    if (typeof ResizeObserver === 'undefined') return;
    const obs = new ResizeObserver(() => measure());
    obs.observe(el);
    return () => obs.disconnect();
  }, []);

  useEffect(() => {
    const el = stageBodyRef.current;
    if (!el) return;
    const measure = () => {
      const rect = el.getBoundingClientRect();
      if (rect.width > 0 && rect.height > 0) {
        setStageBounds({ w: Math.floor(rect.width), h: Math.floor(rect.height) });
      }
    };
    measure();
    const rafId = window.requestAnimationFrame(measure);
    return () => window.cancelAnimationFrame(rafId);
  }, [isFullscreen, isCssFullscreen]);

  const fittedCanvasBox = useMemo(() => {
    if (
      !isFullscreen ||
      stageBounds.w <= 0 ||
      stageBounds.h <= 0 ||
      deviceSize.w <= 0 ||
      deviceSize.h <= 0
    ) {
      return null;
    }
    const scale = Math.min(stageBounds.w / deviceSize.w, stageBounds.h / deviceSize.h);
    return {
      width: Math.max(1, Math.floor(deviceSize.w * scale)),
      height: Math.max(1, Math.floor(deviceSize.h * scale)),
    };
  }, [isFullscreen, stageBounds, deviceSize]);

  useEffect(() => {
    if (!running) return;
    let lastFrames = handleRef.current?.stats().rendered ?? 0;
    const timer = window.setInterval(() => {
      const h = handleRef.current;
      if (!h) return;
      const cur = h.stats().rendered;
      setFps(cur - lastFrames);
      lastFrames = cur;
    }, 1000);
    return () => window.clearInterval(timer);
  }, [running]);

  const canvasToDevice = (e: React.MouseEvent) => {
    const canvas = canvasRef.current;
    if (!canvas) return null;
    const rect = canvas.getBoundingClientRect();
    if (rect.width === 0 || rect.height === 0) return null;
    const { w, h } = deviceSize;
    if (w === 0 || h === 0) return null;
    return {
      x: ((e.clientX - rect.left) / rect.width) * w,
      y: ((e.clientY - rect.top) / rect.height) * h,
    };
  };

  const onMouseDown = async (e: React.MouseEvent) => {
    if (e.button !== 0) return;
    const h = handleRef.current;
    if (!h) return;
    canvasRef.current?.focus();
    const p = canvasToDevice(e);
    if (!p) return;
    mouseDownRef.current = true;
    try {
      await h.injectTouch(MotionAction.Down, p.x, p.y);
    } catch {}
  };

  const onMouseMove = async (e: React.MouseEvent) => {
    if (!mouseDownRef.current) return;
    const h = handleRef.current;
    if (!h) return;
    const p = canvasToDevice(e);
    if (!p) return;
    try {
      await h.injectTouch(MotionAction.Move, p.x, p.y);
    } catch {}
  };

  const onMouseUp = async (e: React.MouseEvent) => {
    if (!mouseDownRef.current) return;
    mouseDownRef.current = false;
    const h = handleRef.current;
    if (!h) return;
    const p = canvasToDevice(e);
    if (!p) return;
    try {
      await h.injectTouch(MotionAction.Up, p.x, p.y);
    } catch {}
  };

  const onContextMenu = async (e: React.MouseEvent) => {
    e.preventDefault();
    try {
      await handleRef.current?.back();
    } catch {}
  };

  const keyMap: Record<string, number> = {
    Enter: KeyCode.Enter,
    Backspace: KeyCode.Backspace,
    Tab: KeyCode.Tab,
    Escape: KeyCode.Escape,
    ArrowUp: KeyCode.ArrowUp,
    ArrowDown: KeyCode.ArrowDown,
    ArrowLeft: KeyCode.ArrowLeft,
    ArrowRight: KeyCode.ArrowRight,
    Delete: KeyCode.Delete,
  };

  const onKeyDown = async (e: React.KeyboardEvent) => {
    if (isFullscreen && e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      void exitFullscreen();
      return;
    }
    const h = handleRef.current;
    if (!h) return;
    e.preventDefault();
    const mapped = keyMap[e.key];
    if (mapped !== undefined) {
      try {
        await h.injectKey(mapped);
      } catch {}
      return;
    }
    if (e.key.length === 1 && !e.ctrlKey && !e.altKey && !e.metaKey) {
      try {
        await h.injectText(e.key);
      } catch {}
    }
  };

  const handleSendQuickText = async () => {
    const h = handleRef.current;
    if (!h || !quickText.trim()) return;
    try {
      await h.injectText(quickText);
      setQuickText('');
      message.success('已发送文本到设备');
    } catch {
      message.error('文本注入失败（部分字符需在手机端切换英文输入法或改用无障碍通道输入）');
    }
  };

  const qualitySliders = (
    <div style={{ width: '100%' }}>
      <div style={{ marginBottom: 10 }}>
        <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 12, color: '#64748b' }}>
          <span>最大分辨率</span>
          <span className="pm-mono">{maxSize}px</span>
        </div>
        <Slider
          min={480}
          max={1920}
          step={120}
          value={maxSize}
          onChange={setMaxSize}
          marks={{ 480: '480', 720: '720', 1080: '1080', 1920: '1920' }}
          disabled={running}
          style={{ margin: '6px 6px 14px' }}
        />
      </div>
      <div style={{ marginBottom: 10 }}>
        <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 12, color: '#64748b' }}>
          <span>最大帧率</span>
          <span className="pm-mono">{maxFps} FPS</span>
        </div>
        <Slider
          min={15}
          max={60}
          step={5}
          value={maxFps}
          onChange={setMaxFps}
          marks={{ 15: '15', 30: '30', 60: '60' }}
          disabled={running}
          style={{ margin: '6px 6px 14px' }}
        />
      </div>
      <div>
        <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 12, color: '#64748b' }}>
          <span>视频码率</span>
          <span className="pm-mono">{bitrateMbps} Mbps</span>
        </div>
        <Slider
          min={1}
          max={12}
          step={1}
          value={bitrateMbps}
          onChange={setBitrateMbps}
          marks={{ 1: '1', 4: '4', 8: '8', 12: '12' }}
          disabled={running}
          style={{ margin: '6px 6px 10px' }}
        />
      </div>
    </div>
  );

  const settingsPopoverContent = (
    <div style={{ width: 'min(260px, 80vw)', maxWidth: 'min(280px, 86vw)' }}>{qualitySliders}</div>
  );

  const fullscreenActions: FullscreenToolbarAction[] = useMemo(
    () => [
      {
        key: 'back',
        label: '返回',
        tooltip: '返回（画布内右键也可返回）',
        icon: <RollbackOutlined />,
        disabled: !running,
        onClick: () => {
          void handleRef.current?.back();
        },
      },
      {
        key: 'home',
        label: '桌面',
        icon: <HomeOutlined />,
        disabled: !running,
        onClick: () => {
          void handleRef.current?.home();
        },
      },
      {
        key: 'appSwitch',
        label: '多任务',
        icon: <AppstoreOutlined />,
        disabled: !running,
        onClick: () => {
          void handleRef.current?.appSwitch();
        },
      },
      {
        key: 'volumeUp',
        label: '音量+',
        icon: <SoundOutlined />,
        disabled: !running,
        onClick: () => {
          void handleRef.current?.volumeUp();
        },
      },
      {
        key: 'volumeDown',
        label: '音量-',
        icon: <SoundOutlined />,
        disabled: !running,
        onClick: () => {
          void handleRef.current?.volumeDown();
        },
      },
      {
        key: 'rotate',
        label: '旋转',
        icon: <RetweetOutlined />,
        disabled: !running,
        onClick: () => {
          void handleRef.current?.rotate();
        },
      },
    ],
    [running],
  );

  const stageHeight = isNarrowScreen
    ? 'clamp(320px, 50dvh, 480px)'
    : 'clamp(360px, 64dvh, 660px)';

  const stageClassName = [
    'pm-remote-stage',
    isFullscreen ? 'is-fullscreen' : '',
    isCssFullscreen ? 'is-css-fullscreen' : '',
  ]
    .filter(Boolean)
    .join(' ');

  return (
    <div
      style={{
        display: 'flex',
        flexDirection: isNarrowScreen ? 'column' : 'row',
        gap: 12,
        alignItems: 'stretch',
      }}
    >
      {/* 左侧（宽屏）/ 上方（窄屏）：竖屏手机画布舞台 */}
      <div
        ref={stageRef}
        className={stageClassName}
        style={{
          flex: isNarrowScreen ? 'none' : '1 1 0',
          minWidth: 0,
          height: isFullscreen ? '100dvh' : stageHeight,
          padding: isFullscreen ? 0 : '10px 10px 8px',
          flexDirection: 'column',
          justifyContent: 'space-between',
        }}
      >
        {/* 顶部悬浮实时状态条（全屏态隐藏以释放垂直空间，改由顶部悬浮 HUD 控制条接管） */}
        <div
          style={{
            width: '100%',
            display: isFullscreen ? 'none' : 'flex',
            justifyContent: 'space-between',
            alignItems: 'center',
            flexWrap: 'wrap',
            gap: 6,
            minHeight: 22,
          }}
        >
          <Space size={4} wrap>
            <Badge status={running ? 'processing' : 'default'} />
            <span style={{ color: '#cbd5e1', fontSize: 11.5 }}>
              {running ? 'Scrcpy H.264 实时流' : starting ? '正在初始化投屏...' : '待机'}
            </span>
          </Space>
          <Space size={6} wrap>
            {running && (
              <>
                <Tag color="blue" style={{ marginInlineEnd: 0, fontSize: 11, lineHeight: '18px' }}>
                  {deviceSize.w}×{deviceSize.h}
                </Tag>
                <Tag color="green" style={{ marginInlineEnd: 0, fontSize: 11, lineHeight: '18px' }}>
                  {fps} fps
                </Tag>
                {decoderName && (
                  <Tag
                    color="purple"
                    style={{ marginInlineEnd: 0, fontSize: 11, lineHeight: '18px' }}
                  >
                    {decoderName}
                  </Tag>
                )}
                {recorder.recording ? (
                  <Tooltip
                    title={`正在录制本地画布（${formatBytes(recorder.bytesRecorded)} · .${recorder.fileExt}），点击停止并自动下载`}
                  >
                    <Button
                      size="small"
                      type="primary"
                      danger
                      icon={<StopOutlined />}
                      onClick={() => recorder.stop()}
                      style={{
                        height: 22,
                        paddingInline: 8,
                        fontSize: 11,
                        display: 'inline-flex',
                        alignItems: 'center',
                        gap: 4,
                      }}
                    >
                      <span
                        className="pm-rec-dot"
                        style={{ width: 6, height: 6, background: '#fff' }}
                      />
                      <span>停止保存 {formatRecordDuration(recorder.durationSec)}</span>
                    </Button>
                  </Tooltip>
                ) : (
                  <Tooltip
                    title={
                      recorder.supported
                        ? `在浏览器端即看即录当前画面直存本地电脑（.${recorder.fileExt}），零服务端磁盘占用`
                        : '当前浏览器不支持 MediaRecorder 画布录屏'
                    }
                  >
                    <Button
                      size="small"
                      icon={<VideoCameraOutlined />}
                      disabled={!recorder.supported}
                      onClick={() => recorder.start()}
                      style={{ height: 22, paddingInline: 8, fontSize: 11 }}
                    >
                      本地录屏
                    </Button>
                  </Tooltip>
                )}
              </>
            )}
            <Tooltip title={isFullscreen ? '退出全屏 (Esc)' : '全屏显示'}>
              <Button
                size="small"
                aria-label={isFullscreen ? '退出全屏' : '全屏显示'}
                icon={isFullscreen ? <FullscreenExitOutlined /> : <FullscreenOutlined />}
                onClick={() => void toggleFullscreen()}
                style={{ height: 22, paddingInline: 8, fontSize: 11 }}
              >
                {isFullscreen ? '退出全屏' : '全屏'}
              </Button>
            </Tooltip>
          </Space>
        </div>

        {/* 中央画布区（全屏切换时严禁变更父节点或 canvasKey，确保解码与录屏 0 中断） */}
        <div
          ref={stageBodyRef}
          style={{
            flex: 1,
            minHeight: 0,
            width: '100%',
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'center',
            overflow: 'hidden',
            paddingBlock: isFullscreen ? 0 : 4,
          }}
        >
          {!running && !starting && (
            <div style={{ textAlign: 'center', padding: 16 }}>
              <div style={{ color: '#94a3b8', fontSize: 13, marginBottom: 12 }}>
                点击启动 60fps H.264 低延迟实时投屏与触控
              </div>
              <Button type="primary" icon={<PlayCircleOutlined />} onClick={start}>
                启动 60fps 实时投屏
              </Button>
            </div>
          )}
          {starting && (
            <Spin
              size="large"
              tip={
                pushProgress < 100
                  ? `推送 scrcpy-server (${pushProgress}%)`
                  : '初始化解码器...'
              }
            />
          )}
          <canvas
            key={canvasKey}
            ref={canvasRef}
            tabIndex={0}
            onMouseDown={onMouseDown}
            onMouseMove={onMouseMove}
            onMouseUp={onMouseUp}
            onMouseLeave={onMouseUp}
            onContextMenu={onContextMenu}
            onKeyDown={onKeyDown}
            style={{
              display: running ? 'block' : 'none',
              width: fittedCanvasBox ? fittedCanvasBox.width : undefined,
              height: fittedCanvasBox ? fittedCanvasBox.height : undefined,
              maxWidth: '100%',
              maxHeight: '100%',
              objectFit: 'contain',
              cursor: 'crosshair',
              outline: 'none',
              borderRadius: isFullscreen ? 0 : 6,
            }}
          />
        </div>

        {/* 底部精简交互提示条（全屏态隐藏以最大化画面空间） */}
        <div
          style={{
            width: '100%',
            display: isFullscreen ? 'none' : 'block',
            textAlign: 'center',
            fontSize: 11,
            color: '#94a3b8',
            whiteSpace: 'nowrap',
            overflow: 'hidden',
            textOverflow: 'ellipsis',
          }}
        >
          左键点按/拖拽 = 触控滑动 · 右键 = 返回 · 点击画布支持键盘直接输入
        </div>

        {/* 全屏态顶部半透明可折叠悬浮控制条 */}
        {isFullscreen && (
          <FullscreenStageToolbar
            channelLabel={
              running ? 'Scrcpy H.264' : starting ? '正在初始化投屏...' : 'Scrcpy 待机'
            }
            status={running ? 'processing' : 'default'}
            resolution={running && deviceSize.w > 0 ? `${deviceSize.w}×${deviceSize.h}` : undefined}
            fps={running ? fps : undefined}
            decoderName={running ? decoderName : undefined}
            actions={fullscreenActions}
            recorder={{
              supported: recorder.supported,
              recording: recorder.recording,
              durationSec: recorder.durationSec,
              bytesRecorded: recorder.bytesRecorded,
              fileExt: recorder.fileExt,
              disabled: !running,
              disabledReason: !running ? '请先启动投屏后再开启本地录屏' : undefined,
              onStart: () => {
                recorder.start();
              },
              onStop: () => {
                recorder.stop();
              },
            }}
            onExitFullscreen={() => {
              void exitFullscreen();
            }}
            getPopupContainer={getPopupContainer}
          />
        )}
      </div>

      {/* 右侧（宽屏）/ 下方（窄屏）：操控与参数工作台 */}
      <div
        style={{
          flex: isNarrowScreen ? 'none' : '0 0 clamp(276px, 30%, 340px)',
          minWidth: 0,
          maxHeight: isNarrowScreen ? undefined : stageHeight,
          overflowY: isNarrowScreen ? undefined : 'auto',
          border: '1px solid #e2e8f0',
          borderRadius: 10,
          padding: 12,
          background: '#ffffff',
          display: 'flex',
          flexDirection: 'column',
          gap: 10,
        }}
      >
        {/* 投屏开关 + 快捷参数弹窗入口 + 全屏入口 */}
        <div style={{ display: 'flex', gap: 8, alignItems: 'center' }}>
          {!running ? (
            <Button
              type="primary"
              block
              icon={<PlayCircleOutlined />}
              loading={starting}
              onClick={start}
            >
              {starting
                ? pushProgress < 100
                  ? `推送服务 (${pushProgress}%)`
                  : '建立视频流...'
                : '启动 60fps 实时投屏'}
            </Button>
          ) : (
            <Button danger block icon={<StopOutlined />} onClick={stop}>
              停止投屏
            </Button>
          )}
          <Popover
            content={settingsPopoverContent}
            title="Scrcpy 画质参数"
            trigger="click"
            placement={isNarrowScreen ? 'bottomRight' : 'leftTop'}
            overlayInnerStyle={{ maxWidth: 'min(280px, 86vw)' }}
          >
            <Tooltip title="画质与码率参数">
              <Button icon={<SettingOutlined />} aria-label="画质与码率参数" />
            </Tooltip>
          </Popover>
          <Tooltip title={isFullscreen ? '退出全屏 (Esc)' : '全屏显示'}>
            <Button
              aria-label={isFullscreen ? '退出全屏' : '全屏显示'}
              icon={isFullscreen ? <FullscreenExitOutlined /> : <FullscreenOutlined />}
              onClick={() => void toggleFullscreen()}
            />
          </Tooltip>
        </div>

        {starting && pushProgress > 0 && pushProgress < 100 && (
          <Progress percent={pushProgress} size="small" style={{ margin: 0 }} />
        )}

        {err && (
          <Alert
            type="error"
            showIcon
            closable
            message="Scrcpy 投屏失败"
            description={
              <div
                style={{
                  whiteSpace: 'pre-wrap',
                  fontFamily: 'monospace',
                  fontSize: 11,
                  maxHeight: 120,
                  overflowY: 'auto',
                  overflowWrap: 'anywhere',
                }}
              >
                {err}
              </div>
            }
            onClose={() => setErr('')}
          />
        )}

        {running && !controlEnabled && (
          <Alert
            type="warning"
            showIcon
            message="只读看屏模式"
            description="手机拒绝了 ADB 触控注入，请在开发者选项开启「USB 调试（安全设置）」或「禁止权限监控」后重连。"
          />
        )}

        {/* 物理导航与快捷按键 */}
        <div>
          <Typography.Text
            type="secondary"
            style={{ fontSize: 12, display: 'block', marginBottom: 6 }}
          >
            物理导航与控制键
          </Typography.Text>
          <div
            style={{
              display: 'grid',
              gridTemplateColumns: 'repeat(3, minmax(0, 1fr))',
              gap: 6,
            }}
          >
            <Tooltip title="返回（画布内右键也可返回）">
              <Button
                size="small"
                disabled={!running}
                icon={<RollbackOutlined />}
                onClick={() => handleRef.current?.back()}
              >
                返回
              </Button>
            </Tooltip>
            <Button
              size="small"
              disabled={!running}
              icon={<HomeOutlined />}
              onClick={() => handleRef.current?.home()}
            >
              桌面
            </Button>
            <Button
              size="small"
              disabled={!running}
              icon={<AppstoreOutlined />}
              onClick={() => handleRef.current?.appSwitch()}
            >
              多任务
            </Button>
            <Button
              size="small"
              disabled={!running}
              icon={<SoundOutlined />}
              onClick={() => handleRef.current?.volumeUp()}
            >
              音量+
            </Button>
            <Button
              size="small"
              disabled={!running}
              icon={<SoundOutlined />}
              onClick={() => handleRef.current?.volumeDown()}
            >
              音量-
            </Button>
            <Button
              size="small"
              disabled={!running}
              icon={<RetweetOutlined />}
              onClick={() => handleRef.current?.rotate()}
            >
              旋转
            </Button>
          </div>
        </div>

        {/* 快捷文本注入 */}
        <div>
          <Typography.Text
            type="secondary"
            style={{ fontSize: 12, display: 'block', marginBottom: 6 }}
          >
            快捷文本输入
          </Typography.Text>
          <Space.Compact style={{ width: '100%' }}>
            <Input
              size="small"
              placeholder="输入文本并回车发送..."
              value={quickText}
              onChange={(e) => setQuickText(e.target.value)}
              onPressEnter={handleSendQuickText}
              disabled={!running || !controlEnabled}
            />
            <Button
              size="small"
              type="primary"
              icon={<SendOutlined />}
              disabled={!running || !controlEnabled}
              onClick={handleSendQuickText}
            >
              发送
            </Button>
          </Space.Compact>
        </div>

        {/* 宽屏下直接展开内联画质滑块，一屏直调无需二次弹窗 */}
        {!isNarrowScreen && (
          <>
            <Divider style={{ margin: '2px 0' }} />
            <div>
              <div
                style={{
                  display: 'flex',
                  justifyContent: 'space-between',
                  alignItems: 'center',
                  marginBottom: 6,
                }}
              >
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                  画质与帧率控制
                </Typography.Text>
                <Typography.Text type="secondary" style={{ fontSize: 11 }}>
                  {running ? '停止后可调' : '启动前生效'}
                </Typography.Text>
              </div>
              {qualitySliders}
            </div>
          </>
        )}
      </div>
    </div>
  );
};

export default ScrcpyView;
