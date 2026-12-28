import type { Adb } from '@yume-chan/adb';
import { ReadableStream } from '@yume-chan/stream-extra';
import { queryDeviceApps, reportWebAdbAudit } from '@/services/device';
import { execAdbShell, executeCommand } from './deviceInfoCollector';

const PUSH_CHUNK_SIZE = 64 * 1024;

/**
 * POSIX / Android sh 安全单引号转义
 */
export function shellQuote(val: string): string {
  return `'${String(val).replace(/'/g, `'\\''`)}'`;
}

export interface StreamingCommandCallbacks {
  onChunk: (text: string) => void;
  onError?: (err: Error) => void;
  onExit?: () => void;
}

export interface StreamingCommandHandle {
  kill: () => Promise<void>;
  exited: Promise<void>;
}

/**
 * 流式执行 ADB Shell 命令，逐块 UTF-8 解码输出，支持随时 kill() 中断
 */
export async function spawnStreamingCommand(
  adb: Adb,
  command: string,
  callbacks: StreamingCommandCallbacks,
): Promise<StreamingCommandHandle> {
  const proc = await adb.subprocess.noneProtocol.spawn(command);
  const reader = proc.output.getReader();
  const decoder = new TextDecoder('utf-8');

  let killed = false;
  let finished = false;

  const exited = (async () => {
    try {
      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        if (value && value.byteLength > 0) {
          const text = decoder.decode(value, { stream: true });
          if (text) {
            try {
              callbacks.onChunk(text);
            } catch {
              // 隔离上层回调异常，防止破坏流关闭与资源释放
            }
          }
        }
      }
      const tail = decoder.decode();
      if (tail) {
        try {
          callbacks.onChunk(tail);
        } catch {
          // ignore callback error
        }
      }
      await Promise.resolve(proc.exited).catch(() => {});
    } catch (err: unknown) {
      if (!killed) {
        const error = err instanceof Error ? err : new Error(String(err));
        try {
          callbacks.onError?.(error);
        } catch {
          // ignore callback error
        }
      }
    } finally {
      finished = true;
      try {
        reader.releaseLock();
      } catch {
        // ignore release error
      }
      try {
        callbacks.onExit?.();
      } catch {
        // ignore callback error
      }
    }
  })();

  const kill = async () => {
    if (killed && finished) return;
    killed = true;
    await Promise.allSettled([
      Promise.resolve().then(() => proc.kill()),
      reader.cancel(),
    ]);
    await exited.catch(() => {});
  };

  return { kill, exited };
}

export interface ForegroundAppInfo {
  packageName: string;
  activityName: string;
  raw: string;
}

const COMPONENT_REGEX =
  /\b([a-zA-Z][a-zA-Z0-9_]*(?:\.[a-zA-Z0-9_]+)+)\/([a-zA-Z0-9_.$]+)\b/;

function parseComponentFromLines(
  output: string,
  linePriorities: RegExp[],
): ForegroundAppInfo | null {
  const lines = (output || '')
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean);
  if (!lines.length) return null;

  for (const matcher of linePriorities) {
    for (const line of lines) {
      if (!matcher.test(line)) continue;
      const m = line.match(COMPONENT_REGEX);
      if (m) {
        const packageName = m[1];
        const rawAct = m[2];
        const activityName = rawAct.startsWith('.') ? `${packageName}${rawAct}` : rawAct;
        return { packageName, activityName, raw: line };
      }
    }
  }
  return null;
}

/**
 * 探测当前前台焦点应用与 Activity，兼容 Android 8 ~ 15 多种 dumpsys 输出格式
 */
export async function detectForegroundApp(adb: Adb): Promise<ForegroundAppInfo | null> {
  // 1. 优先从 dumpsys activity activities 精准匹配 topResumedActivity / mResumedActivity
  const actOut = await execAdbShell(
    adb,
    'dumpsys activity activities 2>/dev/null | grep -E "topResumedActivity|mResumedActivity|ResumedActivity:"',
  );
  const fromActivities = parseComponentFromLines(actOut, [
    /topResumedActivity/i,
    /mResumedActivity/i,
    /ResumedActivity:/i,
  ]);
  if (fromActivities) {
    return fromActivities;
  }

  // 2. 回退 dumpsys window (mCurrentFocus / mFocusedApp)
  const winOut = await execAdbShell(
    adb,
    'dumpsys window 2>/dev/null | grep -E "mCurrentFocus|mFocusedApp"',
  );
  const fromWindow = parseComponentFromLines(winOut, [
    /mCurrentFocus/i,
    /mFocusedApp/i,
  ]);
  if (fromWindow) {
    return fromWindow;
  }

  // 3. 最终回退 dumpsys activity top
  const topOut = await execAdbShell(
    adb,
    'dumpsys activity top 2>/dev/null | grep -E "^\\s*ACTIVITY "',
  );
  return parseComponentFromLines(topOut, [/^ACTIVITY\s+/i]);
}

export interface WebAdbAuditEvent {
  action: string;
  target?: string;
  result?: 'success' | 'failed' | 'warning';
  detail?: string;
}

/**
 * 远程 WebADB 模式下静默上报细粒度审计日志（不阻塞主流程、不弹出错误提示）
 */
export function reportAuditIfRemote(
  deviceId: number | string | undefined,
  event: WebAdbAuditEvent,
): void {
  if (deviceId === undefined || deviceId === null || String(deviceId).trim() === '') {
    return;
  }
  reportWebAdbAudit(deviceId, event).catch(() => {
    // 审计上报失败不影响前端主流程
  });
}

/**
 * 远程 WebADB 模式下静默触发服务端刷新设备应用台账与变更时间线
 */
export function triggerDeviceAppsRefreshIfRemote(
  deviceId: number | string | undefined,
): void {
  if (deviceId === undefined || deviceId === null || String(deviceId).trim() === '') {
    return;
  }
  queryDeviceApps(deviceId, { silent: true }).catch(() => {
    // 静默忽略，避免打断当前 WebADB 操作
  });
}

/**
 * 通过 ADB Sync 按 64KB 分块推送字节流到设备并持续回调传输进度
 */
export async function pushBytesToDevice(
  adb: Adb,
  remotePath: string,
  bytes: Uint8Array,
  onProgress?: (transferred: number, total: number) => void,
): Promise<void> {
  const total = bytes.byteLength;
  onProgress?.(0, total);

  const sync = await adb.sync();
  try {
    let offset = 0;
    const stream = new ReadableStream<Uint8Array>({
      pull(controller) {
        if (total === 0 || offset >= total) {
          controller.close();
          return;
        }
        const end = Math.min(offset + PUSH_CHUNK_SIZE, total);
        const chunk = bytes.subarray(offset, end);
        offset = end;
        controller.enqueue(chunk);
        onProgress?.(offset, total);
        if (offset >= total) {
          controller.close();
        }
      },
    });
    await sync.write({
      filename: remotePath,
      file: stream as any,
    });
    onProgress?.(total, total);
  } finally {
    await sync.dispose();
  }
}

/**
 * 推送本地 APK 文件到设备临时目录并执行 pm install -r，完成后始终清理临时 APK
 */
export async function installLocalApkFile(
  adb: Adb,
  file: File,
  onProgress?: (stage: 'pushing' | 'installing', percent: number) => void,
): Promise<{ success: boolean; output: string }> {
  const rawSafe = (file.name || 'app.apk')
    .replace(/[^a-zA-Z0-9._-]/g, '_')
    .slice(0, 80);
  const safeName = rawSafe.toLowerCase().endsWith('.apk')
    ? rawSafe
    : `${rawSafe || 'app'}.apk`;
  const remotePath = `/data/local/tmp/pm_drop_${Date.now()}_${safeName}`;

  const bytes = new Uint8Array(await file.arrayBuffer());
  onProgress?.('pushing', 0);
  await pushBytesToDevice(adb, remotePath, bytes, (transferred, total) => {
    const pct = total > 0 ? Math.min(75, Math.round((transferred / total) * 75)) : 75;
    onProgress?.('pushing', pct);
  });

  onProgress?.('installing', 80);
  try {
    const rawOut = await executeCommand(adb, `pm install -r ${shellQuote(remotePath)}`);
    const trimmed = (rawOut || '').trim();
    const success =
      /\bsuccess\b/i.test(trimmed) &&
      !/\bfailure\b/i.test(trimmed) &&
      !trimmed.startsWith('[Error]');
    onProgress?.('installing', 100);
    return {
      success,
      output: trimmed || (success ? 'Success' : '安装失败（无输出）'),
    };
  } finally {
    await execAdbShell(adb, `rm -f ${shellQuote(remotePath)}`).catch(() => {});
  }
}
