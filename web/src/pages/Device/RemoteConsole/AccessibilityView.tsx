import {
  ApartmentOutlined,
  AppstoreOutlined,
  BellOutlined,
  ClearOutlined,
  CloudUploadOutlined,
  CopyOutlined,
  DeleteOutlined,
  DisconnectOutlined,
  DownOutlined,
  EnterOutlined,
  EyeInvisibleOutlined,
  FullscreenExitOutlined,
  FullscreenOutlined,
  HomeOutlined,
  KeyOutlined,
  LockOutlined,
  PlayCircleOutlined,
  ReloadOutlined,
  RollbackOutlined,
  SendOutlined,
  SettingOutlined,
  SnippetsOutlined,
  StopOutlined,
  SyncOutlined,
  VideoCameraOutlined,
  WifiOutlined,
} from '@ant-design/icons';
import { useAccess } from '@umijs/max';
import {
  Alert,
  Badge,
  Button,
  Dropdown,
  Empty,
  Input,
  Segmented,
  Select,
  Space,
  Switch,
  Tag,
  Tooltip,
  Tree,
  Typography,
  message,
} from 'antd';
import type { MenuProps } from 'antd';
import type { DataNode } from 'antd/es/tree';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import FullscreenStageToolbar, {
  type FullscreenToolbarAction,
} from '@/components/WebAdb/FullscreenStageToolbar';
import { formatRecordDuration, useCanvasRecorder } from '@/hooks/useCanvasRecorder';
import { useResponsiveLayout } from '@/hooks/useResponsiveLayout';
import { useStageFullscreen } from '@/hooks/useStageFullscreen';
import { buildWsUrl } from '@/services/api';
import {
  listDeviceRecordings,
  startDeviceRecording,
  stopDeviceRecording,
} from '@/services/device';
import { copyText, formatBytes } from '@/utils/format';
import {
  createH264ProjectionDecoder,
  H264_FLAG_CONFIG,
  H264_FLAG_KEYFRAME,
  H264_FLAG_META,
  parseH264WsBinaryFrame,
  type H264ProjectionDecoderHandle,
  type ParsedH264WsFrame,
} from '@/utils/h264ProjectionDecoder';

interface Props {
  deviceId: number | string;
  deviceName?: string;
}

type StreamMode = 'webp' | 'h264';
type InputMode = 'humanized' | 'instant';

interface ImeLiveState {
  enabled: boolean;
  active: boolean;
  autoSwitch: boolean;
}

interface InputFeedback {
  ok: boolean;
  label: string;
  autoSent?: boolean;
  message?: string;
}

interface PhoneClipboardBanner {
  text: string;
  direction: 'from_phone' | 'changed';
  source?: string;
}

const INPUT_CHANNEL_LABELS: Record<string, string> = {
  ime_humanized: 'IME 拟人防风控',
  ime_instant: 'IME 极速上屏',
  acc_paste: '剪贴板粘贴回退',
  acc_set_text: '无障碍回退写入',
  ime_clear: 'IME 清空输入',
  acc_clear: '无障碍清空输入',
  ime_backspace: 'IME 退格',
  acc_backspace: '无障碍退格',
  ime_action: 'IME 回车/发送',
  acc_ime_enter: '无障碍回车',
  none: '未命中输入框',
};

interface PhoneRecordState {
  recordingUid: string;
  status: 'pending' | 'recording' | 'uploading' | 'ready' | 'failed' | string;
  durationSec: number;
  targetDurationSec: number;
  fileSize?: number;
  error?: string;
}

export interface UiNode {
  id?: string;
  viewId?: string;
  className?: string;
  text?: string;
  contentDesc?: string;
  clickable?: boolean;
  editable?: boolean;
  bounds?: [number, number, number, number] | { left: number; top: number; right: number; bottom: number };
  children?: UiNode[];
}

function normalizeBounds(b: UiNode['bounds']): [number, number, number, number] | null {
  if (!b) return null;
  if (Array.isArray(b) && b.length === 4) return b;
  if (typeof b === 'object' && 'left' in b) {
    return [b.left, b.top, b.right, b.bottom];
  }
  return null;
}

const PHONE_RECORD_DURATION_ITEMS: { key: string; label: string; seconds: number }[] = [
  { key: '15', label: '后台录制 15 秒', seconds: 15 },
  { key: '30', label: '后台录制 30 秒', seconds: 30 },
  { key: '60', label: '后台录制 60 秒（推荐）', seconds: 60 },
  { key: '180', label: '后台录制 3 分钟', seconds: 180 },
  { key: '300', label: '后台录制 5 分钟（上限）', seconds: 300 },
];

