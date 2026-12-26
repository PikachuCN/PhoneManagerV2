import { Adb, AdbDaemonTransport } from '@yume-chan/adb';
import AdbWebCredentialStore from '@yume-chan/adb-credential-web';
import { AdbDaemonWebUsbDeviceManager } from '@yume-chan/adb-daemon-webusb';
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

    setState((s) => ({ ...s, connecting: true, error: '' }));
    try {
      const manager = AdbDaemonWebUsbDeviceManager.BROWSER;
      if (!manager) throw new Error('WebUSB 不可用');

      const device = await manager.requestDevice();
      if (!device) {
        setState((s) => ({ ...s, connecting: false, error: '未选择 USB 设备' }));
        return;
      }

      const connection = await device.connect();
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
      setState((s) => ({
        ...s,
        connecting: false,
        error: e?.message || String(e),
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
