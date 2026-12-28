import {
  AimOutlined,
  AppstoreOutlined,
  CopyOutlined,
  FullscreenExitOutlined,
  FullscreenOutlined,
  HomeOutlined,
  InboxOutlined,
  PlayCircleOutlined,
  PoweroffOutlined,
  RetweetOutlined,
  RollbackOutlined,
  SendOutlined,
  SettingOutlined,
  SnippetsOutlined,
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
import { copyText, formatBytes } from '@/utils/format';
import {
  detectForegroundApp,
  installLocalApkFile,
  pushBytesToDevice,
  reportAuditIfRemote,
  shellQuote,
  triggerDeviceAppsRefreshIfRemote,
} from '@/utils/webadb/adbHelpers';
import { executeCommand } from '@/utils/webadb/deviceInfoCollector';
import {
  getPackageProtection,
  getPackageProtectionReason,
} from '@/utils/webadb/packageManager';
import {
  KeyCode,
  MotionAction,
  readClipboardViaAdb,
  startScrcpy,
  type ScrcpyClientHandle,
} from '@/utils/webadb/scrcpyClient';
import FullscreenStageToolbar, {
  type FullscreenToolbarAction,
} from './FullscreenStageToolbar';

export interface ScrcpyViewProps {
  adb: Adb;
  autoStart?: boolean;
  deviceName?: string;
  deviceId?: number | string;
  onNavigateToPackage?: (packageName: string) => void;
  onAppsChanged?: () => void;
}

type ForegroundAppInfo = NonNullable<Awaited<ReturnType<typeof detectForegroundApp>>>;

interface DropTransferState {
  active: boolean;
  fileName: string;
  currentIndex: number;
  totalCount: number;
  kind: 'apk' | 'file';
  stageText: string;
  percent: number;
}

const ScrcpyView: React.FC<ScrcpyViewProps> = ({
  adb,
  autoStart = false,
  deviceName,
  deviceId,
  onNavigateToPackage,
  onAppsChanged,
}) => {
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
  const [phoneClipboard, setPhoneClipboard] = useState('');
  const [readingClip, setReadingClip] = useState(false);
  const lastWrittenClipRef = useRef<{ text: string; at: number }>({ text: '', at: 0 });
  const unregClipboardRef = useRef<(() => void) | null>(null);

  const [maxSize, setMaxSize] = useState(1080);
  const [maxFps, setMaxFps] = useState(60);
  const [bitrateMbps, setBitrateMbps] = useState(4);

  // 拖拽推送 / APK 自动安装状态
  const [isDragOver, setIsDragOver] = useState(false);
  const [dropTransfer, setDropTransfer] = useState<DropTransferState | null>(null);
  const dragDepthRef = useRef(0);
  const mountedRef = useRef(true);

  // 当前前台应用识别与快捷控制状态
  const [fgApp, setFgApp] = useState<ForegroundAppInfo | null>(null);
  const [detectingFg, setDetectingFg] = useState(false);
  const [stoppingFg, setStoppingFg] = useState(false);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    setFgApp(null);
  }, [adb]);

  const stop = useCallback(async () => {
    stopRecorderRef.current();
    unregClipboardRef.current?.();
    unregClipboardRef.current = null;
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
      unregClipboardRef.current?.();
      unregClipboardRef.current = h.onClipboardChanged((clipText) => {
        const recent = lastWrittenClipRef.current;
        if (clipText === recent.text && Date.now() - recent.at < 2000) {
          return;
        }
        setPhoneClipboard(clipText);
      });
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
    // 放行 Ctrl+V / Cmd+V 以便触发原生 onPaste 实现顺畅的中文/多行剪贴板粘贴
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'v') {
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

  const pushClipboardToPhone = async (text: string, paste: boolean) => {
    const h = handleRef.current;
    if (!h || !controlEnabled || !text) return;
    try {
      lastWrittenClipRef.current = { text, at: Date.now() };
      await h.setClipboard(text, paste);
      message.success(paste ? '已写入剪贴板并粘贴到手机（支持中文）' : '已写入手机剪贴板');
    } catch {
      message.error('剪贴板写入失败，请确认设备控制通道已就绪');
    }
  };

  const onCanvasPaste = async (e: React.ClipboardEvent) => {
    if (!running || !controlEnabled) return;
    const text = e.clipboardData?.getData('text/plain');
    if (!text) return;
    e.preventDefault();
    await pushClipboardToPhone(text, true);
  };

  const resolveOutgoingText = async (): Promise<string | null> => {
    if (quickText) return quickText;
    try {
      if (navigator.clipboard?.readText) {
        const clip = await navigator.clipboard.readText();
        if (clip) return clip;
      }
    } catch {
      // ignore permission denial
    }
    message.warning('请先在输入框输入文本，或授予浏览器剪贴板读取权限');
    return null;
  };

  const handleSendQuickText = async () => {
    const h = handleRef.current;
    if (!h || !quickText) return;
    // 默认通过 Scrcpy 剪贴板粘贴通道，原生 100% 兼容中文、Emoji 与长文本
    await pushClipboardToPhone(quickText, true);
    setQuickText('');
  };

  const handleWriteClipboardOnly = async () => {
    const text = await resolveOutgoingText();
    if (!text) return;
    await pushClipboardToPhone(text, false);
    if (quickText) setQuickText('');
  };

  const handleWriteAndPasteClipboard = async () => {
    const text = await resolveOutgoingText();
    if (!text) return;
    await pushClipboardToPhone(text, true);
    if (quickText) setQuickText('');
  };

  const handleReadPhoneClipboard = async () => {
    setReadingClip(true);
    try {
      const synced = handleRef.current?.getLastClipboard() || phoneClipboard;
      const text = synced || (await readClipboardViaAdb(adb));
      if (text) {
        setPhoneClipboard(text);
        await copyText(text, `已同步手机剪贴板到电脑（${text.length} 字）`);
      } else {
        message.info('暂未收到手机剪贴板内容，请先在手机上执行一次“复制”操作后自动同步');
      }
    } finally {
      setReadingClip(false);
    }
  };

  const handleDetectForegroundApp = async () => {
    setDetectingFg(true);
    try {
      const info = await detectForegroundApp(adb);
      if (!mountedRef.current) return;
      if (info && info.packageName) {
        setFgApp(info);
      } else {
        setFgApp(null);
        message.info('未识别到当前前台应用（设备可能处于息屏或锁屏状态）');
      }
    } catch (e: any) {
      if (!mountedRef.current) return;
      message.error(`识别前台应用失败: ${e?.message || e}`);
    } finally {
      if (mountedRef.current) {
        setDetectingFg(false);
      }
    }
  };

  const handleForceStopForegroundApp = async () => {
    if (!fgApp?.packageName) return;
    const protection = getPackageProtection(fgApp.packageName);
    if (protection !== 'none') {
      message.warning(
        getPackageProtectionReason(fgApp.packageName) ||
          '受保护：禁止强行停止受保护或核心系统应用',
      );
      return;
    }
    setStoppingFg(true);
    try {
      const out = await executeCommand(adb, `am force-stop ${shellQuote(fgApp.packageName)}`);
      if (!mountedRef.current) return;
      if (out.trim().startsWith('[Error]')) {
        message.error(`强行停止失败: ${out.trim()}`);
        reportAuditIfRemote(deviceId, {
          action: 'app_force_stop',
          target: fgApp.packageName,
          result: 'failed',
          detail: out.trim().slice(0, 500),
        });
      } else {
        message.success(`已强行停止 ${fgApp.packageName}`);
        reportAuditIfRemote(deviceId, {
          action: 'app_force_stop',
          target: fgApp.packageName,
          result: 'success',
          detail: '通过 Scrcpy 前台识别一键强行停止应用',
        });
      }
    } finally {
      if (mountedRef.current) {
        setStoppingFg(false);
      }
    }
  };

  const handleDroppedFiles = async (droppedFiles: File[]) => {
    if (!droppedFiles.length) return;
    if (dropTransfer?.active) {
      message.warning('当前正在推送或安装文件，请等待完成后再拖入');
      return;
    }

    const totalCount = droppedFiles.length;
    let anyApkSuccess = false;

    for (let i = 0; i < droppedFiles.length; i += 1) {
      const file = droppedFiles[i];
      const isApk = file.name.toLowerCase().endsWith('.apk');

      if (isApk) {
        if (mountedRef.current) {
          setDropTransfer({
            active: true,
            fileName: file.name,
            currentIndex: i + 1,
            totalCount,
            kind: 'apk',
            stageText: '正在推送 APK...',
            percent: 0,
          });
        }
        try {
          const res = await installLocalApkFile(adb, file, (stage, percent) => {
            if (!mountedRef.current) return;
            setDropTransfer({
              active: true,
              fileName: file.name,
              currentIndex: i + 1,
              totalCount,
              kind: 'apk',
              stageText: stage === 'pushing' ? '正在推送 APK...' : '正在执行 pm install -r...',
              percent: Math.min(100, Math.max(0, Math.round(percent))),
            });
          });
          if (res.success) {
            anyApkSuccess = true;
            message.success(`APK 安装成功: ${file.name}`);
            reportAuditIfRemote(deviceId, {
              action: 'apk_install',
              target: file.name,
              result: 'success',
              detail: `通过 Scrcpy 拖拽自动推送并安装 APK (${formatBytes(file.size)})`,
            });
          } else {
            const detail = (res.output || '安装失败').trim();
            message.error(`APK 安装失败 (${file.name}): ${detail.slice(0, 120)}`);
            reportAuditIfRemote(deviceId, {
              action: 'apk_install',
              target: file.name,
              result: 'failed',
              detail: detail.slice(0, 500),
            });
          }
        } catch (e: any) {
          const errMsg = e?.message || String(e);
          message.error(`APK 安装异常 (${file.name}): ${errMsg}`);
          reportAuditIfRemote(deviceId, {
            action: 'apk_install',
            target: file.name,
            result: 'failed',
            detail: errMsg.slice(0, 500),
          });
        }
      } else {
        const safeName = file.name.replace(/[/\\]/g, '_') || `upload_${Date.now()}`;
        const remotePath = `/sdcard/Download/${safeName}`;
        if (mountedRef.current) {
          setDropTransfer({
            active: true,
            fileName: safeName,
            currentIndex: i + 1,
            totalCount,
            kind: 'file',
            stageText: '正在推送至 /sdcard/Download/...',
            percent: 0,
          });
        }
        try {
          const bytes = new Uint8Array(await file.arrayBuffer());
          await pushBytesToDevice(adb, remotePath, bytes, (transferred, total) => {
            if (!mountedRef.current) return;
            const pct = total > 0 ? Math.min(100, Math.round((transferred / total) * 100)) : 100;
            setDropTransfer({
              active: true,
              fileName: safeName,
              currentIndex: i + 1,
              totalCount,
              kind: 'file',
              stageText: '正在推送至 /sdcard/Download/...',
              percent: pct,
            });
          });
          message.success(`文件已推送至 ${remotePath}`);
          reportAuditIfRemote(deviceId, {
            action: 'file_upload',
            target: remotePath,
            result: 'success',
            detail: `通过 Scrcpy 拖拽推送文件 (${formatBytes(file.size)})`,
          });
        } catch (e: any) {
          const errMsg = e?.message || String(e);
          message.error(`文件推送失败 (${safeName}): ${errMsg}`);
          reportAuditIfRemote(deviceId, {
            action: 'file_upload',
            target: remotePath,
            result: 'failed',
            detail: errMsg.slice(0, 500),
          });
        }
      }
    }

    if (mountedRef.current) {
      setDropTransfer(null);
    }
    if (anyApkSuccess) {
      triggerDeviceAppsRefreshIfRemote(deviceId);
      onAppsChanged?.();
    }
  };

  const onWrapperDragEnter = (e: React.DragEvent) => {
    if (!e.dataTransfer?.types?.includes('Files')) return;
    e.preventDefault();
    e.stopPropagation();
    dragDepthRef.current += 1;
    setIsDragOver(true);
  };

  const onWrapperDragOver = (e: React.DragEvent) => {
    if (!e.dataTransfer?.types?.includes('Files')) return;
    e.preventDefault();
    e.stopPropagation();
    e.dataTransfer.dropEffect = 'copy';
  };

  const onWrapperDragLeave = (e: React.DragEvent) => {
    if (!e.dataTransfer?.types?.includes('Files')) return;
    e.preventDefault();
    e.stopPropagation();
    dragDepthRef.current = Math.max(0, dragDepthRef.current - 1);
    if (dragDepthRef.current === 0) {
      setIsDragOver(false);
    }
  };

  const onWrapperDrop = (e: React.DragEvent) => {
    e.preventDefault();
    e.stopPropagation();
    dragDepthRef.current = 0;
    setIsDragOver(false);
    const files = Array.from(e.dataTransfer?.files || []);
    if (files.length > 0) {
      void handleDroppedFiles(files);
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
        position: 'relative',
        display: 'flex',
        flexDirection: isNarrowScreen ? 'column' : 'row',
        gap: 12,
        alignItems: 'stretch',
      }}
      onDragEnter={onWrapperDragEnter}
      onDragOver={onWrapperDragOver}
      onDragLeave={onWrapperDragLeave}
      onDrop={onWrapperDrop}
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
            onPaste={onCanvasPaste}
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
          左键点按/拖拽 = 触控滑动 · 右键 = 返回 · 聚焦画布 Ctrl+V 中文粘贴 · 支持拖入 APK 安装或推送文件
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

        {dropTransfer?.active && (
          <div
            style={{
              background: '#eff6ff',
              border: '1px solid #bfdbfe',
              borderRadius: 6,
              padding: '6px 8px',
            }}
          >
            <div
              style={{
                display: 'flex',
                justifyContent: 'space-between',
                alignItems: 'center',
                gap: 6,
                fontSize: 11.5,
                marginBottom: 4,
              }}
            >
              <span
                style={{
                  overflow: 'hidden',
                  textOverflow: 'ellipsis',
                  whiteSpace: 'nowrap',
                  minWidth: 0,
                  color: '#0f172a',
                  fontWeight: 500,
                }}
              >
                {dropTransfer.totalCount > 1
                  ? `(${dropTransfer.currentIndex}/${dropTransfer.totalCount}) `
                  : ''}
                {dropTransfer.fileName}
              </span>
              <span className="pm-mono" style={{ color: '#1677ff', flexShrink: 0 }}>
                {dropTransfer.percent}%
              </span>
            </div>
            <Progress percent={dropTransfer.percent} size="small" status="active" style={{ margin: 0 }} />
            <div style={{ fontSize: 11, color: '#475569', marginTop: 2 }}>
              {dropTransfer.stageText}
            </div>
          </div>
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

        {/* 快捷文本与剪贴板（支持中文粘贴） */}
        <div>
          <Typography.Text
            type="secondary"
            style={{ fontSize: 12, display: 'block', marginBottom: 6 }}
          >
            剪贴板与中文快速输入
          </Typography.Text>
          <Space.Compact style={{ width: '100%', marginBottom: 6 }}>
            <Input
              size="small"
              placeholder="输入中文/文本，回车直接粘贴至手机..."
              value={quickText}
              onChange={(e) => setQuickText(e.target.value)}
              onPressEnter={() => void handleSendQuickText()}
              disabled={!running || !controlEnabled}
            />
            <Button
              size="small"
              type="primary"
              icon={<SendOutlined />}
              disabled={!running || !controlEnabled || !quickText}
              onClick={() => void handleSendQuickText()}
            >
              粘贴
            </Button>
          </Space.Compact>

          <Space size={6} wrap style={{ width: '100%' }}>
            <Tooltip title="读取并同步手机最新剪贴板文本至本机电脑">
              <Button
                size="small"
                icon={<CopyOutlined />}
                loading={readingClip}
                disabled={!running}
                onClick={() => void handleReadPhoneClipboard()}
              >
                读取/同步剪贴板
              </Button>
            </Tooltip>
            <Tooltip title="将输入框内容（或电脑剪贴板）写入手机剪贴板">
              <Button
                size="small"
                icon={<SnippetsOutlined />}
                disabled={!running || !controlEnabled}
                onClick={() => void handleWriteClipboardOnly()}
              >
                写入剪贴板
              </Button>
            </Tooltip>
            <Tooltip title="写入手机剪贴板并立即粘贴到当前输入框（支持中文与 Emoji）">
              <Button
                size="small"
                type="primary"
                ghost
                icon={<SnippetsOutlined />}
                disabled={!running || !controlEnabled}
                onClick={() => void handleWriteAndPasteClipboard()}
              >
                写入并粘贴(支持中文)
              </Button>
            </Tooltip>
          </Space>

          {phoneClipboard && (
            <div
              style={{
                marginTop: 6,
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'space-between',
                gap: 6,
                background: '#f0fdf4',
                border: '1px solid #bbf7d0',
                borderRadius: 6,
                padding: '4px 8px',
                fontSize: 11.5,
                minWidth: 0,
              }}
            >
              <Tooltip title={phoneClipboard}>
                <span
                  className="pm-mono"
                  style={{
                    overflow: 'hidden',
                    textOverflow: 'ellipsis',
                    whiteSpace: 'nowrap',
                    minWidth: 0,
                    flex: 1,
                    color: '#0f172a',
                  }}
                >
                  手机: {phoneClipboard}
                </span>
              </Tooltip>
              <Button
                size="small"
                type="link"
                style={{ padding: '0 4px', height: 18, fontSize: 11.5, flexShrink: 0 }}
                icon={<CopyOutlined />}
                onClick={() => void copyText(phoneClipboard, '已复制到电脑剪贴板')}
              >
                复制
              </Button>
            </div>
          )}
        </div>

        {/* 当前前台应用识别与快捷控制 */}
        <div>
          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              gap: 6,
              marginBottom: 6,
            }}
          >
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              当前前台应用
            </Typography.Text>
            <Button
              size="small"
              icon={<AimOutlined />}
              loading={detectingFg}
              onClick={() => void handleDetectForegroundApp()}
            >
              识别前台
            </Button>
          </div>
          {fgApp ? (
            <div
              style={{
                background: '#f8fafc',
                border: '1px solid #e2e8f0',
                borderRadius: 6,
                padding: '6px 8px',
                display: 'flex',
                flexDirection: 'column',
                gap: 6,
              }}
            >
              <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 4 }}>
                <Tooltip title={fgApp.packageName}>
                  <span
                    className="pm-mono"
                    style={{
                      fontSize: 11.5,
                      fontWeight: 600,
                      color: '#0f172a',
                      overflow: 'hidden',
                      textOverflow: 'ellipsis',
                      whiteSpace: 'nowrap',
                      minWidth: 0,
                      flex: 1,
                    }}
                  >
                    {fgApp.packageName}
                  </span>
                </Tooltip>
                <Button
                  size="small"
                  type="link"
                  style={{ padding: '0 4px', height: 18, fontSize: 11, flexShrink: 0 }}
                  icon={<CopyOutlined />}
                  onClick={() => void copyText(fgApp.packageName, '已复制前台应用包名')}
                />
              </div>
              {fgApp.activityName && (
                <Tooltip title={fgApp.activityName}>
                  <div
                    className="pm-mono"
                    style={{
                      fontSize: 11,
                      color: '#64748b',
                      overflow: 'hidden',
                      textOverflow: 'ellipsis',
                      whiteSpace: 'nowrap',
                    }}
                  >
                    {fgApp.activityName}
                  </div>
                </Tooltip>
              )}
              <Space size={6} wrap>
                {(() => {
                  const fgProtection = getPackageProtection(fgApp.packageName);
                  const fgProtected = fgProtection !== 'none';
                  const fgReason = getPackageProtectionReason(fgApp.packageName);
                  return (
                    <Tooltip
                      title={
                        fgProtected
                          ? fgReason || '受保护：禁止强行停止核心应用'
                          : `执行 am force-stop ${fgApp.packageName}`
                      }
                    >
                      <Button
                        size="small"
                        danger
                        icon={<PoweroffOutlined />}
                        loading={stoppingFg}
                        disabled={fgProtected}
                        onClick={() => void handleForceStopForegroundApp()}
                      >
                        强行停止
                      </Button>
                    </Tooltip>
                  );
                })()}
                {onNavigateToPackage && (
                  <Button
                    size="small"
                    type="primary"
                    ghost
                    onClick={() => onNavigateToPackage(fgApp.packageName)}
                  >
                    管理/卸载此应用
                  </Button>
                )}
              </Space>
            </div>
          ) : (
            <div style={{ fontSize: 11.5, color: '#94a3b8' }}>
              点击「识别前台」可获取焦点包名与 Activity，支持一键强停或直达应用管理
            </div>
          )}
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

      {/* 拖拽文件上传 / APK 安装高亮蒙层（作为同级覆盖层，不改变画布父节点） */}
      {isDragOver && (
        <div
          style={{
            position: 'absolute',
            inset: 0,
            zIndex: 40,
            pointerEvents: 'none',
            borderRadius: 10,
            border: '2px dashed #38bdf8',
            background: 'rgba(15, 23, 42, 0.78)',
            backdropFilter: 'blur(4px)',
            display: 'flex',
            flexDirection: 'column',
            alignItems: 'center',
            justifyContent: 'center',
            gap: 8,
            color: '#f8fafc',
            padding: 20,
            textAlign: 'center',
          }}
        >
          <InboxOutlined style={{ fontSize: 40, color: '#38bdf8' }} />
          <div style={{ fontSize: 15, fontWeight: 600 }}>松开鼠标即可推送至设备</div>
          <div style={{ fontSize: 12.5, color: '#cbd5e1' }}>
            .apk 文件将自动推送并安装；其他文件将自动推送至 /sdcard/Download/
          </div>
        </div>
      )}
    </div>
  );
};

export default ScrcpyView;
