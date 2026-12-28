import {
  AndroidOutlined,
  ArrowDownOutlined,
  ArrowUpOutlined,
  CheckCircleOutlined,
  CopyOutlined,
  DeleteOutlined,
  DownloadOutlined,
  GlobalOutlined,
  KeyOutlined,
  LinkOutlined,
  LockOutlined,
  PlusOutlined,
  QrcodeOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
  SaveOutlined,
  ThunderboltOutlined,
  WarningOutlined,
  WifiOutlined,
} from '@ant-design/icons';
import { ProCard } from '@ant-design/pro-components';
import { history, useAccess } from '@umijs/max';
import {
  Alert,
  Button,
  Checkbox,
  Col,
  Divider,
  Empty,
  Input,
  InputNumber,
  Popconfirm,
  Row,
  Segmented,
  Select,
  Space,
  Spin,
  Switch,
  Table,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { QRCodeSVG } from 'qrcode.react';
import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { isLoopbackUrl } from '@/components/Network/PhoneProbeModal';
import { listEnrollmentTokens } from '@/services/enrollment';
import {
  createBootstrapLink,
  downloadBootstrappedApk,
  getBootstrapPreset,
  getKeystoreInfo,
  listApkReleases,
  listBootstrapLinks,
  revokeBootstrapLink,
  saveBootstrapPreset,
} from '@/services/ota';
import { listRemoteConfigs } from '@/services/remoteConfig';
import { getNetworkSummary } from '@/services/system';
import { copyText, formatBytes, formatRelativeTime, formatTime } from '@/utils/format';

export interface BootstrapApkPanelProps {
  initialReleaseId?: number;
  compact?: boolean;
}

const TTL_OPTIONS = [
  { label: '15 分钟', value: 15 },
  { label: '30 分钟（推荐）', value: 30 },
  { label: '60 分钟（1 小时）', value: 60 },
  { label: '240 分钟（4 小时）', value: 240 },
];

export function isLanOrPrivateUrl(rawUrl?: string | null): boolean {
  if (!rawUrl || !rawUrl.trim()) return false;
  const trimmed = rawUrl.trim();
  if (isLoopbackUrl(trimmed)) return false;

  let hostname = '';
  try {
    const withScheme = /^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(trimmed)
      ? trimmed
      : `http://${trimmed}`;
    hostname = new URL(withScheme).hostname.toLowerCase().replace(/^\[|\]$/g, '');
  } catch {
    return false;
  }

  if (!hostname) return false;

  // IPv4 private / link-local / CGNAT
  const ipv4Match = hostname.match(/^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/);
  if (ipv4Match) {
    const a = Number(ipv4Match[1]);
    const b = Number(ipv4Match[2]);
    const c = Number(ipv4Match[3]);
    const d = Number(ipv4Match[4]);
    if (a <= 255 && b <= 255 && c <= 255 && d <= 255) {
      if (a === 10) return true;
      if (a === 172 && b >= 16 && b <= 31) return true;
      if (a === 192 && b === 168) return true;
      if (a === 169 && b === 254) return true;
      if (a === 100 && b >= 64 && b <= 127) return true;
      return false;
    }
  }

  // IPv6 ULA (fc00::/7) / link-local (fe80::/10)
  if (hostname.includes(':')) {
    if (/^f[cd][0-9a-f]{2}:/i.test(hostname) || /^fe[89ab][0-9a-f]:/i.test(hostname)) {
      return true;
    }
    return false;
  }

  // Local intranet domains or single-label hostnames
  if (
    hostname.endsWith('.local') ||
    hostname.endsWith('.lan') ||
    hostname.endsWith('.internal') ||
    hostname.endsWith('.intranet') ||
    !hostname.includes('.')
  ) {
    return true;
  }

  return false;
}

export function normalizeServerUrl(raw: string): string {
  return raw.trim().replace(/\/+$/, '');
}

export function isValidHttpServerUrl(raw: string): boolean {
  const cleaned = normalizeServerUrl(raw);
  if (!/^https?:\/\/[^/\s]+/i.test(cleaned)) return false;
  try {
    const u = new URL(cleaned);
    return (u.protocol === 'http:' || u.protocol === 'https:') && Boolean(u.hostname);
  } catch {
    return false;
  }
}

export function dedupServerUrls(urls: string[]): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const item of urls) {
    const cleaned = normalizeServerUrl(item || '');
    if (!cleaned) continue;
    let key = cleaned.toLowerCase();
    try {
      const u = new URL(cleaned);
      key = `${u.protocol.toLowerCase()}//${u.host.toLowerCase()}${u.pathname.replace(/\/+$/, '')}`;
    } catch {
      // fallback to raw lowercased string
    }
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(cleaned);
  }
  return out;
}

export function parseMultilineServerUrls(raw: string): string[] {
  if (!raw || !raw.trim()) return [];
  return dedupServerUrls(
    raw
      .split(/[\r\n,;]+/)
      .map((s) => normalizeServerUrl(s))
      .filter(Boolean),
  );
}

interface GroupOpsPwdStatus {
  loading: boolean;
  hasGroupHash: boolean;
  explicitDisabled: boolean;
  explicitEnabled: boolean;
}

