import {
  ApiOutlined,
  ArrowLeftOutlined,
  ArrowRightOutlined,
  CheckCircleFilled,
  CheckCircleOutlined,
  CheckOutlined,
  CloseCircleFilled,
  CloudServerOutlined,
  DatabaseOutlined,
  ExclamationCircleFilled,
  HddOutlined,
  KeyOutlined,
  LockOutlined,
  MailOutlined,
  PhoneOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
  SettingOutlined,
  UserOutlined,
} from '@ant-design/icons';
import { history, useModel } from '@umijs/max';
import type { InputRef } from 'antd';
import {
  Alert,
  Button,
  Collapse,
  Form,
  Input,
  InputNumber,
  Radio,
  Select,
  Space,
  Spin,
  Steps,
  Switch,
  Tag,
  Tooltip,
  message,
} from 'antd';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { clearToken, getToken, setToken } from '@/services/api';
import { getBootstrapStatus, getCurrentUser } from '@/services/auth';
import { completeSetup, getSetupStatus, testSetupDatabase } from '@/services/setup';
import './index.less';

interface DbFormState {
  driver: API.SetupDbDriver;
  usePreconfigured: boolean;
  useRawDsn: boolean;
  rawDsn: string;
  sqlitePath: string;
  host: string;
  port?: number;
  database: string;
  username: string;
  password: string;
  sslMode: string;
  charset: string;
}

interface AdminFormState {
  username: string;
  displayName: string;
  password: string;
  confirmPassword: string;
  email: string;
  phone: string;
}

interface SiteFormState {
  externalUrl: string;
  enrollmentToken: string;
  socks5Enabled: boolean;
  socks5UnifiedAddr: string;
  socks5PublicHost: string;
  rpId: string;
  rpOrigin: string;
  rpDisplayName: string;
}

const DB_ENGINES: {
  key: API.SetupDbDriver;
  title: string;
  badge: string;
  badgeVariant: 'primary' | 'pro' | 'default';
  desc: string;
  icon: React.ReactNode;
}[] = [
  {
    key: 'sqlite',
    title: 'SQLite',
    badge: '零依赖默认',
    badgeVariant: 'primary',
    desc: '内置纯 Go SQLite (WAL)，单文件即开即用，适合单机及中小规模部署',
    icon: <HddOutlined />,
  },
  {
    key: 'postgres',
    title: 'PostgreSQL',
    badge: '生产推荐',
    badgeVariant: 'pro',
    desc: '高并发与强一致性表现卓越，推荐企业级集群与中大规模设备管控',
    icon: <DatabaseOutlined />,
  },
  {
    key: 'mysql',
    title: 'MySQL',
    badge: '企业兼容',
    badgeVariant: 'default',
    desc: '全面兼容 MySQL 8.0+ / MariaDB，便于接入既有企业数据库体系',
    icon: <CloudServerOutlined />,
  },
];

const ENGINE_LABELS: Record<API.SetupDbDriver, string> = {
  sqlite: 'SQLite',
  postgres: 'PostgreSQL',
  mysql: 'MySQL',
};

function normalizeDriver(raw?: string): API.SetupDbDriver {
  const lower = (raw || '').trim().toLowerCase();
  if (lower === 'postgres' || lower === 'postgresql' || lower === 'pg') return 'postgres';
  if (lower === 'mysql' || lower === 'mariadb') return 'mysql';
  return 'sqlite';
}

function generateEnrollmentToken(): string {
  const alphabet = 'ABCDEFGHJKLMNPQRSTUVWXYZ23456789';
  const seg = (len: number) => {
    const bytes = new Uint8Array(len);
    if (typeof window !== 'undefined' && window.crypto?.getRandomValues) {
      window.crypto.getRandomValues(bytes);
    } else {
      for (let i = 0; i < len; i += 1) {
        bytes[i] = Math.floor(Math.random() * 256);
      }
    }
    let out = '';
    for (let i = 0; i < len; i += 1) {
      out += alphabet[bytes[i] % alphabet.length];
    }
    return out;
  };
  return `PM-${seg(4)}-${seg(4)}-${seg(4)}`;
}

function deriveRpFromExternalUrl(rawUrl?: string): { rpId: string; rpOrigin: string } {
  const trimmed = (rawUrl || '').trim();
  if (!trimmed) return { rpId: '', rpOrigin: '' };
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
      return { rpId: '', rpOrigin: '' };
    }
    return {
      rpId: parsed.hostname,
      rpOrigin: parsed.origin,
    };
  } catch {
    return { rpId: '', rpOrigin: '' };
  }
}

function evaluatePasswordStrength(pwd: string): {
  level: 0 | 1 | 2 | 3;
  label: string;
  color: string;
  hint: string;
} {
  if (!pwd) {
    return {
      level: 0,
      label: '',
      color: '#cbd5e1',
      hint: '密码至少 8 位，支持直接粘贴密码管理器生成的强密码',
    };
  }
  const len = pwd.length;
  if (len < 8) {
    return {
      level: 1,
      label: '弱',
      color: '#ef4444',
      hint: `还需至少 ${8 - len} 位字符`,
    };
  }
  let classes = 0;
  if (/[a-z]/.test(pwd)) classes += 1;
  if (/[A-Z]/.test(pwd)) classes += 1;
  if (/[0-9]/.test(pwd)) classes += 1;
  if (/[^a-zA-Z0-9]/.test(pwd)) classes += 1;

  if ((len >= 10 && classes >= 3) || (len >= 12 && classes >= 2)) {
    return {
      level: 3,
      label: '强',
      color: '#22c55e',
      hint: '高强度密码，安全性优秀',
    };
  }
  if (classes >= 2 || len >= 12) {
    return {
      level: 2,
      label: '中',
      color: '#eab308',
      hint: '强度中等，建议组合大小写字母、数字与符号',
    };
  }
  return {
    level: 1,
    label: '弱',
    color: '#f97316',
    hint: '建议增加大小写字母、数字或特殊符号提升强度',
  };
}

function buildDbInput(state: DbFormState): API.SetupDbInput {
  if (state.usePreconfigured) {
    return {
      driver: state.driver,
      usePreconfigured: true,
    };
  }
  if (state.useRawDsn) {
    return {
      driver: state.driver,
      useRawDsn: true,
      rawDsn: state.rawDsn.trim(),
    };
  }
  if (state.driver === 'sqlite') {
    return {
      driver: 'sqlite',
      sqlitePath: state.sqlitePath.trim() || undefined,
    };
  }
  if (state.driver === 'postgres') {
    return {
      driver: 'postgres',
      host: state.host.trim(),
      port: state.port ?? 5432,
      database: state.database.trim(),
      username: state.username.trim(),
      password: state.password,
      sslMode: state.sslMode || 'disable',
    };
  }
  return {
    driver: 'mysql',
    host: state.host.trim(),
    port: state.port ?? 3306,
    database: state.database.trim(),
    username: state.username.trim(),
    password: state.password,
    charset: state.charset.trim() || 'utf8mb4',
  };
}

