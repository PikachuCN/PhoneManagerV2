import type { AdbDaemonConnection, AdbPacketData, AdbPacketInit } from '@yume-chan/adb';
import type { Consumable } from '@yume-chan/stream-extra';
import { ReadableStream, WritableStream } from '@yume-chan/stream-extra';

const HEADER_SIZE = 24;

/**
 * 基于 WebSocket 二进制帧实现的 @yume-chan/adb AdbDaemonConnection。
 * 用于通过服务端反向多路复用隧道 (`/api/v1/devices/:id/webadb/ws`) 远程连接手机本机 adbd，
 * 复用完整的 Scrcpy 60fps 投屏、Shell、文件管理、截图与 APK 安装能力。
 */
export async function createWebSocketAdbConnection(
  wsUrl: string,
  timeoutMs = 15000,
): Promise<{ connection: AdbDaemonConnection; close: () => void }> {
  const ws = new WebSocket(wsUrl);
  ws.binaryType = 'arraybuffer';

  await new Promise<void>((resolve, reject) => {
    const timer = window.setTimeout(() => {
      try {
        ws.close();
      } catch {}
      reject(new Error('远程 WebADB 隧道连接超时，请确认设备在线且已开启 ADB (tcpip 5555)'));
    }, timeoutMs);

    ws.onopen = () => {
      window.clearTimeout(timer);
      resolve();
    };
    ws.onerror = () => {
      window.clearTimeout(timer);
      reject(new Error('远程 WebADB WebSocket 握手失败'));
    };
    ws.onclose = (ev) => {
      window.clearTimeout(timer);
      reject(new Error(ev.reason || `远程 WebADB 连接已关闭 (code=${ev.code})`));
    };
  });

  // 粘包/拆包解析缓冲区
  let recvBuf: Uint8Array = new Uint8Array(0);
  const appendBytes = (chunk: Uint8Array) => {
    if (recvBuf.byteLength === 0) {
      recvBuf = chunk;
      return;
    }
    const merged = new Uint8Array(recvBuf.byteLength + chunk.byteLength);
    merged.set(recvBuf, 0);
    merged.set(chunk, recvBuf.byteLength);
    recvBuf = merged;
  };

  const readable = new ReadableStream<AdbPacketData>({
    start(controller) {
      ws.onmessage = (ev) => {
        if (!(ev.data instanceof ArrayBuffer)) {
          return;
        }
        appendBytes(new Uint8Array(ev.data));

        while (recvBuf.byteLength >= HEADER_SIZE) {
          const dv = new DataView(recvBuf.buffer, recvBuf.byteOffset, recvBuf.byteLength);
          const command = dv.getUint32(0, true);
          const arg0 = dv.getUint32(4, true);
          const arg1 = dv.getUint32(8, true);
          const payloadLength = dv.getUint32(12, true);

          if (recvBuf.byteLength < HEADER_SIZE + payloadLength) {
            break;
          }

          const payload = recvBuf.slice(HEADER_SIZE, HEADER_SIZE + payloadLength);
          recvBuf = recvBuf.slice(HEADER_SIZE + payloadLength);

          controller.enqueue({
            command,
            arg0,
            arg1,
            payload,
          });
        }
      };

      ws.onclose = () => {
        try {
          controller.close();
        } catch {}
      };

      ws.onerror = () => {
        try {
          controller.error(new Error('远程 WebADB 隧道异常断开'));
        } catch {}
      };
    },
    cancel() {
      try {
        if (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING) {
          ws.close();
        }
      } catch {}
    },
  });

  const writable = new WritableStream<Consumable<AdbPacketInit>>({
    async write(consumable) {
      await consumable.tryConsume(async (init) => {
        if (ws.readyState !== WebSocket.OPEN) {
          throw new Error('远程 WebADB WebSocket 已断开');
        }
        const payload = init.payload ?? new Uint8Array(0);
        const payloadLen = payload.byteLength;
        const packet = new Uint8Array(HEADER_SIZE + payloadLen);
        const dv = new DataView(packet.buffer);
        dv.setUint32(0, init.command >>> 0, true);
        dv.setUint32(4, init.arg0 >>> 0, true);
        dv.setUint32(8, init.arg1 >>> 0, true);
        dv.setUint32(12, payloadLen >>> 0, true);
        dv.setUint32(16, init.checksum >>> 0, true);
        dv.setInt32(20, init.magic | 0, true);
        if (payloadLen > 0) {
          packet.set(payload, HEADER_SIZE);
        }
        ws.send(packet);
      });
    },
    close() {
      try {
        if (ws.readyState === WebSocket.OPEN) ws.close();
      } catch {}
    },
    abort() {
      try {
        if (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING) {
          ws.close();
        }
      } catch {}
    },
  });

  const connection: AdbDaemonConnection = {
    readable: readable as any,
    writable: writable as any,
  };

  return {
    connection,
    close: () => {
      try {
        ws.close();
      } catch {}
    },
  };
}
