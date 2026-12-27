export const NETWORK_POLICY_OPTIONS = [
  { label: '严格蜂窝 4G/5G (cellular_strict — 无蜂窝绝不回退WiFi)', value: 'cellular_strict' },
  { label: '优先蜂窝回退默认 (cellular_preferred)', value: 'cellular_preferred' },
  { label: '跟随系统网络 (system_default)', value: 'system_default' },
];

export const GLOBAL_AUTH_MODE_OPTIONS = [
  {
    label: '内网/白名单免密 + 公网统一账密（推荐）',
    value: 'lan_no_auth',
  },
  {
    label: '全部来源强制全局统一账密',
    value: 'unified_auth',
  },
  {
    label: '完全免密直连（仅限受信任内网隔离环境）',
    value: 'no_auth',
  },
  {
    label: '一机一随机独立密码',
    value: 'random_per_port',
  },
];

export const PORT_AUTH_MODE_OPTIONS = [
  { label: '跟随全局接入策略 (inherit)', value: 'inherit' },
  { label: '内网/白名单免密 + 公网统一账密', value: 'lan_no_auth' },
  { label: '强制全局统一账密', value: 'unified_auth' },
  { label: '独立自定义账号密码', value: 'custom_auth' },
  { label: '完全免密直连', value: 'no_auth' },
];

export interface AuthModeMeta {
  label: string;
  shortLabel: string;
  color: string;
  description: string;
}

export const AUTH_MODE_META_MAP: Record<string, AuthModeMeta> = {
  lan_no_auth: {
    label: '内网免密 + 公网统一账密',
    shortLabel: '内网免密 / 公网账密',
    color: 'cyan',
    description: '本机与局域网私网（或命中白名单）可直接填 IP:端口 免密直连，公网访问自动校验统一账密防扫描盗刷',
  },
  unified_auth: {
    label: '全局统一账密',
    shortLabel: '统一账密',
    color: 'blue',
    description: '内网与公网访问均须携带全局统一代理账号与密码',
  },
  no_auth: {
    label: '完全免密直连',
    shortLabel: '免密直连',
    color: 'green',
    description: '无需填写账号密码即可直连（若配置了 IP 白名单则仅放行白名单来源）',
  },
  random_per_port: {
    label: '一机一随机独立密码',
    shortLabel: '独立随机账密',
    color: 'purple',
    description: '每个手机专属端口使用各自独立生成的随机账号密码',
  },
  custom_auth: {
    label: '独立自定义账密',
    shortLabel: '独立账密',
    color: 'purple',
    description: '使用该手机端口单独配置的自定义账号与密码',
  },
};

export function getAuthModeMeta(mode?: string): AuthModeMeta {
  if (!mode) return AUTH_MODE_META_MAP.lan_no_auth;
  return (
    AUTH_MODE_META_MAP[mode] || {
      label: mode,
      shortLabel: mode,
      color: 'default',
      description: '代理端口鉴权模式',
    }
  );
}

export function hasAllocatedPort(record?: API.DeviceProxyPort | null): boolean {
  if (!record) return false;
  if (typeof record.hasPort === 'boolean') return record.hasPort && record.port > 0;
  return Boolean(record.port && record.port > 0);
}

export interface ResolvedPortCredentials {
  effectiveMode: string;
  username: string;
  password: string;
  ipWhitelist: string;
  hasCredentials: boolean;
}

export function resolvePortCredentials(
  record: API.DeviceProxyPort,
  policy?: API.DedicatedProxyPolicy | null,
): ResolvedPortCredentials {
  const effectiveMode =
    record.effectiveAuthMode ||
    (record.authMode && record.authMode !== 'inherit' ? record.authMode : undefined) ||
    policy?.authMode ||
    (record.authRequired === false ? 'no_auth' : 'lan_no_auth');

  let username = record.effectiveUsername ?? '';
  let password = record.effectivePassword ?? '';

  if (!username && effectiveMode !== 'no_auth') {
    if (effectiveMode === 'lan_no_auth' || effectiveMode === 'unified_auth') {
      username = policy?.unifiedUsername || record.username || 'pmproxy';
      password = policy?.unifiedPassword || record.password || '';
    } else {
      username = record.username || policy?.unifiedUsername || '';
      password = record.password || policy?.unifiedPassword || '';
    }
  }

  const ipWhitelist =
    record.effectiveIpWhitelist ??
    ([record.ipWhitelist, policy?.defaultIpWhitelist].filter(Boolean).join(',') || '');

  const hasCredentials = effectiveMode !== 'no_auth' && Boolean(username);

  return {
    effectiveMode,
    username,
    password,
    ipWhitelist,
    hasCredentials,
  };
}

export interface PortConnectionStrings {
  hostPort: string;
  socks5Uri: string;
  socks5NoAuthUri: string;
  httpUri: string;
  httpNoAuthUri: string;
  fingerprintLine: string;
  curlCommand: string;
}

export function buildPortConnectionStrings(
  host: string,
  record: API.DeviceProxyPort,
  policy?: API.DedicatedProxyPolicy | null,
  forceAuth?: 'auto' | 'with_auth' | 'no_auth',
): PortConnectionStrings {
  const cleanHost = (host || '127.0.0.1').trim();
  const port = record.port;
  const cred = resolvePortCredentials(record, policy);

  const useAuth =
    forceAuth === 'no_auth'
      ? false
      : forceAuth === 'with_auth'
      ? Boolean(cred.username)
      : cred.hasCredentials;

  const authPrefix =
    useAuth && cred.username
      ? `${encodeURIComponent(cred.username)}:${encodeURIComponent(cred.password || '')}@`
      : '';

  const hostPort = `${cleanHost}:${port}`;
  const socks5Uri = `socks5h://${authPrefix}${hostPort}`;
  const socks5NoAuthUri = `socks5h://${hostPort}`;
  const httpUri = `http://${authPrefix}${hostPort}`;
  const httpNoAuthUri = `http://${hostPort}`;
  const fingerprintLine =
    useAuth && cred.username
      ? `${cleanHost}:${port}:${cred.username}:${cred.password || ''}`
      : hostPort;
  const curlCommand = `curl -x ${socks5Uri} https://4.ipw.cn`;

  return {
    hostPort,
    socks5Uri,
    socks5NoAuthUri,
    httpUri,
    httpNoAuthUri,
    fingerprintLine,
    curlCommand,
  };
}

export function generateReadablePassword(len = 8): string {
  const chars = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789';
  let out = '';
  for (let i = 0; i < len; i += 1) {
    out += chars.charAt(Math.floor(Math.random() * chars.length));
  }
  return out;
}
