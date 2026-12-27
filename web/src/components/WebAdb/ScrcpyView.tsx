import {
  AppstoreOutlined,
  ExclamationCircleOutlined,
  HomeOutlined,
  PlayCircleOutlined,
  RetweetOutlined,
  RollbackOutlined,
  SettingOutlined,
  SoundOutlined,
  StopOutlined,
} from '@ant-design/icons';
import type { Adb } from '@yume-chan/adb';
import { Alert, Button, Popover, Progress, Slider, Space, Spin, Tag, Tooltip, message } from 'antd';
import React, { useCallback, useEffect, useRef, useState } from 'react';
import {
  KeyCode,
  MotionAction,
  startScrcpy,
  type ScrcpyClientHandle,
} from '@/utils/webadb/scrcpyClient';

interface Props {
  adb: Adb;
  autoStart?: boolean;
}

const ScrcpyView: React.FC<Props> = ({ adb, autoStart = false }) => {
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const handleRef = useRef<ScrcpyClientHandle | null>(null);
  const mouseDownRef = useRef(false);

  const [running, setRunning] = useState(false);
  const [starting, setStarting] = useState(false);
  const [pushProgress, setPushProgress] = useState(0);
  const [err, setErr] = useState('');
  const [deviceSize, setDeviceSize] = useState({ w: 0, h: 0 });
  const [decoderName, setDecoderName] = useState('');
  const [controlEnabled, setControlEnabled] = useState(true);
  const [canvasKey, setCanvasKey] = useState(0);
  const [fps, setFps] = useState(0);

  const [maxSize, setMaxSize] = useState(1080);
  const [maxFps, setMaxFps] = useState(60);
  const [bitrateMbps, setBitrateMbps] = useState(4);

  const stop = useCallback(async () => {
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

  const settingsPanel = (
    <div style={{ width: 260 }}>
      <div style={{ marginBottom: 12 }}>
        <div style={{ fontSize: 12, color: '#64748b', marginBottom: 4 }}>最大分辨率 (px)</div>
        <Slider
          min={480}
          max={1920}
          step={120}
          value={maxSize}
          onChange={setMaxSize}
          marks={{ 480: '480', 720: '720', 1080: '1080', 1920: '1920' }}
          disabled={running}
        />
      </div>
      <div style={{ marginBottom: 12 }}>
        <div style={{ fontSize: 12, color: '#64748b', marginBottom: 4 }}>最大帧率 (FPS)</div>
        <Slider
          min={15}
          max={60}
          step={5}
          value={maxFps}
          onChange={setMaxFps}
          marks={{ 15: '15', 30: '30', 60: '60' }}
          disabled={running}
        />
      </div>
      <div>
        <div style={{ fontSize: 12, color: '#64748b', marginBottom: 4 }}>视频码率 (Mbps)</div>
        <Slider
          min={1}
          max={12}
          step={1}
          value={bitrateMbps}
          onChange={setBitrateMbps}
          marks={{ 1: '1', 4: '4', 8: '8', 12: '12' }}
          disabled={running}
        />
      </div>
    </div>
  );

  return (
    <div>
      <Space wrap style={{ marginBottom: 12 }}>
        {!running ? (
          <Button type="primary" icon={<PlayCircleOutlined />} loading={starting} onClick={start}>
            {starting
              ? pushProgress < 100
                ? `推送 Scrcpy Server (${pushProgress}%)`
                : '建立 H.264 视频流...'
              : '启动 60fps 实时投屏'}
          </Button>
        ) : (
          <>
            <Button danger icon={<StopOutlined />} onClick={stop}>
              停止投屏
            </Button>
            <Tooltip title="返回（画布内右键也可返回）">
              <Button icon={<RollbackOutlined />} onClick={() => handleRef.current?.back()}>
                返回
              </Button>
            </Tooltip>
            <Button icon={<HomeOutlined />} onClick={() => handleRef.current?.home()}>
              桌面
            </Button>
            <Button icon={<AppstoreOutlined />} onClick={() => handleRef.current?.appSwitch()}>
              最近任务
            </Button>
            <Button icon={<SoundOutlined />} onClick={() => handleRef.current?.volumeUp()}>
              音量+
            </Button>
            <Button icon={<SoundOutlined />} onClick={() => handleRef.current?.volumeDown()}>
              音量-
            </Button>
            <Button icon={<RetweetOutlined />} onClick={() => handleRef.current?.rotate()}>
              旋转
            </Button>
          </>
        )}
        <Popover content={settingsPanel} title="Scrcpy 画质参数" trigger="click" placement="bottomLeft">
          <Button icon={<SettingOutlined />}>画质参数</Button>
        </Popover>
        {running && (
          <>
            <Tag color="blue">
              {deviceSize.w}×{deviceSize.h}
            </Tag>
            <Tag color="green">{fps} fps</Tag>
            {decoderName && <Tag color="purple">{decoderName}</Tag>}
          </>
        )}
      </Space>

      {err && (
        <Alert
          type="error"
          showIcon
          closable
          style={{ marginBottom: 12 }}
          message="Scrcpy 投屏失败"
          description={<div style={{ whiteSpace: 'pre-wrap', fontFamily: 'monospace', fontSize: 12 }}>{err}</div>}
          onClose={() => setErr('')}
        />
      )}

      {running && !controlEnabled && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 12 }}
          message="当前处于只读看屏模式（手机拒绝了 ADB 触控注入权限）"
          description="如需鼠标/键盘远程操控，请在手机「开发者选项」中开启「USB 调试（安全设置）」（小米/HyperOS）或「禁止权限监控」（OPPO/Realme），然后重新启动投屏。"
        />
      )}

      {starting && pushProgress > 0 && pushProgress < 100 && (
        <div style={{ marginBottom: 12 }}>
          <Progress percent={pushProgress} size="small" />
        </div>
      )}

      <Alert
        type="info"
        showIcon
        icon={<ExclamationCircleOutlined />}
        style={{ marginBottom: 12 }}
        message="鼠标左键点击/拖拽 = 触控与滑动 · 鼠标右键 = 返回 · 点击画布后支持键盘直接输入"
      />

      <div className="pm-remote-stage" style={{ minHeight: 'clamp(360px, 50dvh, 520px)' }}>
        {!running && !starting && (
          <div style={{ color: '#94a3b8', fontSize: 14 }}>点击「启动 60fps 实时投屏」开启 H.264 画面操控</div>
        )}
        {starting && (
          <Spin size="large" tip={pushProgress < 100 ? `推送 scrcpy-server (${pushProgress}%)` : '初始化解码器...'} />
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
            maxWidth: '100%',
            maxHeight: '62dvh',
            objectFit: 'contain',
            cursor: 'crosshair',
            outline: 'none',
          }}
        />
      </div>
    </div>
  );
};

export default ScrcpyView;