const BootstrapApkPanel: React.FC<BootstrapApkPanelProps> = ({
  initialReleaseId,
  compact = false,
}) => {
  const access = useAccess();
  const canViewBootstrap = access.canAny('ota:view', 'ota:push', 'device:usb:provision');
  const canOperate = access.canAny('ota:push', 'device:usb:provision');
  const canReadRemoteConfigs = access.canAny('config:manage', 'ota:view');

  const [initializing, setInitializing] = useState(true);
  const [presetResp, setPresetResp] = useState<API.BootstrapPresetResponse | null>(null);
  const [releases, setReleases] = useState<API.ApkRelease[]>([]);
  const [tokens, setTokens] = useState<API.EnrollmentToken[]>([]);
  const [keystore, setKeystore] = useState<API.KeystoreInfo | null>(null);
  const [links, setLinks] = useState<API.BootstrapDownloadLink[]>([]);
  const [linksLoading, setLinksLoading] = useState(false);

  // 表单状态
  const [releaseId, setReleaseId] = useState<number>(
    initialReleaseId && initialReleaseId > 0 ? initialReleaseId : 0,
  );
  const [serverUrls, setServerUrls] = useState<string[]>([]);
  const [newUrlInput, setNewUrlInput] = useState('');
  const [preferLan, setPreferLan] = useState<boolean>(true);
  const [selectedTokenId, setSelectedTokenId] = useState<number | undefined>(undefined);
  const [manualEnrollmentToken, setManualEnrollmentToken] = useState<string>('');
  const [includeOpsPassword, setIncludeOpsPassword] = useState<boolean>(true);
  const [customOpsPassword, setCustomOpsPassword] = useState<string>('');
  const [fileNamePrefix, setFileNamePrefix] = useState<string>('');
  const [expireMinutes, setExpireMinutes] = useState<number>(30);
  const [maxDownloads, setMaxDownloads] = useState<number>(0);

  // 分组级管理员密码状态（当所选口令归属某分组时）
  const [groupPwdStatus, setGroupPwdStatus] = useState<GroupOpsPwdStatus>({
    loading: false,
    hasGroupHash: false,
    explicitDisabled: false,
    explicitEnabled: false,
  });

  // 操作态与结果
  const [fillingUrls, setFillingUrls] = useState(false);
  const [savingPreset, setSavingPreset] = useState(false);
  const [downloadingApk, setDownloadingApk] = useState(false);
  const [creatingLink, setCreatingLink] = useState(false);
  const [revokingToken, setRevokingToken] = useState<string | null>(null);
  const [lastDownloadInfo, setLastDownloadInfo] = useState<{
    filename: string;
    sha256: string;
    signatureChecksum: string;
    fileSize: number;
  } | null>(null);
  const [activeLink, setActiveLink] = useState<API.BootstrapDownloadLink | null>(null);
  const [qrMode, setQrMode] = useState<'lan' | 'external'>('lan');

  const agentReleases = useMemo(() => {
    const arr = releases.filter((r) => r.isAgentPackage !== false);
    arr.sort((a, b) => b.id - a.id);
    return arr;
  }, [releases]);

  const activeStableRelease = useMemo(
    () =>
      agentReleases.find((r) => r.isActive && r.channel === 'stable') ||
      agentReleases.find((r) => r.isActive) ||
      agentReleases[0] ||
      null,
    [agentReleases],
  );

  const selectedRelease = useMemo(() => {
    if (releaseId > 0) {
      return agentReleases.find((r) => r.id === releaseId) || null;
    }
    return activeStableRelease;
  }, [releaseId, agentReleases, activeStableRelease]);

  const isReleaseSigMatched = useCallback(
    (r: API.ApkRelease | null): boolean => {
      if (!r) return false;
      if (typeof r.signatureMatched === 'boolean') return r.signatureMatched;
      if (!keystore?.signatureChecksum || !r.signatureChecksum) return false;
      return keystore.signatureChecksum === r.signatureChecksum;
    },
    [keystore?.signatureChecksum],
  );

  const selectedTokenObj = useMemo(
    () => tokens.find((t) => t.id === selectedTokenId) || null,
    [tokens, selectedTokenId],
  );

  const loopbackUrls = useMemo(
    () => serverUrls.filter((u) => isLoopbackUrl(u)),
    [serverUrls],
  );

  const buildRecommendedUrls = useCallback(
    (resp: API.BootstrapPresetResponse | null, extraAccessible?: string[]): string[] => {
      const lanCandidates: string[] = [];
      const wanCandidates: string[] = [];

      const pushCandidate = (raw?: string) => {
        const cleaned = normalizeServerUrl(raw || '');
        if (!cleaned || !isValidHttpServerUrl(cleaned) || isLoopbackUrl(cleaned)) return;
        if (isLanOrPrivateUrl(cleaned)) {
          lanCandidates.push(cleaned);
        } else {
          wanCandidates.push(cleaned);
        }
      };

      (resp?.detectedLanUrls || []).forEach(pushCandidate);
      (resp?.recommendedServerUrls || []).forEach(pushCandidate);
      if (resp?.detectedExternalUrl) {
        pushCandidate(resp.detectedExternalUrl);
      }
      (extraAccessible || []).forEach(pushCandidate);

      return dedupServerUrls([...lanCandidates, ...wanCandidates]);
    },
    [],
  );

  const loadLinks = useCallback(async (selectFirstIfEmpty = false) => {
    setLinksLoading(true);
    try {
      const list = await listBootstrapLinks();
      const arr = Array.isArray(list) ? [...list] : [];
      setLinks(arr);
      if (selectFirstIfEmpty && arr.length > 0) {
        setActiveLink((prev) => prev || arr[0]);
      } else {
        setActiveLink((prev) => {
          if (!prev) return null;
          const refreshed = arr.find((item) => item.token === prev.token);
          return refreshed || null;
        });
      }
    } catch {
      // handled by apiGet
    } finally {
      setLinksLoading(false);
    }
  }, []);

  const loadAll = useCallback(async () => {
    if (!canViewBootstrap) {
      setInitializing(false);
      return;
    }
    setInitializing(true);
    try {
      const [pResp, rList, tList, ksInfo, lList] = await Promise.all([
        getBootstrapPreset().catch(() => null),
        listApkReleases({ packageScope: 'agent' }).catch(() => []),
        listEnrollmentTokens().catch(() => []),
        getKeystoreInfo().catch(() => null),
        listBootstrapLinks().catch(() => []),
      ]);

      const rArr = Array.isArray(rList) ? rList : [];
      const tArr = Array.isArray(tList) ? tList : [];
      const lArr = Array.isArray(lList) ? lList : [];

      setPresetResp(pResp);
      setReleases(rArr);
      setTokens(tArr);
      setKeystore(ksInfo);
      setLinks(lArr);
      if (lArr.length > 0) {
        setActiveLink((prev) => {
          if (prev) {
            return lArr.find((i) => i.token === prev.token) || lArr[0];
          }
          return lArr[0];
        });
      }

      const preset = pResp?.preset;

      // 1. 版本选择：initialReleaseId 优先，其次预设 releaseId，默认 0
      if (initialReleaseId && initialReleaseId > 0) {
        setReleaseId(initialReleaseId);
      } else if (preset && typeof preset.releaseId === 'number') {
        setReleaseId(preset.releaseId);
      } else {
        setReleaseId(0);
      }

      // 2. 服务器地址列表：优先预设，空则自动填充推荐地址
      const presetUrls = dedupServerUrls(preset?.serverUrls || []);
      if (presetUrls.length > 0) {
        setServerUrls(presetUrls);
      } else {
        setServerUrls(buildRecommendedUrls(pResp));
      }

      // 3. 内网优先与密码/短链选项
      setPreferLan(preset?.preferLan !== undefined ? Boolean(preset.preferLan) : true);
      setIncludeOpsPassword(
        preset?.includeOpsPassword !== undefined ? Boolean(preset.includeOpsPassword) : true,
      );
      setExpireMinutes(
        preset?.linkExpireMinutes && preset.linkExpireMinutes >= 5
          ? preset.linkExpireMinutes
          : 30,
      );
      setMaxDownloads(
        preset?.linkMaxDownloads && preset.linkMaxDownloads > 0 ? preset.linkMaxDownloads : 0,
      );
      setFileNamePrefix(preset?.fileNamePrefix || '');

      // 4. 注册口令：匹配预设 tokenId / enrollmentToken，否则自动选第一个已启用口令
      const presetTokenById =
        preset?.tokenId && preset.tokenId > 0
          ? tArr.find((t) => t.id === preset.tokenId)
          : undefined;
      const presetTokenByStr =
        !presetTokenById && preset?.enrollmentToken
          ? tArr.find((t) => t.token === preset.enrollmentToken)
          : undefined;
      const autoToken =
        presetTokenById || presetTokenByStr || tArr.find((t) => t.enabled) || tArr[0];

      if (autoToken) {
        setSelectedTokenId(autoToken.id);
        setManualEnrollmentToken('');
      } else if (preset?.enrollmentToken) {
        setSelectedTokenId(undefined);
        setManualEnrollmentToken(preset.enrollmentToken);
      } else {
        setSelectedTokenId(undefined);
        setManualEnrollmentToken('');
      }
    } finally {
      setInitializing(false);
    }
  }, [canViewBootstrap, initialReleaseId, buildRecommendedUrls]);

  useEffect(() => {
    loadAll();
  }, [loadAll]);

  useEffect(() => {
    if (initialReleaseId !== undefined) {
      setReleaseId(initialReleaseId > 0 ? initialReleaseId : 0);
    }
  }, [initialReleaseId]);

  // 选中口令归属具体分组时，检查分组级管理员密码覆盖状态（仅在具备远程配置读取权限时静默查询）
  useEffect(() => {
    const groupId = selectedTokenObj?.groupId || 0;
    if (!canReadRemoteConfigs || !groupId || groupId <= 0) {
      setGroupPwdStatus({
        loading: false,
        hasGroupHash: false,
        explicitDisabled: false,
        explicitEnabled: false,
      });
      return;
    }

    let cancelled = false;
    setGroupPwdStatus((prev) => ({ ...prev, loading: true }));
    listRemoteConfigs({ groupId }, { silent: true })
      .then((list) => {
        if (cancelled) return;
        const arr = Array.isArray(list) ? list : [];
        const hashRec = arr.find((i) => i.cfgKey === 'security.opsPasswordHash');
        const reqRec = arr.find((i) => i.cfgKey === 'security.opsPasswordRequired');
        const reqRaw = String(reqRec?.value ?? '').trim().toLowerCase();
        setGroupPwdStatus({
          loading: false,
          hasGroupHash: Boolean(String(hashRec?.value ?? '').trim()),
          explicitDisabled: ['false', '0', 'no', 'off'].includes(reqRaw),
          explicitEnabled: ['true', '1', 'yes', 'on'].includes(reqRaw),
        });
      })
      .catch(() => {
        if (!cancelled) {
          setGroupPwdStatus({
            loading: false,
            hasGroupHash: false,
            explicitDisabled: false,
            explicitEnabled: false,
          });
        }
      });

    return () => {
      cancelled = true;
    };
  }, [canReadRemoteConfigs, selectedTokenObj?.groupId]);

  // 当 activeLink 切换时，自动优先选中可用的内网/外网扫码通道
  useEffect(() => {
    if (!activeLink) return;
    if (activeLink.lanDownloadUrl) {
      setQrMode('lan');
    } else {
      setQrMode('external');
    }
  }, [activeLink?.token, activeLink?.lanDownloadUrl]);

  const handleOneClickFillUrls = async () => {
    setFillingUrls(true);
    try {
      let urls = buildRecommendedUrls(presetResp);
      if (urls.length === 0) {
        const summary = await getNetworkSummary(true).catch(() => null);
        if (summary) {
          urls = buildRecommendedUrls(presetResp, [
            summary.recommendedUrl,
            ...(summary.accessibleUrls || []),
            ...(summary.externalUrl ? [summary.externalUrl] : []),
          ]);
        }
      }
      if (urls.length === 0) {
        message.warning('未探测到可用的非回环内网或公网地址，请手动输入添加');
        return;
      }
      setServerUrls(urls);
      const lanCount = urls.filter((u) => isLanOrPrivateUrl(u)).length;
      const wanCount = urls.length - lanCount;
      message.success(`已自动填充 ${urls.length} 个服务器地址（内网 ${lanCount} 个，公网 ${wanCount} 个）`);
    } finally {
      setFillingUrls(false);
    }
  };

  const handleAddServerUrl = () => {
    const raw = newUrlInput.trim();
    if (!raw) return;
    const candidates = parseMultilineServerUrls(raw);
    if (candidates.length === 0) return;

    const invalid = candidates.filter((u) => !isValidHttpServerUrl(u));
    if (invalid.length > 0) {
      message.warning(`地址格式无效（必须以 http:// 或 https:// 开头）：${invalid[0]}`);
      return;
    }

    const merged = dedupServerUrls([...serverUrls, ...candidates]);
    const addedCount = merged.length - serverUrls.length;
    setServerUrls(merged);
    setNewUrlInput('');
    if (addedCount === 0) {
      message.info('该服务器地址已在列表中');
    } else if (candidates.some((u) => isLoopbackUrl(u))) {
      message.warning('已添加地址，但包含 localhost/127.0.0.1 回环地址，手机将无法连接');
    }
  };

  const handleMoveUrl = (index: number, delta: -1 | 1) => {
    const target = index + delta;
    if (target < 0 || target >= serverUrls.length) return;
    const next = [...serverUrls];
    const [item] = next.splice(index, 1);
    next.splice(target, 0, item);
    setServerUrls(next);
  };

  const handleRemoveUrl = (index: number) => {
    setServerUrls((prev) => prev.filter((_, i) => i !== index));
  };

  const collectAndValidatePayload = (
    forLink: boolean,
  ): API.BootstrapBuildPayload | null => {
    let effectiveUrls = [...serverUrls];
    if (effectiveUrls.length === 0 && newUrlInput.trim()) {
      const parsed = parseMultilineServerUrls(newUrlInput);
      const valid = parsed.filter((u) => isValidHttpServerUrl(u));
      if (valid.length > 0) {
        effectiveUrls = valid;
        setServerUrls(valid);
        setNewUrlInput('');
      }
    }

    if (effectiveUrls.length === 0) {
      message.warning('请至少添加一个手机可访问的服务器地址（可点击「一键填充内网 + 外网地址」）');
      return null;
    }

    const invalid = effectiveUrls.find((u) => !isValidHttpServerUrl(u));
    if (invalid) {
      message.warning(`服务器地址无效：${invalid}`);
      return null;
    }

    if (effectiveUrls.every((u) => isLoopbackUrl(u))) {
      message.error('所有服务器地址均为 localhost / 127.0.0.1 回环地址，手机安装后无法连回服务端，请改为局域网或公网地址');
      return null;
    }

    const effectiveTokenStr = selectedTokenObj?.token || manualEnrollmentToken.trim();
    if (!selectedTokenId && !effectiveTokenStr) {
      message.warning('请选择一个已启用的注册口令，或在「注册口令管理」中先创建一个口令');
      return null;
    }

    if (selectedTokenObj && !selectedTokenObj.enabled) {
      message.warning(`所选注册口令「${selectedTokenObj.name}」当前已停用，请先启用或改选其他口令`);
      return null;
    }

    if (agentReleases.length === 0) {
      message.warning('当前版本库暂无可用 Agent APK 基座包，请先在 OTA 版本管理中上传或从 GitHub 同步');
      return null;
    }

    const payload: API.BootstrapBuildPayload = {
      releaseId: releaseId || 0,
      serverUrls: effectiveUrls,
      preferLan,
      tokenId: selectedTokenId || undefined,
      enrollmentToken: effectiveTokenStr || undefined,
      includeOpsPassword,
      customOpsPassword: customOpsPassword.trim() || undefined,
      fileNamePrefix: fileNamePrefix.trim() || undefined,
    };

    if (forLink) {
      payload.expireMinutes = expireMinutes;
      payload.maxDownloads = maxDownloads || 0;
    }

    return payload;
  };

  const handleSavePreset = async () => {
    if (!canOperate) return;
    const validUrls = serverUrls.filter((u) => isValidHttpServerUrl(u));
    setSavingPreset(true);
    try {
      const saved = await saveBootstrapPreset({
        releaseId: releaseId || 0,
        serverUrls: validUrls,
        preferLan,
        tokenId: selectedTokenId || 0,
        enrollmentToken: selectedTokenObj?.token || manualEnrollmentToken.trim() || '',
        includeOpsPassword,
        linkExpireMinutes: expireMinutes,
        linkMaxDownloads: maxDownloads || 0,
        fileNamePrefix: fileNamePrefix.trim() || '',
      });
      if (saved) {
        setPresetResp((prev) => (prev ? { ...prev, preset: saved } : prev));
      }
      message.success('已保存为默认预配置 APK 预设（绝不保存临时明文密码）');
    } finally {
      setSavingPreset(false);
    }
  };

  const handleDownloadApk = async () => {
    if (!canOperate) return;
    const payload = collectAndValidatePayload(false);
    if (!payload) return;
    setDownloadingApk(true);
    try {
      const res = await downloadBootstrappedApk(payload);
      setLastDownloadInfo({
        filename: res.filename,
        sha256: res.sha256,
        signatureChecksum: res.signatureChecksum,
        fileSize: res.fileSize,
      });
      message.success(
        `专属预配置 APK「${res.filename}」已生成并开始下载${
          res.sha256 ? `（SHA-256: ${res.sha256.slice(0, 12)}...）` : ''
        }`,
      );
    } finally {
      setDownloadingApk(false);
    }
  };

  const handleCreateQrLink = async () => {
    if (!canOperate) return;
    const payload = collectAndValidatePayload(true);
    if (!payload) return;
    setCreatingLink(true);
    try {
      const created = await createBootstrapLink(payload);
      if (created) {
        setActiveLink(created);
        setQrMode(created.lanDownloadUrl ? 'lan' : 'external');
        setLinks((prev) => [created, ...prev.filter((i) => i.token !== created.token)]);
        message.success('手机扫码直装短链已生成（支持手机浏览器与微信扫码引导下载）');
      }
    } finally {
      setCreatingLink(false);
    }
  };

  const handleRevokeLink = async (token: string) => {
    if (!canOperate) return;
    setRevokingToken(token);
    try {
      await revokeBootstrapLink(token);
      message.success('临时直装短链已立即作废并清理磁盘缓存文件');
      setLinks((prev) => {
        const next = prev.filter((item) => item.token !== token);
        setActiveLink((curr) => {
          if (curr?.token === token) {
            return next[0] || null;
          }
          return curr;
        });
        return next;
      });
    } finally {
      setRevokingToken(null);
    }
  };

  // 计算当前选中口令对应的管理员密码状态展示
  const opsPasswordBadge = useMemo(() => {
    if (customOpsPassword.trim()) {
      return {
        color: 'purple' as const,
        text: '将使用本次临时覆盖密码（服务端实时加盐哈希）',
      };
    }
    const groupId = selectedTokenObj?.groupId || 0;
    if (groupId > 0) {
      if (groupPwdStatus.loading) {
        return { color: 'default' as const, text: '正在检查分组管理员密码状态...' };
      }
      if (groupPwdStatus.explicitDisabled) {
        return {
          color: 'warning' as const,
          text: `分组「${selectedTokenObj?.groupName || `#${groupId}`}」已关闭管理员密码`,
        };
      }
      if (groupPwdStatus.hasGroupHash) {
        return {
          color: 'success' as const,
          text: `分组「${selectedTokenObj?.groupName || `#${groupId}`}」已配置管理员密码`,
        };
      }
    }
    if (presetResp?.hasGlobalOpsPassword) {
      return {
        color: presetResp.globalOpsPasswordRequired ? ('success' as const) : ('blue' as const),
        text: presetResp.globalOpsPasswordRequired
          ? '已配置并启用全局管理员密码（将自动继承哈希）'
          : '已配置全局管理员密码（远程锁未强制开启）',
      };
    }
    return {
      color: 'default' as const,
      text: '后台尚未配置管理员密码（可前往远程配置设密或填写下方临时密码）',
    };
  }, [customOpsPassword, selectedTokenObj, groupPwdStatus, presetResp]);

  const currentQrUrl = useMemo(() => {
    if (!activeLink) return '';
    if (qrMode === 'lan' && activeLink.lanDownloadUrl) {
      return activeLink.lanDownloadUrl;
    }
    if (activeLink.externalDownloadUrl) {
      return activeLink.externalDownloadUrl;
    }
    if (activeLink.lanDownloadUrl) {
      return activeLink.lanDownloadUrl;
    }
    if (typeof window !== 'undefined' && activeLink.downloadPath) {
      return `${window.location.origin}${activeLink.downloadPath}`;
    }
    return activeLink.downloadPath || '';
  }, [activeLink, qrMode]);

  const linkColumns: ColumnsType<API.BootstrapDownloadLink> = [
    {
      title: '专属 APK 与版本',
      dataIndex: 'fileName',
      width: 240,
      render: (_, r) => (
        <div style={{ minWidth: 0 }}>
          <Typography.Text
            strong
            className="pm-mono"
            ellipsis={{ tooltip: r.fileName }}
            style={{ display: 'block', maxWidth: 220, fontSize: 12 }}
          >
            {r.fileName}
          </Typography.Text>
          <Space size={4} wrap style={{ marginTop: 2 }}>
            <Tag color="blue" style={{ marginInlineEnd: 0, fontSize: 11 }}>
              v{r.versionName} ({r.versionCode})
            </Tag>
            <span style={{ fontSize: 11, color: '#64748b' }}>{formatBytes(r.fileSize)}</span>
            {r.hasOpsPassword ? (
              <Tag color="green" icon={<LockOutlined />} style={{ marginInlineEnd: 0, fontSize: 11 }}>
                含管理员密码
              </Tag>
            ) : (
              <Tag style={{ marginInlineEnd: 0, fontSize: 11 }}>无内置密码</Tag>
            )}
          </Space>
        </div>
      ),
    },
    {
      title: '口令 / 分组',
      width: 150,
      render: (_, r) => (
        <div style={{ fontSize: 12 }}>
          <div>{r.tokenName || '-'}</div>
          {r.groupName ? (
            <Tag color="geekblue" style={{ marginInlineEnd: 0, fontSize: 11, marginTop: 2 }}>
              {r.groupName}
            </Tag>
          ) : (
            <Typography.Text type="secondary" style={{ fontSize: 11 }}>
              默认分组
            </Typography.Text>
          )}
        </div>
      ),
    },
    {
      title: '内置服务器地址',
      dataIndex: 'serverUrls',
      width: 190,
      render: (_, r) => {
        const urls = r.serverUrls || [];
        return (
          <Tooltip
            title={
              <div>
                <div style={{ marginBottom: 4 }}>
                  策略：{r.preferLan ? '内网优先（回到 Wi-Fi 空闲回切）' : '按顺序连接'}
                </div>
                {urls.map((u, idx) => (
                  <div key={u} className="pm-mono" style={{ fontSize: 11 }}>
                    {idx + 1}. {u}
                  </div>
                ))}
              </div>
            }
          >
            <Space size={4} wrap>
              <Tag color="cyan" style={{ marginInlineEnd: 0 }}>
                {urls.length} 个地址
              </Tag>
              {r.preferLan && (
                <Tag color="blue" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                  内网优先
                </Tag>
              )}
            </Space>
          </Tooltip>
        );
      },
    },
    {
      title: '已下载 / 上限',
      width: 105,
      render: (_, r) => (
        <span className="pm-mono" style={{ fontSize: 12, whiteSpace: 'nowrap' }}>
          {r.downloadCount} / {r.maxDownloads > 0 ? r.maxDownloads : '不限'}
        </span>
      ),
    },
    {
      title: '过期时间',
      dataIndex: 'expiresAt',
      width: 150,
      render: (_, r) => (
        <div style={{ fontSize: 12 }}>
          <div>{formatTime(r.expiresAt, 'MM-DD HH:mm:ss')}</div>
          <Typography.Text type="secondary" style={{ fontSize: 11 }}>
            {formatRelativeTime(r.expiresAt)}
          </Typography.Text>
        </div>
      ),
    },
    {
      title: '操作',
      width: 185,
      render: (_, r) => {
        const preferredCopyUrl =
          r.lanDownloadUrl ||
          r.externalDownloadUrl ||
          (typeof window !== 'undefined' ? `${window.location.origin}${r.downloadPath}` : r.downloadPath);
        return (
          <Space size={4} wrap={false}>
            <Button
              type="link"
              size="small"
              style={{ paddingInline: 2 }}
              icon={<QrcodeOutlined />}
              onClick={() => {
                setActiveLink(r);
                setQrMode(r.lanDownloadUrl ? 'lan' : 'external');
              }}
            >
              二维码
            </Button>
            <Button
              type="link"
              size="small"
              style={{ paddingInline: 2 }}
              icon={<CopyOutlined />}
              onClick={() => copyText(preferredCopyUrl, '已复制限时下载链接')}
            >
              复制
            </Button>
            {canOperate && (
              <Popconfirm
                title="确认立即作废该限时直装短链？"
                description="作废后手机将无法再通过该二维码下载，且服务端立即删除临时 APK 文件。"
                okText="立即作废"
                okButtonProps={{ danger: true }}
                onConfirm={() => handleRevokeLink(r.token)}
              >
                <Button
                  type="link"
                  size="small"
                  danger
                  style={{ paddingInline: 2 }}
                  loading={revokingToken === r.token}
                >
                  立即作废
                </Button>
              </Popconfirm>
            )}
          </Space>
        );
      },
    },
  ];

  if (initializing) {
    return (
      <div style={{ padding: '48px 0', textAlign: 'center' }}>
        <Spin tip="正在加载预配置 APK 预设、版本库与网络地址..." />
      </div>
    );
  }

  if (!canViewBootstrap) {
    return (
      <Alert
        type="warning"
        showIcon
        message="无权访问预配置 APK 功能"
        description="需要具备 OTA 查看/推送（ota:view / ota:push）或设备配机（device:usb:provision）权限才可查看或生成预配置 APK。"
      />
    );
  }

  return (
    <Space direction="vertical" size={compact ? 14 : 18} style={{ width: '100%' }}>
      <Alert
        type="info"
        showIcon
        message="纯净基座安全隔离 · 纯 Go 毫秒级重签名注入"
        description="生成的专属 APK 会以 v1+v2+v3 企业签名写入 assets/pm_bootstrap.json（含多服务器地址、注册口令与加盐 SHA-256 管理员密码哈希，绝不写入明文密码）。OTA 版本库与 OSS/R2 原始基座包完全不受影响；手机安装打开即自动按内网优先接入，默认进入极简锁屏界面。"
      />

      {agentReleases.length === 0 && (
        <Alert
          type="warning"
          showIcon
          message="当前版本库中暂无 Agent APK 基座包"
          description={
            <Space wrap>
              <span>请先在「OTA 版本管理」上传或从 GitHub 同步至少一个 Agent 客户端 APK。</span>
              <Button
                type="link"
                size="small"
                style={{ padding: 0, height: 'auto' }}
                onClick={() => history.push('/ota/releases')}
              >
                前往 OTA 版本管理 →
              </Button>
            </Space>
          }
        />
      )}

      <Row gutter={[compact ? 16 : 20, compact ? 16 : 20]} align="stretch">
        {/* 左侧：预配置参数表单 */}
        <Col xs={24} xl={compact ? 14 : 14}>
          <ProCard
            bordered
            bodyStyle={{ padding: compact ? '14px 16px' : '18px 20px' }}
            title={
              <Space size={8}>
                <AndroidOutlined style={{ color: '#1677ff' }} />
                <span>预配置 APK 注入参数</span>
              </Space>
            }
            extra={
              <Tooltip title="刷新预设、版本、口令与短链列表">
                <Button size="small" icon={<ReloadOutlined />} onClick={loadAll}>
                  刷新
                </Button>
              </Tooltip>
            }
          >
            <Space direction="vertical" size={16} style={{ width: '100%' }}>
              {/* 1. 基座 Agent APK 版本 & 注册口令（两列栅格） */}
              <Row gutter={[14, 12]}>
                <Col xs={24} md={12}>
                  <div style={{ marginBottom: 6, fontWeight: 500, fontSize: 13 }}>
                    基座 Agent APK 版本
                  </div>
                  <Select
                    style={{ width: '100%' }}
                    value={releaseId}
                    onChange={setReleaseId}
                    optionLabelProp="label"
                    options={[
                      {
                        value: 0,
                        label: activeStableRelease
                          ? `自动使用当前生效 Stable (v${activeStableRelease.versionName})`
                          : '自动使用当前生效 Stable Agent 包',
                        title: '自动使用当前生效 Stable Agent 包',
                      },
                      ...agentReleases.map((r) => ({
                        value: r.id,
                        label: `v${r.versionName} (${r.versionCode}) · ${r.channel}${
                          r.isActive ? ' [生效]' : ''
                        }`,
                        release: r,
                      })),
                    ]}
                    optionRender={(option) => {
                      const rel = (option.data as any).release as API.ApkRelease | undefined;
                      if (!rel) {
                        return (
                          <Space wrap size={6}>
                            <Tag color="green" style={{ marginInlineEnd: 0 }}>
                              自动优选
                            </Tag>
                            <span>当前生效 Stable Agent 包</span>
                            {activeStableRelease && (
                              <Tag color="blue" style={{ marginInlineEnd: 0 }}>
                                v{activeStableRelease.versionName}
                              </Tag>
                            )}
                          </Space>
                        );
                      }
                      const matched = isReleaseSigMatched(rel);
                      return (
                        <div
                          style={{
                            display: 'flex',
                            justifyContent: 'space-between',
                            alignItems: 'center',
                            gap: 6,
                          }}
                        >
                          <Space size={4} wrap>
                            <span style={{ fontWeight: 500 }}>v{rel.versionName}</span>
                            <span className="pm-mono" style={{ fontSize: 11, color: '#64748b' }}>
                              ({rel.versionCode})
                            </span>
                            <Tag
                              color={rel.channel === 'stable' ? 'blue' : 'orange'}
                              style={{ marginInlineEnd: 0, fontSize: 11 }}
                            >
                              {rel.channel}
                            </Tag>
                            {rel.isActive && (
                              <Tag color="green" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                                生效
                              </Tag>
                            )}
                          </Space>
                          <Tag
                            color={matched ? 'success' : 'warning'}
                            style={{ marginInlineEnd: 0, fontSize: 11 }}
                          >
                            {matched ? '签名一致' : '重签后一致'}
                          </Tag>
                        </div>
                      );
                    }}
                  />
                  {selectedRelease && (
                    <Space wrap size={6} style={{ marginTop: 6 }}>
                      {isReleaseSigMatched(selectedRelease) ? (
                        <Tag
                          color="success"
                          icon={<SafetyCertificateOutlined />}
                          style={{ marginInlineEnd: 0, fontSize: 11 }}
                        >
                          企业签名一致
                        </Tag>
                      ) : (
                        <Tag
                          color="warning"
                          icon={<WarningOutlined />}
                          style={{ marginInlineEnd: 0, fontSize: 11 }}
                        >
                          生成时将自动使用企业密钥统一重签
                        </Tag>
                      )}
                      <Typography.Text type="secondary" style={{ fontSize: 11 }}>
                        基座大小 {formatBytes(selectedRelease.fileSize)}
                      </Typography.Text>
                    </Space>
                  )}
                </Col>

                <Col xs={24} md={12}>
                  <div style={{ marginBottom: 6, fontWeight: 500, fontSize: 13 }}>
                    <Space size={4}>
                      <KeyOutlined style={{ color: '#1677ff' }} />
                      <span>内置注册口令 (Enrollment Token)</span>
                    </Space>
                  </div>
                  <Select
                    style={{ width: '100%' }}
                    showSearch
                    optionFilterProp="searchText"
                    placeholder="选择已启用的注册口令"
                    value={selectedTokenId}
                    onChange={(val) => {
                      setSelectedTokenId(val);
                      setManualEnrollmentToken('');
                    }}
                    options={tokens.map((t) => ({
                      value: t.id,
                      searchText: `${t.name} ${t.token} ${t.groupName || ''}`,
                      label: `${t.name}${t.groupName ? ` · ${t.groupName}` : ''} (${t.usedCount}/${
                        t.maxUses > 0 ? t.maxUses : '不限'
                      })`,
                      tokenItem: t,
                    }))}
                    optionRender={(option) => {
                      const item = (option.data as any).tokenItem as API.EnrollmentToken;
                      return (
                        <div
                          style={{
                            display: 'flex',
                            justifyContent: 'space-between',
                            alignItems: 'center',
                            gap: 6,
                          }}
                        >
                          <Space size={4} wrap>
                            <span style={{ fontWeight: 500 }}>{item.name}</span>
                            {item.groupName && (
                              <Tag color="blue" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                                {item.groupName}
                              </Tag>
                            )}
                            {!item.enabled && (
                              <Tag color="error" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                                已停用
                              </Tag>
                            )}
                          </Space>
                          <Typography.Text type="secondary" style={{ fontSize: 11 }}>
                            已用 {item.usedCount} / {item.maxUses > 0 ? item.maxUses : '不限'}
                          </Typography.Text>
                        </div>
                      );
                    }}
                  />
                  {selectedTokenObj ? (
                    <Space wrap size={6} style={{ marginTop: 6 }}>
                      <Tag color="blue" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                        入库分组：{selectedTokenObj.groupName || '默认分组'}
                      </Tag>
                      <Tag style={{ marginInlineEnd: 0, fontSize: 11 }}>
                        额度：{selectedTokenObj.usedCount} /{' '}
                        {selectedTokenObj.maxUses > 0 ? selectedTokenObj.maxUses : '不限'}
                      </Tag>
                    </Space>
                  ) : manualEnrollmentToken ? (
                    <Typography.Text type="secondary" style={{ fontSize: 11, display: 'block', marginTop: 6 }}>
                      当前使用预设手工口令：<code className="pm-mono">{manualEnrollmentToken}</code>
                    </Typography.Text>
                  ) : (
                    <Typography.Text type="warning" style={{ fontSize: 11, display: 'block', marginTop: 6 }}>
                      尚未选择注册口令，请先在「注册口令管理」创建并启用口令
                    </Typography.Text>
                  )}
                </Col>
              </Row>

              {/* 2. 多服务器有序地址编辑器 */}
              <div
                style={{
                  background: '#f8fafc',
                  border: '1px solid #e2e8f0',
                  borderRadius: 10,
                  padding: '12px 14px',
                }}
              >
                <div
                  style={{
                    display: 'flex',
                    justifyContent: 'space-between',
                    alignItems: 'center',
                    flexWrap: 'wrap',
                    gap: 8,
                    marginBottom: 10,
                  }}
                >
                  <Space size={6}>
                    <GlobalOutlined style={{ color: '#1677ff' }} />
                    <Typography.Text strong style={{ fontSize: 13 }}>
                      多服务器接入地址列表（按优先级从上到下尝试）
                    </Typography.Text>
                  </Space>
                  <Button
                    size="small"
                    type="primary"
                    ghost
                    icon={<ThunderboltOutlined />}
                    loading={fillingUrls}
                    onClick={handleOneClickFillUrls}
                  >
                    一键填充内网 + 外网地址
                  </Button>
                </div>

                {serverUrls.length > 0 ? (
                  <Space direction="vertical" size={6} style={{ width: '100%', marginBottom: 10 }}>
                    {serverUrls.map((url, idx) => {
                      const loopback = isLoopbackUrl(url);
                      const lan = !loopback && isLanOrPrivateUrl(url);
                      return (
                        <div
                          key={`${url}-${idx}`}
                          style={{
                            display: 'flex',
                            alignItems: 'center',
                            justifyContent: 'space-between',
                            gap: 8,
                            background: loopback ? '#fef2f2' : '#ffffff',
                            border: `1px solid ${loopback ? '#fecaca' : '#e2e8f0'}`,
                            borderRadius: 8,
                            padding: '6px 10px',
                          }}
                        >
                          <Space size={6} style={{ minWidth: 0, flex: 1 }}>
                            <Tag style={{ marginInlineEnd: 0, fontSize: 11 }}>#{idx + 1}</Tag>
                            {loopback ? (
                              <Tag color="error" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                                回环不可达
                              </Tag>
                            ) : lan ? (
                              <Tag
                                color="blue"
                                icon={<WifiOutlined />}
                                style={{ marginInlineEnd: 0, fontSize: 11 }}
                              >
                                内网
                              </Tag>
                            ) : (
                              <Tag
                                color="green"
                                icon={<GlobalOutlined />}
                                style={{ marginInlineEnd: 0, fontSize: 11 }}
                              >
                                公网
                              </Tag>
                            )}
                            <Typography.Text
                              className="pm-mono"
                              ellipsis={{ tooltip: url }}
                              style={{ fontSize: 12, maxWidth: '100%' }}
                            >
                              {url}
                            </Typography.Text>
                          </Space>

                          <Space size={2} wrap={false}>
                            <Tooltip title="提高优先级">
                              <Button
                                size="small"
                                type="text"
                                disabled={idx === 0}
                                icon={<ArrowUpOutlined />}
                                onClick={() => handleMoveUrl(idx, -1)}
                              />
                            </Tooltip>
                            <Tooltip title="降低优先级">
                              <Button
                                size="small"
                                type="text"
                                disabled={idx === serverUrls.length - 1}
                                icon={<ArrowDownOutlined />}
                                onClick={() => handleMoveUrl(idx, 1)}
                              />
                            </Tooltip>
                            <Tooltip title="移除地址">
                              <Button
                                size="small"
                                type="text"
                                danger
                                icon={<DeleteOutlined />}
                                onClick={() => handleRemoveUrl(idx)}
                              />
                            </Tooltip>
                          </Space>
                        </div>
                      );
                    })}
                  </Space>
                ) : (
                  <div
                    style={{
                      background: '#ffffff',
                      border: '1px dashed #cbd5e1',
                      borderRadius: 8,
                      padding: '12px',
                      textAlign: 'center',
                      color: '#64748b',
                      fontSize: 12,
                      marginBottom: 10,
                    }}
                  >
                    暂未添加服务器地址，可点击右上角「一键填充内网 + 外网地址」或在下方手动添加
                  </div>
                )}

                <Space.Compact style={{ width: '100%' }}>
                  <Input
                    value={newUrlInput}
                    onChange={(e) => setNewUrlInput(e.target.value)}
                    onPressEnter={handleAddServerUrl}
                    placeholder="输入 http://192.168.x.x:5000 或 https://pm.yourcompany.com（支持逗号/换行批量粘贴）"
                  />
                  <Button icon={<PlusOutlined />} onClick={handleAddServerUrl}>
                    添加地址
                  </Button>
                </Space.Compact>

                {loopbackUrls.length > 0 && (
                  <Alert
                    type="error"
                    showIcon
                    style={{ marginTop: 10 }}
                    message="检测到 localhost / 127.0.0.1 回环地址，手机安装后无法通过回环地址连接电脑，请删除或替换为局域网 / 公网地址！"
                  />
                )}

                <div
                  style={{
                    display: 'flex',
                    justifyContent: 'space-between',
                    alignItems: 'center',
                    gap: 12,
                    marginTop: 12,
                    paddingTop: 10,
                    borderTop: '1px solid #e2e8f0',
                  }}
                >
                  <div>
                    <div style={{ fontSize: 13, fontWeight: 500 }}>
                      优先连接内网地址（回到公司 Wi-Fi 空闲自动回切）
                    </div>
                    <div style={{ fontSize: 12, color: '#64748b' }}>
                      建连时内网地址 1.8s 短超时优先探测，不通自动切公网备用；切回公司 Wi-Fi 且无活跃代理流时自动平滑回切内网
                    </div>
                  </div>
                  <Switch checked={preferLan} onChange={setPreferLan} />
                </div>
              </div>

              {/* 3. 管理员密码保护配置 */}
              <div
                style={{
                  background: '#ffffff',
                  border: '1px solid #e2e8f0',
                  borderRadius: 10,
                  padding: '12px 14px',
                }}
              >
                <div
                  style={{
                    display: 'flex',
                    justifyContent: 'space-between',
                    alignItems: 'center',
                    flexWrap: 'wrap',
                    gap: 8,
                    marginBottom: 10,
                  }}
                >
                  <Space size={6}>
                    <LockOutlined style={{ color: '#2563eb' }} />
                    <Typography.Text strong style={{ fontSize: 13 }}>
                      客户端管理员密码保护（默认极简锁屏）
                    </Typography.Text>
                  </Space>
                  <Tag color={opsPasswordBadge.color} style={{ marginInlineEnd: 0 }}>
                    {opsPasswordBadge.text}
                  </Tag>
                </div>

                <Checkbox
                  checked={includeOpsPassword}
                  onChange={(e) => setIncludeOpsPassword(e.target.checked)}
                >
                  <b>自动内置当前管理员密码哈希（离线生效）</b>
                </Checkbox>
                <div style={{ fontSize: 12, color: '#64748b', marginTop: 4, marginLeft: 24 }}>
                  新手机首次安装即受保护，首页默认展示精简状态卡与业务归属档案；需输入管理员密码才展开流量、硬件/网络、健康检查与运维诊断。APK 内仅写入加盐 SHA-256 哈希，反编译也无法还原明文。
                </div>

                <div style={{ marginTop: 12 }}>
                  <div style={{ fontSize: 12, color: '#475569', marginBottom: 6 }}>
                    本次覆盖临时管理员密码（可选，留空则自动继承上方当前管理员密码哈希）：
                  </div>
                  <Input.Password
                    value={customOpsPassword}
                    onChange={(e) => setCustomOpsPassword(e.target.value)}
                    placeholder="留空不覆盖；填写后由服务端实时加盐 SHA-256 哈希，绝不落库、绝不存明文"
                    autoComplete="new-password"
                  />
                </div>
              </div>

              {/* 4. 打包前缀与扫码短链有效期（多列栅格） */}
              <Row gutter={[14, 12]}>
                <Col xs={24} md={8}>
                  <div style={{ marginBottom: 6, fontWeight: 500, fontSize: 13 }}>
                    文件名前缀（可选）
                  </div>
                  <Input
                    value={fileNamePrefix}
                    onChange={(e) => setFileNamePrefix(e.target.value)}
                    placeholder="如 east-live"
                    maxLength={40}
                  />
                </Col>
                <Col xs={24} md={8}>
                  <div style={{ marginBottom: 6, fontWeight: 500, fontSize: 13 }}>
                    扫码短链有效期
                  </div>
                  <Select
                    style={{ width: '100%' }}
                    value={expireMinutes}
                    onChange={setExpireMinutes}
                    options={TTL_OPTIONS}
                  />
                </Col>
                <Col xs={24} md={8}>
                  <div style={{ marginBottom: 6, fontWeight: 500, fontSize: 13 }}>
                    最大下载次数（0=不限）
                  </div>
                  <InputNumber
                    style={{ width: '100%' }}
                    min={0}
                    max={10000}
                    precision={0}
                    value={maxDownloads}
                    onChange={(v) => setMaxDownloads(typeof v === 'number' ? v : 0)}
                    placeholder="0 表示不限制"
                  />
                </Col>
              </Row>

              {/* 5. 三个主操作按钮 */}
              <div
                style={{
                  display: 'flex',
                  flexWrap: 'wrap',
                  gap: 10,
                  paddingTop: 6,
                  borderTop: '1px solid #f1f5f9',
                }}
              >
                <Tooltip title={!canOperate ? '当前账号无 OTA 推送或设备配机权限' : undefined}>
                  <Button
                    icon={<SaveOutlined />}
                    loading={savingPreset}
                    disabled={!canOperate}
                    onClick={handleSavePreset}
                  >
                    保存为默认预设
                  </Button>
                </Tooltip>
                <Tooltip title={!canOperate ? '当前账号无 OTA 推送或设备配机权限' : undefined}>
                  <Button
                    icon={<DownloadOutlined />}
                    loading={downloadingApk}
                    disabled={!canOperate || agentReleases.length === 0}
                    onClick={handleDownloadApk}
                  >
                    直接下载专属 APK
                  </Button>
                </Tooltip>
                <Tooltip title={!canOperate ? '当前账号无 OTA 推送或设备配机权限' : undefined}>
                  <Button
                    type="primary"
                    icon={<QrcodeOutlined />}
                    loading={creatingLink}
                    disabled={!canOperate || agentReleases.length === 0}
                    onClick={handleCreateQrLink}
                  >
                    生成手机扫码直装二维码
                  </Button>
                </Tooltip>
              </div>

              {lastDownloadInfo && (
                <Alert
                  type="success"
                  showIcon
                  closable
                  onClose={() => setLastDownloadInfo(null)}
                  message={`最近直下完成：${lastDownloadInfo.filename} (${formatBytes(
                    lastDownloadInfo.fileSize,
                  )})`}
                  description={
                    <Space direction="vertical" size={2} style={{ fontSize: 12 }}>
                      {lastDownloadInfo.sha256 && (
                        <div>
                          SHA-256：
                          <Typography.Text copyable code className="pm-mono" style={{ fontSize: 11 }}>
                            {lastDownloadInfo.sha256}
                          </Typography.Text>
                        </div>
                      )}
                      {lastDownloadInfo.signatureChecksum && (
                        <div>
                          SIGNATURE_CHECKSUM：
                          <Typography.Text copyable code className="pm-mono" style={{ fontSize: 11 }}>
                            {lastDownloadInfo.signatureChecksum}
                          </Typography.Text>
                        </div>
                      )}
                    </Space>
                  }
                />
              )}
            </Space>
          </ProCard>
        </Col>

        {/* 右侧：手机扫码直装二维码卡片 */}
        <Col xs={24} xl={compact ? 10 : 10}>
          <ProCard
            bordered
            style={{ height: '100%' }}
            bodyStyle={{
              padding: compact ? '14px 16px' : '18px 20px',
              display: 'flex',
              flexDirection: 'column',
              justifyContent: 'space-between',
            }}
            title={
              <Space size={8}>
                <QrcodeOutlined style={{ color: '#1677ff' }} />
                <span>手机扫码直装二维码</span>
              </Space>
            }
            extra={
              activeLink && canOperate ? (
                <Popconfirm
                  title="确认立即作废当前二维码短链？"
                  description="作废后手机扫码将无法继续下载，临时 APK 将从服务端立即删除。"
                  okText="立即作废"
                  okButtonProps={{ danger: true }}
                  onConfirm={() => handleRevokeLink(activeLink.token)}
                >
                  <Button
                    size="small"
                    danger
                    loading={revokingToken === activeLink.token}
                  >
                    立即作废
                  </Button>
                </Popconfirm>
              ) : null
            }
          >
            {activeLink ? (
              <div style={{ textAlign: 'center' }}>
                <div style={{ marginBottom: 14 }}>
                  <Segmented
                    block
                    size={compact ? 'small' : 'middle'}
                    value={qrMode}
                    onChange={(v) => setQrMode(v as 'lan' | 'external')}
                    options={[
                      {
                        label: '内网扫码（连公司 Wi-Fi 推荐）',
                        value: 'lan',
                        disabled: !activeLink.lanDownloadUrl,
                      },
                      {
                        label: '外网扫码',
                        value: 'external',
                        disabled: !activeLink.externalDownloadUrl && !activeLink.downloadPath,
                      },
                    ]}
                  />
                </div>

                <div
                  style={{
                    display: 'inline-block',
                    padding: 16,
                    background: '#ffffff',
                    border: '1px solid #e2e8f0',
                    borderRadius: 14,
                    boxShadow: '0 6px 20px rgba(15, 23, 42, 0.06)',
                    maxWidth: '100%',
                  }}
                >
                  {currentQrUrl ? (
                    <QRCodeSVG
                      value={currentQrUrl}
                      size={compact ? 188 : 216}
                      level="M"
                      style={{ maxWidth: '100%', height: 'auto', display: 'block' }}
                    />
                  ) : (
                    <Empty description="暂无可用二维码链接" />
                  )}
                </div>

                <div style={{ marginTop: 12, textAlign: 'left' }}>
                  <div
                    className="pm-mono"
                    style={{
                      fontSize: 11,
                      color: '#334155',
                      background: '#f8fafc',
                      border: '1px solid #e2e8f0',
                      borderRadius: 6,
                      padding: '6px 8px',
                      wordBreak: 'break-all',
                    }}
                  >
                    {currentQrUrl}
                  </div>
                  <Space wrap style={{ width: '100%', marginTop: 8 }}>
                    <Button
                      size="small"
                      type="primary"
                      ghost
                      icon={<CopyOutlined />}
                      onClick={() => copyText(currentQrUrl, '已复制手机直装链接')}
                    >
                      复制当前链接
                    </Button>
                    <Button
                      size="small"
                      icon={<LinkOutlined />}
                      href={currentQrUrl}
                      target="_blank"
                      rel="noopener noreferrer"
                    >
                      浏览器打开下载
                    </Button>
                  </Space>
                </div>

                <Divider style={{ margin: '12px 0' }} />

                <div
                  style={{
                    textAlign: 'left',
                    background: '#f8fafc',
                    border: '1px solid #e2e8f0',
                    borderRadius: 8,
                    padding: '10px 12px',
                    fontSize: 12,
                  }}
                >
                  <Space wrap size={[6, 6]} style={{ marginBottom: 8 }}>
                    <Tag color="blue" style={{ marginInlineEnd: 0 }}>
                      v{activeLink.versionName} ({activeLink.versionCode})
                    </Tag>
                    <Tag style={{ marginInlineEnd: 0 }}>{formatBytes(activeLink.fileSize)}</Tag>
                    {activeLink.groupName && (
                      <Tag color="geekblue" style={{ marginInlineEnd: 0 }}>
                        {activeLink.groupName}
                      </Tag>
                    )}
                    {activeLink.hasOpsPassword ? (
                      <Tag
                        color="success"
                        icon={<CheckCircleOutlined />}
                        style={{ marginInlineEnd: 0 }}
                      >
                        已内置管理员密码哈希
                      </Tag>
                    ) : (
                      <Tag style={{ marginInlineEnd: 0 }}>未内置密码</Tag>
                    )}
                  </Space>

                  <div style={{ color: '#475569', lineHeight: 1.7 }}>
                    <div>
                      下载统计：
                      <b className="pm-mono">
                        {activeLink.downloadCount} /{' '}
                        {activeLink.maxDownloads > 0 ? activeLink.maxDownloads : '不限'}
                      </b>{' '}
                      次
                    </div>
                    <div>
                      过期时间：
                      <b>{formatTime(activeLink.expiresAt)}</b>（{formatRelativeTime(activeLink.expiresAt)}）
                    </div>
                    <div>
                      内置地址：
                      <b>{(activeLink.serverUrls || []).length} 个</b>（
                      {activeLink.preferLan ? '内网优先 + Wi-Fi 空闲回切' : '按顺序尝试'}）
                    </div>
                  </div>
                </div>

                <Alert
                  type="info"
                  showIcon
                  style={{ marginTop: 10, textAlign: 'left' }}
                  message="支持系统相机、手机浏览器或微信扫码：微信内置浏览器会自动弹出外跳系统浏览器下载引导页。"
                />
              </div>
            ) : (
              <div style={{ textAlign: 'center', padding: '56px 16px', color: '#94a3b8' }}>
                <QrcodeOutlined style={{ fontSize: 52, marginBottom: 12 }} />
                <div style={{ fontSize: 14, color: '#475569', marginBottom: 6 }}>
                  尚未生成手机扫码直装二维码
                </div>
                <div style={{ fontSize: 12 }}>
                  在左侧确认多服务器地址、注册口令与管理员密码策略后，点击「生成手机扫码直装二维码」即可实时产出 192-bit 限时短链。
                </div>
              </div>
            )}
          </ProCard>
        </Col>
      </Row>

      {/* 底部：当前生效的限时临时短链列表 */}
      <ProCard
        bordered
        bodyStyle={{ padding: compact ? '10px 12px' : '12px 16px' }}
        title={
          <Space size={8}>
            <LinkOutlined style={{ color: '#1677ff' }} />
            <span>当前生效的限时直装短链</span>
            <Tag color="blue" style={{ marginInlineEnd: 0 }}>
              {links.length}
            </Tag>
          </Space>
        }
        extra={
          <Button
            size="small"
            icon={<ReloadOutlined />}
            loading={linksLoading}
            onClick={() => loadLinks(false)}
          >
            刷新短链
          </Button>
        }
      >
        <Table<API.BootstrapDownloadLink>
          rowKey="token"
          size="small"
          loading={linksLoading}
          dataSource={links}
          columns={linkColumns}
          pagination={false}
          scroll={{ x: 860 }}
          locale={{
            emptyText: (
              <Empty
                image={Empty.PRESENTED_IMAGE_SIMPLE}
                description="暂无生效中的限时直装短链（过期或作废后会自动清理磁盘临时 APK）"
              />
            ),
          }}
        />
      </ProCard>
    </Space>
  );
};

export default BootstrapApkPanel;