const AccessibilityView: React.FC<Props> = ({ deviceId, deviceName }) => {
  const access = useAccess();
  const canPhoneRecord = access.canAny('device:accessibility:control', 'device:command');
  const { isNarrowScreen } = useResponsiveLayout();

  const wsRef = useRef<WebSocket | null>(null);
  const stageRef = useRef<HTMLDivElement>(null);
  const stageBodyRef = useRef<HTMLDivElement>(null);
  const viewportRef = useRef<HTMLDivElement>(null);

  const {
    isFullscreen,
    isCssFullscreen,
    toggleFullscreen,
    exitFullscreen,
    getPopupContainer,
  } = useStageFullscreen(stageRef);

  // 独立画布：WebP 使用 2D 上下文，H.264 使用独立 WebGL/Bitmap/TinyH264 上下文，绝不混用！
  const webpCanvasRef = useRef<HTMLCanvasElement>(null);
  const h264CanvasRef = useRef<HTMLCanvasElement>(null);
  const h264DecoderRef = useRef<H264ProjectionDecoderHandle | null>(null);
  const lastH264ConfigRef = useRef<ParsedH264WsFrame | null>(null);
  const pendingH264FramesRef = useRef<ParsedH264WsFrame[]>([]);
  const h264ErrorCountRef = useRef(0);
  const lastH264RenderedRef = useRef(0);

  const webpFrameCountRef = useRef(0);
  const dragStartRef = useRef<{ x: number; y: number; time: number } | null>(null);

  const [mode, setMode] = useState<StreamMode>('webp');
  const modeRef = useRef<StreamMode>('webp');
  modeRef.current = mode;

  const [connected, setConnected] = useState(false);
  const [connecting, setConnecting] = useState(false);
  const [err, setErr] = useState('');
  const [projFallbackMsg, setProjFallbackMsg] = useState('');

  // WebP 模式参数
  const [fpsSetting, setFpsSetting] = useState(4);
  const [qualitySetting, setQualitySetting] = useState(65);
  const fpsSettingRef = useRef(fpsSetting);
  const qualitySettingRef = useRef(qualitySetting);
  fpsSettingRef.current = fpsSetting;
  qualitySettingRef.current = qualitySetting;

  // H.264 高清投屏参数
  const [projMaxWidth, setProjMaxWidth] = useState<number>(720);
  const [projMaxFps, setProjMaxFps] = useState<number>(30);
  const [projBitrateMbps, setProjBitrateMbps] = useState<number>(2);
  const projMaxWidthRef = useRef(projMaxWidth);
  const projMaxFpsRef = useRef(projMaxFps);
  const projBitrateMbpsRef = useRef(projBitrateMbps);
  projMaxWidthRef.current = projMaxWidth;
  projMaxFpsRef.current = projMaxFps;
  projBitrateMbpsRef.current = projBitrateMbps;

  const [h264CanvasKey, setH264CanvasKey] = useState(0);
  const [h264DecoderName, setH264DecoderName] = useState('');
  const [h264HasFrame, setH264HasFrame] = useState(false);

  const [actualFps, setActualFps] = useState(0);
  const [screenSize, setScreenSize] = useState({ w: 1080, h: 2400 });
  const [videoSize, setVideoSize] = useState({ w: 0, h: 0 });
  const [webpSize, setWebpSize] = useState({ w: 0, h: 0 });
  const [stageBounds, setStageBounds] = useState({ w: 0, h: 0 });

  const [uiTree, setUiTree] = useState<UiNode | null>(null);
  const [selectedNode, setSelectedNode] = useState<UiNode | null>(null);
  const [showOverlay, setShowOverlay] = useState(true);
  const [inputText, setInputText] = useState('');
  const [inputMode, setInputMode] = useState<InputMode>('humanized');
  const [autoSend, setAutoSend] = useState(false);
  const [clipSensitive, setClipSensitive] = useState(false);
  const [imeState, setImeState] = useState<ImeLiveState>({
    enabled: false,
    active: false,
    autoSwitch: false,
  });
  const [inputFeedback, setInputFeedback] = useState<InputFeedback | null>(null);
  const [readingPhoneClip, setReadingPhoneClip] = useState(false);
  const [phoneClipBanner, setPhoneClipBanner] = useState<PhoneClipboardBanner | null>(null);
  const clipReadTimerRef = useRef<number | null>(null);
  const inputFeedbackTimerRef = useRef<number | null>(null);

  // 手机端原生后台录屏状态
  const [phoneRecord, setPhoneRecord] = useState<PhoneRecordState | null>(null);
  const [phoneRecBusy, setPhoneRecBusy] = useState(false);

  // 通用前端画布本地录屏（始终指向当前活跃可见视频画布）
  const localRecorder = useCanvasRecorder(
    () => (modeRef.current === 'h264' ? h264CanvasRef.current : webpCanvasRef.current),
    `${deviceName || `device_${deviceId}`}_${mode}`,
  );
  const stopLocalRecorderRef = useRef(localRecorder.stop);
  stopLocalRecorderRef.current = localRecorder.stop;
  const localRecordingRef = useRef(localRecorder.recording);
  localRecordingRef.current = localRecorder.recording;

  // 监测舞台中央区域尺寸，确保画布与 SVG 控件树红框像素级 1:1 贴合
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

  // 进出全屏时立即主动补测一次舞台区域尺寸，保证画布与 SVG 控件树红框零延迟 1:1 对齐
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

  // 初始化时探测是否有进行中的手机端后台录屏任务
  useEffect(() => {
    if (!deviceId) return;
    listDeviceRecordings(deviceId, { page: 1, pageSize: 1 }, { silent: true })
      .then((res) => {
        const active = res?.activeRecording;
        if (active && ['pending', 'recording', 'uploading'].includes(active.status)) {
          setPhoneRecord({
            recordingUid: active.recordingUid,
            status: active.status,
            durationSec: active.durationSec || 0,
            targetDurationSec: active.targetDurationSec || 0,
            fileSize: active.fileSize,
            error: active.errorMessage,
          });
        } else {
          setPhoneRecord(null);
        }
      })
      .catch(() => {});
  }, [deviceId]);

  // 手机端后台录制进行中时本地推进秒表显示（实际时长以 record_status 上报为准）
  useEffect(() => {
    if (phoneRecord?.status !== 'recording') return;
    const t = window.setInterval(() => {
      setPhoneRecord((prev) => {
        if (!prev || prev.status !== 'recording') return prev;
        const maxSec = prev.targetDurationSec > 0 ? prev.targetDurationSec : 300;
        return {
          ...prev,
          durationSec: Math.min(maxSec, (prev.durationSec || 0) + 1),
        };
      });
    }, 1000);
    return () => window.clearInterval(t);
  }, [phoneRecord?.status]);

  // 若未建立 WS 连接但存在进行中的手机后台录屏任务，降级每 3 秒静默轮询状态
  useEffect(() => {
    if (connected) return;
    if (
      !phoneRecord ||
      !['pending', 'recording', 'uploading'].includes(phoneRecord.status)
    ) {
      return;
    }
    const timer = window.setInterval(() => {
      listDeviceRecordings(deviceId, { page: 1, pageSize: 5 }, { silent: true })
        .then((res) => {
          const active = res?.activeRecording;
          if (active && active.recordingUid === phoneRecord.recordingUid) {
            setPhoneRecord({
              recordingUid: active.recordingUid,
              status: active.status,
              durationSec: active.durationSec || 0,
              targetDurationSec: active.targetDurationSec || 0,
              fileSize: active.fileSize,
              error: active.errorMessage,
            });
            return;
          }
          const matched = (res?.list || []).find(
            (r) => r.recordingUid === phoneRecord.recordingUid,
          );
          if (matched) {
            if (matched.status === 'ready') {
              message.success(
                '手机后台录屏已完成并归档，可在「设备详情 -> 远程录屏档案」在线回放或下载',
              );
            } else if (matched.status === 'failed') {
              message.error(
                `手机后台录屏失败：${matched.errorMessage || '设备未响应或权限被拒'}`,
              );
            }
            setPhoneRecord({
              recordingUid: matched.recordingUid,
              status: matched.status,
              durationSec: matched.durationSec || 0,
              targetDurationSec: matched.targetDurationSec || 0,
              fileSize: matched.fileSize,
              error: matched.errorMessage,
            });
          }
        })
        .catch(() => {});
    }, 3000);
    return () => window.clearInterval(timer);
  }, [connected, deviceId, phoneRecord]);

  const disposeH264Decoder = useCallback((clearCachedConfig = true) => {
    const dec = h264DecoderRef.current;
    h264DecoderRef.current = null;
    if (dec) {
      try {
        dec.dispose();
      } catch {
        // ignore
      }
    }
    pendingH264FramesRef.current = [];
    if (clearCachedConfig) {
      lastH264ConfigRef.current = null;
      h264ErrorCountRef.current = 0;
    }
    lastH264RenderedRef.current = 0;
    setH264DecoderName('');
    setH264HasFrame(false);
  }, []);

  const sendRawJson = useCallback((ws: WebSocket | null, payload: Record<string, any>) => {
    if (!ws || ws.readyState !== WebSocket.OPEN) return false;
    try {
      ws.send(JSON.stringify(payload));
      return true;
    } catch {
      return false;
    }
  }, []);

  const sendAction = useCallback((cmd: Record<string, any>) => {
    const ws = wsRef.current;
    if (!ws || ws.readyState !== WebSocket.OPEN) {
      message.warning('无障碍远控会话未连接');
      return;
    }
    ws.send(JSON.stringify(cmd));
  }, []);

  // H.264 独立 canvas 挂载与解码器生命周期管理
  useEffect(() => {
    if (!connected || mode !== 'h264') {
      disposeH264Decoder();
      return;
    }
    const canvas = h264CanvasRef.current;
    if (!canvas) return;

    lastH264RenderedRef.current = 0;
    setH264HasFrame(false);

    let decoder: H264ProjectionDecoderHandle;
    try {
      decoder = createH264ProjectionDecoder({
        canvas,
        onSizeChanged: (w, h) => {
          setVideoSize({ w, h });
        },
        onError: (decodeErr) => {
          if (h264DecoderRef.current !== decoder) return;
          console.warn('[H264Projection] decode error', decodeErr);
          h264ErrorCountRef.current += 1;
          if (h264ErrorCountRef.current <= 2) {
            sendRawJson(wsRef.current, { type: 'proj_request_idr', payload: {} });
            setH264CanvasKey((k) => k + 1);
          } else {
            setProjFallbackMsg(
              `浏览器 H.264 解码异常（${decodeErr.message}），可切换回「省流截屏 (WebP)」继续操作。`,
            );
          }
        },
      });
    } catch (initErr: any) {
      setProjFallbackMsg(
        `初始化 H.264 解码器失败（${initErr?.message || initErr}），建议切换「省流截屏 (WebP)」。`,
      );
      return;
    }

    h264DecoderRef.current = decoder;
    setH264DecoderName(decoder.decoderName);

    // 补发在 canvas 挂载前缓冲到达的 SPS/PPS 与关键帧（以及重建解码器时恢复缓存的 SPS/PPS）
    const queued = pendingH264FramesRef.current;
    pendingH264FramesRef.current = [];
    const queueHasConfig = queued.some((f) => f.flags === H264_FLAG_CONFIG);
    if (!queueHasConfig && lastH264ConfigRef.current) {
      decoder.feedFrame(lastH264ConfigRef.current);
    }
    for (const f of queued) {
      decoder.feedFrame(f);
      if (f.flags === H264_FLAG_KEYFRAME) {
        setH264HasFrame(true);
      }
    }

    return () => {
      if (h264DecoderRef.current === decoder) {
        h264DecoderRef.current = null;
      }
      try {
        decoder.dispose();
      } catch {
        // ignore
      }
    };
  }, [connected, mode, h264CanvasKey, disposeH264Decoder, sendRawJson]);

  const drawWebpImage = useCallback((img: HTMLImageElement) => {
    const canvas = webpCanvasRef.current;
    if (!canvas) return;
    const ctx = canvas.getContext('2d');
    if (!ctx) return;

    const nw = img.naturalWidth || 720;
    const nh = img.naturalHeight || 1600;
    if (canvas.width !== nw || canvas.height !== nh) {
      canvas.width = nw;
      canvas.height = nh;
    }
    ctx.clearRect(0, 0, canvas.width, canvas.height);
    ctx.drawImage(img, 0, 0, canvas.width, canvas.height);
    setWebpSize((prev) => (prev.w === nw && prev.h === nh ? prev : { w: nw, h: nh }));
  }, []);

  const switchToWebpOnActiveWs = useCallback(
    (ws: WebSocket | null) => {
      if (localRecordingRef.current) {
        stopLocalRecorderRef.current();
      }
      disposeH264Decoder();
      setH264CanvasKey((k) => k + 1);
      modeRef.current = 'webp';
      setMode('webp');
      setActualFps(0);
      webpFrameCountRef.current = 0;

      if (ws && ws.readyState === WebSocket.OPEN) {
        sendRawJson(ws, { type: 'proj_session_stop', payload: {} });
        sendRawJson(ws, {
          type: 'acc_session_start',
          payload: {
            fps: fpsSettingRef.current,
            quality: qualitySettingRef.current,
            maxWidth: 720,
          },
        });
      }
    },
    [disposeH264Decoder, sendRawJson],
  );

  const disconnect = useCallback(() => {
    if (localRecordingRef.current) {
      stopLocalRecorderRef.current();
    }
    const ws = wsRef.current;
    wsRef.current = null;
    if (ws) {
      try {
        if (ws.readyState === WebSocket.OPEN) {
          if (modeRef.current === 'h264') {
            ws.send(JSON.stringify({ type: 'proj_session_stop', payload: {} }));
          }
          ws.send(JSON.stringify({ type: 'acc_session_stop', payload: {} }));
        }
        ws.close(1000, 'client_disconnect');
      } catch {
        // ignore
      }
    }
    disposeH264Decoder();
    setH264CanvasKey((k) => k + 1);
    setConnected(false);
    setConnecting(false);
    setActualFps(0);
    setReadingPhoneClip(false);
    if (clipReadTimerRef.current !== null) {
      window.clearTimeout(clipReadTimerRef.current);
      clipReadTimerRef.current = null;
    }
  }, [disposeH264Decoder]);

  const connect = useCallback(() => {
    disconnect();
    setConnecting(true);
    setErr('');
    setProjFallbackMsg('');

    const curMode = modeRef.current;
    const query: Record<string, string | number | undefined> =
      curMode === 'h264'
        ? {
            mode: 'h264',
            maxWidth: projMaxWidthRef.current,
            maxFps: projMaxFpsRef.current,
            bitrate: projBitrateMbpsRef.current * 1_000_000,
            autoConfirm: 'true',
          }
        : {
            mode: 'webp',
            fps: fpsSettingRef.current,
            quality: qualitySettingRef.current,
          };

    const url = buildWsUrl(`/api/v1/devices/${deviceId}/accessibility/ws`, query);
    const ws = new WebSocket(url);
    ws.binaryType = 'arraybuffer';
    wsRef.current = ws;

    ws.onopen = () => {
      if (wsRef.current !== ws) return;
      setConnected(true);
      setConnecting(false);
      if (modeRef.current === 'h264') {
        setH264CanvasKey((k) => k + 1);
        sendRawJson(ws, { type: 'acc_session_stop', payload: {} });
        sendRawJson(ws, {
          type: 'proj_session_start',
          payload: {
            maxWidth: projMaxWidthRef.current,
            maxFps: projMaxFpsRef.current,
            bitrate: projBitrateMbpsRef.current * 1_000_000,
            autoConfirm: true,
          },
        });
      } else {
        sendRawJson(ws, {
          type: 'acc_session_start',
          payload: {
            fps: fpsSettingRef.current,
            quality: qualitySettingRef.current,
            maxWidth: 720,
          },
        });
      }
    };

    ws.onmessage = (ev) => {
      if (wsRef.current !== ws) return;

      if (ev.data instanceof ArrayBuffer) {
        const parsedH264 = parseH264WsBinaryFrame(ev.data);
        if (parsedH264) {
          if (parsedH264.flags === H264_FLAG_META && parsedH264.meta) {
            const m = parsedH264.meta;
            if (m.width > 0 && m.height > 0) {
              setVideoSize({ w: m.width, h: m.height });
            }
            const sw = m.screenWidth || m.width;
            const sh = m.screenHeight || m.height;
            if (sw > 0 && sh > 0) {
              setScreenSize({ w: sw, h: sh });
            }
            return;
          }

          if (modeRef.current !== 'h264') return;

          if (parsedH264.flags === H264_FLAG_CONFIG) {
            lastH264ConfigRef.current = parsedH264;
          }

          const dec = h264DecoderRef.current;
          if (dec) {
            dec.feedFrame(parsedH264);
            if (parsedH264.flags === H264_FLAG_KEYFRAME && lastH264ConfigRef.current) {
              setH264HasFrame(true);
            }
          } else {
            // 缓冲尚未挂载完成的 H.264 canvas 前置帧（始终保留最新配置帧）
            const queue = pendingH264FramesRef.current;
            if (parsedH264.flags === H264_FLAG_CONFIG) {
              pendingH264FramesRef.current = [parsedH264];
            } else if (queue.length < 60) {
              queue.push(parsedH264);
            }
          }
          return;
        }

        // 原始二进制 WebP / JPEG 图片帧
        if (modeRef.current !== 'webp') return;
        const blob = new Blob([ev.data], { type: 'image/webp' });
        const objUrl = URL.createObjectURL(blob);
        const img = new Image();
        img.onload = () => {
          webpFrameCountRef.current += 1;
          drawWebpImage(img);
          URL.revokeObjectURL(objUrl);
        };
        img.onerror = () => {
          URL.revokeObjectURL(objUrl);
        };
        img.src = objUrl;
        return;
      }

      if (typeof ev.data === 'string') {
        try {
          const msg = JSON.parse(ev.data);
          const msgType = msg.type || msg.event;
          if (msgType === 'acc_frame' || msgType === 'frame') {
            if (modeRef.current !== 'webp') return;
            const payload = msg.payload ?? msg;
            if (payload.screenWidth && payload.screenHeight) {
              setScreenSize({ w: payload.screenWidth, h: payload.screenHeight });
            } else if (payload.width && payload.height) {
              setScreenSize({ w: payload.width, h: payload.height });
            }
            const b64 = payload.data || payload.image || payload.frame;
            if (b64) {
              const mime = payload.mime || 'image/webp';
              const img = new Image();
              img.onload = () => {
                webpFrameCountRef.current += 1;
                drawWebpImage(img);
              };
              img.src = b64.startsWith('data:') ? b64 : `data:${mime};base64,${b64}`;
            }
          } else if (msgType === 'acc_tree' || msgType === 'tree') {
            const payload = msg.payload ?? msg;
            if (Array.isArray(payload.nodes)) {
              setUiTree({
                id: 'root',
                className: 'ScreenRoot',
                text: `界面根节点 (${payload.nodes.length})`,
                children: payload.nodes,
              });
            } else {
              setUiTree(payload.root || payload.tree || payload);
            }
            if (payload.width && payload.height) {
              setScreenSize({ w: payload.width, h: payload.height });
            }
          } else if (msgType === 'acc_state') {
            const payload = msg.payload ?? msg;
            if (
              typeof payload.imeEnabled === 'boolean' ||
              typeof payload.imeActive === 'boolean' ||
              typeof payload.imeAutoSwitch === 'boolean'
            ) {
              setImeState((prev) => ({
                enabled:
                  typeof payload.imeEnabled === 'boolean' ? payload.imeEnabled : prev.enabled,
                active: typeof payload.imeActive === 'boolean' ? payload.imeActive : prev.active,
                autoSwitch:
                  typeof payload.imeAutoSwitch === 'boolean'
                    ? payload.imeAutoSwitch
                    : prev.autoSwitch,
              }));
            }
            if (payload.streaming === false && payload.message && modeRef.current === 'webp') {
              setErr(payload.message);
            }
          } else if (msgType === 'acc_input_result') {
            const payload = msg.payload ?? msg;
            const ok = payload.ok !== false;
            const channelKey = String(payload.channel || '');
            const channelLabel = INPUT_CHANNEL_LABELS[channelKey] || channelKey || '文本输入';
            setInputFeedback({
              ok,
              label: channelLabel,
              autoSent: Boolean(payload.autoSent),
              message: payload.message ? String(payload.message) : undefined,
            });
            if (inputFeedbackTimerRef.current !== null) {
              window.clearTimeout(inputFeedbackTimerRef.current);
            }
            inputFeedbackTimerRef.current = window.setTimeout(() => {
              setInputFeedback(null);
              inputFeedbackTimerRef.current = null;
            }, 5000);
            if (!ok) {
              message.warning(
                payload.message || '未能写入文本，请先点击手机输入框获取焦点或开启防风控输入法',
              );
            }
          } else if (msgType === 'acc_clipboard') {
            const payload = msg.payload ?? msg;
            const direction = String(payload.direction || '');
            const clipText = typeof payload.text === 'string' ? payload.text : '';
            if (direction === 'from_phone') {
              setReadingPhoneClip(false);
              if (clipReadTimerRef.current !== null) {
                window.clearTimeout(clipReadTimerRef.current);
                clipReadTimerRef.current = null;
              }
              if (payload.needsIme && !clipText) {
                message.warning(
                  payload.message ||
                    'Android 10+ 读取后台剪贴板需激活防风控输入法，请点击「开启输入法」或通过 WebADB 自动授权',
                );
              } else if (clipText) {
                setPhoneClipBanner({
                  text: clipText,
                  direction: 'from_phone',
                  source: payload.source ? String(payload.source) : undefined,
                });
                void copyText(clipText, `已读取手机剪贴板并复制到电脑（${clipText.length} 字）`);
              } else {
                message.info(payload.message || '手机剪贴板当前为空');
              }
            } else if (direction === 'changed') {
              if (clipText) {
                setPhoneClipBanner({
                  text: clipText,
                  direction: 'changed',
                  source: payload.source ? String(payload.source) : undefined,
                });
              }
            } else if (direction === 'to_phone') {
              if (payload.ok === false) {
                message.warning(payload.message || '写入手机剪贴板失败');
              } else {
                message.success(
                  payload.autoPasted ? '已写入手机剪贴板并尝试粘贴' : '已写入手机剪贴板',
                );
              }
            }
          } else if (msgType === 'proj_state') {
            const payload = msg.payload ?? msg;
            if (payload.screenWidth > 0 && payload.screenHeight > 0) {
              setScreenSize({ w: payload.screenWidth, h: payload.screenHeight });
            }
            if (payload.width > 0 && payload.height > 0) {
              setVideoSize({ w: payload.width, h: payload.height });
            }
            if (payload.recording && payload.recordingUid) {
              setPhoneRecord((prev) =>
                prev && prev.recordingUid === payload.recordingUid && prev.status === 'recording'
                  ? prev
                  : {
                      recordingUid: String(payload.recordingUid),
                      status: 'recording',
                      durationSec:
                        prev && prev.recordingUid === payload.recordingUid ? prev.durationSec : 0,
                      targetDurationSec:
                        prev && prev.recordingUid === payload.recordingUid
                          ? prev.targetDurationSec
                          : 0,
                    },
              );
            }
            if (payload.active === false && payload.fallback === 'webp' && modeRef.current === 'h264') {
              const fallbackText =
                payload.message ||
                (payload.reason === 'consent_denied'
                  ? '手机端拒绝了屏幕投射授权，已自动回退至省流截屏 (WebP) 模式。'
                  : payload.reason === 'consent_timeout'
                  ? '等待手机端屏幕投射授权超时（15 秒），已自动回退至省流截屏 (WebP) 模式。'
                  : '手机端未获得高清投屏授权，已自动无缝回退至省流截屏 (WebP) 模式。');
              setProjFallbackMsg(fallbackText);
              switchToWebpOnActiveWs(ws);
            } else if (payload.active === false && modeRef.current === 'h264' && payload.message) {
              setProjFallbackMsg(payload.message);
            }
          } else if (msgType === 'record_status') {
            const payload = msg.payload ?? msg;
            const nextStatus = String(payload.status || '');
            setPhoneRecord((prev) => {
              const isSame = prev?.recordingUid === payload.recordingUid;
              const prevStatus = isSame ? prev?.status : '';
              if (nextStatus === 'ready' && prevStatus !== 'ready') {
                message.success(
                  '手机后台录屏已完成并归档，可在「设备详情 -> 远程录屏档案」在线回放或下载',
                );
              } else if (nextStatus === 'failed' && prevStatus !== 'failed') {
                message.error(`手机后台录屏失败：${payload.error || '设备未响应或权限被拒'}`);
              }
              return {
                recordingUid: String(payload.recordingUid || prev?.recordingUid || ''),
                status: nextStatus,
                durationSec:
                  typeof payload.durationSec === 'number'
                    ? payload.durationSec
                    : isSame
                    ? prev?.durationSec ?? 0
                    : 0,
                targetDurationSec:
                  typeof payload.targetDurationSec === 'number'
                    ? payload.targetDurationSec
                    : isSame
                    ? prev?.targetDurationSec ?? 0
                    : 0,
                fileSize: payload.fileSize ?? (isSame ? prev?.fileSize : undefined),
                error: payload.error || '',
              };
            });
          } else if (msgType === 'error') {
            setErr(msg.message || msg.error || '远控会话异常');
          }
        } catch {
          // ignore malformed json
        }
      }
    };

    ws.onerror = () => {
      if (wsRef.current !== ws) return;
      setErr('无障碍 WebSocket 连接异常，请确认设备在线且已开启无障碍服务');
      setConnecting(false);
    };

    ws.onclose = (ev) => {
      if (wsRef.current !== ws) return;
      wsRef.current = null;
      if (localRecordingRef.current) {
        stopLocalRecorderRef.current();
      }
      disposeH264Decoder();
      setConnected(false);
      setConnecting(false);
      setActualFps(0);
      if (ev.code !== 1000 && ev.reason) {
        setErr(ev.reason);
      }
    };
  }, [
    deviceId,
    disconnect,
    disposeH264Decoder,
    drawWebpImage,
    sendRawJson,
    switchToWebpOnActiveWs,
  ]);

  useEffect(() => {
    setUiTree(null);
    setSelectedNode(null);
    setErr('');
    setProjFallbackMsg('');
    setWebpSize({ w: 0, h: 0 });
    setVideoSize({ w: 0, h: 0 });
    setImeState({ enabled: false, active: false, autoSwitch: false });
    setInputFeedback(null);
    setPhoneClipBanner(null);
    return () => {
      if (clipReadTimerRef.current !== null) {
        window.clearTimeout(clipReadTimerRef.current);
        clipReadTimerRef.current = null;
      }
      if (inputFeedbackTimerRef.current !== null) {
        window.clearTimeout(inputFeedbackTimerRef.current);
        inputFeedbackTimerRef.current = null;
      }
      disconnect();
    };
  }, [disconnect, deviceId]);

  // 实时 FPS 统计（兼容 WebP 与 H.264 双引擎）
  useEffect(() => {
    if (!connected) return;
    const t = window.setInterval(() => {
      if (modeRef.current === 'h264') {
        const cur = h264DecoderRef.current?.stats().rendered ?? 0;
        const delta = Math.max(0, cur - lastH264RenderedRef.current);
        lastH264RenderedRef.current = cur;
        setActualFps(delta);
        if (cur > 0) {
          h264ErrorCountRef.current = 0;
          setH264HasFrame(true);
        }
      } else {
        setActualFps(webpFrameCountRef.current);
        webpFrameCountRef.current = 0;
      }
    }, 1000);
    return () => window.clearInterval(t);
  }, [connected]);

  const handleModeChange = (nextMode: StreamMode) => {
    if (nextMode === mode) return;
    if (localRecorder.recording) {
      localRecorder.stop();
      message.info('切换画面模式前已自动保存当前本地录屏');
    }
    setProjFallbackMsg('');
    setErr('');
    modeRef.current = nextMode;
    setMode(nextMode);
    setActualFps(0);

    const ws = wsRef.current;
    if (!ws || ws.readyState !== WebSocket.OPEN) return;

    if (nextMode === 'h264') {
      pendingH264FramesRef.current = [];
      lastH264ConfigRef.current = null;
      h264ErrorCountRef.current = 0;
      setH264HasFrame(false);
      setH264CanvasKey((k) => k + 1);
      sendRawJson(ws, { type: 'acc_session_stop', payload: {} });
      sendRawJson(ws, {
        type: 'proj_session_start',
        payload: {
          maxWidth: projMaxWidthRef.current,
          maxFps: projMaxFpsRef.current,
          bitrate: projBitrateMbpsRef.current * 1_000_000,
          autoConfirm: true,
        },
      });
    } else {
      disposeH264Decoder();
      setH264CanvasKey((k) => k + 1);
      webpFrameCountRef.current = 0;
      sendRawJson(ws, { type: 'proj_session_stop', payload: {} });
      sendRawJson(ws, {
        type: 'acc_session_start',
        payload: {
          fps: fpsSettingRef.current,
          quality: qualitySettingRef.current,
          maxWidth: 720,
        },
      });
    }
  };

  const applyH264Params = (nextWidth: number, nextFps: number, nextBitrateMbps: number) => {
    setProjMaxWidth(nextWidth);
    setProjMaxFps(nextFps);
    setProjBitrateMbps(nextBitrateMbps);
    projMaxWidthRef.current = nextWidth;
    projMaxFpsRef.current = nextFps;
    projBitrateMbpsRef.current = nextBitrateMbps;

    if (connected && modeRef.current === 'h264') {
      sendRawJson(wsRef.current, {
        type: 'proj_session_start',
        payload: {
          maxWidth: nextWidth,
          maxFps: nextFps,
          bitrate: nextBitrateMbps * 1_000_000,
          autoConfirm: true,
        },
      });
    }
  };

  const handleStartPhoneRecord = async (seconds: number) => {
    setPhoneRecBusy(true);
    try {
      const rec = await startDeviceRecording(deviceId, {
        durationSec: seconds,
        maxWidth: projMaxWidth,
        maxFps: Math.min(projMaxFps, 30),
        bitrateKbps: projBitrateMbps * 1000,
        triggerSource: 'console',
      });
      setPhoneRecord({
        recordingUid: rec.recordingUid,
        status: rec.status || 'pending',
        durationSec: rec.durationSec || 0,
        targetDurationSec: rec.targetDurationSec || seconds,
      });
      message.success(`已发起手机后台原生录屏（目标 ${seconds} 秒），关掉控制台仍可持续录制`);
    } finally {
      setPhoneRecBusy(false);
    }
  };

  const handleStopPhoneRecord = async () => {
    setPhoneRecBusy(true);
    try {
      await stopDeviceRecording(deviceId, phoneRecord?.recordingUid);
      message.success('已发送提前停止指令，手机封装完成后将自动回传 MP4');
    } finally {
      setPhoneRecBusy(false);
    }
  };

  const phoneRecordMenu: MenuProps = useMemo(
    () => ({
      items: PHONE_RECORD_DURATION_ITEMS.map((it) => ({
        key: it.key,
        label: it.label,
      })),
      onClick: ({ key }) => {
        const found = PHONE_RECORD_DURATION_ITEMS.find((x) => x.key === key);
        if (found) {
          handleStartPhoneRecord(found.seconds);
        }
      },
    }),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [deviceId, projMaxWidth, projMaxFps, projBitrateMbps],
  );

  // 计算画布像素级贴合尺寸（确保坐标映射与红框叠加在 WebP 与 H.264 下 100% 精确一致）
  const aspectDims = useMemo(() => {
    if (mode === 'h264' && videoSize.w > 0 && videoSize.h > 0) {
      return videoSize;
    }
    if (mode === 'webp' && webpSize.w > 0 && webpSize.h > 0) {
      return webpSize;
    }
    return screenSize.w > 0 && screenSize.h > 0 ? screenSize : { w: 1080, h: 2400 };
  }, [mode, videoSize, webpSize, screenSize]);

  const fittedBox = useMemo(() => {
    if (stageBounds.w <= 0 || stageBounds.h <= 0 || aspectDims.w <= 0 || aspectDims.h <= 0) {
      return null;
    }
    const scale = Math.min(stageBounds.w / aspectDims.w, stageBounds.h / aspectDims.h);
    return {
      width: Math.max(1, Math.floor(aspectDims.w * scale)),
      height: Math.max(1, Math.floor(aspectDims.h * scale)),
    };
  }, [stageBounds, aspectDims]);

  const selectedBounds = useMemo(
    () => (selectedNode ? normalizeBounds(selectedNode.bounds) : null),
    [selectedNode],
  );

  const toDeviceCoords = (e: React.MouseEvent<HTMLDivElement>) => {
    const vp = viewportRef.current;
    if (!vp) return null;
    const rect = vp.getBoundingClientRect();
    if (!rect.width || !rect.height) return null;
    return {
      x: Math.max(
        0,
        Math.min(screenSize.w, Math.round(((e.clientX - rect.left) / rect.width) * screenSize.w)),
      ),
      y: Math.max(
        0,
        Math.min(screenSize.h, Math.round(((e.clientY - rect.top) / rect.height) * screenSize.h)),
      ),
    };
  };

  const handleMouseDown = (e: React.MouseEvent<HTMLDivElement>) => {
    if (e.button !== 0 || !connected) return;
    viewportRef.current?.focus({ preventScroll: true });
    const pt = toDeviceCoords(e);
    if (!pt) return;
    dragStartRef.current = { ...pt, time: Date.now() };
  };

  const handleMouseUp = (e: React.MouseEvent<HTMLDivElement>) => {
    const start = dragStartRef.current;
    dragStartRef.current = null;
    if (!start || !connected) return;
    const end = toDeviceCoords(e);
    if (!end) return;

    const dx = Math.abs(end.x - start.x);
    const dy = Math.abs(end.y - start.y);
    const duration = Math.max(80, Math.min(2000, Date.now() - start.time));

    if (dx < 16 && dy < 16) {
      if (duration >= 550) {
        sendAction({
          type: 'acc_cmd',
          payload: { action: 'long_press', x: end.x, y: end.y, durationMs: duration },
        });
      } else {
        sendAction({ type: 'acc_cmd', payload: { action: 'tap', x: end.x, y: end.y } });
      }
    } else {
      sendAction({
        type: 'acc_cmd',
        payload: {
          action: 'swipe',
          x: start.x,
          y: start.y,
          x2: end.x,
          y2: end.y,
          durationMs: Math.max(150, Math.min(800, duration)),
        },
      });
    }
  };

  const nodeMapRef = useRef<Map<string, UiNode>>(new Map());
  const buildTreeData = (root: UiNode | null): DataNode[] => {
    nodeMapRef.current.clear();
    if (!root) return [];
    let counter = 0;
    const convert = (node: UiNode): DataNode => {
      const key = `n_${counter++}`;
      nodeMapRef.current.set(key, node);
      const shortClass = (node.className || 'View').split('.').pop();
      const label = node.text || node.contentDesc || node.viewId || shortClass;
      return {
        key,
        title: (
          <Space size={4} style={{ fontSize: 12 }}>
            <span style={{ color: '#0284c7' }}>{shortClass}</span>
            {label && label !== shortClass && (
              <Typography.Text ellipsis style={{ maxWidth: 180 }}>
                “{label}”
              </Typography.Text>
            )}
            {node.clickable && (
              <Tag color="green" style={{ fontSize: 10, lineHeight: '14px' }}>
                可点
              </Tag>
            )}
          </Space>
        ),
        children: (node.children || []).map(convert),
      };
    };
    return [convert(root)];
  };

  const treeData = buildTreeData(uiTree);

  const clickSelectedNode = () => {
    if (!selectedNode) return;
    const b = normalizeBounds(selectedNode.bounds);
    if (!b) return;
    const cx = Math.round((b[0] + b[2]) / 2);
    const cy = Math.round((b[1] + b[3]) / 2);
    sendAction({
      type: 'acc_cmd',
      payload: { action: 'tap', x: cx, y: cy, nodeId: selectedNode.viewId || selectedNode.id },
    });
    message.success(`已点击控件中心 (${cx}, ${cy})`);
  };

  const sendTextInput = () => {
    if (!inputText) return;
    sendAction({
      type: 'acc_cmd',
      payload: {
        action: 'input_text',
        text: inputText,
        mode: inputMode,
        autoSend,
        nodeId: selectedNode?.viewId || selectedNode?.id,
      },
    });
    setInputText('');
  };

  const resolveOutgoingClipText = async (): Promise<string | null> => {
    if (inputText) return inputText;
    try {
      if (navigator.clipboard?.readText) {
        const clip = await navigator.clipboard.readText();
        if (clip) return clip;
      }
    } catch {
      // ignore permission denial
    }
    message.warning('请先在上方输入框键入内容，或授予浏览器剪贴板读取权限');
    return null;
  };

  const handleReadPhoneClipboard = () => {
    if (!connected) return;
    setReadingPhoneClip(true);
    if (clipReadTimerRef.current !== null) {
      window.clearTimeout(clipReadTimerRef.current);
    }
    clipReadTimerRef.current = window.setTimeout(() => {
      setReadingPhoneClip(false);
      clipReadTimerRef.current = null;
    }, 4500);
    sendAction({ type: 'acc_cmd', payload: { action: 'clipboard_get' } });
  };

  const handleWritePhoneClipboard = async (autoPaste: boolean) => {
    if (!connected) return;
    const text = await resolveOutgoingClipText();
    if (!text) return;
    sendAction({
      type: 'acc_cmd',
      payload: {
        action: 'clipboard_set',
        text,
        sensitive: clipSensitive,
        autoPaste,
      },
    });
    if (inputText) {
      setInputText('');
    }
  };

  const handleStagePaste = (e: React.ClipboardEvent<HTMLDivElement>) => {
    if (!connected) return;
    const pasted = e.clipboardData?.getData('text/plain');
    if (!pasted) return;
    e.preventDefault();
    sendAction({
      type: 'acc_cmd',
      payload: {
        action: 'input_text',
        text: pasted,
        mode: inputMode,
        autoSend: false,
        nodeId: selectedNode?.viewId || selectedNode?.id,
      },
    });
    message.info(
      `已通过「${inputMode === 'humanized' ? '拟人防风控' : '极速上屏'}」粘贴 ${pasted.length} 字到手机`,
    );
  };

  const handleOpenImeGuide = () => {
    const action = imeState.enabled && !imeState.active ? 'show_ime_picker' : 'open_ime_settings';
    sendAction({ type: 'acc_cmd', payload: { action } });
    message.info(
      action === 'show_ime_picker'
        ? '已通知手机弹出输入法切换器，请选择「PhoneManager 远控输入法」'
        : '已通知手机打开系统输入法管理页，请开启「PhoneManager 远控输入法」',
    );
  };

  const handleStartLocalRecord = useCallback(() => {
    if (mode === 'h264' && !h264HasFrame) {
      message.warning('正在等待高清 H.264 首帧画面，请稍候片刻再开始本地录屏');
      return;
    }
    if (mode === 'webp' && webpSize.w <= 0) {
      message.warning('正在等待截屏首帧画面，请稍候片刻再开始本地录屏');
      return;
    }
    localRecorder.start();
  }, [mode, h264HasFrame, webpSize.w, localRecorder]);

  const fullscreenActions: FullscreenToolbarAction[] = useMemo(() => {
    const base: FullscreenToolbarAction[] = [
      {
        key: 'back',
        label: '返回',
        tooltip: '返回（画布内右键也可返回）',
        icon: <RollbackOutlined />,
        disabled: !connected,
        onClick: () =>
          sendAction({ type: 'acc_cmd', payload: { action: 'global', globalAction: 'back' } }),
      },
      {
        key: 'home',
        label: '桌面',
        icon: <HomeOutlined />,
        disabled: !connected,
        onClick: () =>
          sendAction({ type: 'acc_cmd', payload: { action: 'global', globalAction: 'home' } }),
      },
      {
        key: 'recents',
        label: '多任务',
        icon: <AppstoreOutlined />,
        disabled: !connected,
        onClick: () =>
          sendAction({ type: 'acc_cmd', payload: { action: 'global', globalAction: 'recents' } }),
      },
      {
        key: 'notifications',
        label: '通知栏',
        icon: <BellOutlined />,
        disabled: !connected,
        onClick: () =>
          sendAction({
            type: 'acc_cmd',
            payload: { action: 'global', globalAction: 'notifications' },
          }),
      },
      {
        key: 'lock_screen',
        label: '锁屏',
        icon: <LockOutlined />,
        disabled: !connected,
        onClick: () =>
          sendAction({
            type: 'acc_cmd',
            payload: { action: 'global', globalAction: 'lock_screen' },
          }),
      },
    ];
    if (mode === 'h264') {
      base.push({
        key: 'refresh_idr',
        label: '刷新关键帧',
        tooltip: '画面花屏或弱网卡顿时，立即请求手机补发 H.264 关键帧',
        icon: <ReloadOutlined />,
        disabled: !connected,
        onClick: () => {
          sendRawJson(wsRef.current, { type: 'proj_request_idr', payload: {} });
          message.info('已请求手机端补发关键帧');
        },
      });
    }
    return base;
  }, [connected, mode, sendAction, sendRawJson]);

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

  const phoneRecActive =
    phoneRecord?.status === 'pending' || phoneRecord?.status === 'recording';
  const phoneRecUploading = phoneRecord?.status === 'uploading';

  return (
    <div>
      {/* 顶栏：画质引擎切换（WebP ⇄ H.264 30fps）+ 双模录屏控制 */}
      <div
        style={{
          background: '#f8fafc',
          border: '1px solid #e2e8f0',
          borderRadius: 10,
          padding: '8px 12px',
          marginBottom: 10,
          display: 'flex',
          flexWrap: 'wrap',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: 8,
        }}
      >
        <Space wrap size={8}>
          <Segmented
            size="small"
            value={mode}
            onChange={(val) => handleModeChange(val as StreamMode)}
            options={[
              { label: '省流截屏 (WebP)', value: 'webp' },
              { label: '高清投屏 (H.264 30fps)', value: 'h264' },
            ]}
          />

          {mode === 'webp' ? (
            <>
              <Select
                size="small"
                style={{ width: 102 }}
                value={fpsSetting}
                onChange={(v) => {
                  setFpsSetting(v);
                  fpsSettingRef.current = v;
                  if (connected) {
                    sendAction({
                      type: 'acc_cmd',
                      payload: {
                        action: 'stream_config',
                        fps: v,
                        quality: qualitySetting,
                        maxWidth: 720,
                      },
                    });
                  }
                }}
                options={[
                  { label: '2 FPS 省流', value: 2 },
                  { label: '4 FPS 均衡', value: 4 },
                  { label: '8 FPS 流畅', value: 8 },
                  { label: '12 FPS 高刷', value: 12 },
                ]}
              />

              <Select
                size="small"
                style={{ width: 94 }}
                value={qualitySetting}
                onChange={(v) => {
                  setQualitySetting(v);
                  qualitySettingRef.current = v;
                  if (connected) {
                    sendAction({
                      type: 'acc_cmd',
                      payload: {
                        action: 'stream_config',
                        fps: fpsSetting,
                        quality: v,
                        maxWidth: 720,
                      },
                    });
                  }
                }}
                options={[
                  { label: '画质 45%', value: 45 },
                  { label: '画质 65%', value: 65 },
                  { label: '画质 85%', value: 85 },
                ]}
              />
            </>
          ) : (
            <>
              <Select
                size="small"
                style={{ width: 82 }}
                value={projMaxWidth}
                onChange={(v) => applyH264Params(v, projMaxFps, projBitrateMbps)}
                options={[
                  { label: '540p', value: 540 },
                  { label: '720p', value: 720 },
                  { label: '1080p', value: 1080 },
                ]}
              />
              <Select
                size="small"
                style={{ width: 84 }}
                value={projMaxFps}
                onChange={(v) => applyH264Params(projMaxWidth, v, projBitrateMbps)}
                options={[
                  { label: '20 fps', value: 20 },
                  { label: '30 fps', value: 30 },
                ]}
              />
              <Select
                size="small"
                style={{ width: 88 }}
                value={projBitrateMbps}
                onChange={(v) => applyH264Params(projMaxWidth, projMaxFps, v)}
                options={[
                  { label: '1 Mbps', value: 1 },
                  { label: '2 Mbps', value: 2 },
                  { label: '4 Mbps', value: 4 },
                ]}
              />
            </>
          )}
        </Space>

        {/* 右侧：前端画布即看即录 + 手机端原生后台录屏 + 全屏显示 */}
        <Space wrap size={8}>
          <Tooltip title={isFullscreen ? '退出全屏 (Esc)' : '全屏沉浸式操控'}>
            <Button
              size="small"
              aria-label={isFullscreen ? '退出全屏' : '全屏显示'}
              icon={isFullscreen ? <FullscreenExitOutlined /> : <FullscreenOutlined />}
              onClick={() => void toggleFullscreen()}
            >
              {isFullscreen ? '退出全屏' : '全屏显示'}
            </Button>
          </Tooltip>
          {localRecorder.recording ? (
            <Tooltip
              title={`正在录制本地画布（${formatBytes(localRecorder.bytesRecorded)} · .${localRecorder.fileExt}），点击停止并自动下载`}
            >
              <Button
                size="small"
                type="primary"
                danger
                icon={<StopOutlined />}
                onClick={() => localRecorder.stop()}
                style={{ display: 'inline-flex', alignItems: 'center', gap: 5 }}
              >
                <span className="pm-rec-dot" style={{ width: 6, height: 6, background: '#fff' }} />
                <span>停止本地录屏 {formatRecordDuration(localRecorder.durationSec)}</span>
              </Button>
            </Tooltip>
          ) : (
            <Tooltip
              title={
                !connected
                  ? '请先连接会话后再开启浏览器本地录屏'
                  : localRecorder.supported
                  ? `在浏览器端录制当前画面并直存本地电脑（.${localRecorder.fileExt}），零服务端磁盘占用`
                  : '当前浏览器不支持 MediaRecorder 画布录屏'
              }
            >
              <Button
                size="small"
                icon={<VideoCameraOutlined />}
                disabled={!connected || !localRecorder.supported}
                onClick={handleStartLocalRecord}
              >
                本地录屏
              </Button>
            </Tooltip>
          )}

          {canPhoneRecord && (
            <>
              {phoneRecActive ? (
                <Space size={6} wrap>
                  <Tag
                    color="error"
                    style={{
                      marginInlineEnd: 0,
                      display: 'inline-flex',
                      alignItems: 'center',
                      gap: 5,
                    }}
                  >
                    <span className="pm-rec-dot" style={{ width: 6, height: 6 }} />
                    <span>
                      {phoneRecord?.status === 'pending'
                        ? '后台录屏启动中...'
                        : `后台录屏中 ${formatRecordDuration(phoneRecord?.durationSec || 0)}${
                            phoneRecord?.targetDurationSec
                              ? ` / ${formatRecordDuration(phoneRecord.targetDurationSec)}`
                              : ''
                          }`}
                    </span>
                  </Tag>
                  <Button
                    size="small"
                    danger
                    icon={<StopOutlined />}
                    loading={phoneRecBusy}
                    onClick={handleStopPhoneRecord}
                  >
                    提前停止并回传
                  </Button>
                </Space>
              ) : phoneRecUploading ? (
                <Tag
                  icon={<CloudUploadOutlined />}
                  color="processing"
                  style={{ marginInlineEnd: 0 }}
                >
                  手机 MP4 回传中...
                </Tag>
              ) : (
                <Space size={6}>
                  {phoneRecord?.status === 'ready' && (
                    <Tooltip title="可在「设备详情 -> 远程录屏档案」Tab 在线播放或下载 MP4">
                      <Tag color="success" style={{ marginInlineEnd: 0 }}>
                        后台录屏已就绪
                      </Tag>
                    </Tooltip>
                  )}
                  {phoneRecord?.status === 'failed' && (
                    <Tooltip title={phoneRecord.error || '上次后台录屏失败'}>
                      <Tag color="warning" style={{ marginInlineEnd: 0 }}>
                        上次录屏失败
                      </Tag>
                    </Tooltip>
                  )}
                  <Dropdown menu={phoneRecordMenu} trigger={['click']} disabled={phoneRecBusy}>
                    <Button size="small" loading={phoneRecBusy} icon={<VideoCameraOutlined />}>
                      手机后台录屏 <DownOutlined />
                    </Button>
                  </Dropdown>
                </Space>
              )}
            </>
          )}
        </Space>
      </div>

      {projFallbackMsg && (
        <Alert
          type="warning"
          showIcon
          closable
          style={{ marginBottom: 10 }}
          message="高清投屏状态提示"
          description={projFallbackMsg}
          onClose={() => setProjFallbackMsg('')}
        />
      )}

      {err && (
        <Alert
          type="error"
          showIcon
          closable
          style={{ marginBottom: 10 }}
          message="无障碍远控连接提示"
          description={err}
          onClose={() => setErr('')}
        />
      )}

      {/* >=960px 左右双栏一屏同显；<960px 自动上下堆叠 */}
      <div
        style={{
          display: 'flex',
          flexDirection: isNarrowScreen ? 'column' : 'row',
          gap: 12,
          alignItems: 'stretch',
        }}
      >
        {/* 左侧：竖屏手机实时交互画布舞台 */}
        <div
          ref={stageRef}
          className={stageClassName}
          style={{
            flex: isNarrowScreen ? 'none' : '1 1 44%',
            minWidth: 0,
            height: isFullscreen ? '100dvh' : stageHeight,
            padding: isFullscreen ? 0 : '10px 10px 8px',
            flexDirection: 'column',
            justifyContent: 'space-between',
          }}
        >
          {/* 顶部紧凑状态条（全屏态隐藏以释放空间，由悬浮控制条接管） */}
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
            <Space size={5}>
              <Badge status={connected ? 'success' : connecting ? 'processing' : 'default'} />
              <span style={{ color: '#cbd5e1', fontSize: 11.5 }}>
                {connected
                  ? mode === 'h264'
                    ? '免 ADB 高清 H.264 实时流'
                    : '无障碍省流 WebP 画面'
                  : connecting
                  ? '正在建立会话...'
                  : '静默零开销态'}
              </span>
            </Space>
            <Space size={4} wrap>
              {connected && (
                <>
                  <Tag
                    color="green"
                    style={{ marginInlineEnd: 0, fontSize: 11, lineHeight: '18px' }}
                  >
                    {actualFps} fps
                  </Tag>
                  <Tag
                    color="blue"
                    style={{ marginInlineEnd: 0, fontSize: 11, lineHeight: '18px' }}
                  >
                    {screenSize.w}×{screenSize.h}
                  </Tag>
                  {mode === 'h264' && h264DecoderName && (
                    <Tag
                      color="purple"
                      style={{ marginInlineEnd: 0, fontSize: 11, lineHeight: '18px' }}
                    >
                      {h264DecoderName}
                    </Tag>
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

          {/* 中央实时画布（底层视频画布与上层透明 SVG 红框叠层，杜绝 WebGL/2D 上下文冲突） */}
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
              position: 'relative',
            }}
          >
            {!connected ? (
              <div style={{ color: '#94a3b8', textAlign: 'center', padding: '16px 20px' }}>
                <SettingOutlined style={{ fontSize: 32, marginBottom: 10 }} />
                <div style={{ fontSize: 13, color: '#e2e8f0', marginBottom: 6 }}>
                  {mode === 'h264'
                    ? '免 ADB 原生高清投屏（MediaProjection H.264 30fps）'
                    : '免 ADB 无障碍看屏与触控（省流 WebP / Android 11+ 免弹窗）'}
                </div>
                <div style={{ fontSize: 11.5, marginBottom: 14 }}>
                  支持左键单击、长按(&gt;0.5s)、拖拽滑动，以及右侧 UI 控件树精准点击
                </div>
                <Button
                  type="primary"
                  icon={<PlayCircleOutlined />}
                  loading={connecting}
                  onClick={connect}
                >
                  {mode === 'h264' ? '启动高清 H.264 投屏' : '连接无障碍远程桌面'}
                </Button>
              </div>
            ) : (
              <div
                ref={viewportRef}
                tabIndex={0}
                onMouseDown={handleMouseDown}
                onMouseUp={handleMouseUp}
                onPaste={handleStagePaste}
                onKeyDown={(e) => {
                  if (isFullscreen && e.key === 'Escape') {
                    e.preventDefault();
                    e.stopPropagation();
                    void exitFullscreen();
                  }
                }}
                onContextMenu={(e) => {
                  e.preventDefault();
                  sendAction({
                    type: 'acc_cmd',
                    payload: { action: 'global', globalAction: 'back' },
                  });
                }}
                style={{
                  position: 'relative',
                  width: fittedBox ? fittedBox.width : '100%',
                  height: fittedBox ? fittedBox.height : '100%',
                  cursor: 'crosshair',
                  borderRadius: isFullscreen ? 0 : 6,
                  overflow: 'hidden',
                  userSelect: 'none',
                  outline: 'none',
                  background: '#050811',
                }}
              >
                {mode === 'webp' ? (
                  <canvas
                    key="webp-2d-canvas"
                    ref={webpCanvasRef}
                    style={{
                      width: '100%',
                      height: '100%',
                      display: 'block',
                      objectFit: 'contain',
                    }}
                  />
                ) : (
                  <>
                    <canvas
                      key={`h264-canvas-${h264CanvasKey}`}
                      ref={h264CanvasRef}
                      style={{
                        width: '100%',
                        height: '100%',
                        display: 'block',
                        objectFit: 'contain',
                      }}
                    />
                    {!h264HasFrame && (
                      <div
                        style={{
                          position: 'absolute',
                          inset: 0,
                          display: 'flex',
                          flexDirection: 'column',
                          alignItems: 'center',
                          justifyContent: 'center',
                          background: 'rgba(5, 8, 17, 0.72)',
                          color: '#cbd5e1',
                          gap: 8,
                          padding: 16,
                          textAlign: 'center',
                          pointerEvents: 'none',
                        }}
                      >
                        <SyncOutlined spin style={{ fontSize: 24, color: '#38bdf8' }} />
                        <div style={{ fontSize: 12.5 }}>正在唤醒手机并初始化 H.264 高清流...</div>
                        <div style={{ fontSize: 11, color: '#94a3b8' }}>
                          若手机未预授权，无障碍将在 15 秒受控窗口内自动确认；未获权将自动回退 WebP
                        </div>
                      </div>
                    )}
                  </>
                )}

                {/* 上层透明 SVG 控件树红框高亮层（WebP 与 H.264 共享，绝不触碰底层画布上下文） */}
                {showOverlay && selectedBounds && screenSize.w > 0 && screenSize.h > 0 && (
                  <svg
                    viewBox={`0 0 ${screenSize.w} ${screenSize.h}`}
                    preserveAspectRatio="none"
                    style={{
                      position: 'absolute',
                      inset: 0,
                      width: '100%',
                      height: '100%',
                      pointerEvents: 'none',
                    }}
                  >
                    <rect
                      x={selectedBounds[0]}
                      y={selectedBounds[1]}
                      width={Math.max(1, selectedBounds[2] - selectedBounds[0])}
                      height={Math.max(1, selectedBounds[3] - selectedBounds[1])}
                      fill="rgba(239, 68, 68, 0.16)"
                      stroke="#ef4444"
                      strokeWidth={Math.max(4, screenSize.w / 180)}
                    />
                  </svg>
                )}
              </div>
            )}
          </div>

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
            左键单击 / 长按(&gt;0.5s) / 拖拽滑动 · 右键返回 · 聚焦画布 Ctrl+V 直接粘贴
          </div>

          {isFullscreen && (
            <FullscreenStageToolbar
              channelLabel={
                connected
                  ? mode === 'h264'
                    ? '免 ADB H.264'
                    : '无障碍 WebP'
                  : connecting
                  ? '正在建立会话...'
                  : '无障碍待机'
              }
              status={connected ? 'success' : connecting ? 'processing' : 'default'}
              resolution={connected ? `${screenSize.w}×${screenSize.h}` : undefined}
              fps={connected ? actualFps : undefined}
              decoderName={connected && mode === 'h264' && h264DecoderName ? h264DecoderName : undefined}
              actions={fullscreenActions}
              recorder={{
                supported: localRecorder.supported,
                recording: localRecorder.recording,
                durationSec: localRecorder.durationSec,
                bytesRecorded: localRecorder.bytesRecorded,
                fileExt: localRecorder.fileExt,
                disabled: !connected,
                disabledReason: !connected ? '请先连接会话后再开启浏览器本地录屏' : undefined,
                onStart: handleStartLocalRecord,
                onStop: () => {
                  localRecorder.stop();
                },
              }}
              onExitFullscreen={() => {
                void exitFullscreen();
              }}
              getPopupContainer={getPopupContainer}
            />
          )}
        </div>

        {/* 右侧：操控面板 + UI 控件树工作台 */}
        <div
          style={{
            flex: isNarrowScreen ? 'none' : '1 1 56%',
            minWidth: 0,
            height: isNarrowScreen ? 'auto' : stageHeight,
            display: 'flex',
            flexDirection: 'column',
            gap: 10,
          }}
        >
          {/* 上半区：会话开关 + 物理导航键 + 快捷文本 */}
          <div
            style={{
              border: '1px solid #e2e8f0',
              borderRadius: 10,
              padding: '10px 12px',
              background: '#ffffff',
              flexShrink: 0,
              display: 'flex',
              flexDirection: 'column',
              gap: 8,
            }}
          >
            <Space wrap size={6} style={{ width: '100%', justifyContent: 'space-between' }}>
              <Space wrap size={6}>
                {!connected ? (
                  <Button
                    size="small"
                    type="primary"
                    icon={<PlayCircleOutlined />}
                    loading={connecting}
                    onClick={connect}
                  >
                    连接会话
                  </Button>
                ) : (
                  <Tooltip title="断开后手机端立即释放投屏/截屏服务恢复零开销静默态">
                    <Button size="small" danger icon={<DisconnectOutlined />} onClick={disconnect}>
                      断开会话
                    </Button>
                  </Tooltip>
                )}

                {connected && mode === 'h264' && (
                  <Tooltip title="画面花屏或弱网卡顿时，立即请求手机补发 H.264 关键帧">
                    <Button
                      size="small"
                      icon={<ReloadOutlined />}
                      onClick={() => {
                        sendRawJson(wsRef.current, { type: 'proj_request_idr', payload: {} });
                        message.info('已请求手机端补发关键帧');
                      }}
                    >
                      刷新关键帧
                    </Button>
                  </Tooltip>
                )}
              </Space>

              <Space wrap size={6}>
                {connected &&
                  (imeState.active ? (
                    <Tooltip title="防风控远控输入法已激活：远控键盘 0 遮挡、拟人分段上屏、Android 10-15 剪贴板直通">
                      <Tag color="success" icon={<KeyOutlined />} style={{ marginInlineEnd: 0 }}>
                        IME 防风控已激活
                      </Tag>
                    </Tooltip>
                  ) : imeState.autoSwitch ? (
                    <Tooltip title="已授权 WRITE_SECURE_SETTINGS，输入或读取剪贴板时将自动无感切入防风控输入法，断开后自动恢复原键盘">
                      <Tag color="cyan" icon={<KeyOutlined />} style={{ marginInlineEnd: 0 }}>
                        IME 自动切换就绪
                      </Tag>
                    </Tooltip>
                  ) : (
                    <Space size={4}>
                      <Tooltip title="未启用或未切换为防风控输入法，将自动降级为无障碍粘贴/写入回退模式">
                        <Tag color="warning" style={{ marginInlineEnd: 0 }}>
                          无障碍回退
                        </Tag>
                      </Tooltip>
                      <Button
                        size="small"
                        type="link"
                        style={{ padding: '0 4px', height: 22, fontSize: 12 }}
                        onClick={handleOpenImeGuide}
                      >
                        {imeState.enabled ? '切换输入法' : '开启输入法'}
                      </Button>
                    </Space>
                  ))}
                <Button
                  size="small"
                  icon={<WifiOutlined />}
                  disabled={!connected}
                  onClick={() => {
                    sendAction({ type: 'acc_cmd', payload: { action: 'open_wireless_debug' } });
                    message.info('已通知手机打开「开发者选项 / 无线调试」设置页');
                  }}
                >
                  无线调试设置
                </Button>
              </Space>
            </Space>

            {/* 物理导航与系统动作键 */}
            <div
              style={{
                display: 'grid',
                gridTemplateColumns: 'repeat(auto-fit, minmax(74px, 1fr))',
                gap: 6,
              }}
            >
              <Button
                size="small"
                icon={<RollbackOutlined />}
                disabled={!connected}
                onClick={() =>
                  sendAction({ type: 'acc_cmd', payload: { action: 'global', globalAction: 'back' } })
                }
              >
                返回
              </Button>
              <Button
                size="small"
                icon={<HomeOutlined />}
                disabled={!connected}
                onClick={() =>
                  sendAction({ type: 'acc_cmd', payload: { action: 'global', globalAction: 'home' } })
                }
              >
                桌面
              </Button>
              <Button
                size="small"
                icon={<AppstoreOutlined />}
                disabled={!connected}
                onClick={() =>
                  sendAction({
                    type: 'acc_cmd',
                    payload: { action: 'global', globalAction: 'recents' },
                  })
                }
              >
                多任务
              </Button>
              <Button
                size="small"
                icon={<BellOutlined />}
                disabled={!connected}
                onClick={() =>
                  sendAction({
                    type: 'acc_cmd',
                    payload: { action: 'global', globalAction: 'notifications' },
                  })
                }
              >
                通知
              </Button>
              <Button
                size="small"
                icon={<LockOutlined />}
                disabled={!connected}
                onClick={() =>
                  sendAction({
                    type: 'acc_cmd',
                    payload: { action: 'global', globalAction: 'lock_screen' },
                  })
                }
              >
                锁屏
              </Button>
            </div>

            {/* 防风控输入法与快速剪贴板工作区 */}
            <div
              style={{
                borderTop: '1px solid #f1f5f9',
                paddingTop: 8,
                display: 'flex',
                flexDirection: 'column',
                gap: 6,
              }}
            >
              <div
                style={{
                  display: 'flex',
                  flexWrap: 'wrap',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  gap: 6,
                }}
              >
                <Space size={6} wrap>
                  <Segmented
                    size="small"
                    value={inputMode}
                    onChange={(v) => setInputMode(v as InputMode)}
                    options={[
                      { label: '拟人防风控', value: 'humanized' },
                      { label: '极速上屏', value: 'instant' },
                    ]}
                  />
                  <Tooltip title="文本发送完毕后自动触发输入框回车 / 发送 / 搜索动作">
                    <Space size={4}>
                      <Switch size="small" checked={autoSend} onChange={setAutoSend} />
                      <span style={{ fontSize: 11.5, color: '#475569' }}>自动发送</span>
                    </Space>
                  </Tooltip>
                </Space>

                <Space size={4} wrap>
                  {inputFeedback && (
                    <Tag
                      color={inputFeedback.ok ? 'success' : 'error'}
                      style={{ marginInlineEnd: 0, fontSize: 11, lineHeight: '18px' }}
                    >
                      {inputFeedback.ok ? '✓ ' : '✕ '}
                      {inputFeedback.label}
                      {inputFeedback.autoSent ? '·已发送' : ''}
                    </Tag>
                  )}
                  <Tooltip title="触发手机输入框回车 / 发送动作">
                    <Button
                      size="small"
                      icon={<EnterOutlined />}
                      disabled={!connected}
                      onClick={() =>
                        sendAction({ type: 'acc_cmd', payload: { action: 'editor_action' } })
                      }
                    >
                      回车
                    </Button>
                  </Tooltip>
                  <Tooltip title="发送退格键删除一字">
                    <Button
                      size="small"
                      aria-label="退格"
                      icon={<DeleteOutlined />}
                      disabled={!connected}
                      onClick={() =>
                        sendAction({ type: 'acc_cmd', payload: { action: 'backspace' } })
                      }
                    >
                      退格
                    </Button>
                  </Tooltip>
                  <Tooltip title="清空当前焦点输入框文本">
                    <Button
                      size="small"
                      aria-label="清空输入框"
                      icon={<ClearOutlined />}
                      disabled={!connected}
                      onClick={() =>
                        sendAction({ type: 'acc_cmd', payload: { action: 'clear_text' } })
                      }
                    >
                      清空
                    </Button>
                  </Tooltip>
                </Space>
              </div>

              <Space.Compact style={{ width: '100%' }}>
                <Input
                  size="small"
                  placeholder={
                    inputMode === 'humanized'
                      ? '输入文本（拟人候选防风控上屏，聚焦左侧画面可 Ctrl+V 粘贴）...'
                      : '输入文本（极速立即上屏，聚焦左侧画面可 Ctrl+V 粘贴）...'
                  }
                  value={inputText}
                  onChange={(e) => setInputText(e.target.value)}
                  onPressEnter={sendTextInput}
                  disabled={!connected}
                />
                <Button
                  size="small"
                  type="primary"
                  icon={<SendOutlined />}
                  disabled={!connected || !inputText}
                  onClick={sendTextInput}
                >
                  发送文本
                </Button>
              </Space.Compact>

              {/* 快速剪贴板双向工作栏 */}
              <div
                style={{
                  display: 'flex',
                  flexWrap: 'wrap',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  gap: 6,
                  background: '#f8fafc',
                  border: '1px solid #e2e8f0',
                  borderRadius: 6,
                  padding: '5px 8px',
                }}
              >
                <Space size={4} wrap>
                  <Button
                    size="small"
                    icon={<CopyOutlined />}
                    loading={readingPhoneClip}
                    disabled={!connected}
                    onClick={handleReadPhoneClipboard}
                  >
                    读取手机剪贴板
                  </Button>
                  <Tooltip title="将上方输入框内容（留空则读取电脑剪贴板）写入手机剪贴板">
                    <Button
                      size="small"
                      icon={<SnippetsOutlined />}
                      disabled={!connected}
                      onClick={() => void handleWritePhoneClipboard(false)}
                    >
                      写入剪贴板
                    </Button>
                  </Tooltip>
                  <Tooltip title="写入手机剪贴板并立即粘贴到当前焦点输入框">
                    <Button
                      size="small"
                      type="primary"
                      ghost
                      icon={<SnippetsOutlined />}
                      disabled={!connected}
                      onClick={() => void handleWritePhoneClipboard(true)}
                    >
                      写入并粘贴
                    </Button>
                  </Tooltip>
                </Space>

                <Tooltip title="Android 13+ 写入手机剪贴板时隐藏底部明文预览浮窗">
                  <Space size={4}>
                    <EyeInvisibleOutlined style={{ color: '#64748b', fontSize: 12 }} />
                    <span style={{ fontSize: 11.5, color: '#475569' }}>隐藏预览</span>
                    <Switch
                      size="small"
                      checked={clipSensitive}
                      onChange={setClipSensitive}
                    />
                  </Space>
                </Tooltip>
              </div>

              {/* 手机剪贴板读取结果 / 远控期实时复制同步横幅 */}
              {phoneClipBanner && (
                <div
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    gap: 8,
                    background:
                      phoneClipBanner.direction === 'changed' ? '#eff6ff' : '#f0fdf4',
                    border: `1px solid ${
                      phoneClipBanner.direction === 'changed' ? '#bfdbfe' : '#bbf7d0'
                    }`,
                    borderRadius: 6,
                    padding: '4px 8px',
                    fontSize: 12,
                    minWidth: 0,
                  }}
                >
                  <div
                    style={{
                      display: 'flex',
                      alignItems: 'center',
                      gap: 6,
                      minWidth: 0,
                      flex: 1,
                    }}
                  >
                    <Tag
                      color={phoneClipBanner.direction === 'changed' ? 'blue' : 'green'}
                      style={{ marginInlineEnd: 0, fontSize: 10.5, flexShrink: 0 }}
                    >
                      {phoneClipBanner.direction === 'changed'
                        ? '手机新复制'
                        : '手机剪贴板'}
                    </Tag>
                    <Tooltip title={phoneClipBanner.text}>
                      <span
                        className="pm-mono"
                        style={{
                          overflow: 'hidden',
                          textOverflow: 'ellipsis',
                          whiteSpace: 'nowrap',
                          minWidth: 0,
                          color: '#0f172a',
                        }}
                      >
                        {phoneClipBanner.text}
                      </span>
                    </Tooltip>
                  </div>
                  <Space size={4} style={{ flexShrink: 0 }}>
                    <Button
                      size="small"
                      type="link"
                      style={{ padding: '0 4px', height: 20, fontSize: 11.5 }}
                      icon={<CopyOutlined />}
                      onClick={() => void copyText(phoneClipBanner.text, '已复制到电脑剪贴板')}
                    >
                      复制
                    </Button>
                    <Button
                      size="small"
                      type="text"
                      style={{ padding: '0 4px', height: 20, fontSize: 11, color: '#64748b' }}
                      onClick={() => setPhoneClipBanner(null)}
                    >
                      收起
                    </Button>
                  </Space>
                </div>
              )}
            </div>
          </div>

          {/* 下半区：UI 控件树 Layout Inspector（自适应占满剩余高度） */}
          <div
            style={{
              flex: 1,
              minHeight: isNarrowScreen ? 300 : 0,
              maxHeight: isNarrowScreen ? 420 : undefined,
              border: '1px solid #e2e8f0',
              borderRadius: 10,
              padding: '10px 12px',
              background: '#ffffff',
              display: 'flex',
              flexDirection: 'column',
            }}
          >
            <div
              style={{
                display: 'flex',
                justifyContent: 'space-between',
                alignItems: 'center',
                flexWrap: 'wrap',
                gap: 8,
                marginBottom: 8,
                flexShrink: 0,
              }}
            >
              <Space size={6}>
                <ApartmentOutlined style={{ color: '#1677ff' }} />
                <b style={{ fontSize: 13 }}>UI 控件树 (Layout Inspector)</b>
              </Space>
              <Space size={8}>
                <span style={{ fontSize: 12, color: '#64748b' }}>红框高亮</span>
                <Switch size="small" checked={showOverlay} onChange={setShowOverlay} />
                <Button
                  size="small"
                  type="primary"
                  icon={<ReloadOutlined />}
                  disabled={!connected}
                  onClick={() => sendAction({ type: 'acc_cmd', payload: { action: 'dump_tree' } })}
                >
                  拉取控件树
                </Button>
              </Space>
            </div>

            {selectedNode && (
              <Alert
                type="info"
                style={{ marginBottom: 8, padding: '6px 10px', flexShrink: 0 }}
                message={
                  <div
                    style={{
                      display: 'flex',
                      justifyContent: 'space-between',
                      alignItems: 'center',
                      flexWrap: 'wrap',
                      gap: 6,
                    }}
                  >
                    <span className="pm-mono" style={{ fontSize: 11.5, overflowWrap: 'anywhere' }}>
                      {selectedNode.viewId || selectedNode.className}
                    </span>
                    <Button size="small" type="primary" onClick={clickSelectedNode}>
                      精准点击
                    </Button>
                  </div>
                }
                description={
                  <div style={{ fontSize: 11.5, overflowWrap: 'anywhere' }}>
                    文本: {selectedNode.text || selectedNode.contentDesc || '-'} · 坐标:{' '}
                    {JSON.stringify(normalizeBounds(selectedNode.bounds))}
                  </div>
                }
              />
            )}

            <div
              style={{
                flex: 1,
                minHeight: 0,
                overflow: 'auto',
                borderTop: '1px solid #f1f5f9',
                paddingTop: 6,
              }}
            >
              {treeData.length > 0 ? (
                <Tree
                  showLine
                  defaultExpandAll
                  treeData={treeData}
                  onSelect={(keys) => {
                    const k = keys[0] as string;
                    setSelectedNode(k ? nodeMapRef.current.get(k) || null : null);
                  }}
                />
              ) : (
                <Empty
                  image={Empty.PRESENTED_IMAGE_SIMPLE}
                  style={{ marginBlock: 28 }}
                  description="连接会话后点击「拉取控件树」检视屏幕 UI 节点并精准操作"
                />
              )}
            </div>
          </div>
        </div>
      </div>
    </div>
  );
};

export default AccessibilityView;
