import { message } from 'antd';
import type React from 'react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';

export type CanvasSource =
  | React.RefObject<HTMLCanvasElement | null>
  | (() => HTMLCanvasElement | null);

export interface CanvasRecorderState {
  supported: boolean;
  recording: boolean;
  durationSec: number;
  bytesRecorded: number;
  mimeType: string;
  fileExt: 'mp4' | 'webm';
  start: () => boolean;
  stop: (options?: { silent?: boolean }) => void;
}

const MIME_CANDIDATES: { mime: string; ext: 'mp4' | 'webm' }[] = [
  { mime: 'video/mp4;codecs=avc1.42E01E', ext: 'mp4' },
  { mime: 'video/mp4;codecs=avc1.42001E', ext: 'mp4' },
  { mime: 'video/mp4', ext: 'mp4' },
  { mime: 'video/webm;codecs=vp9', ext: 'webm' },
  { mime: 'video/webm;codecs=vp8', ext: 'webm' },
  { mime: 'video/webm', ext: 'webm' },
];

function detectPreferredMime(): { mime: string; ext: 'mp4' | 'webm' } {
  if (typeof window === 'undefined' || typeof MediaRecorder === 'undefined') {
    return { mime: '', ext: 'webm' };
  }
  if (typeof MediaRecorder.isTypeSupported === 'function') {
    for (const candidate of MIME_CANDIDATES) {
      try {
        if (MediaRecorder.isTypeSupported(candidate.mime)) {
          return candidate;
        }
      } catch {
        // ignore unsupported probe
      }
    }
  }
  return { mime: '', ext: 'webm' };
}

