import {
  ScrcpyVideoCodecId,
  type ScrcpyMediaStreamPacket,
} from '@yume-chan/scrcpy';
import { TinyH264Decoder } from '@yume-chan/scrcpy-decoder-tinyh264';
import {
  BitmapVideoFrameRenderer,
  WebCodecsVideoDecoder,
  WebGLVideoFrameRenderer,
} from '@yume-chan/scrcpy-decoder-webcodecs';

/** WebSocket H.264 二进制帧魔数 ('H') */
export const H264_WS_MAGIC = 0x48;
/** WebSocket H.264 帧头长度: [0x48:1B][flags:1B][ptsUs:int64 BE (8B)] */
export const H264_WS_HEADER_LEN = 10;

export const H264_FLAG_DELTA = 0x00;
export const H264_FLAG_CONFIG = 0x01;
export const H264_FLAG_KEYFRAME = 0x02;
export const H264_FLAG_META = 0x03;

export interface ProjectionVideoMeta {
  width: number;
  height: number;
  screenWidth: number;
  screenHeight: number;
  fps?: number;
  bitrate?: number;
}

export interface ParsedH264WsFrame {
  flags: number;
  ptsUs: bigint;
  payload: Uint8Array;
  meta?: ProjectionVideoMeta;
}

const utf8Decoder = new TextDecoder('utf-8');

/**
 * 判断并解包服务端转发的 MediaProjection H.264 WebSocket 二进制帧：
 * 格式：[0x48 ('H'): 1B][flags: 1B][ptsUs: int64 BE (8B)][payload]
 * 若首字节非 0x48（如既有原始 WebP 图片帧），返回 null。
 */
export function parseH264WsBinaryFrame(buffer: ArrayBuffer): ParsedH264WsFrame | null {
  if (!buffer || buffer.byteLength < 1) return null;
  const view = new DataView(buffer);
  if (view.getUint8(0) !== H264_WS_MAGIC) {
    return null;
  }
  if (buffer.byteLength < H264_WS_HEADER_LEN) {
    return null;
  }

  const flags = view.getUint8(1);
  let ptsUs: bigint;
  if (typeof view.getBigInt64 === 'function') {
    ptsUs = view.getBigInt64(2, false);
  } else {
    const high = BigInt(view.getInt32(2, false));
    const low = BigInt(view.getUint32(6, false));
    ptsUs = (high << BigInt(32)) | low;
  }

  const payload = new Uint8Array(buffer, H264_WS_HEADER_LEN);
  if (flags === H264_FLAG_META) {
    try {
      const text = utf8Decoder.decode(payload);
      const parsed = JSON.parse(text) as ProjectionVideoMeta;
      return { flags, ptsUs, payload, meta: parsed };
    } catch {
      return { flags, ptsUs, payload };
    }
  }
  return { flags, ptsUs, payload };
}

export interface H264ProjectionDecoderOptions {
  canvas: HTMLCanvasElement;
  onSizeChanged?: (width: number, height: number) => void;
  onError?: (err: Error) => void;
}

export interface H264ProjectionDecoderHandle {
  readonly decoderName: 'WebCodecs' | 'TinyH264';
  feedFrame(frame: ParsedH264WsFrame): void;
  stats(): { rendered: number; skipped: number };
  dispose(): void;
}

/**
 * 复用已安装的 @yume-chan/scrcpy-decoder-webcodecs（硬件加速 WebCodecs + WebGL/Bitmap）
 * 与 @yume-chan/scrcpy-decoder-tinyh264（软解兜底）的免 ADB H.264 投屏解码器封装。
 *
 * 注意：调用方必须传入独立的 <canvas> 元素，绝不可与 2D getContext('2d') 共用同一 canvas。
 */
export function createH264ProjectionDecoder(
  options: H264ProjectionDecoderOptions,
): H264ProjectionDecoderHandle {
  const { canvas, onSizeChanged, onError } = options;

  let decoderName: 'WebCodecs' | 'TinyH264' = 'WebCodecs';
  let decoder: {
    writable: { getWriter(): { write(chunk: ScrcpyMediaStreamPacket): Promise<void>; releaseLock(): void; close(): Promise<void> } };
    sizeChanged: any;
    framesRendered: number;
    framesSkipped: number;
    dispose(): void;
  };

  if (WebCodecsVideoDecoder.isSupported) {
    // 传入 enableCapture = true 开启 WebGL preserveDrawingBuffer，确保 canvas.captureStream 本地录屏画面不闪烁不黑屏
    const renderer = WebGLVideoFrameRenderer.isSupported
      ? new WebGLVideoFrameRenderer(canvas, true)
      : new BitmapVideoFrameRenderer(canvas);
    decoder = new WebCodecsVideoDecoder({
      codec: ScrcpyVideoCodecId.H264,
      renderer,
    });
  } else {
    decoderName = 'TinyH264';
    decoder = new TinyH264Decoder({ canvas });
  }

  const writer = decoder.writable.getWriter();
  let disposed = false;
  let hasConfig = false;
  let awaitingKeyframe = true;

  const unregSize = decoder.sizeChanged(({ width, height }: { width: number; height: number }) => {
    if (!disposed && width > 0 && height > 0) {
      onSizeChanged?.(width, height);
    }
  });

  const writePacket = (packet: ScrcpyMediaStreamPacket) => {
    if (disposed) return;
    writer.write(packet).catch((err) => {
      if (disposed) return;
      const errorObj = err instanceof Error ? err : new Error(String(err));
      onError?.(errorObj);
    });
  };

  return {
    get decoderName() {
      return decoderName;
    },

    feedFrame(frame: ParsedH264WsFrame) {
      if (disposed) return;
      const { flags, ptsUs, payload } = frame;
      if (flags === H264_FLAG_META || payload.byteLength === 0) {
        return;
      }

      if (flags === H264_FLAG_CONFIG) {
        hasConfig = true;
        awaitingKeyframe = true;
        writePacket({
          type: 'configuration',
          data: payload,
        });
        return;
      }

      if (!hasConfig) {
        // 尚未收到 SPS/PPS 配置包，丢弃前置帧防止解码器抛错终止流
        return;
      }

      if (flags === H264_FLAG_KEYFRAME) {
        awaitingKeyframe = false;
        writePacket({
          type: 'data',
          keyframe: true,
          pts: ptsUs,
          data: payload,
        });
        return;
      }

      if (flags === H264_FLAG_DELTA) {
        if (awaitingKeyframe) {
          // 配置包后尚未等到首个 IDR 关键帧，跳过中间 Delta 帧
          return;
        }
        writePacket({
          type: 'data',
          keyframe: false,
          pts: ptsUs,
          data: payload,
        });
      }
    },

    stats() {
      return {
        rendered: decoder.framesRendered,
        skipped: decoder.framesSkipped,
      };
    },

    dispose() {
      if (disposed) return;
      disposed = true;
      try {
        unregSize();
      } catch {
        // ignore
      }
      try {
        writer.releaseLock();
      } catch {
        // ignore
      }
      try {
        decoder.dispose();
      } catch {
        // ignore
      }
    },
  };
}
