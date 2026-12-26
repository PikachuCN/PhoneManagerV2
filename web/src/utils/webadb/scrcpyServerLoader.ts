import type { Adb } from '@yume-chan/adb';
import { AdbScrcpyClient } from '@yume-chan/adb-scrcpy';
import { ReadableStream } from '@yume-chan/stream-extra';

export const SCRCPY_SERVER_VERSION = '3.3.3';
export const SCRCPY_DEVICE_PATH = '/data/local/tmp/scrcpy-server.jar';

const PUSH_CHUNK_SIZE = 16 * 1024;

let cachedServerBytes: Uint8Array | null = null;

function decodeBase64Bytes(b64: string): Uint8Array {
  const clean = b64.replace(/\s+/g, '');
  const binStr = atob(clean);
  const bytes = new Uint8Array(binStr.length);
  for (let i = 0; i < binStr.length; i++) {
    bytes[i] = binStr.charCodeAt(i);
  }
  return bytes;
}

function validateScrcpyServerJar(bytes: Uint8Array, expectedSize?: number): void {
  if (
    bytes.byteLength < 50_000 ||
    (expectedSize && bytes.byteLength !== expectedSize) ||
    bytes[0] !== 0x50 ||
    bytes[1] !== 0x4b ||
    bytes[2] !== 0x03 ||
    bytes[3] !== 0x04
  ) {
    throw new Error(
      `scrcpy-server 二进制校验失败（实际大小 ${bytes.byteLength} 字节），可能被浏览器下载插件篡改或截断`,
    );
  }
}

async function loadScrcpyServerBytes(): Promise<Uint8Array> {
  if (cachedServerBytes) {
    return cachedServerBytes;
  }
  const { SCRCPY_SERVER_BASE64, SCRCPY_SERVER_EXPECTED_SIZE } = await import(
    './scrcpyServerAsset'
  );
  const bytes = decodeBase64Bytes(SCRCPY_SERVER_BASE64);
  validateScrcpyServerJar(bytes, SCRCPY_SERVER_EXPECTED_SIZE);
  cachedServerBytes = bytes;
  return bytes;
}

export async function pushScrcpyServer(
  adb: Adb,
  onProgress?: (pct: number, bytes: number, total: number) => void,
): Promise<void> {
  onProgress?.(5, 0, 0);
  const serverBytes = await loadScrcpyServerBytes();
  const total = serverBytes.byteLength;
  onProgress?.(15, 0, total);

  let offset = 0;
  const stream = new ReadableStream<Uint8Array>({
    pull(controller) {
      if (offset >= total) {
        controller.close();
        return;
      }
      const end = Math.min(offset + PUSH_CHUNK_SIZE, total);
      controller.enqueue(serverBytes.subarray(offset, end));
      offset = end;
      const pct = 15 + Math.round((offset / total) * 80);
      onProgress?.(Math.min(95, pct), offset, total);
    },
  });

  await AdbScrcpyClient.pushServer(adb, stream as any, SCRCPY_DEVICE_PATH);
  onProgress?.(100, total, total);
}
