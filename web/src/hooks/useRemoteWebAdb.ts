import { Adb, AdbDaemonTransport } from '@yume-chan/adb';
import AdbWebCredentialStore from '@yume-chan/adb-credential-web';
import { useCallback, useEffect, useRef, useState } from 'react';
import { buildWsUrl } from '@/services/api';
import { createWebSocketAdbConnection } from '@/utils/webadb/wsAdbConnection';

export interface RemoteWebAdbState {
  connected: boolean;
  connecting: boolean;
  adb: Adb | null;
  error: string;
}

/**
 * 远程 WebADB Hook：通过服务端 Smux 反向隧道 WebSocket 桥接
 * (`ws(s)://<host>/api/v1/devices/:id/webadb/ws?token=...&port=...`)
 * 接入 @yume-chan/adb，免公网暴露端口实现远程 Scrcpy / Shell / 文件管理。
 */
export function useRemoteWebAdb(deviceId: number | string) {
  const [state, setState] = useState<RemoteWebAdbState>({
    connected: false,
    connecting: false,
    adb: null,
    error: '',
  });

  const adbRef = useRef<Adb | null>(null);
  const closeWsRef = useRef<(() => void) | null>(null);
  const credentialStoreRef = useRef<AdbWebCredentialStore | null>(null);

  if (!credentialStoreRef.current && typeof window !== 'undefined') {
    credentialStoreRef.current = new AdbWebCredentialStore('PhoneManager v2 Remote WebADB');
  }

  const disconnect = useCallback(async () => {
    const cur = adbRef.current;
    adbRef.current = null;
    if (cur) {
      try {
        await cur.close();
      } catch {}
    }
    if (closeWsRef.current) {
      closeWsRef.current();
      closeWsRef.current = null;
    }
    setState({ connected: false, connecting: false, adb: null, error: '' });
  }, []);

  const connect = useCallback(
    async (port?: number) => {
      await disconnect();
      setState({ connected: false, connecting: true, adb: null, error: '' });
      try {
        const wsUrl = buildWsUrl(`/api/v1/devices/${deviceId}/webadb/ws`, {
          port: port || 5555,
        });
        const { connection, close } = await createWebSocketAdbConnection(wsUrl);
        closeWsRef.current = close;

        const transport = await AdbDaemonTransport.authenticate({
          serial: `remote-${deviceId}:${port || 5555}`,
          connection,
          credentialStore: credentialStoreRef.current!,
        });

        const adb = new Adb(transport);
        adbRef.current = adb;

        transport.disconnected.then(() => {
          adbRef.current = null;
          setState((s) => ({ ...s, connected: false, adb: null }));
        });

        setState({ connected: true, connecting: false, adb, error: '' });
      } catch (e: any) {
        if (closeWsRef.current) {
          closeWsRef.current();
          closeWsRef.current = null;
        }
        setState({
          connected: false,
          connecting: false,
          adb: null,
          error: e?.message || String(e),
        });
      }
    },
    [deviceId, disconnect],
  );

  useEffect(() => {
    return () => {
      if (adbRef.current) {
        adbRef.current.close().catch(() => {});
        adbRef.current = null;
      }
      if (closeWsRef.current) {
        closeWsRef.current();
        closeWsRef.current = null;
      }
    };
  }, []);

  return { ...state, connect, disconnect };
}
