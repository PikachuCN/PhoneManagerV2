import type { Adb } from '@yume-chan/adb';
import {
  AdbScrcpyClient,
  AdbScrcpyExitedError,
  AdbScrcpyOptionsLatest,
} from '@yume-chan/adb-scrcpy';
import {
  AndroidKeyCode,
  AndroidKeyEventAction,
  AndroidMotionEventAction,
  AndroidMotionEventButton,
  ScrcpyInstanceId,
} from '@yume-chan/scrcpy';
import { TinyH264Decoder } from '@yume-chan/scrcpy-decoder-tinyh264';
import {
  BitmapVideoFrameRenderer,
  WebCodecsVideoDecoder,
  WebGLVideoFrameRenderer,
} from '@yume-chan/scrcpy-decoder-webcodecs';
import { WritableStream } from '@yume-chan/stream-extra';
import { execAdbShell } from './deviceInfoCollector';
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
  readonly controlEnabled: boolean;
  injectTouch(action: number, x: number, y: number): Promise<void>;
  injectKey(keyCode: number, action?: number): Promise<void>;
  injectText(text: string): Promise<void>;
  setClipboard(text: string, paste?: boolean): Promise<void>;
  onClipboardChanged(cb: (text: string) => void): () => void;
  getLastClipboard(): string;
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

function formatScrcpyError(err: any): Error {
  if (err instanceof AdbScrcpyExitedError) {
    const lines = (err.output || []).map((l) => l.trim()).filter(Boolean);
    const joined = lines.join('\n');
    let hint = '';
    if (/SecurityException|INJECT_EVENTS|permission/i.test(joined)) {
      hint =
        '（检测到系统权限拦截：小米/HyperOS 请开启「开发者选项 → USB 调试（安全设置）」；OPPO/Realme 请开启「禁止权限监控」）';
    } else if (/ClassNotFoundException|NoClassDefFoundError/i.test(joined)) {
      hint = '（手机端 scrcpy-server.jar 加载异常，请重新点击启动投屏以覆盖推送）';
    } else if (/MediaCodec|CodecException|configure/i.test(joined)) {
      hint = '（手机硬件编码器不支持当前分辨率/帧率，请点击「画质参数」将分辨率调低至 720px、帧率调至 30fps 后重试）';
    }
    const detail = joined ? `\n手机端日志:\n${lines.slice(-8).join('\n')}` : '';
    return new Error(`Scrcpy 服务进程提前退出${hint}${detail}`);
  }
  return err instanceof Error ? err : new Error(String(err));
}

async function launchScrcpyClientWithFallback(
  adb: Adb,
  options: ScrcpyStartOptions,
) {
  const buildOpts = (tunnelForward: boolean, control: boolean) =>
    new AdbScrcpyOptionsLatest({
      scid: ScrcpyInstanceId.random(),
      tunnelForward,
      video: true,
      audio: false,
      control,
      maxSize: options.maxSize ?? 1080,
      videoBitRate: options.videoBitRate ?? 4_000_000,
      maxFps: options.maxFps ?? 60,
      clipboardAutosync: control,
    });

  // 1. 优先使用默认反向隧道 + 完整触控通道
  try {
    const client = await AdbScrcpyClient.start(
      adb,
      SCRCPY_DEVICE_PATH,
      buildOpts(false, true),
    );
    return { client, controlEnabled: true };
  } catch (firstErr: any) {
    // 2. 回退正向隧道（兼容部分无线 ADB / ROM SELinux 禁用 adb reverse 场景）
    try {
      const client = await AdbScrcpyClient.start(
        adb,
        SCRCPY_DEVICE_PATH,
        buildOpts(true, true),
      );
      return { client, controlEnabled: true };
    } catch (secondErr: any) {
      const outText =
        secondErr instanceof AdbScrcpyExitedError
          ? (secondErr.output || []).join('\n')
          : firstErr instanceof AdbScrcpyExitedError
          ? (firstErr.output || []).join('\n')
          : '';
      // 3. 若因厂商系统限制（如小米未开启「USB 调试（安全设置）」）在初始化控制通道时报 SecurityException，降级为纯看屏模式
      if (/SecurityException|INJECT_EVENTS|permission/i.test(outText)) {
        try {
          const client = await AdbScrcpyClient.start(
            adb,
            SCRCPY_DEVICE_PATH,
            buildOpts(true, false),
          );
          return { client, controlEnabled: false };
        } catch {}
      }
      throw formatScrcpyError(
        secondErr instanceof AdbScrcpyExitedError ? secondErr : firstErr,
      );
    }
  }
}

export async function startScrcpy(
  adb: Adb,
  canvas: HTMLCanvasElement,
  options: ScrcpyStartOptions = {},
  onPushProgress?: (pct: number) => void,
): Promise<ScrcpyClientHandle> {
  await pushScrcpyServer(adb, (pct) => onPushProgress?.(pct));

  const { client, controlEnabled } = await launchScrcpyClientWithFallback(adb, options);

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
      ? new WebGLVideoFrameRenderer(canvas, true)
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

  let lastClipboard = '';
  let clipboardListeners: ((text: string) => void)[] = [];
  if (client.clipboard) {
    client.clipboard
      .pipeTo(
        new WritableStream<string>({
          write(text) {
            lastClipboard = text;
            clipboardListeners.forEach((cb) => {
              try {
                cb(text);
              } catch {
                // ignore listener error
              }
            });
          },
        }),
      )
      .catch(() => {});
  }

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
    get controlEnabled() {
      return controlEnabled;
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

    async setClipboard(text: string, paste = false) {
      await ensureController().setClipboard({
        sequence: BigInt(0),
        paste,
        content: text,
      });
      lastClipboard = text;
    },

    onClipboardChanged(cb: (text: string) => void) {
      clipboardListeners.push(cb);
      return () => {
        clipboardListeners = clipboardListeners.filter((x) => x !== cb);
      };
    },

    getLastClipboard() {
      return lastClipboard;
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
      clipboardListeners = [];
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

export async function readClipboardViaAdb(adb: Adb): Promise<string> {
  // 部分 Android 版本支持 cmd clipboard get
  const raw = (await execAdbShell(adb, 'cmd clipboard get')).trim();
  if (raw && !/unknown|error|exception|usage:|not found|inaccessible/i.test(raw)) {
    return raw;
  }
  return '';
}

export const MotionAction = AndroidMotionEventAction;
export const KeyCode = AndroidKeyCode;
