import { Adb, AdbDaemonTransport } from '@yume-chan/adb';
import AdbWebCredentialStore from '@yume-chan/adb-credential-web';
import {
  AdbDaemonWebUsbDevice,
  AdbDaemonWebUsbDeviceManager,
} from '@yume-chan/adb-daemon-webusb';
import { useCallback, useEffect, useRef, useState } from 'react';

export interface WebAdbState {
  supported: boolean;
  secure: boolean;
  connected: boolean;
  connecting: boolean;
  adb: Adb | null;
  deviceName: string;
  deviceSerial: string;
  error: string;
}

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
    adb: null,
    deviceName: '',
    deviceSerial: '',
    error: '',
  });

  const adbRef = useRef<Adb | null>(null);
  const credentialStoreRef = useRef<AdbWebCredentialStore | null>(null);
  if (!credentialStoreRef.current && typeof window !== 'undefined') {
    credentialStoreRef.current = new AdbWebCredentialStore('PhoneManager v2 WebADB');
  }

  const connect = useCallback(async () => {
    if (!state.supported) {
      setState((s) => ({ ...s, error: '当前浏览器不支持 WebUSB（请使用 Chrome / Edge）' }));
      return;
    }
    if (!state.secure) {
      setState((s) => ({ ...s, error: 'WebUSB 仅在 HTTPS 或 localhost 环境下可用' }));
      return;
    }

    if (adbRef.current) {
      try {
        await adbRef.current.close();
      } catch {}
      adbRef.current = null;
    }

    setState((s) => ({ ...s, connecting: true, error: '' }));
    let selectedDevice: AdbDaemonWebUsbDevice | undefined;
    let openedConnection: Awaited<ReturnType<AdbDaemonWebUsbDevice['connect']>> | undefined;
    try {
      const manager = AdbDaemonWebUsbDeviceManager.BROWSER;
      if (!manager) throw new Error('WebUSB 不可用');

      const device = await manager.requestDevice();
      if (!device) {
        setState((s) => ({ ...s, connecting: false, error: '未选择 USB 设备' }));
        return;
      }
      selectedDevice = device;

      const connection = await device.connect();
      openedConnection = connection;

      const transport = await AdbDaemonTransport.authenticate({
        serial: device.serial,
        connection,
        credentialStore: credentialStoreRef.current!,
      });

      const adb = new Adb(transport);
      adbRef.current = adb;

      transport.disconnected.then(() => {
        adbRef.current = null;
        setState((s) => ({
          ...s,
          connected: false,
          adb: null,
          deviceName: '',
          deviceSerial: '',
        }));
      });

      setState((s) => ({
        ...s,
        connecting: false,
        connected: true,
        adb,
        deviceName: device.name || device.serial,
        deviceSerial: device.serial,
        error: '',
      }));
    } catch (e: any) {
      if (openedConnection) {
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
      setState((s) => ({
        ...s,
        connecting: false,
        error: formatWebUsbError(e),
      }));
    }
  }, [state.supported, state.secure]);

  const disconnect = useCallback(async () => {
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
      adb: null,
      deviceName: '',
      deviceSerial: '',
      error: '',
    }));
  }, []);

  useEffect(() => {
    return () => {
      if (adbRef.current) {
        adbRef.current.close().catch(() => {});
        adbRef.current = null;
      }
    };
  }, []);

  return { ...state, connect, disconnect };
}
