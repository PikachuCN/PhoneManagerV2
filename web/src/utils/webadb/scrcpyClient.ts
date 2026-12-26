import type { Adb } from '@yume-chan/adb';
import { AdbScrcpyClient, AdbScrcpyOptionsLatest } from '@yume-chan/adb-scrcpy';
import {
  AndroidKeyCode,
  AndroidKeyEventAction,
  AndroidMotionEventAction,
  AndroidMotionEventButton,
} from '@yume-chan/scrcpy';
import { TinyH264Decoder } from '@yume-chan/scrcpy-decoder-tinyh264';
import {
  BitmapVideoFrameRenderer,
  WebCodecsVideoDecoder,
  WebGLVideoFrameRenderer,
} from '@yume-chan/scrcpy-decoder-webcodecs';
import { pushScrcpyServer, SCRCPY_DEVICE_PATH } from './scrcpyServerLoader';

export interface ScrcpyStartOptions {
  maxSize?: number;
  maxFps?: number;
  videoBitRate?: number;
}

export interface ScrcpyClientHandle {
  readonly width: number;
  readonly height: number;
  readonly decoderName: string;
  injectTouch(action: number, x: number, y: number): Promise<void>;
  injectKey(keyCode: number, action?: number): Promise<void>;
  injectText(text: string): Promise<void>;
  back(): Promise<void>;
  home(): Promise<void>;
  appSwitch(): Promise<void>;
  volumeUp(): Promise<void>;
  volumeDown(): Promise<void>;
  rotate(): Promise<void>;
  close(): Promise<void>;
  onSizeChanged(cb: (w: number, h: number) => void): () => void;
  stats(): { rendered: number; skipped: number };
}

export async function startScrcpy(
  adb: Adb,
  canvas: HTMLCanvasElement,
  options: ScrcpyStartOptions = {},
  onPushProgress?: (pct: number) => void,
): Promise<ScrcpyClientHandle> {
  await pushScrcpyServer(adb, (pct) => onPushProgress?.(pct));

  const scrcpyOpts = new AdbScrcpyOptionsLatest({
    video: true,
    audio: false,
    control: true,
    maxSize: options.maxSize ?? 1080,
    videoBitRate: options.videoBitRate ?? 4_000_000,
    maxFps: options.maxFps ?? 60,
    clipboardAutosync: false,
  });

  const client = await AdbScrcpyClient.start(adb, SCRCPY_DEVICE_PATH, scrcpyOpts);

  const videoStreamPromise = client.videoStream;
  if (!videoStreamPromise) {
    await client.close();
    throw new Error('视频流未启用');
  }
  const videoStream = await videoStreamPromise;
  const metadata = videoStream.metadata;

  let decoder: {
    writable: any;
    sizeChanged: any;
    framesRendered: number;
    framesSkipped: number;
    dispose(): void;
  };
  let decoderName = 'WebCodecs';

  if (typeof VideoDecoder !== 'undefined') {
    const renderer = WebGLVideoFrameRenderer.isSupported
      ? new WebGLVideoFrameRenderer(canvas)
      : new BitmapVideoFrameRenderer(canvas);
    decoder = new WebCodecsVideoDecoder({ codec: metadata.codec, renderer });
  } else {
    decoderName = 'TinyH264';
    decoder = new TinyH264Decoder({ canvas });
  }

  videoStream.stream.pipeTo(decoder.writable).catch((err) => {
    console.warn('[scrcpy] video stream ended', err);
  });

  let width = metadata.width ?? 0;
  let height = metadata.height ?? 0;
  if (width > 0 && height > 0) {
    canvas.width = width;
    canvas.height = height;
  }

  let sizeListeners: ((w: number, h: number) => void)[] = [];
  const unregSize = decoder.sizeChanged(({ width: w, height: h }: { width: number; height: number }) => {
    width = w;
    height = h;
    canvas.width = w;
    canvas.height = h;
    sizeListeners.forEach((cb) => cb(w, h));
  });

  const controller = client.controller;
  const ensureController = () => {
    if (!controller) throw new Error('控制通道未启用');
    return controller;
  };

  const handle: ScrcpyClientHandle = {
    get width() {
      return width;
    },
    get height() {
      return height;
    },
    get decoderName() {
      return decoderName;
    },

    async injectTouch(action: number, x: number, y: number) {
      const isUp = action === AndroidMotionEventAction.Up;
      await ensureController().injectTouch({
        action: action as any,
        pointerId: BigInt(-1),
        pointerX: Math.max(0, Math.min(width, x)),
        pointerY: Math.max(0, Math.min(height, y)),
        videoWidth: width,
        videoHeight: height,
        pressure: isUp ? 0 : 1,
        actionButton: 0,
        buttons: isUp ? 0 : AndroidMotionEventButton.Primary,
      } as any);
    },

    async injectKey(keyCode: number, action?: number) {
      const c = ensureController();
      if (action === undefined) {
        await c.injectKeyCode({
          action: AndroidKeyEventAction.Down as any,
          keyCode: keyCode as any,
          repeat: 0,
          metaState: 0 as any,
        });
        await c.injectKeyCode({
          action: AndroidKeyEventAction.Up as any,
          keyCode: keyCode as any,
          repeat: 0,
          metaState: 0 as any,
        });
      } else {
        await c.injectKeyCode({
          action: action as any,
          keyCode: keyCode as any,
          repeat: 0,
          metaState: 0 as any,
        });
      }
    },

    async injectText(text: string) {
      await ensureController().injectText(text);
    },

    async back() {
      await handle.injectKey(AndroidKeyCode.AndroidBack);
    },
    async home() {
      await handle.injectKey(AndroidKeyCode.AndroidHome);
    },
    async appSwitch() {
      await handle.injectKey(AndroidKeyCode.AndroidAppSwitch);
    },
    async volumeUp() {
      await handle.injectKey(AndroidKeyCode.VolumeUp);
    },
    async volumeDown() {
      await handle.injectKey(AndroidKeyCode.VolumeDown);
    },
    async rotate() {
      await ensureController().rotateDevice();
    },

    async close() {
      unregSize();
      try {
        decoder.dispose();
      } catch {}
      try {
        await client.close();
      } catch {}
    },

    onSizeChanged(cb: (w: number, h: number) => void) {
      sizeListeners.push(cb);
      return () => {
        sizeListeners = sizeListeners.filter((x) => x !== cb);
      };
    },

    stats() {
      return { rendered: decoder.framesRendered, skipped: decoder.framesSkipped };
    },
  };

  return handle;
}

export const MotionAction = AndroidMotionEventAction;
export const KeyCode = AndroidKeyCode;
