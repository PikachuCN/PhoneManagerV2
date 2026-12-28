import {
  Adb,
  AdbCommand,
  AdbDaemonTransport,
  type AdbDaemonConnection,
  type AdbPacketData,
  type AdbPacketInit,
} from '@yume-chan/adb';
import AdbWebCredentialStore from '@yume-chan/adb-credential-web';
import {
  AdbDaemonWebUsbDevice,
  AdbDaemonWebUsbDeviceManager,
} from '@yume-chan/adb-daemon-webusb';
import { Consumable, TransformStream, WritableStream } from '@yume-chan/stream-extra';
import { useCallback, useEffect, useRef, useState } from 'react';

export type WebAdbStage =
  | 'idle'
  | 'selecting'
  | 'opening'
  | 'waiting_cnxn'
  | 'waiting_auth'
  | 'connected';

export interface WebAdbState {
  supported: boolean;
  secure: boolean;
  connected: boolean;
  connecting: boolean;
  stage: WebAdbStage;
  stageHint: string;
  hyperOsChargeOnlyWarning: boolean;
  adb: Adb | null;
  deviceName: string;
  deviceSerial: string;
  error: string;
}

const CNXN_RESEND_INTERVAL_MS = 2500;
const HYPEROS_CHARGE_ONLY_WARNING_MS = 4000;
const HANDSHAKE_TIMEOUT_MS = 60_000;

const HYPEROS_CHARGE_ONLY_HINT =
  '手机超过 4 秒未响应 ADB 握手：HyperOS 默认「仅充电」会静默丢弃请求，请解锁手机并下拉通知栏将 USB 切换为「传输文件(MTP)」（或在开发者选项开启「仅充电模式下允许 ADB 调试」），切换后会自动接通无需重选。';

const WAITING_AUTH_HINT =
  '已收到手机响应！请在手机屏幕弹出的「允许 USB 调试吗？」窗口勾选「一律允许」并点击确定。';

function formatWebUsbError(err: any): string {
  const raw = err?.message || String(err || '');
  if (
    err instanceof AdbDaemonWebUsbDevice.DeviceBusyError ||
    /already in used|claimInterface|Unable to claim interface/i.test(raw)
  ) {
    return 'USB 调试接口已被其它程序占用（如本机 adb.exe、Android Studio、手机助手或其它浏览器标签页）。请先在命令行执行 adb kill-server 或关闭占用程序后重试。';
  }
  if (/Access denied/i.test(raw)) {
    return '浏览器无权访问该 USB 设备（Access denied），请检查手机是否处于「文件传输 / USB 调试」模式或驱动是否为标准 WinUSB / ADB Interface。';
  }
  if (/No device selected|NotFoundError/i.test(raw)) {
    return '未选择 USB 设备';
  }
  return raw;
}

