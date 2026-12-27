declare namespace API {
  export interface DedicatedProxyPolicy {
    autoAssignOnConnect: boolean;
    defaultEnabled: boolean;
    authMode: 'lan_no_auth' | 'unified_auth' | 'no_auth' | 'random_per_port' | string;
    unifiedUsername: string;
    unifiedPassword?: string;
    defaultIpWhitelist?: string;
    defaultNetPolicy: string;
  }

  export interface ProxyOverview {
    totalDevices?: number;
    serverPublicIp?: string;
    policy?: DedicatedProxyPolicy;
  }

  export interface DeviceProxyPort {
    hasPort?: boolean;
    authMode?: string;
    effectiveAuthMode?: string;
    effectiveUsername?: string;
    effectivePassword?: string;
    effectiveIpWhitelist?: string;
    protocols?: string[];
    carrier?: string;
    networkType?: string;
    devicePublicIp?: string;
    devicePublicIpLocation?: string;
    lastTestStatus?: 'ok' | 'failed' | string;
    lastTestError?: string;
  }

  export interface ProxyDiagnosticStep {
    key: string;
    title: string;
    status: 'ok' | 'failed' | 'warning' | 'skipped' | string;
    durationMs: number;
    detail: string;
  }

  export interface ProxyTestResult {
    deviceName?: string;
    port?: number;
    listening?: boolean;
    protocol?: string;
    networkPolicy?: string;
    serverPublicIp?: string;
    ipIsolated?: boolean;
    targetUrl?: string;
    targetStatus?: number;
    targetLatencyMs?: number;
    targetBytes?: number;
    targetError?: string;
    errorCode?: string;
    steps?: ProxyDiagnosticStep[];
  }

  export interface BatchProxyTestResult {
    total: number;
    succeeded: number;
    failed: number;
    durationMs: number;
    results: ProxyTestResult[];
  }

  export interface ProxyAccessLog {
    id: number;
    accountId?: number;
    username?: string;
    deviceId: number;
    deviceName?: string;
    assetCode?: string;
    port: number;
    protocol: string;
    clientIp: string;
    targetHost: string;
    targetPort: number;
    status: string;
    errorMsg?: string;
    txBytes: number;
    rxBytes: number;
    durationMs: number;
    createdAt: string;
  }
}
