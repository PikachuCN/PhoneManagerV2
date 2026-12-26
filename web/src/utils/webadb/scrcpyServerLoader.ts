import type { Adb } from '@yume-chan/adb';
import { AdbScrcpyClient } from '@yume-chan/adb-scrcpy';
import { ReadableStream } from '@yume-chan/stream-extra';

export const SCRCPY_SERVER_VERSION = '3.3.3';
export const SCRCPY_SERVER_URL = `/scrcpy/scrcpy-server-v${SCRCPY_SERVER_VERSION}`;
export const SCRCPY_DEVICE_PATH = '/data/local/tmp/scrcpy-server.jar';

export async function pushScrcpyServer(
  adb: Adb,
  onProgress?: (pct: number, bytes: number, total: number) => void,
): Promise<void> {
  const resp = await fetch(SCRCPY_SERVER_URL);
  if (!resp.ok) throw new Error(`下载 scrcpy-server.jar 失败: HTTP ${resp.status}`);
  const total = parseInt(resp.headers.get('content-length') || '0', 10);

  let received = 0;
  const reader = resp.body!.getReader();
  const chunks: Uint8Array[] = [];
  while (true) {
    const { done, value } = await reader.read();
    if (done) break;
    chunks.push(value);
    received += value.byteLength;
    if (total > 0) onProgress?.(Math.round((received / total) * 90), received, total);
  }
  const merged = new Uint8Array(received);
  let off = 0;
  for (const c of chunks) {
    merged.set(c, off);
    off += c.byteLength;
  }

  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      controller.enqueue(merged);
      controller.close();
    },
  });
  await AdbScrcpyClient.pushServer(adb, stream as any, SCRCPY_DEVICE_PATH);
  onProgress?.(100, received, total || received);
}