function sanitizeFilePrefix(raw: string): string {
  const cleaned = (raw || 'phonemanager-recording')
    .trim()
    .replace(/[/\\:*?"<>|\s]+/g, '_')
    .replace(/_+/g, '_')
    .replace(/^_|_$/g, '');
  return cleaned || 'phonemanager-recording';
}

function formatTimestamp(d: Date): string {
  const pad = (n: number) => String(n).padStart(2, '0');
  return (
    `${d.getFullYear()}${pad(d.getMonth() + 1)}${pad(d.getDate())}_` +
    `${pad(d.getHours())}${pad(d.getMinutes())}${pad(d.getSeconds())}`
  );
}

export function formatRecordDuration(seconds: number): string {
  const s = Math.max(0, Math.floor(seconds));
  const m = Math.floor(s / 60);
  const r = s % 60;
  return `${String(m).padStart(2, '0')}:${String(r).padStart(2, '0')}`;
}

/**
 * 通用浏览器画布本地录屏 Hook：
 * 基于 canvas.captureStream(30) + MediaRecorder，优先尝试原生 MP4 (H.264)，
 * 不支持时优雅回退 WebM (VP9 / VP8)。组件卸载或外部主动停止时自动安全封装并下载文件。
 */
export function useCanvasRecorder(
  canvasSource: CanvasSource,
  filePrefix = 'phonemanager-recording',
): CanvasRecorderState {
  const supported = useMemo(() => {
    return (
      typeof window !== 'undefined' &&
      typeof MediaRecorder !== 'undefined' &&
      typeof HTMLCanvasElement !== 'undefined' &&
      typeof HTMLCanvasElement.prototype.captureStream === 'function'
    );
  }, []);

  const preferred = useMemo(() => detectPreferredMime(), []);

  const [recording, setRecording] = useState(false);
  const [durationSec, setDurationSec] = useState(0);
  const [bytesRecorded, setBytesRecorded] = useState(0);
  const [activeMimeType, setActiveMimeType] = useState(preferred.mime);
  const [activeExt, setActiveExt] = useState<'mp4' | 'webm'>(preferred.ext);

  const canvasSourceRef = useRef<CanvasSource>(canvasSource);
  canvasSourceRef.current = canvasSource;

  const filePrefixRef = useRef(filePrefix);
  filePrefixRef.current = filePrefix;

  const mountedRef = useRef(true);
  const recorderRef = useRef<MediaRecorder | null>(null);
  const streamRef = useRef<MediaStream | null>(null);
  const timerRef = useRef<number | null>(null);
  const startTimeRef = useRef<number>(0);
  const silentStopRef = useRef(false);

  const clearTimer = useCallback(() => {
    if (timerRef.current !== null) {
      window.clearInterval(timerRef.current);
      timerRef.current = null;
    }
  }, []);

  const stop = useCallback(
    (options?: { silent?: boolean }) => {
      clearTimer();
      silentStopRef.current = Boolean(options?.silent);
      const rec = recorderRef.current;
      recorderRef.current = null;
      if (mountedRef.current) {
        setRecording(false);
      }
      if (!rec) {
        if (streamRef.current) {
          streamRef.current.getTracks().forEach((t) => t.stop());
          streamRef.current = null;
        }
        return;
      }
      try {
        if (rec.state !== 'inactive') {
          try {
            rec.requestData();
          } catch {
            // ignore
          }
          rec.stop();
        } else if (streamRef.current) {
          streamRef.current.getTracks().forEach((t) => t.stop());
          streamRef.current = null;
        }
      } catch {
        if (streamRef.current) {
          streamRef.current.getTracks().forEach((t) => t.stop());
          streamRef.current = null;
        }
      }
    },
    [clearTimer],
  );

  const start = useCallback((): boolean => {
    if (!supported) {
      message.warning('当前浏览器不支持画布录屏（MediaRecorder / captureStream）');
      return false;
    }
    if (recorderRef.current && recorderRef.current.state !== 'inactive') {
      return true;
    }

    const src = canvasSourceRef.current;
    const canvas = typeof src === 'function' ? src() : src?.current ?? null;
    if (!canvas || canvas.width <= 0 || canvas.height <= 0) {
      message.warning('画面尚未就绪，请等待首帧渲染后再开始本地录屏');
      return false;
    }

    let stream: MediaStream;
    try {
      stream = canvas.captureStream(30);
    } catch (e: any) {
      message.error(`无法捕获画布视频流：${e?.message || e}`);
      return false;
    }

    let recorder: MediaRecorder;
    try {
      const opts: MediaRecorderOptions = preferred.mime
        ? { mimeType: preferred.mime, videoBitsPerSecond: 3_000_000 }
        : { videoBitsPerSecond: 3_000_000 };
      recorder = new MediaRecorder(stream, opts);
    } catch {
      try {
        recorder = preferred.mime
          ? new MediaRecorder(stream, { mimeType: preferred.mime })
          : new MediaRecorder(stream);
      } catch (e2: any) {
        stream.getTracks().forEach((t) => t.stop());
        message.error(`初始化本地录屏器失败：${e2?.message || e2}`);
        return false;
      }
    }

    const actualMime = recorder.mimeType || preferred.mime || 'video/webm';
    const actualExt: 'mp4' | 'webm' = actualMime.toLowerCase().includes('mp4') ? 'mp4' : 'webm';
    const chunks: Blob[] = [];
    let totalBytes = 0;
    let saved = false;
    const prefixSnapshot = sanitizeFilePrefix(filePrefixRef.current);

    streamRef.current = stream;
    recorderRef.current = recorder;
    startTimeRef.current = Date.now();
    silentStopRef.current = false;

    setActiveMimeType(actualMime);
    setActiveExt(actualExt);
    setDurationSec(0);
    setBytesRecorded(0);
    setRecording(true);

    const finalizeAndDownload = () => {
      if (saved) return;
      saved = true;

      if (streamRef.current === stream) {
        streamRef.current = null;
      }
      stream.getTracks().forEach((t) => {
        try {
          t.stop();
        } catch {
          // ignore
        }
      });

      if (chunks.length === 0 || totalBytes === 0) {
        if (!silentStopRef.current) {
          message.info('录屏时间过短，未产生有效视频数据');
        }
        return;
      }

      const blob = new Blob(chunks, { type: actualMime });
      const filename = `${prefixSnapshot}_${formatTimestamp(new Date())}.${actualExt}`;
      try {
        const objUrl = URL.createObjectURL(blob);
        const a = document.createElement('a');
        a.href = objUrl;
        a.download = filename;
        a.style.display = 'none';
        document.body.appendChild(a);
        a.click();
        document.body.removeChild(a);
        window.setTimeout(() => URL.revokeObjectURL(objUrl), 5000);
        if (!silentStopRef.current) {
          message.success(`本地录屏已保存：${filename}`);
        }
      } catch (err: any) {
        if (!silentStopRef.current) {
          message.error(`保存本地录屏文件失败：${err?.message || err}`);
        }
      }
    };

    recorder.ondataavailable = (ev: BlobEvent) => {
      if (ev.data && ev.data.size > 0) {
        chunks.push(ev.data);
        totalBytes += ev.data.size;
        if (mountedRef.current) {
          setBytesRecorded(totalBytes);
        }
      }
    };

    recorder.onerror = () => {
      clearTimer();
      if (recorderRef.current === recorder) {
        recorderRef.current = null;
      }
      if (mountedRef.current) {
        setRecording(false);
      }
      finalizeAndDownload();
    };

    recorder.onstop = () => {
      clearTimer();
      if (recorderRef.current === recorder) {
        recorderRef.current = null;
      }
      if (mountedRef.current) {
        setRecording(false);
      }
      finalizeAndDownload();
    };

    try {
      recorder.start(1000);
    } catch (e: any) {
      stream.getTracks().forEach((t) => t.stop());
      streamRef.current = null;
      recorderRef.current = null;
      setRecording(false);
      message.error(`启动本地录屏失败：${e?.message || e}`);
      return false;
    }

    clearTimer();
    timerRef.current = window.setInterval(() => {
      if (mountedRef.current) {
        setDurationSec(Math.floor((Date.now() - startTimeRef.current) / 1000));
      }
    }, 500);

    return true;
  }, [clearTimer, preferred.mime, supported]);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      stop({ silent: true });
    };
  }, [stop]);

  return {
    supported,
    recording,
    durationSec,
    bytesRecorded,
    mimeType: activeMimeType,
    fileExt: activeExt,
    start,
    stop,
  };
}