export function useWebAdb() {
  const [state, setState] = useState<WebAdbState>({
    supported: typeof navigator !== 'undefined' && 'usb' in navigator,
    secure:
      typeof window !== 'undefined' &&
      (window.location.protocol === 'https:' ||
        window.location.hostname === 'localhost' ||
        window.location.hostname === '127.0.0.1'),
    connected: false,
    connecting: false,
    stage: 'idle',
    stageHint: '',
    hyperOsChargeOnlyWarning: false,
    adb: null,
    deviceName: '',
    deviceSerial: '',
    error: '',
  });

  const adbRef = useRef<Adb | null>(null);
  const selectedDeviceRef = useRef<AdbDaemonWebUsbDevice | null>(null);
  const activeAbortRef = useRef<(() => Promise<void>) | null>(null);
  const attemptIdRef = useRef<number>(0);
  const credentialStoreRef = useRef<AdbWebCredentialStore | null>(null);

  if (!credentialStoreRef.current && typeof window !== 'undefined') {
    // 使用无空格应用标识（IndexedDB "Tango" 仍自动复用已保存的历史 RSA 密钥）
    credentialStoreRef.current = new AdbWebCredentialStore('phonemanager-v2');
  }

  const cancelConnect = useCallback(async () => {
    attemptIdRef.current += 1;
    const abortFn = activeAbortRef.current;
    activeAbortRef.current = null;
    if (abortFn) {
      try {
        await abortFn();
      } catch {
        // ignore abort errors
      }
    }
    const pendingDevice = selectedDeviceRef.current;
    selectedDeviceRef.current = null;
    if (pendingDevice?.raw?.opened) {
      try {
        await pendingDevice.raw.close();
      } catch {
        // ignore close errors
      }
    }
    setState((s) => ({
      ...s,
      connecting: false,
      stage: s.connected ? 'connected' : 'idle',
      stageHint: s.connected ? s.stageHint : '',
      hyperOsChargeOnlyWarning: false,
      error: '',
    }));
  }, []);

  const connect = useCallback(async () => {
    if (!state.supported) {
      setState((s) => ({
        ...s,
        stage: 'idle',
        stageHint: '',
        hyperOsChargeOnlyWarning: false,
        error: '当前浏览器不支持 WebUSB（请使用 Chrome / Edge）',
      }));
      return;
    }
    if (!state.secure) {
      setState((s) => ({
        ...s,
        stage: 'idle',
        stageHint: '',
        hyperOsChargeOnlyWarning: false,
        error: 'WebUSB 仅在 HTTPS 或 localhost 环境下可用',
      }));
      return;
    }

    // 取消任何进行中的握手，释放旧连接
    if (activeAbortRef.current) {
      await cancelConnect();
    }
    if (adbRef.current) {
      try {
        await adbRef.current.close();
      } catch {
        // ignore
      }
      adbRef.current = null;
    }

    const myAttemptId = ++attemptIdRef.current;
    const isStale = () => attemptIdRef.current !== myAttemptId;

    setState((s) => ({
      ...s,
      connecting: true,
      connected: false,
      adb: null,
      stage: 'selecting',
      stageHint: '请在浏览器弹出的设备列表中选中手机并点击「连接」...',
      hyperOsChargeOnlyWarning: false,
      error: '',
    }));

    let selectedDevice: AdbDaemonWebUsbDevice | undefined;
    let openedConnection: Awaited<ReturnType<AdbDaemonWebUsbDevice['connect']>> | undefined;
    let monitoredConnection: AdbDaemonConnection | undefined;

    let handshakeFinished = false;
    let receivedInbound = false;
    let cancelled = false;
    let timedOut = false;
    let resendTimer: number | null = null;
    let warningTimer: number | null = null;
    let timeoutTimer: number | null = null;
    let resendingCnxn = false;
    let firstCnxnPacket: AdbPacketInit | null = null;

    const clearHandshakeTimers = () => {
      if (resendTimer !== null) {
        window.clearInterval(resendTimer);
        resendTimer = null;
      }
      if (warningTimer !== null) {
        window.clearTimeout(warningTimer);
        warningTimer = null;
      }
      if (timeoutTimer !== null) {
        window.clearTimeout(timeoutTimer);
        timeoutTimer = null;
      }
    };

    const forceCloseRawUsb = async () => {
      const dev = selectedDevice || selectedDeviceRef.current;
      if (dev?.raw?.opened) {
        try {
          await dev.raw.close();
        } catch {
          // ignore
        }
      }
    };

    activeAbortRef.current = async () => {
      cancelled = true;
      clearHandshakeTimers();
      // 立即关闭底层 USB 句柄，强制打断挂起的 WinUSB transferIn URB
      await forceCloseRawUsb();
    };

    try {
      const manager = AdbDaemonWebUsbDeviceManager.BROWSER;
      if (!manager) throw new Error('WebUSB 不可用');

      const device = await manager.requestDevice();
      if (isStale() || cancelled) {
        if (device?.raw?.opened) {
          try {
            await device.raw.close();
          } catch {}
        }
        return;
      }
      if (!device) {
        activeAbortRef.current = null;
        setState((s) => ({
          ...s,
          connecting: false,
          stage: 'idle',
          stageHint: '',
          hyperOsChargeOnlyWarning: false,
          error: '未选择 USB 设备',
        }));
        return;
      }

      selectedDevice = device;
      selectedDeviceRef.current = device;

      setState((s) => ({
        ...s,
        stage: 'opening',
        stageHint: '正在打开 USB 调试接口并重置端点状态...',
      }));

      const connection = await device.connect();
      openedConnection = connection;
      if (isStale() || cancelled) {
        await forceCloseRawUsb();
        return;
      }

      // 尝试清理 Windows WinUSB 可能残留的数据翻转 (data toggle) 挂起态（安全忽略不支持或非 halted 错误）
      if (typeof device.raw.clearHalt === 'function') {
        try {
          await device.raw.clearHalt('in', connection.inEndpoint.endpointNumber);
        } catch {
          // non-fatal
        }
        try {
          await device.raw.clearHalt('out', connection.outEndpoint.endpointNumber);
        } catch {
          // non-fatal
        }
      }

      if (isStale() || cancelled) {
        await forceCloseRawUsb();
        return;
      }

      setState((s) => ({
        ...s,
        stage: 'waiting_cnxn',
        stageHint: '已发送 ADB 握手请求 (CNXN)，正在等待手机响应...',
        hyperOsChargeOnlyWarning: false,
      }));

      // 启动 60 秒整体握手超时，彻底避免永久转圈
      timeoutTimer = window.setTimeout(() => {
        if (handshakeFinished || cancelled) return;
        timedOut = true;
        clearHandshakeTimers();
        void forceCloseRawUsb();
      }, HANDSHAKE_TIMEOUT_MS);

      const rawWriter = connection.writable.getWriter();
      let writeQueue: Promise<void> = Promise.resolve();
      let streamClosed = false;

      const writePacketToRaw = (init: AdbPacketInit): Promise<void> => {
        const next = writeQueue.then(async () => {
          if (streamClosed || cancelled || timedOut) return;
          await Consumable.WritableStream.write(rawWriter, init);
        });
        writeQueue = next.catch(() => {});
        return next;
      };

      const startCnxnWatchers = () => {
        if (warningTimer === null) {
          warningTimer = window.setTimeout(() => {
            if (handshakeFinished || receivedInbound || cancelled || isStale()) return;
            setState((s) => ({
              ...s,
              stage: 'waiting_cnxn',
              hyperOsChargeOnlyWarning: true,
              stageHint: HYPEROS_CHARGE_ONLY_HINT,
            }));
          }, HYPEROS_CHARGE_ONLY_WARNING_MS);
        }

        if (resendTimer === null) {
          resendTimer = window.setInterval(() => {
            if (
              handshakeFinished ||
              receivedInbound ||
              cancelled ||
              timedOut ||
              !firstCnxnPacket ||
              resendingCnxn
            ) {
              return;
            }
            resendingCnxn = true;
            const cloned: AdbPacketInit = {
              command: firstCnxnPacket.command,
              arg0: firstCnxnPacket.arg0,
              arg1: firstCnxnPacket.arg1,
              payload: new Uint8Array(firstCnxnPacket.payload),
              checksum: firstCnxnPacket.checksum,
              magic: firstCnxnPacket.magic,
            };
            writePacketToRaw(cloned)
              .catch(() => {
                // 下一次重试或底层连接断开将接管处理
              })
              .finally(() => {
                resendingCnxn = false;
              });
          }, CNXN_RESEND_INTERVAL_MS);
        }
      };

      const inspectReadable = new TransformStream<AdbPacketData, AdbPacketData>({
        transform(packet, controller) {
          if (!handshakeFinished) {
            if (packet.command === AdbCommand.Auth) {
              receivedInbound = true;
              if (resendTimer !== null) {
                window.clearInterval(resendTimer);
                resendTimer = null;
              }
              if (warningTimer !== null) {
                window.clearTimeout(warningTimer);
                warningTimer = null;
              }
              if (!cancelled && !isStale()) {
                setState((s) => ({
                  ...s,
                  stage: 'waiting_auth',
                  hyperOsChargeOnlyWarning: false,
                  stageHint: WAITING_AUTH_HINT,
                }));
              }
            } else if (packet.command === AdbCommand.Connect) {
              receivedInbound = true;
              if (resendTimer !== null) {
                window.clearInterval(resendTimer);
                resendTimer = null;
              }
              if (warningTimer !== null) {
                window.clearTimeout(warningTimer);
                warningTimer = null;
              }
            }
          }
          controller.enqueue(packet);
        },
      });

      const monitoredReadable = connection.readable.pipeThrough(inspectReadable);

      const monitoredWritable = new WritableStream<Consumable<AdbPacketInit>>({
        async write(consumable) {
          await consumable.tryConsume(async (init) => {
            if (!handshakeFinished && init.command === AdbCommand.Connect && !firstCnxnPacket) {
              firstCnxnPacket = {
                command: init.command,
                arg0: init.arg0,
                arg1: init.arg1,
                payload: new Uint8Array(init.payload),
                checksum: init.checksum,
                magic: init.magic,
              };
              startCnxnWatchers();
            }
            await writePacketToRaw(init);
          });
        },
        async close() {
          streamClosed = true;
          clearHandshakeTimers();
          try {
            await writeQueue;
          } catch {}
          try {
            await rawWriter.close();
          } catch {}
        },
        async abort(reason) {
          streamClosed = true;
          clearHandshakeTimers();
          try {
            await rawWriter.abort(reason);
          } catch {}
        },
      });

      monitoredConnection = {
        readable: monitoredReadable as any,
        writable: monitoredWritable as any,
      };

      const transport = await AdbDaemonTransport.authenticate({
        serial: device.serial,
        connection: monitoredConnection,
        credentialStore: credentialStoreRef.current!,
      });

      handshakeFinished = true;
      clearHandshakeTimers();
      activeAbortRef.current = null;
      selectedDeviceRef.current = null;

      if (isStale() || cancelled) {
        try {
          await transport.close();
        } catch {}
        return;
      }

      const adb = new Adb(transport);
      adbRef.current = adb;

      transport.disconnected.then(() => {
        if (adbRef.current === adb) {
          adbRef.current = null;
        }
        setState((s) => ({
          ...s,
          connected: false,
          connecting: false,
          stage: 'idle',
          stageHint: '',
          hyperOsChargeOnlyWarning: false,
          adb: null,
          deviceName: '',
          deviceSerial: '',
        }));
      });

      setState((s) => ({
        ...s,
        connecting: false,
        connected: true,
        stage: 'connected',
        stageHint: 'USB 调试已连接就绪',
        hyperOsChargeOnlyWarning: false,
        adb,
        deviceName: device.name || device.serial,
        deviceSerial: device.serial,
        error: '',
      }));
    } catch (e: any) {
      clearHandshakeTimers();
      activeAbortRef.current = null;
      selectedDeviceRef.current = null;

      if (monitoredConnection) {
        try {
          await monitoredConnection.readable.cancel();
        } catch {}
        try {
          await monitoredConnection.writable.close();
        } catch {}
      } else if (openedConnection) {
        try {
          await openedConnection.readable.cancel();
        } catch {}
        try {
          await openedConnection.writable.close();
        } catch {}
      }
      if (selectedDevice?.raw?.opened) {
        try {
          await selectedDevice.raw.close();
        } catch {}
      }

      if (cancelled || isStale()) {
        return;
      }

      const errMsg = timedOut
        ? receivedInbound
          ? '等待手机授权超时（60 秒）：请解锁手机屏幕，在弹出的「允许 USB 调试吗？」窗口勾选「一律允许」并点击确定后重试。'
          : '连接超时（60 秒内手机未响应 ADB 握手）：HyperOS 请将 USB 切换为「传输文件(MTP)」或开启「仅充电模式下允许 ADB 调试」，并确认本机未运行 adb.exe 占用端口。'
        : formatWebUsbError(e);

      setState((s) => ({
        ...s,
        connecting: false,
        connected: false,
        stage: 'idle',
        stageHint: '',
        hyperOsChargeOnlyWarning: false,
        error: errMsg,
      }));
    }
  }, [state.supported, state.secure, cancelConnect]);

  const disconnect = useCallback(async () => {
    attemptIdRef.current += 1;
    if (activeAbortRef.current) {
      const abortFn = activeAbortRef.current;
      activeAbortRef.current = null;
      try {
        await abortFn();
      } catch {}
    }
    selectedDeviceRef.current = null;

    const cur = adbRef.current;
    adbRef.current = null;
    if (cur) {
      try {
        await cur.close();
      } catch {}
    }
    setState((s) => ({
      ...s,
      connected: false,
      connecting: false,
      stage: 'idle',
      stageHint: '',
      hyperOsChargeOnlyWarning: false,
      adb: null,
      deviceName: '',
      deviceSerial: '',
      error: '',
    }));
  }, []);

  useEffect(() => {
    return () => {
      attemptIdRef.current += 1;
      if (activeAbortRef.current) {
        activeAbortRef.current().catch(() => {});
        activeAbortRef.current = null;
      }
      if (adbRef.current) {
        adbRef.current.close().catch(() => {});
        adbRef.current = null;
      }
      if (selectedDeviceRef.current?.raw?.opened) {
        selectedDeviceRef.current.raw.close().catch(() => {});
      }
      selectedDeviceRef.current = null;
    };
  }, []);

  return { ...state, connect, disconnect, cancelConnect };
}