const BrandEmblem: React.FC<{ size?: number }> = ({ size = 40 }) => (
  <svg viewBox="0 0 36 36" width={size} height={size} fill="none" aria-hidden="true">
    <defs>
      <linearGradient id="pmSetupLogoGrad" x1="0" y1="0" x2="36" y2="36">
        <stop offset="0%" stopColor="#1677ff" />
        <stop offset="100%" stopColor="#0ea5e9" />
      </linearGradient>
    </defs>
    <rect width="36" height="36" rx="9" fill="url(#pmSetupLogoGrad)" />
    <rect x="11" y="6" width="14" height="24" rx="3" stroke="#fff" strokeWidth="2.2" />
    <circle cx="18" cy="25.5" r="1.4" fill="#fff" />
    <line x1="15" y1="10" x2="21" y2="10" stroke="#fff" strokeWidth="1.8" strokeLinecap="round" />
  </svg>
);

const SetupPage: React.FC = () => {
  const { initialState, setInitialState } = useModel('@@initialState');
  const [dbForm] = Form.useForm();
  const [adminForm] = Form.useForm();
  const [siteForm] = Form.useForm();

  const stepHeadingRef = useRef<HTMLHeadingElement>(null);
  const setupTokenInputRef = useRef<InputRef>(null);
  const engineBtnRefs = useRef<Record<API.SetupDbDriver, HTMLButtonElement | null>>({
    sqlite: null,
    postgres: null,
    mysql: null,
  });
  const hasChangedStepRef = useRef(false);

  const [loadingStatus, setLoadingStatus] = useState(true);
  const [loadError, setLoadError] = useState('');
  const [setupStatus, setSetupStatus] = useState<API.SetupStatus | null>(null);
  const [currentStep, setCurrentStep] = useState<0 | 1 | 2>(0);

  // Optional setup token
  const [setupToken, setSetupToken] = useState('');
  const [setupTokenError, setSetupTokenError] = useState('');

  // Step 1: Database state
  const [dbState, setDbState] = useState<DbFormState>({
    driver: 'sqlite',
    usePreconfigured: false,
    useRawDsn: false,
    rawDsn: '',
    sqlitePath: '',
    host: '127.0.0.1',
    port: 5432,
    database: 'phonemanager',
    username: 'postgres',
    password: '',
    sslMode: 'disable',
    charset: 'utf8mb4',
  });
  const [testingDb, setTestingDb] = useState(false);
  const [testResult, setTestResult] = useState<API.SetupTestDbResult | null>(null);
  const [testFingerprint, setTestFingerprint] = useState('');
  const [testError, setTestError] = useState('');
  const [adoptExistingUsers, setAdoptExistingUsers] = useState(false);

  // Step 2: Admin state
  const [adminState, setAdminState] = useState<AdminFormState>({
    username: 'admin',
    displayName: '系统管理员',
    password: '',
    confirmPassword: '',
    email: '',
    phone: '',
  });

  // Step 3: Site & Security state
  const [siteState, setSiteState] = useState<SiteFormState>({
    externalUrl: '',
    enrollmentToken: '',
    socks5Enabled: true,
    socks5UnifiedAddr: ':1080',
    socks5PublicHost: '',
    rpId: '',
    rpOrigin: '',
    rpDisplayName: 'PhoneManager v2',
  });
  const [rpManuallyEdited, setRpManuallyEdited] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [submitError, setSubmitError] = useState('');

  const hydrateFromStatus = useCallback((status: API.SetupStatus) => {
    const pre = status.preconfiguredDb;
    const preDriver = pre?.configured ? normalizeDriver(pre.driver) : 'sqlite';
    const nextDb: DbFormState = {
      driver: preDriver,
      usePreconfigured: Boolean(pre?.configured),
      useRawDsn: false,
      rawDsn: '',
      sqlitePath: status.defaultSqlitePath || '',
      host: '127.0.0.1',
      port: preDriver === 'mysql' ? 3306 : 5432,
      database: 'phonemanager',
      username: preDriver === 'mysql' ? 'root' : 'postgres',
      password: '',
      sslMode: 'disable',
      charset: 'utf8mb4',
    };
    setDbState(nextDb);

    const extUrl =
      status.defaults?.externalUrl ||
      status.recommendedExternalUrl ||
      (typeof window !== 'undefined' ? window.location.origin : '');
    const derivedRp = deriveRpFromExternalUrl(extUrl);
    const defaultRpId = (status.defaults?.rpId || '').trim();
    const defaultRpOrigin = (status.defaults?.rpOrigin || '').trim().replace(/\/+$/, '');
    const nextSite: SiteFormState = {
      externalUrl: extUrl,
      enrollmentToken: status.suggestedEnrollmentToken || generateEnrollmentToken(),
      socks5Enabled: status.defaults?.socks5Enabled ?? true,
      socks5UnifiedAddr: status.defaults?.socks5UnifiedAddr || ':1080',
      socks5PublicHost: status.defaults?.socks5PublicHost || status.recommendedSocks5Host || '',
      rpId: defaultRpId || derivedRp.rpId,
      rpOrigin: defaultRpOrigin || derivedRp.rpOrigin,
      rpDisplayName: status.defaults?.rpDisplayName || 'PhoneManager v2',
    };
    setSiteState(nextSite);
    const rpIdDiffers = Boolean(defaultRpId && defaultRpId !== derivedRp.rpId);
    const rpOriginDiffers = Boolean(defaultRpOrigin && defaultRpOrigin !== derivedRp.rpOrigin);
    setRpManuallyEdited(rpIdDiffers || rpOriginDiffers);
  }, []);

  const fetchStatus = useCallback(async () => {
    setLoadingStatus(true);
    setLoadError('');
    try {
      const status = await getSetupStatus(true);
      if (status.initialized || !status.setupRequired) {
        setInitialState((s) => ({
          ...s,
          bootstrapStatus: {
            ...(s?.bootstrapStatus || {}),
            initialized: true,
            setupRequired: false,
          },
        }));
        history.replace(getToken() ? '/dashboard' : '/login');
        return;
      }
      setSetupStatus(status);
      hydrateFromStatus(status);
      setLoadingStatus(false);
    } catch (e: any) {
      setLoadError(e?.message || '无法连接服务端，请确认服务已正常启动后重试');
      setLoadingStatus(false);
    }
  }, [hydrateFromStatus, setInitialState]);

  useEffect(() => {
    if (
      initialState?.bootstrapStatus?.initialized &&
      !initialState?.bootstrapStatus?.setupRequired
    ) {
      history.replace(getToken() ? '/dashboard' : '/login');
      return;
    }
    fetchStatus();
  }, [
    fetchStatus,
    initialState?.bootstrapStatus?.initialized,
    initialState?.bootstrapStatus?.setupRequired,
  ]);

  // Synchronize active step form fields when switching steps so back/forth preserves every value
  useEffect(() => {
    if (loadingStatus || !setupStatus) return;
    if (currentStep === 0) {
      dbForm.setFieldsValue(dbState);
    } else if (currentStep === 1 && !adoptExistingUsers) {
      adminForm.setFieldsValue(adminState);
    } else if (currentStep === 2) {
      siteForm.setFieldsValue(siteState);
    }
  }, [currentStep, loadingStatus, setupStatus, adoptExistingUsers]);

  // Move focus to step heading when navigating between steps
  useEffect(() => {
    if (loadingStatus || !setupStatus) return;
    if (!hasChangedStepRef.current) {
      hasChangedStepRef.current = true;
      return;
    }
    const timer = window.setTimeout(() => {
      stepHeadingRef.current?.focus({ preventScroll: true });
    }, 0);
    return () => window.clearTimeout(timer);
  }, [currentStep, loadingStatus, setupStatus]);

  const currentDbPayload = useMemo(() => buildDbInput(dbState), [dbState]);
  const currentFingerprint = useMemo(
    () =>
      JSON.stringify({
        token: setupStatus?.setupTokenRequired ? setupToken.trim() : '',
        db: currentDbPayload,
      }),
    [setupStatus?.setupTokenRequired, setupToken, currentDbPayload],
  );

  const isTestFresh = Boolean(testResult && testFingerprint === currentFingerprint);
  const isDbVerified = Boolean(
    isTestFresh && testResult?.connected && testResult.writable !== false,
  );
  const hasExistingUsers = Boolean(isDbVerified && (testResult?.existingUsersCount ?? 0) > 0);

  const updateDbState = (patch: Partial<DbFormState>) => {
    setDbState((prev) => {
      const next = { ...prev, ...patch };
      return next;
    });
    setTestError('');
    setSubmitError('');
  };

  const handleSelectEngine = (driver: API.SetupDbDriver) => {
    setDbState((prev) => {
      let nextPort = prev.port;
      let nextUser = prev.username;
      if (driver === 'postgres') {
        if (!nextPort || nextPort === 3306) nextPort = 5432;
        if (!nextUser || nextUser === 'root') nextUser = 'postgres';
      } else if (driver === 'mysql') {
        if (!nextPort || nextPort === 5432) nextPort = 3306;
        if (!nextUser || nextUser === 'postgres') nextUser = 'root';
      }
      const next: DbFormState = {
        ...prev,
        driver,
        usePreconfigured: false,
        port: nextPort,
        username: nextUser,
      };
      dbForm.setFieldsValue(next);
      return next;
    });
    setAdoptExistingUsers(false);
    setTestError('');
    setSubmitError('');
  };

  const handleEngineKeyDown = (
    e: React.KeyboardEvent<HTMLButtonElement>,
    index: number,
  ) => {
    const keys = DB_ENGINES.map((item) => item.key);
    let nextIdx = -1;
    if (e.key === 'ArrowRight' || e.key === 'ArrowDown') {
      nextIdx = (index + 1) % keys.length;
    } else if (e.key === 'ArrowLeft' || e.key === 'ArrowUp') {
      nextIdx = (index - 1 + keys.length) % keys.length;
    }
    if (nextIdx >= 0) {
      e.preventDefault();
      const targetKey = keys[nextIdx];
      handleSelectEngine(targetKey);
      engineBtnRefs.current[targetKey]?.focus();
    }
  };

  const ensureSetupTokenPresent = (): boolean => {
    if (setupStatus?.setupTokenRequired && !setupToken.trim()) {
      setSetupTokenError('请先输入初始化保护口令 (PM_SETUP_TOKEN)');
      setupTokenInputRef.current?.focus();
      return false;
    }
    setSetupTokenError('');
    return true;
  };

  const runDbTest = async (): Promise<API.SetupTestDbResult | null> => {
    if (!ensureSetupTokenPresent()) return null;

    if (!dbState.usePreconfigured) {
      try {
        await dbForm.validateFields();
      } catch {
        return null;
      }
    }

    const payload: API.SetupTestDbPayload = {
      ...(setupStatus?.setupTokenRequired ? { setupToken: setupToken.trim() } : {}),
      database: currentDbPayload,
    };

    setTestingDb(true);
    setTestError('');
    try {
      const res = await testSetupDatabase(payload, true);
      setTestResult(res);
      setTestFingerprint(currentFingerprint);
      if (res.connected && res.writable !== false && res.existingUsersCount > 0) {
        setAdoptExistingUsers(true);
      } else {
        setAdoptExistingUsers(false);
      }
      return res;
    } catch (e: any) {
      setTestResult(null);
      setTestFingerprint('');
      setAdoptExistingUsers(false);
      setTestError(e?.message || '数据库连接测试失败，请检查参数与网络连通性');
      return null;
    } finally {
      setTestingDb(false);
    }
  };

  const handleStep1Next = async () => {
    if (isDbVerified) {
      setCurrentStep(1);
      return;
    }
    const res = await runDbTest();
    if (!res || !res.connected || res.writable === false) {
      return;
    }
    if (res.existingUsersCount > 0) {
      message.info('检测到目标数据库已存在用户数据，请确认接管方式后再点击下一步');
      return;
    }
    setCurrentStep(1);
  };

  const handleStep2Next = async () => {
    if (adoptExistingUsers) {
      setCurrentStep(2);
      return;
    }
    try {
      const values = await adminForm.validateFields();
      setAdminState((prev) => ({ ...prev, ...values }));
      setCurrentStep(2);
    } catch {
      // form validation messages shown inline
    }
  };

  const handleStepChangeClick = (targetStep: number) => {
    if (submitting) return;
    if (targetStep < currentStep) {
      setCurrentStep(targetStep as 0 | 1 | 2);
    }
  };

  const handleRegenerateToken = () => {
    const nextToken = generateEnrollmentToken();
    setSiteState((prev) => ({ ...prev, enrollmentToken: nextToken }));
    siteForm.setFieldValue('enrollmentToken', nextToken);
  };

  const handleSyncRpFromUrl = () => {
    const derived = deriveRpFromExternalUrl(siteState.externalUrl);
    setRpManuallyEdited(false);
    setSiteState((prev) => ({
      ...prev,
      rpId: derived.rpId,
      rpOrigin: derived.rpOrigin,
    }));
    siteForm.setFieldsValue({
      rpId: derived.rpId,
      rpOrigin: derived.rpOrigin,
    });
  };

  const handleComplete = async () => {
    setSubmitError('');
    if (!ensureSetupTokenPresent()) return;

    try {
      const values = await siteForm.validateFields();
      const mergedSite: SiteFormState = { ...siteState, ...values };
      setSiteState(mergedSite);

      const payload: API.SetupCompletePayload = {
        ...(setupStatus?.setupTokenRequired && setupToken.trim()
          ? { setupToken: setupToken.trim() }
          : {}),
        database: currentDbPayload,
        adoptExistingUsers,
        ...(adoptExistingUsers
          ? {}
          : {
              admin: {
                username: adminState.username.trim(),
                displayName: adminState.displayName.trim() || adminState.username.trim(),
                password: adminState.password,
                email: adminState.email.trim() || undefined,
                phone: adminState.phone.trim() || undefined,
              },
            }),
        site: {
          externalUrl: mergedSite.externalUrl.trim() || undefined,
          enrollmentToken: mergedSite.enrollmentToken.trim() || undefined,
          rpId: mergedSite.rpId.trim() || undefined,
          rpOrigin: mergedSite.rpOrigin.trim() || undefined,
          rpDisplayName: mergedSite.rpDisplayName.trim() || undefined,
          socks5Enabled: Boolean(mergedSite.socks5Enabled),
          socks5UnifiedAddr: mergedSite.socks5UnifiedAddr.trim() || undefined,
          socks5PublicHost: mergedSite.socks5PublicHost.trim() || undefined,
        },
      };

      setSubmitting(true);
      const res = await completeSetup(payload, true);

      let nextBootstrap: API.BootstrapStatus = {
        initialized: true,
        setupRequired: false,
        setupTokenRequired: false,
      };
      try {
        const freshBootstrap = await getBootstrapStatus();
        if (freshBootstrap) {
          nextBootstrap = { ...freshBootstrap, initialized: true, setupRequired: false };
        }
      } catch {
        // fallback to initialized state
      }

      if (res.autoLogin && res.token) {
        setToken(res.token);
        let user = res.user;
        if (!user || !user.permissions) {
          try {
            user = await getCurrentUser(true);
          } catch {
            // keep user from completeSetup response if /me fails transiently
          }
        }
        await setInitialState((s) => ({
          ...s,
          currentUser: user,
          versionInfo: s?.versionInfo
            ? { ...s.versionInfo, setupRequired: false, dbDriver: res.dbDriver }
            : s?.versionInfo,
          bootstrapStatus: nextBootstrap,
        }));
        message.success('初始化完成，正在进入 PhoneManager v2 控制台');
        setTimeout(() => {
          history.replace('/dashboard');
        }, 0);
      } else {
        clearToken();
        await setInitialState((s) => ({
          ...s,
          currentUser: undefined,
          versionInfo: s?.versionInfo
            ? { ...s.versionInfo, setupRequired: false, dbDriver: res.dbDriver }
            : s?.versionInfo,
          bootstrapStatus: nextBootstrap,
        }));
        message.success('初始化完成，请使用已有管理员账号登录');
        setTimeout(() => {
          history.replace('/login');
        }, 0);
      }
    } catch (e: any) {
      if (e?.errorFields) return;
      const errMsg = e?.message || '系统初始化失败，请核对配置后重试';
      setSubmitError(errMsg);
      message.error(errMsg);
    } finally {
      setSubmitting(false);
    }
  };

  const pwdStrength = useMemo(
    () => evaluatePasswordStrength(adminState.password),
    [adminState.password],
  );

  const dbSummaryText = useMemo(() => {
    const label = ENGINE_LABELS[dbState.driver];
    if (dbState.usePreconfigured) {
      return `${label}（使用预设配置）`;
    }
    if (dbState.useRawDsn) {
      return `${label}（高级 DSN 模式）`;
    }
    if (dbState.driver === 'sqlite') {
      return `${label} · ${dbState.sqlitePath.trim() || setupStatus?.defaultSqlitePath || '默认数据路径'}`;
    }
    const defaultPort = dbState.driver === 'mysql' ? 3306 : 5432;
    return `${label} · ${dbState.host || '127.0.0.1'}:${dbState.port || defaultPort}/${dbState.database || 'phonemanager'}`;
  }, [dbState, setupStatus?.defaultSqlitePath]);

  return (
    <main className="pm-setup-shell">
      <div className="pm-setup-container">
        <section className="pm-setup-card" aria-label="首次启动初始化向导">
          <div className="pm-setup-card-accent" />

          {loadingStatus ? (
            <div className="pm-setup-loading" role="status" aria-live="polite">
              <div className="pm-setup-emblem">
                <BrandEmblem size={44} />
              </div>
              <Spin size="default" />
              <div className="pm-setup-loading-text">正在读取服务端初始化环境信息...</div>
            </div>
          ) : loadError || !setupStatus ? (
            <div className="pm-setup-loading">
              <div className="pm-setup-emblem">
                <BrandEmblem size={44} />
              </div>
              <Alert
                type="error"
                showIcon
                message="初始化向导加载失败"
                description={loadError || '未能获取初始化状态'}
                style={{ maxWidth: 460, textAlign: 'left' }}
              />
              <Button type="primary" icon={<ReloadOutlined />} onClick={fetchStatus}>
                重新加载
              </Button>
            </div>
          ) : (
            <div className="pm-setup-card-body">
              <header className="pm-setup-header">
                <div className="pm-setup-brand">
                  <div className="pm-setup-emblem">
                    <BrandEmblem size={42} />
                  </div>
                  <div className="pm-setup-brand-text">
                    <h1 className="pm-setup-title">PhoneManager v2</h1>
                    <p className="pm-setup-subtitle">首次部署初始化向导 · 完成后自动热启动服务</p>
                  </div>
                </div>
                <div className="pm-setup-header-badges">
                  {initialState?.versionInfo?.version && (
                    <span className="pm-setup-version-pill">
                      {initialState.versionInfo.version}
                    </span>
                  )}
                  <span className="pm-setup-mode-pill">
                    <SettingOutlined aria-hidden="true" />
                    待初始化
                  </span>
                </div>
              </header>

              <div className="pm-setup-steps-wrap">
                <Steps
                  size="small"
                  current={currentStep}
                  onChange={handleStepChangeClick}
                  items={[
                    {
                      title: '数据库配置',
                      description: '存储引擎与连通性检测',
                    },
                    {
                      title: '管理员账号',
                      description: adoptExistingUsers ? '接管已有数据库账号' : '创建超级管理员',
                    },
                    {
                      title: '站点与安全',
                      description: '访问地址与 4G 代理',
                    },
                  ]}
                />
              </div>

              {setupStatus.setupTokenRequired && (
                <div className="pm-setup-token-card">
                  <div className="pm-setup-token-head">
                    <KeyOutlined aria-hidden="true" />
                    <span>初始化保护口令（PM_SETUP_TOKEN）</span>
                  </div>
                  <div className="pm-setup-token-desc">
                    当前服务已启用防抢注口令保护，请输入服务端配置的 <code>PM_SETUP_TOKEN</code>{' '}
                    以进行数据库测试与完成初始化。
                  </div>
                  <Input.Password
                    ref={setupTokenInputRef}
                    value={setupToken}
                    onChange={(e) => {
                      setSetupToken(e.target.value);
                      if (setupTokenError) setSetupTokenError('');
                    }}
                    placeholder="请输入服务端配置的 PM_SETUP_TOKEN 口令"
                    autoComplete="off"
                    spellCheck={false}
                    autoCapitalize="none"
                    status={setupTokenError ? 'error' : undefined}
                  />
                  {setupTokenError && (
                    <div className="pm-setup-token-error" role="alert">
                      {setupTokenError}
                    </div>
                  )}
                </div>
              )}

              {/* ================= STEP 1: 数据库配置 ================= */}
              {currentStep === 0 && (
                <div>
                  <div className="pm-setup-step-head">
                    <h2
                      ref={stepHeadingRef}
                      tabIndex={-1}
                      className="pm-setup-step-heading"
                    >
                      第 1 步：选择并测试数据库存储引擎
                    </h2>
                    <p className="pm-setup-step-desc">
                      支持开箱即用的内置 SQLite，或接入生产级 PostgreSQL / MySQL（支持接管已有历史库）。
                    </p>
                  </div>

                  {setupStatus.preconfiguredDb?.configured && (
                    <div className="pm-setup-preconfig-box">
                      <div className="pm-setup-preconfig-info">
                        <div className="pm-setup-preconfig-title">
                          <span>检测到已预设数据库连接</span>
                          <Tag color="blue" style={{ marginInlineEnd: 0 }}>
                            {ENGINE_LABELS[normalizeDriver(setupStatus.preconfiguredDb.driver)]}
                          </Tag>
                          {setupStatus.preconfiguredDb.source && (
                            <Tag style={{ marginInlineEnd: 0 }}>
                              来源：{setupStatus.preconfiguredDb.source}
                            </Tag>
                          )}
                        </div>
                        {setupStatus.preconfiguredDb.dsnMasked && (
                          <div className="pm-setup-preconfig-dsn">
                            {setupStatus.preconfiguredDb.dsnMasked}
                          </div>
                        )}
                      </div>
                      <Button
                        size="small"
                        type={dbState.usePreconfigured ? 'default' : 'primary'}
                        onClick={() => {
                          const nextUse = !dbState.usePreconfigured;
                          const preDriver = normalizeDriver(setupStatus.preconfiguredDb?.driver);
                          updateDbState({
                            usePreconfigured: nextUse,
                            ...(nextUse ? { driver: preDriver } : {}),
                          });
                          setAdoptExistingUsers(false);
                        }}
                      >
                        {dbState.usePreconfigured ? '改为自定义参数' : '恢复使用预设配置'}
                      </Button>
                    </div>
                  )}

                  <div
                    className="pm-setup-engine-grid"
                    role="radiogroup"
                    aria-label="选择数据库引擎"
                  >
                    {DB_ENGINES.map((engine, index) => {
                      const isSelected = dbState.driver === engine.key;
                      return (
                        <button
                          key={engine.key}
                          ref={(el) => {
                            engineBtnRefs.current[engine.key] = el;
                          }}
                          type="button"
                          role="radio"
                          aria-checked={isSelected}
                          tabIndex={isSelected ? 0 : -1}
                          className={`pm-setup-engine-card${isSelected ? ' is-selected' : ''}`}
                          onClick={() => handleSelectEngine(engine.key)}
                          onKeyDown={(e) => handleEngineKeyDown(e, index)}
                        >
                          <div className="pm-setup-engine-top">
                            <span className="pm-setup-engine-icon" aria-hidden="true">
                              {engine.icon}
                            </span>
                            <span className="pm-setup-engine-check" aria-hidden="true">
                              <CheckOutlined />
                            </span>
                          </div>
                          <div className="pm-setup-engine-name-row">
                            <span className="pm-setup-engine-name">{engine.title}</span>
                            <span
                              className={`pm-setup-engine-badge${
                                engine.badgeVariant === 'primary'
                                  ? ' is-primary'
                                  : engine.badgeVariant === 'pro'
                                    ? ' is-pro'
                                    : ''
                              }`}
                            >
                              {engine.badge}
                            </span>
                          </div>
                          <span className="pm-setup-engine-desc">{engine.desc}</span>
                        </button>
                      );
                    })}
                  </div>

                  {!dbState.usePreconfigured && (
                    <div className="pm-setup-panel">
                      <div className="pm-setup-panel-bar">
                        <span className="pm-setup-panel-title">
                          {ENGINE_LABELS[dbState.driver]} 连接参数
                        </span>
                        <label className="pm-setup-dsn-toggle">
                          <span>高级 DSN 模式</span>
                          <Switch
                            size="small"
                            checked={dbState.useRawDsn}
                            onChange={(checked) => {
                              updateDbState({ useRawDsn: checked });
                              setAdoptExistingUsers(false);
                            }}
                          />
                        </label>
                      </div>

                      <Form
                        form={dbForm}
                        className="pm-setup-form"
                        layout="vertical"
                        requiredMark={false}
                        validateTrigger={['onBlur', 'onSubmit']}
                        initialValues={dbState}
                        onValuesChange={(_, allValues) => {
                          setDbState((prev) => ({ ...prev, ...allValues }));
                          setAdoptExistingUsers(false);
                          setTestError('');
                          setSubmitError('');
                        }}
                      >
                        {dbState.useRawDsn ? (
                          <Form.Item
                            name="rawDsn"
                            label="连接字符串 (DSN)"
                            rules={[{ required: true, message: '请输入完整的数据库连接 DSN' }]}
                            extra={
                              dbState.driver === 'postgres'
                                ? '示例：postgres://user:pass@127.0.0.1:5432/phonemanager?sslmode=disable'
                                : dbState.driver === 'mysql'
                                  ? '示例：user:pass@tcp(127.0.0.1:3306)/phonemanager?charset=utf8mb4&parseTime=True&loc=Local'
                                  : `示例：${setupStatus.defaultSqlitePath || './data/phonemanager.db'}`
                            }
                          >
                            <Input.TextArea
                              rows={2}
                              spellCheck={false}
                              autoCapitalize="none"
                              autoCorrect="off"
                              placeholder="请输入数据库连接 DSN"
                            />
                          </Form.Item>
                        ) : dbState.driver === 'sqlite' ? (
                          <Form.Item
                            name="sqlitePath"
                            label="SQLite 数据文件路径"
                            extra={`留空将使用默认路径 ${setupStatus.defaultSqlitePath || './data/phonemanager.db'}，自动启用 WAL 模式与外键约束。`}
                          >
                            <Input
                              placeholder={setupStatus.defaultSqlitePath || './data/phonemanager.db'}
                              spellCheck={false}
                              autoCapitalize="none"
                              autoCorrect="off"
                            />
                          </Form.Item>
                        ) : (
                          <>
                            <div className="pm-setup-grid-2">
                              <Form.Item
                                name="host"
                                label="数据库主机"
                                rules={[{ required: true, message: '请输入数据库主机地址' }]}
                              >
                                <Input
                                  placeholder="127.0.0.1"
                                  spellCheck={false}
                                  autoCapitalize="none"
                                  autoCorrect="off"
                                />
                              </Form.Item>

                              <Form.Item
                                name="port"
                                label="端口"
                                rules={[{ required: true, message: '请输入端口号' }]}
                              >
                                <InputNumber
                                  min={1}
                                  max={65535}
                                  placeholder={dbState.driver === 'mysql' ? '3306' : '5432'}
                                />
                              </Form.Item>

                              <Form.Item
                                name="database"
                                label="数据库名称"
                                rules={[{ required: true, message: '请输入数据库名称' }]}
                              >
                                <Input
                                  placeholder="phonemanager"
                                  spellCheck={false}
                                  autoCapitalize="none"
                                  autoCorrect="off"
                                />
                              </Form.Item>

                              {dbState.driver === 'postgres' ? (
                                <Form.Item name="sslMode" label="SSL 模式">
                                  <Select
                                    options={[
                                      { label: 'disable（内网关闭）', value: 'disable' },
                                      { label: 'require（加密连接）', value: 'require' },
                                      { label: 'verify-ca（验证 CA）', value: 'verify-ca' },
                                      { label: 'verify-full（严格证书）', value: 'verify-full' },
                                    ]}
                                  />
                                </Form.Item>
                              ) : (
                                <Form.Item name="charset" label="字符集">
                                  <Input
                                    placeholder="utf8mb4"
                                    spellCheck={false}
                                    autoCapitalize="none"
                                  />
                                </Form.Item>
                              )}

                              <Form.Item
                                name="username"
                                label="数据库用户名"
                                rules={[{ required: true, message: '请输入数据库用户名' }]}
                              >
                                <Input
                                  placeholder={dbState.driver === 'mysql' ? 'root' : 'postgres'}
                                  autoComplete="off"
                                  spellCheck={false}
                                  autoCapitalize="none"
                                  autoCorrect="off"
                                />
                              </Form.Item>

                              <Form.Item name="password" label="数据库密码">
                                <Input.Password
                                  placeholder="请输入数据库密码（无密码可留空）"
                                  autoComplete="new-password"
                                  spellCheck={false}
                                  autoCapitalize="none"
                                />
                              </Form.Item>
                            </div>
                          </>
                        )}
                      </Form>
                    </div>
                  )}

                  <div className="pm-setup-test-row">
                    <Button
                      icon={<ApiOutlined />}
                      loading={testingDb}
                      onClick={runDbTest}
                      style={{ borderRadius: 9 }}
                    >
                      测试数据库连接
                    </Button>
                    <span className="pm-setup-test-hint">
                      {isDbVerified
                        ? '当前配置已通过连通性与写入校验'
                        : '点击「下一步」时如尚未测试，将自动验证连通性'}
                    </span>
                  </div>

                  <div className="pm-setup-db-status" role="status" aria-live="polite">
                    {testingDb ? (
                      <div className="pm-setup-status-card is-loading">
                        <Spin size="small" />
                        <span>正在探测数据库连通性、版本及读写权限...</span>
                      </div>
                    ) : testError ? (
                      <div className="pm-setup-status-card is-error">
                        <CloseCircleFilled className="pm-setup-status-icon" aria-hidden="true" />
                        <div className="pm-setup-status-body">
                          <div className="pm-setup-status-title-row">数据库连接测试失败</div>
                          <div className="pm-setup-status-detail">{testError}</div>
                        </div>
                      </div>
                    ) : isTestFresh && testResult ? (
                      testResult.connected && testResult.writable !== false ? (
                        <div className="pm-setup-status-card is-success">
                          <CheckCircleFilled className="pm-setup-status-icon" aria-hidden="true" />
                          <div className="pm-setup-status-body">
                            <div className="pm-setup-status-title-row">
                              <span>数据库连接成功</span>
                              <Tag color="success" style={{ marginInlineEnd: 0 }}>
                                {ENGINE_LABELS[normalizeDriver(testResult.driver)]}
                              </Tag>
                              {testResult.serverVersion && (
                                <Tag style={{ marginInlineEnd: 0 }}>
                                  {testResult.serverVersion}
                                </Tag>
                              )}
                              <Tag color="cyan" style={{ marginInlineEnd: 0 }}>
                                {testResult.latencyMs} ms
                              </Tag>
                              <Tag color="green" style={{ marginInlineEnd: 0 }}>
                                可写
                              </Tag>
                            </div>
                            <div className="pm-setup-status-detail">
                              {testResult.existingUsersCount > 0
                                ? `检测到已有业务表数据：${testResult.existingUsersCount} 个用户、${testResult.existingDevices} 台设备。`
                                : testResult.hasExistingSchema
                                  ? '检测到已有表结构但暂无用户记录，初始化时将同步结构并创建管理员。'
                                  : '检测到全新空白数据库，初始化时将自动建表并写入基础权限与默认分组。'}
                            </div>
                          </div>
                        </div>
                      ) : testResult.connected && testResult.writable === false ? (
                        <div className="pm-setup-status-card is-warning">
                          <ExclamationCircleFilled
                            className="pm-setup-status-icon"
                            aria-hidden="true"
                          />
                          <div className="pm-setup-status-body">
                            <div className="pm-setup-status-title-row">
                              数据库已连接，但缺少写入权限
                            </div>
                            <div className="pm-setup-status-detail">
                              {testResult.error || '请检查目标目录权限或数据库用户建表写入权限'}
                            </div>
                          </div>
                        </div>
                      ) : (
                        <div className="pm-setup-status-card is-error">
                          <CloseCircleFilled className="pm-setup-status-icon" aria-hidden="true" />
                          <div className="pm-setup-status-body">
                            <div className="pm-setup-status-title-row">无法连接到目标数据库</div>
                            <div className="pm-setup-status-detail">
                              {testResult.error || '请核对主机、端口、库名及认证凭据'}
                            </div>
                          </div>
                        </div>
                      )
                    ) : null}
                  </div>

                  {hasExistingUsers && (
                    <div className="pm-setup-adopt-card">
                      <div className="pm-setup-adopt-header">
                        <span className="pm-setup-adopt-title">
                          检测到目标数据库已包含既有账号与业务数据
                        </span>
                        <span className="pm-setup-adopt-stats">
                          {testResult?.existingUsersCount} 个用户 · {testResult?.existingDevices}{' '}
                          台设备
                        </span>
                      </div>
                      <Radio.Group
                        value={adoptExistingUsers}
                        onChange={(e) => setAdoptExistingUsers(Boolean(e.target.value))}
                        style={{ width: '100%' }}
                      >
                        <div className="pm-setup-adopt-options">
                          <Radio
                            value={true}
                            className={`pm-setup-adopt-option${adoptExistingUsers ? ' is-active' : ''}`}
                          >
                            <div>
                              <div className="pm-setup-adopt-opt-title">
                                接管已有数据库（推荐，跳过新建管理员）
                              </div>
                              <div className="pm-setup-adopt-opt-desc">
                                完整保留原有账号、权限与设备台账，初始化完成后跳转登录页使用原账号登录。
                              </div>
                            </div>
                          </Radio>
                          <Radio
                            value={false}
                            className={`pm-setup-adopt-option${!adoptExistingUsers ? ' is-active' : ''}`}
                          >
                            <div>
                              <div className="pm-setup-adopt-opt-title">
                                保留数据并新增超级管理员
                              </div>
                              <div className="pm-setup-adopt-opt-desc">
                                保留目标库历史数据，同时在下一步额外创建一个新的超级管理员账号。
                              </div>
                            </div>
                          </Radio>
                        </div>
                      </Radio.Group>
                    </div>
                  )}

                  <div className="pm-setup-actions">
                    <div className="pm-setup-actions-right">
                      <Button
                        type="primary"
                        loading={testingDb}
                        onClick={handleStep1Next}
                        className="pm-setup-primary-btn"
                      >
                        下一步：管理员账号
                        <ArrowRightOutlined />
                      </Button>
                    </div>
                  </div>
                </div>
              )}

              {/* ================= STEP 2: 管理员账号 ================= */}
              {currentStep === 1 && (
                <div>
                  <div className="pm-setup-step-head">
                    <h2
                      ref={stepHeadingRef}
                      tabIndex={-1}
                      className="pm-setup-step-heading"
                    >
                      第 2 步：{adoptExistingUsers ? '确认接管既有管理员' : '创建超级管理员账号'}
                    </h2>
                    <p className="pm-setup-step-desc">
                      {adoptExistingUsers
                        ? '已选择沿用目标数据库中的现有账号与密码，无需重复创建管理员。'
                        : '设置您的专属超级管理员凭据，系统不再生成任何公开默认密码。'}
                    </p>
                  </div>

                  {adoptExistingUsers ? (
                    <div className="pm-setup-adopt-confirm">
                      <div className="pm-setup-adopt-confirm-head">
                        <SafetyCertificateOutlined style={{ fontSize: 20, color: '#1677ff' }} />
                        <span>将直接接管目标数据库的既有账号体系</span>
                      </div>
                      <p className="pm-setup-adopt-confirm-desc">
                        目标数据库已包含 <strong>{testResult?.existingUsersCount ?? 0}</strong>{' '}
                        个用户与 <strong>{testResult?.existingDevices ?? 0}</strong>{' '}
                        台设备记录。系统将完整保留所有历史账号、角色权限与设备数据，不覆盖任何原密码；初始化完成后将跳转至登录页，请使用原有管理员账号登录控制台。
                      </p>
                      <Button
                        onClick={() => setAdoptExistingUsers(false)}
                        style={{ borderRadius: 9 }}
                      >
                        改为保留数据并新建超级管理员
                      </Button>
                    </div>
                  ) : (
                    <Form
                      form={adminForm}
                      className="pm-setup-form"
                      layout="vertical"
                      requiredMark="optional"
                      validateTrigger={['onBlur', 'onSubmit']}
                      initialValues={adminState}
                      onValuesChange={(_, allValues) => {
                        setAdminState((prev) => ({ ...prev, ...allValues }));
                        setSubmitError('');
                      }}
                    >
                      <div className="pm-setup-grid-2">
                        <Form.Item
                          name="username"
                          label="管理员用户名"
                          rules={[
                            { required: true, message: '请输入管理员用户名' },
                            {
                              pattern: /^[a-zA-Z0-9_-]{3,32}$/,
                              message: '仅支持 3~32 位字母、数字、下划线或连字符',
                            },
                          ]}
                        >
                          <Input
                            prefix={<UserOutlined style={{ color: '#94a3b8' }} />}
                            placeholder="例如：admin"
                            autoComplete="username"
                            spellCheck={false}
                            autoCapitalize="none"
                            autoCorrect="off"
                            enterKeyHint="next"
                          />
                        </Form.Item>

                        <Form.Item name="displayName" label="显示名称">
                          <Input
                            placeholder="例如：系统管理员"
                            autoComplete="name"
                            enterKeyHint="next"
                          />
                        </Form.Item>
                      </div>

                      <div className="pm-setup-grid-2">
                        <Form.Item
                          name="password"
                          label="登录密码"
                          rules={[
                            { required: true, message: '请设置管理员登录密码' },
                            { min: 8, message: '密码长度至少为 8 位' },
                          ]}
                          extra={
                            <div className="pm-pwd-strength" aria-live="polite">
                              <div className="pm-pwd-bars" aria-hidden="true">
                                {[1, 2, 3].map((idx) => (
                                  <span
                                    key={idx}
                                    className="pm-pwd-bar"
                                    style={{
                                      backgroundColor:
                                        pwdStrength.level >= idx ? pwdStrength.color : '#e2e8f0',
                                    }}
                                  />
                                ))}
                              </div>
                              <div className="pm-pwd-meta">
                                <span>{pwdStrength.hint}</span>
                                {pwdStrength.label && (
                                  <span
                                    className="pm-pwd-label"
                                    style={{ color: pwdStrength.color }}
                                  >
                                    强度：{pwdStrength.label}
                                  </span>
                                )}
                              </div>
                            </div>
                          }
                        >
                          <Input.Password
                            prefix={<LockOutlined style={{ color: '#94a3b8' }} />}
                            placeholder="至少 8 位，建议字母+数字+符号"
                            autoComplete="new-password"
                            spellCheck={false}
                            autoCapitalize="none"
                            autoCorrect="off"
                            enterKeyHint="next"
                            visibilityToggle
                          />
                        </Form.Item>

                        <Form.Item
                          name="confirmPassword"
                          label="确认登录密码"
                          dependencies={['password']}
                          rules={[
                            { required: true, message: '请再次输入登录密码以确认' },
                            ({ getFieldValue }) => ({
                              validator(_, value) {
                                if (!value || getFieldValue('password') === value) {
                                  return Promise.resolve();
                                }
                                return Promise.reject(new Error('两次输入的密码不一致'));
                              },
                            }),
                          ]}
                        >
                          <Input.Password
                            prefix={<LockOutlined style={{ color: '#94a3b8' }} />}
                            placeholder="请再次输入登录密码"
                            autoComplete="new-password"
                            spellCheck={false}
                            autoCapitalize="none"
                            autoCorrect="off"
                            enterKeyHint="next"
                            visibilityToggle
                          />
                        </Form.Item>
                      </div>

                      <div className="pm-setup-grid-2">
                        <Form.Item
                          name="email"
                          label="联系邮箱"
                          rules={[{ type: 'email', message: '请输入有效的邮箱地址' }]}
                        >
                          <Input
                            type="email"
                            prefix={<MailOutlined style={{ color: '#94a3b8' }} />}
                            placeholder="选填，例如：ops@company.com"
                            autoComplete="email"
                            spellCheck={false}
                            autoCapitalize="none"
                            enterKeyHint="next"
                          />
                        </Form.Item>

                        <Form.Item name="phone" label="联系手机号">
                          <Input
                            type="tel"
                            prefix={<PhoneOutlined style={{ color: '#94a3b8' }} />}
                            placeholder="选填，便于团队运维联系"
                            autoComplete="tel"
                            enterKeyHint="done"
                          />
                        </Form.Item>
                      </div>
                    </Form>
                  )}

                  <div className="pm-setup-actions">
                    <Button
                      icon={<ArrowLeftOutlined />}
                      onClick={() => setCurrentStep(0)}
                      className="pm-setup-secondary-btn"
                    >
                      上一步
                    </Button>
                    <div className="pm-setup-actions-right">
                      <Button
                        type="primary"
                        onClick={handleStep2Next}
                        className="pm-setup-primary-btn"
                      >
                        下一步：站点与安全
                        <ArrowRightOutlined />
                      </Button>
                    </div>
                  </div>
                </div>
              )}

              {/* ================= STEP 3: 站点与安全基础配置 ================= */}
              {currentStep === 2 && (
                <div>
                  <div className="pm-setup-step-head">
                    <h2
                      ref={stepHeadingRef}
                      tabIndex={-1}
                      className="pm-setup-step-heading"
                    >
                      第 3 步：确认站点访问与安全基础配置
                    </h2>
                    <p className="pm-setup-step-desc">
                      已为您自动侦测局域网推荐地址并生成高强度设备注册口令，您可按实际网络环境微调。
                    </p>
                  </div>

                  <Form
                    form={siteForm}
                    className="pm-setup-form"
                    layout="vertical"
                    requiredMark="optional"
                    validateTrigger={['onBlur', 'onSubmit']}
                    initialValues={siteState}
                    onValuesChange={(changedValues, allValues) => {
                      const manuallyEdited =
                        rpManuallyEdited || 'rpId' in changedValues || 'rpOrigin' in changedValues;
                      if ('rpId' in changedValues || 'rpOrigin' in changedValues) {
                        setRpManuallyEdited(true);
                      }

                      let derivedPatch: Partial<SiteFormState> = {};
                      if ('externalUrl' in changedValues && !manuallyEdited) {
                        const rawExt = (changedValues.externalUrl || '').trim();
                        if (!rawExt) {
                          derivedPatch = { rpId: '', rpOrigin: '' };
                          siteForm.setFieldsValue(derivedPatch);
                        } else {
                          const derived = deriveRpFromExternalUrl(rawExt);
                          if (derived.rpId && derived.rpOrigin) {
                            derivedPatch = {
                              rpId: derived.rpId,
                              rpOrigin: derived.rpOrigin,
                            };
                            siteForm.setFieldsValue(derivedPatch);
                          }
                        }
                      }

                      setSiteState((prev) => ({ ...prev, ...allValues, ...derivedPatch }));
                      setSubmitError('');
                    }}
                  >
                    <div className="pm-setup-grid-2">
                      <Form.Item
                        name="externalUrl"
                        label="外部访问地址 (External URL)"
                        rules={[
                          {
                            validator(_, value) {
                              const trimmed = (value || '').trim();
                              if (!trimmed) return Promise.resolve();
                              try {
                                const parsed = new URL(trimmed);
                                if (parsed.protocol === 'http:' || parsed.protocol === 'https:') {
                                  return Promise.resolve();
                                }
                              } catch {
                                // fall through
                              }
                              return Promise.reject(
                                new Error('请输入以 http:// 或 https:// 开头的有效地址'),
                              );
                            },
                          },
                        ]}
                        extra="用于配机二维码、APK 下载及手机端回连"
                      >
                        <Input
                          type="url"
                          placeholder="http://192.168.1.100:5000"
                          spellCheck={false}
                          autoCapitalize="none"
                          autoCorrect="off"
                        />
                      </Form.Item>

                      <Form.Item
                        label="首个设备注册口令"
                        htmlFor="pm_setup_enrollment_token"
                        extra="手机端首次配机接入时的认证凭据，后续可随时增删"
                      >
                        <Space.Compact style={{ width: '100%' }}>
                          <Form.Item name="enrollmentToken" noStyle>
                            <Input
                              id="pm_setup_enrollment_token"
                              placeholder="PM-XXXX-XXXX-XXXX"
                              spellCheck={false}
                              autoCapitalize="none"
                              autoCorrect="off"
                              className="pm-mono"
                            />
                          </Form.Item>
                          <Tooltip title="重新生成随机强口令">
                            <Button
                              icon={<ReloadOutlined />}
                              onClick={handleRegenerateToken}
                              aria-label="重新生成随机强口令"
                            />
                          </Tooltip>
                        </Space.Compact>
                      </Form.Item>
                    </div>

                    <div className="pm-setup-socks-box">
                      <div className="pm-setup-socks-head">
                        <div>
                          <div className="pm-setup-socks-title">内置 4G SOCKS5 代理服务</div>
                          <div className="pm-setup-socks-sub">
                            开启后可为业务系统提供统一 SOCKS5 与设备专属端口 4G 蜂窝出口
                          </div>
                        </div>
                        <Form.Item
                          name="socks5Enabled"
                          valuePropName="checked"
                          style={{ marginBottom: 0 }}
                        >
                          <Switch />
                        </Form.Item>
                      </div>

                      {siteState.socks5Enabled && (
                        <div className="pm-setup-grid-2">
                          <Form.Item
                            name="socks5UnifiedAddr"
                            label="统一代理监听地址"
                            extra="默认监听 :1080（支持 IP:Port 格式）"
                          >
                            <Input
                              placeholder=":1080"
                              spellCheck={false}
                              autoCapitalize="none"
                            />
                          </Form.Item>

                          <Form.Item
                            name="socks5PublicHost"
                            label="对外访问主机 / IP"
                            extra="用于控制台展示客户端可连接的代理主机"
                          >
                            <Input
                              placeholder={
                                setupStatus.recommendedSocks5Host || '例如：192.168.1.100'
                              }
                              spellCheck={false}
                              autoCapitalize="none"
                            />
                          </Form.Item>
                        </div>
                      )}
                    </div>

                    <Collapse
                      ghost
                      size="small"
                      className="pm-setup-advanced-collapse"
                      items={[
                        {
                          key: 'passkey',
                          label: `高级：Passkey (WebAuthn) 域名设置（${rpManuallyEdited ? '已自定义' : '已自动跟随外部访问地址'}）`,
                          forceRender: true,
                          children: (
                            <div>
                              <div className="pm-setup-grid-2">
                                <Form.Item
                                  name="rpId"
                                  label="RP ID（生效域名 / 主机）"
                                  extra="通常为不含端口的域名或 localhost"
                                >
                                  <Input
                                    placeholder="localhost 或 pm.example.com"
                                    spellCheck={false}
                                    autoCapitalize="none"
                                  />
                                </Form.Item>

                                <Form.Item
                                  name="rpOrigin"
                                  label="RP Origin（完整来源地址）"
                                  extra="需与浏览器访问地址的协议、域名、端口一致"
                                >
                                  <Input
                                    placeholder="https://pm.example.com"
                                    spellCheck={false}
                                    autoCapitalize="none"
                                  />
                                </Form.Item>
                              </div>

                              <div
                                style={{
                                  display: 'flex',
                                  alignItems: 'center',
                                  justifyContent: 'space-between',
                                  gap: 12,
                                  flexWrap: 'wrap',
                                }}
                              >
                                <Form.Item
                                  name="rpDisplayName"
                                  label="Passkey 显示名称"
                                  style={{ flex: '1 1 240px' }}
                                >
                                  <Input placeholder="PhoneManager v2" />
                                </Form.Item>

                                {rpManuallyEdited && (
                                  <Button
                                    type="link"
                                    size="small"
                                    onClick={handleSyncRpFromUrl}
                                    style={{ paddingInline: 0 }}
                                  >
                                    重置为跟随外部访问地址
                                  </Button>
                                )}
                              </div>
                            </div>
                          ),
                        },
                      ]}
                    />
                  </Form>

                  <div className="pm-setup-summary-card">
                    <div className="pm-setup-summary-title">
                      <CheckCircleOutlined style={{ color: '#1677ff' }} />
                      <span>初始化配置总览（确认无误后将持久化并立即热启动服务）</span>
                    </div>
                    <div className="pm-setup-summary-grid">
                      <div className="pm-setup-summary-item">
                        <div className="pm-setup-summary-k">数据库存储</div>
                        <div className="pm-setup-summary-v">{dbSummaryText}</div>
                      </div>
                      <div className="pm-setup-summary-item">
                        <div className="pm-setup-summary-k">管理员模式</div>
                        <div className="pm-setup-summary-v">
                          {adoptExistingUsers
                            ? `接管已有账号（${testResult?.existingUsersCount ?? 0} 人，完成后跳转登录）`
                            : `新建超级管理员：${adminState.username.trim() || 'admin'}（完成后自动登录）`}
                        </div>
                      </div>
                      <div className="pm-setup-summary-item">
                        <div className="pm-setup-summary-k">外部访问地址</div>
                        <div className="pm-setup-summary-v">
                          {siteState.externalUrl.trim() || '自动识别'}
                        </div>
                      </div>
                      <div className="pm-setup-summary-item">
                        <div className="pm-setup-summary-k">4G SOCKS5 代理</div>
                        <div className="pm-setup-summary-v">
                          {siteState.socks5Enabled
                            ? `已启用（${siteState.socks5UnifiedAddr.trim() || ':1080'}）`
                            : '已关闭（后续可在配置中开启）'}
                        </div>
                      </div>
                    </div>
                  </div>

                  {submitError && (
                    <Alert
                      type="error"
                      showIcon
                      message="初始化提交失败"
                      description={submitError}
                      style={{ marginBottom: 16, borderRadius: 10 }}
                    />
                  )}

                  <div className="pm-setup-actions">
                    <Button
                      icon={<ArrowLeftOutlined />}
                      disabled={submitting}
                      onClick={() => setCurrentStep(1)}
                      className="pm-setup-secondary-btn"
                    >
                      上一步
                    </Button>
                    <div className="pm-setup-actions-right">
                      <Button
                        type="primary"
                        icon={<CheckCircleOutlined />}
                        loading={submitting}
                        disabled={submitting}
                        onClick={handleComplete}
                        className="pm-setup-primary-btn"
                      >
                        完成初始化并进入系统
                      </Button>
                    </div>
                  </div>
                </div>
              )}
            </div>
          )}
        </section>

        <footer className="pm-setup-footer">
          <SafetyCertificateOutlined aria-hidden="true" />
          <span>配置将原子持久化至数据目录 setup.yaml，初始化完成后向导接口永久锁定</span>
        </footer>
      </div>
    </main>
  );
};

export default SetupPage;
