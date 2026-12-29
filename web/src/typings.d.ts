declare namespace API {
  export interface Response<T = any> {
    code: number;
    message: string;
    data: T;
  }

  export interface PageData<T = any> {
    list: T[];
    total: number;
    page?: number;
    pageSize?: number;
  }

  export interface VersionInfo {
    name?: string;
    version: string;
    commit?: string;
    buildTime?: string;
    goVersion?: string;
    dbDriver?: string;
    uptimeSec?: number;
    setupRequired?: boolean;
    siteName?: string;
    siteSubtitle?: string;
    siteFooter?: string;
    loginShowApkDownload?: boolean;
  }

  export interface SysRole {
    id: number;
    code: string;
    name: string;
    description?: string;
    dataScope: 'all' | 'custom_groups';
    isSystem?: boolean;
    status?: number;
    permissionCodes?: string[];
    groupIds?: number[];
    createdAt?: string;
    updatedAt?: string;
  }

  export interface BootstrapStatus {
    initialized: boolean;
    setupRequired: boolean;
    setupTokenRequired?: boolean;
    passkeyEnabled?: boolean;
    hasAgentApk?: boolean;
    latestApkVersion?: string;
    latestApkDownloadUrl?: string;
    siteName?: string;
    siteSubtitle?: string;
    siteFooter?: string;
    loginShowApkDownload?: boolean;
  }

  export type SetupDbDriver = 'sqlite' | 'postgres' | 'mysql';

  export interface SetupPreconfiguredDb {
    configured: boolean;
    source?: string;
    driver: SetupDbDriver | string;
    dsnMasked?: string;
    hasPassword?: boolean;
  }

  export interface SetupDefaults {
    externalUrl?: string;
    rpId?: string;
    rpOrigin?: string;
    rpDisplayName?: string;
    socks5Enabled: boolean;
    socks5UnifiedAddr: string;
    socks5PublicHost?: string;
  }

  export interface SetupStatus {
    initialized: boolean;
    setupRequired: boolean;
    setupTokenRequired?: boolean;
    dataDir?: string;
    defaultSqlitePath?: string;
    recommendedExternalUrl?: string;
    recommendedSocks5Host?: string;
    suggestedEnrollmentToken?: string;
    preconfiguredDb?: SetupPreconfiguredDb;
    defaults?: SetupDefaults;
  }

  export interface SetupDbInput {
    driver: SetupDbDriver;
    useRawDsn?: boolean;
    rawDsn?: string;
    sqlitePath?: string;
    host?: string;
    port?: number;
    database?: string;
    username?: string;
    password?: string;
    sslMode?: string;
    charset?: string;
    usePreconfigured?: boolean;
  }

  export interface SetupTestDbPayload {
    setupToken?: string;
    database: SetupDbInput;
  }

  export interface SetupTestDbResult {
    connected: boolean;
    driver: string;
    serverVersion?: string;
    latencyMs: number;
    hasExistingSchema: boolean;
    existingUsersCount: number;
    existingDevices: number;
    writable: boolean;
    error?: string;
  }

  export interface SetupAdminInput {
    username: string;
    displayName?: string;
    password: string;
    email?: string;
    phone?: string;
  }

  export interface SetupSiteInput {
    externalUrl?: string;
    enrollmentToken?: string;
    rpId?: string;
    rpOrigin?: string;
    rpDisplayName?: string;
    socks5Enabled?: boolean;
    socks5UnifiedAddr?: string;
    socks5PublicHost?: string;
  }

  export interface SetupCompletePayload {
    setupToken?: string;
    database: SetupDbInput;
    adoptExistingUsers?: boolean;
    admin?: SetupAdminInput;
    site?: SetupSiteInput;
  }

  export interface SetupCompleteResult {
    initialized: boolean;
    dbDriver: string;
    autoLogin: boolean;
    token?: string;
    expiresAt?: string;
    user?: CurrentUser;
  }

  export interface CurrentUser {
    id: number;
    username: string;
    displayName?: string;
    email?: string;
    phone?: string;
    status: number; // 1=active, 0=disabled
    isSuperAdmin?: boolean;
    mustChangePassword?: boolean;
    roleIds?: number[];
    roles?: SysRole[];
    permissions?: string[];
    dataScope?: 'all' | 'custom_groups';
    groupIds?: number[];
    lastLoginAt?: string;
    lastLoginIp?: string;
    remark?: string;
    createdAt?: string;
  }

  export interface LoginResult {
    token: string;
    expiresAt?: string;
    user: CurrentUser;
  }

  export interface PasskeyItem {
    id: number;
    userId?: number;
    name: string;
    credentialId: string;
    signCount?: number;
    createdAt: string;
    lastUsedAt?: string;
  }

  export interface DeviceGroup {
    id: number;
    code: string;
    name: string;
    description?: string;
    color?: string;
    sortOrder?: number;
    deviceCount?: number;
    createdAt?: string;
    updatedAt?: string;
  }

  export interface EnterprisePolicy {
    uninstallBlocked?: boolean;
    disallowFactoryReset?: boolean;
    disallowInstallUnknownSources?: boolean;
    disallowAppsControl?: boolean;
    stayOnWhilePluggedIn?: boolean;
    autoGrantPermissions?: boolean;
    [key: string]: any;
  }

  export interface DeviceCustomField {
    label: string;
    value: string;
  }

  export type DeviceQuotaBypassMode = 'today' | 'month' | 'clear';

  export interface Device {
    id: number;
    deviceUuid: string;
    name: string;
    assetCode?: string;
    ownerName?: string;
    wechatAccount?: string;
    customFields?: string;
    groupId?: number;
    groupName?: string;
    status: number; // 1=active, 0=init, -1=disabled
    isPermanentlyDeleted?: boolean;
    isOnline: boolean;
    tunnelConnectedAt?: string;

    // 硬件与 OS
    manufacturer?: string;
    brand?: string;
    model?: string;
    marketName?: string;
    cpuModel?: string;
    cpuMarketName?: string;
    cpuAbi?: string;
    osName?: string;
    osVersion?: string;
    osBuild?: string;
    androidVersion?: string;
    sdkInt?: number;
    totalRamMb?: number;
    totalStorageGb?: number;
    screenResolution?: string;

    // 硬件指纹
    imei?: string;
    imei2?: string;
    meid?: string;
    serialNumber?: string;
    macAddress?: string;

    // SIM 与网络
    phoneNumber?: string;
    carrier?: string;
    simOperator?: string;
    simState?: string;
    simSlotCount?: number;
    networkType?: string;
    cellularReady?: boolean;
    wifiSsid?: string;
    localIp?: string;
    publicIp?: string;
    publicIpLocation?: string;
    publicIpIsp?: string;
    publicIpRiskScore?: number;
    publicIpRiskLevel?: string;
    publicIpCheckedAt?: string;

    // 定位
    latitude?: number;
    longitude?: number;
    locationAddress?: string;
    locationUpdatedAt?: string;

    // 遥测
    batteryLevel?: number;
    isCharging?: boolean;
    batteryTemp?: number;
    memoryUsedMb?: number;
    memoryTotalMb?: number;
    storageUsedGb?: number;
    signalStrength?: number;
    proxyRunning?: boolean;

    // 远控与合规
    adbdListening?: boolean;
    adbdPort?: number;
    accessibilityEnabled?: boolean;
    imeEnabled?: boolean;
    imeActive?: boolean;
    imeAutoSwitch?: boolean;
    vpnActive?: boolean | null;
    adbEnabled?: boolean | null;
    devOptionsEnabled?: boolean | null;
    screenLockSecure?: boolean | null;
    rootLikely?: boolean | null;
    isEnterpriseMode?: boolean;
    enterprisePolicy?: EnterprisePolicy | string;

    // Agent 与 OTA
    agentVersionCode?: number;
    agentVersionName?: string;
    agentChannel?: string;
    heartbeatIntervalMs?: number;
    appListHash?: string;
    appCount?: number;
    dailyQuotaMb?: number;
    monthlyQuotaMb?: number;
    quotaBypassPeriod?: string;
    todayAgentBytes?: number;
    todayProxyBytes?: number;
    todayCellularBytes?: number;
    monthAgentBytes?: number;
    monthProxyBytes?: number;
    monthCellularBytes?: number;
    effectiveDailyQuotaMb?: number;
    effectiveMonthlyQuotaMb?: number;
    quotaExceeded?: boolean;
    quotaReason?: string;
    tags?: string;
    remark?: string;

    // 代理端口
    proxyPort?: number;
    proxyPortEnabled?: boolean;

    // 屏幕快照轻量元数据
    hasSnapshot?: boolean;
    snapshotAt?: string;

    // MCMS V5 资产台账
    mcmsPhoneId?: number;
    mcmsAssetCode?: string;
    mcmsCustodianName?: string;
    mcmsLocation?: string;
    mcmsAssetStatus?: string;
    mcmsSyncedAt?: string;

    lastHeartbeatAt?: string;
    lastOnlineAt?: string;
    createdAt?: string;
    updatedAt?: string;
  }

  export interface DeviceListSummary {
    totalActive: number;
    online: number;
    offline: number;
    cellularReady: number;
    quotaExceeded: number;
    lowBattery: number;
    remoteReady: number;
    ungrouped: number;
    disabled: number;
  }

  export interface FilteredDeviceIdsResult {
    ids: number[];
    total: number;
    truncated?: boolean;
  }

  export type BatchTagsMode = 'append' | 'remove' | 'replace';

  export interface BatchUpdateDevicesPayload {
    deviceIds: number[];
    groupId?: number;
    ownerName?: string;
    agentChannel?: 'stable' | 'beta' | 'manual' | string;
    dailyQuotaMb?: number;
    monthlyQuotaMb?: number;
    quotaBypassMode?: DeviceQuotaBypassMode;
    heartbeatIntervalMs?: number;
    adbdPort?: number;
    remark?: string;
    tagsMode?: BatchTagsMode;
    tags?: string;
  }

  export interface BatchUpdateDevicesResult {
    requested: number;
    updated: number;
    syncedOnline: number;
  }

  export type BatchLifecycleAction = 'disable' | 'reactivate' | 'permanent_delete';

  export interface BatchLifecyclePayload {
    deviceIds: number[];
    action: BatchLifecycleAction;
    confirmText?: string;
  }

  export interface BatchOperationResult {
    requested: number;
    succeeded: number;
    skipped: number;
    errors?: string[];
  }

  export interface BatchEnterprisePolicyPayload {
    deviceIds: number[];
    policyPatch: Record<string, boolean | undefined>;
  }

  export interface BatchEnterprisePolicyResult {
    requested: number;
    updated: number;
    sentNow: number;
    queued: number;
    skippedStandardMode: number;
  }

  export type BatchProxyPortsAction = 'enable' | 'disable' | 'release';

  export interface BatchProxyPortsPayload {
    deviceIds: number[];
    action: BatchProxyPortsAction;
  }

  export interface PushDeviceClipboardPayload {
    text: string;
    sensitive?: boolean;
    autoPaste?: boolean;
  }

  export interface PushDeviceClipboardResult {
    dispatched: boolean;
    deviceId: number;
  }

  export interface PushBatchDeviceClipboardPayload {
    deviceIds: number[];
    text: string;
    sensitive?: boolean;
    autoPaste?: boolean;
  }

  export interface PushBatchDeviceClipboardResult {
    requested: number;
    dispatched: number;
    skippedOffline: number;
    skippedForbidden?: number;
  }

  export interface DeviceWallItem extends Device {
    osName?: string;
    osVersion?: string;
    osBuild?: string;
    imeEnabled?: boolean;
    imeActive?: boolean;
    imeAutoSwitch?: boolean;
    hasSnapshot?: boolean;
    snapshotAt?: string;
    snapshotUrl?: string;
    activeStreams?: number;
  }

  export interface DeviceWallResponse {
    list: DeviceWallItem[];
    summary: {
      total: number;
      online: number;
      withSnapshot: number;
      cellularReady: number;
    };
  }

  export interface DuplicateGroup {
    matchType: string;
    matchKey: string;
    devices: Device[];
  }

  export interface DeviceStatusSnapshot {
    id: number;
    deviceId: number;
    batteryLevel: number;
    isCharging?: boolean;
    batteryTemp?: number;
    memoryUsedMb?: number;
    memoryTotalMb?: number;
    storageUsedGb?: number;
    networkType?: string;
    cellularReady?: boolean;
    signalStrength?: number;
    proxyRunning?: boolean;
    activeStreams?: number;
    reportTime: string;
  }

  export interface DeviceTrafficDaily {
    id?: number;
    deviceId?: number;
    date: string;
    mobileTxBytes: number;
    mobileRxBytes: number;
    wifiTxBytes: number;
    wifiRxBytes: number;
    proxyTxBytes: number;
    proxyRxBytes: number;
    apkDownloadBytes: number;
    logUploadBytes: number;
    agentTxBytes?: number;
    agentRxBytes?: number;
    agentCellularBytes?: number;
  }

  export interface DeviceTrafficResponse {
    daily: DeviceTrafficDaily[];
    summary: {
      proxyBytes: number;
      systemBytes: number;
      mobileBytes: number;
      wifiBytes: number;
      agentBytes?: number;
      agentCellularBytes?: number;
      todayAgentBytes?: number;
      todayCellularBytes?: number;
      todayProxyBytes?: number;
      monthAgentBytes?: number;
      monthCellularBytes?: number;
      monthProxyBytes?: number;
      effectiveDailyQuotaMb?: number;
      effectiveMonthlyQuotaMb?: number;
      quotaExceeded?: boolean;
      quotaReason?: string;
      quotaBypassPeriod?: string;
    };
  }

  export interface DeviceApp {
    id?: number;
    packageName: string;
    appName: string;
    versionName?: string;
    versionCode?: number;
    isSystem?: boolean;
    installerPackage?: string;
    firstInstallTime?: number;
    lastUpdateTime?: number;
  }

  export interface DeviceAppEvent {
    id: number;
    deviceId: number;
    packageName: string;
    appName?: string;
    eventType: 'installed' | 'uninstalled' | 'upgraded' | 'downgraded' | string;
    oldVersionName?: string;
    newVersionName?: string;
    eventTime: string;
  }

  export interface WebAdbAuditPayload {
    action: string;
    target?: string;
    result?: 'success' | 'failed' | 'warning';
    detail?: string;
  }

  export type WirelessAdbPairStatus =
    | 'waiting_scan'
    | 'pairing'
    | 'granting_permissions'
    | 'switching_tcpip'
    | 'ready'
    | 'failed'
    | 'expired';

  export interface WirelessAdbPermissionStep {
    name: string;
    ok: boolean;
    warning?: boolean;
    detail: string;
  }

  export interface WirelessAdbPairSession {
    sessionId: string;
    deviceId: number;
    serviceName: string;
    password: string;
    qrContent: string;
    status: WirelessAdbPairStatus;
    message: string;
    pairingPort?: number;
    connectPort?: number;
    finalAdbPort?: number;
    securitySettingsBlocked?: boolean;
    permissionSteps?: WirelessAdbPermissionStep[];
    expiresAt: string;
    updatedAt: string;
  }

  export interface WirelessAdbPairSessionPayload {
    autoGrantPermissions?: boolean;
    autoSwitchTcpip5555?: boolean;
    openSettings?: boolean;
  }

  export interface WirelessAdbPairCodePayload {
    pairingPort: number;
    pairingCode: string;
    connectPort?: number;
    autoGrantPermissions?: boolean;
    autoSwitchTcpip5555?: boolean;
  }

  export interface WirelessAdbAutoSetupPayload {
    port?: number;
    grantPermissions?: boolean;
    switchTcpip5555?: boolean;
  }

  export interface WirelessAdbAutoSetupResult {
    ok: boolean;
    finalAdbPort: number;
    adbdMode: 'tcpip' | 'tls' | string;
    securitySettingsBlocked: boolean;
    message: string;
    permissionSteps: WirelessAdbPermissionStep[];
  }

  export interface DeviceLog {
    id: number;
    deviceId: number;
    level: 'DEBUG' | 'INFO' | 'WARN' | 'ERROR' | string;
    tag?: string;
    message: string;
    logTime: string;
    receivedAt?: string;
  }

  export interface DeviceRecording {
    id: number;
    recordingUid: string;
    deviceId: number;
    groupId?: number;
    status: 'pending' | 'recording' | 'uploading' | 'ready' | 'failed' | string;
    triggerSource?: string;
    targetDurationSec: number;
    durationSec: number;
    width: number;
    height: number;
    bitrateKbps: number;
    fileName?: string;
    fileSize: number;
    sha256?: string;
    cloudObjectKey?: string;
    cloudSyncStatus?: '' | 'uploading' | 'synced' | 'failed' | string;
    cloudSyncError?: string;
    cloudSyncedAt?: string;
    errorMessage?: string;
    createdBy?: string;
    startedAt?: string;
    finishedAt?: string;
    createdAt: string;
    updatedAt?: string;
  }

  export interface DeviceRecordingPageData extends PageData<DeviceRecording> {
    activeRecording?: DeviceRecording | null;
  }

  export interface StartDeviceRecordingPayload {
    durationSec?: number;
    maxWidth?: number;
    maxFps?: number;
    bitrateKbps?: number;
    autoConfirm?: boolean;
    triggerSource?: string;
  }

  export interface EnrollmentToken {
    id: number;
    name: string;
    token: string;
    groupId?: number;
    groupName?: string;
    maxUses: number;
    usedCount: number;
    expiresAt?: string;
    enabled: boolean;
    remark?: string;
    createdAt: string;
  }

  export interface EnterpriseQrResult {
    qrJson: string;
    payload: Record<string, any>;
    componentName?: string;
    downloadUrl?: string;
    signatureChecksum?: string;
    serverUrl?: string;
    serverUrls?: string[];
    enrollmentToken?: string;
    downloadSourceUsed?: 'cloud' | 'local' | 'custom' | string;
    cloudDownloadUrl?: string;
    localDownloadUrl?: string;
    signatureMatched?: boolean;
  }

  export interface ProxyOverview {
    enabled: boolean;
    unifiedAddr: string;
    publicHost?: string;
    portPoolMin: number;
    portPoolMax: number;
    onlineDevices: number;
    cellularReadyDevices: number;
    dedicatedPortsTotal: number;
    dedicatedPortsActive: number;
    enabledPortsCount: number;
    activeAccounts: number;
    activeConns: number;
    totalTxBytes: number;
    totalRxBytes: number;
  }

  export interface ProxyAccount {
    id: number;
    username: string;
    password?: string;
    enabled: boolean;
    ipWhitelist?: string;
    groupIds?: string | number[];
    networkPolicy?: string;
    maxConcurrency?: number;
    dailyTrafficQuotaMb?: number;
    totalTxBytes?: number;
    totalRxBytes?: number;
    activeConns?: number;
    expiresAt?: string;
    remark?: string;
    createdAt?: string;
    updatedAt?: string;
  }

  export interface DeviceProxyPort {
    id: number;
    deviceId: number;
    port: number;
    enabled: boolean;
    authRequired: boolean;
    username?: string;
    password?: string;
    ipWhitelist?: string;
    networkPolicy?: string;
    totalTxBytes?: number;
    totalRxBytes?: number;
    lastExitIp?: string;
    lastExitLocation?: string;
    lastExitIsp?: string;
    lastLatencyMs?: number;
    lastTestedAt?: string;
    deviceName?: string;
    deviceUuid?: string;
    assetCode?: string;
    groupId?: number;
    groupName?: string;
    isOnline?: boolean;
    cellularReady?: boolean;
    listening?: boolean;
    activeConns?: number;
  }

  export interface ProxyTestResult {
    success: boolean;
    deviceId?: number;
    exitIp?: string;
    isp?: string;
    location?: string;
    latencyMs?: number;
    probeUrl?: string;
    error?: string;
  }

  export interface ApkRelease {
    id: number;
    packageName: string;
    versionCode: number;
    versionName: string;
    channel: 'stable' | 'beta' | string;
    abi?: string;
    fileName?: string;
    isActive: boolean;
    isAgentPackage?: boolean;
    fileSize: number;
    sha256: string;
    upstreamSha256?: string;
    signatureChecksum?: string;
    signedByServer?: boolean;
    signatureMatched?: boolean;
    cloudObjectKey?: string;
    cloudSyncStatus?: 'local' | 'uploading' | 'synced' | 'failed' | 'custom_url' | string;
    cloudSyncError?: string;
    cloudSyncedAt?: string;
    externalDownloadUrl?: string;
    effectiveDownloadUrl?: string;
    localDownloadUrl?: string;
    minSdk?: number;
    source?: 'upload' | 'github' | 'source_build' | string;
    sourceUrl?: string;
    sourceCommit?: string;
    sourceBranch?: string;
    buildTaskId?: number;
    releaseNotes?: string;
    createdAt: string;
  }

  export interface SourceBuildConfig {
    enabled: boolean;
    engine: 'auto' | 'local' | 'github_actions' | string;
    repo: string;
    branch: string;
    watchPath: string;
    pollIntervalMinutes: number;
    targetChannel: 'beta' | 'stable' | string;
    autoActivate: boolean;
    autoPushUpgrade: boolean;
    embedServerUrlMode: 'empty' | 'external_url' | 'custom' | string;
    customServerUrl?: string;
    embedEnrollmentToken?: string;
    webhookSecret?: string;
    hasWebhookSecret?: boolean;
    clearWebhookSecret?: boolean;
    lastCheckedAt?: string;
    lastBuiltCommit?: string;
    lastBuildStatus?: string;
    lastBuildMessage?: string;
  }

  export interface BuildEnvStatus {
    localReady: boolean;
    cloudReady: boolean;
    recommendedEngine: 'local' | 'github_actions' | 'none' | string;
    javaPath?: string;
    javaHome?: string;
    javaVersion?: string;
    androidSdkDir?: string;
    gitPath?: string;
    apksignerPath?: string;
    hasGitHubToken?: boolean;
    keystoreConfigured: boolean;
    keystoreAlias?: string;
    keystoreSignatureChecksum?: string;
    notes?: string[];
  }

  export interface AgentBuildTask {
    id: number;
    triggerType: 'manual' | 'scheduled' | 'webhook' | string;
    triggerBy?: string;
    engine: 'local' | 'github_actions' | string;
    repo?: string;
    branch?: string;
    commitSha?: string;
    commitMessage?: string;
    targetChannel: 'beta' | 'stable' | string;
    versionCode?: number;
    versionName?: string;
    embedServerUrl?: string;
    status: 'pending' | 'syncing' | 'building' | 'importing' | 'success' | 'failed' | 'cancelled' | string;
    stageMessage?: string;
    releaseId?: number;
    autoActivated?: boolean;
    autoUpgradeCount?: number;
    cloudRunId?: number;
    cloudRunUrl?: string;
    durationMs?: number;
    logText?: string;
    errorMessage?: string;
    startedAt?: string;
    finishedAt?: string;
    createdAt: string;
    updatedAt?: string;
  }

  export interface KeystoreInfo {
    configured: boolean;
    alias?: string;
    subject?: string;
    certSha256Hex?: string;
    signatureChecksum?: string;
    fileSize?: number;
    updatedAt?: string;
    autoGenerated?: boolean;
    backupExportedAt?: string;
    mismatchedReleaseCount?: number;
  }

  export interface OtaStorageConfig {
    enabled: boolean;
    provider: 'r2' | 'oss' | 'cos' | 's3' | string;
    endpoint: string;
    region: string;
    bucket: string;
    accessKeyId: string;
    secretAccessKey?: string;
    hasSecretAccessKey?: boolean;
    clearSecretKey?: boolean;
    keyPrefix: string;
    forcePathStyle: boolean;
    accessMode: 'public_cdn' | 'presigned' | string;
    publicBaseUrl?: string;
    presignExpireSeconds: number;
    autoUploadOnImport: boolean;
    deleteRemoteOnReleaseDelete: boolean;
    lastTestAt?: string;
    lastTestStatus?: string;
    lastTestMessage?: string;
  }

  export interface OtaStorageTestResult {
    success?: boolean;
    ok?: boolean;
    latencyMs?: number;
    probeKey?: string;
    previewUrl?: string;
    objectKey?: string;
    message?: string;
    error?: string;
    testedAt?: string;
  }

  export interface GitHubReleaseAsset {
    name: string;
    size: number;
    downloadUrl?: string;
    browserDownloadUrl?: string;
    imported?: boolean;
    importedReleaseId?: number;
    importedChannel?: string;
    releaseId?: number;
  }

  export interface GitHubReleaseCandidate {
    tagName: string;
    name?: string;
    body?: string;
    prerelease?: boolean;
    draft?: boolean;
    publishedAt?: string;
    htmlUrl?: string;
    assets?: GitHubReleaseAsset[];
    apkAssets?: GitHubReleaseAsset[];
    apkCount?: number;
    imported?: boolean;
    importedCount?: number;
    importedReleaseIds?: number[];
    suggestedChannel?: 'stable' | 'beta' | string;
  }

  export interface BatchResignResult {
    total?: number;
    resigned?: number;
    resignedCount?: number;
    skipped?: number;
    failed?: number;
    errors?: string[];
    releases?: ApkRelease[];
  }

  export interface CleanupReleasesResult {
    deletedCount?: number;
    deleted?: number;
    freedBytes?: number;
    cloudDeletedCount?: number;
    keptCount?: number;
    deletedIds?: number[];
  }

  export interface BootstrapPreset {
    releaseId: number;
    serverUrls: string[];
    preferLan: boolean;
    tokenId?: number;
    enrollmentToken?: string;
    includeOpsPassword: boolean;
    linkExpireMinutes: number;
    linkMaxDownloads: number;
    fileNamePrefix?: string;
  }

  export interface BootstrapPresetResponse {
    preset: BootstrapPreset;
    detectedLanUrls: string[];
    detectedExternalUrl?: string;
    recommendedServerUrls: string[];
    hasGlobalOpsPassword: boolean;
    globalOpsPasswordRequired: boolean;
  }

  export interface BootstrapBuildPayload {
    releaseId?: number;
    serverUrls: string[];
    preferLan?: boolean;
    tokenId?: number;
    enrollmentToken?: string;
    includeOpsPassword?: boolean;
    customOpsPassword?: string;
    fileNamePrefix?: string;
    expireMinutes?: number;
    maxDownloads?: number;
  }

  export interface BootstrapDownloadLink {
    token: string;
    fileName: string;
    fileSize: number;
    sha256: string;
    signatureChecksum?: string;
    releaseId: number;
    versionName: string;
    versionCode: number;
    serverUrls: string[];
    preferLan: boolean;
    tokenId?: number;
    tokenName?: string;
    groupName?: string;
    hasOpsPassword: boolean;
    downloadCount: number;
    maxDownloads: number;
    downloadPath: string;
    lanDownloadUrl?: string;
    externalDownloadUrl?: string;
    expiresAt: string;
    createdBy?: string;
    createdAt: string;
  }

  export interface OtaTask {
    id: number;
    deviceId: number;
    deviceName?: string;
    deviceUuid?: string;
    releaseId: number;
    packageName?: string;
    targetVersionName?: string;
    targetVersionCode?: number;
    installMode: 'confirm' | 'silent' | string;
    allowMetered?: boolean;
    installApproved?: boolean;
    phase: string;
    status: number;
    progress?: number;
    errorMessage?: string;
    createdAt: string;
    updatedAt?: string;
  }

  export interface OtaAutomationConfig {
    githubRepo: string;
    githubApiBase?: string;
    githubToken?: string;
    hasGithubToken?: boolean;
    clearToken?: boolean;
    autoSyncEnabled: boolean;
    syncIntervalMinutes: number;
    syncIncludePrerelease: boolean;
    autoActivateOnSync: boolean;
    autoUpgradeEnabled: boolean;
    autoUpgradeChannels: string[];
    autoUpgradeGroupIds: number[];
    autoUpgradeMode: 'silent' | 'confirm' | string;
    autoUpgradeAllowMetered: boolean;
    maxConsecutiveFailures: number;
    lastSyncAt?: string;
    lastSyncTag?: string;
    lastSyncStatus?: string;
    lastSyncMessage?: string;
  }

  export interface GeoDBStatus {
    geoDir?: string;
    countryLoaded?: boolean;
    countryPath?: string;
    countrySize?: number;
    countryUpdatedAt?: string;
    asnLoaded?: boolean;
    asnPath?: string;
    asnSize?: number;
    asnUpdatedAt?: string;
    qqwryLoaded?: boolean;
    qqwryPath?: string;
    qqwrySize?: number;
    qqwryUpdatedAt?: string;
    qqwryVersion?: string;
    qqwryRecordCount?: number;
    message?: string;
    [key: string]: any;
  }

  export interface OtaDashboard {
    totalDevices: number;
    outdatedDevices: number;
    activeReleases: ApkRelease[];
    versionDistribution: { version: string; count: number }[];
    pendingTasks: number;
    downloadedTasks: number;
    failedTasks: number;
  }

  export interface RemoteConfigItem {
    id: number;
    groupId: number;
    cfgKey: string;
    value: string;
    valueType?: string;
    description?: string;
    updatedAt?: string;
  }

  export interface RemoteConfigBatchItemInput {
    cfgKey: string;
    value: string;
    valueType?: string;
    description?: string;
  }

  export interface RemoteConfigBatchPayload {
    groupId: number;
    items: RemoteConfigBatchItemInput[];
    deleteKeys?: string[];
  }

  export interface RemoteConfigBatchResult {
    items: RemoteConfigItem[];
    deletedCount: number;
    pushedOnline: number;
    totalOnline: number;
  }

  export interface RemoteConfigCatalogItem {
    key: string;
    valueType: string;
    defaultValue: string;
    wiredSince: string;
    description: string;
  }

  export interface WallpaperItem {
    id: number;
    name: string;
    fileName?: string;
    url: string;
    fileSize?: number;
    sha256?: string;
    mimeType?: string;
    createdBy?: string;
    createdAt: string;
  }

  export interface McmsConfig {
    enabled: boolean;
    baseUrl: string;
    accessKey: string;
    secretKey?: string;
    syncIntervalMinutes: number;
    pushBackHardware: boolean;
    autoBindAssetCode: boolean;
  }

  export interface McmsSyncLog {
    id: number;
    triggerType: string;
    totalRemote: number;
    matchedCount: number;
    updatedCount: number;
    pushedBackCount: number;
    unmatchedCount: number;
    status: string;
    summary?: string;
    details?: string;
    durationMs?: number;
    createdAt: string;
  }

  export interface OpenApiPermissionDef {
    code: string;
    name: string;
    module: string;
    description: string;
  }

  export interface OpenApiKey {
    id: number;
    name: string;
    accessKeyId: string;
    permissions?: string;
    permissionList?: string[];
    enabled: boolean;
    expiresAt?: string;
    callCount?: number;
    lastUsedAt?: string;
    lastUsedIp?: string;
    createdBy?: string;
    remark?: string;
    createdAt: string;
  }

  export interface OpenApiLog {
    id: number;
    accessKeyId: string;
    keyName?: string;
    method: string;
    endpoint: string;
    statusCode: number;
    clientIp?: string;
    durationMs?: number;
    errorMsg?: string;
    createdAt: string;
  }

  export interface PermissionItem {
    id?: number;
    code: string;
    name: string;
    module: string;
    type?: string;
    parentCode?: string;
    sortOrder?: number;
    description?: string;
  }

  export interface AlertRule {
    id: number;
    name: string;
    ruleType: string;
    groupId?: number;
    groupName?: string;
    threshold?: number;
    cooldownMinutes?: number;
    channel: 'wecom' | 'dingtalk' | 'webhook' | 'none' | string;
    webhookUrl: string;
    webhookSecret?: string;
    enabled: boolean;
    description?: string;
    createdAt?: string;
  }

  export interface AlertHistory {
    id: number;
    ruleId?: number;
    ruleName?: string;
    ruleType: string;
    deviceId?: number;
    deviceName?: string;
    groupId?: number;
    level?: string;
    message: string;
    notifyStatus?: string;
    notifyError?: string;
    acknowledged?: boolean;
    acknowledgedBy?: string;
    acknowledgedAt?: string;
    createdAt: string;
  }

  export interface MarketNameItem {
    id: number;
    modelKey: string;
    marketName: string;
    cpuMarketName?: string;
    brand?: string;
    createdAt?: string;
  }

  export interface BackupItem {
    fileName: string;
    size: number;
    driver?: string;
    format?: string;
    createdAt: string;
  }

  export interface AuditLog {
    id: number;
    userId?: number;
    username: string;
    action: string;
    resource?: string;
    resourceId?: string;
    method?: string;
    path?: string;
    clientIp?: string;
    statusCode?: number;
    detail?: string;
    durationMs?: number;
    createdAt: string;
  }

  export interface ServerInfo {
    version: string;
    commit?: string;
    buildTime?: string;
    goVersion: string;
    os: string;
    arch: string;
    numCpu: number;
    goroutines: number;
    memAllocMB: number;
    memSysMB: number;
    numGC?: number;
    dbDriver: string;
    uptimeSec: number;
    startedAt?: string;
    onlineTunnels: number;
    totalSmuxStreams: number;
    socks5UnifiedAddr?: string;
    socks5ActivePorts: number;
    socks5ActiveConns: number;
    socks5TotalTxBytes?: number;
    socks5TotalRxBytes?: number;
  }

  export interface NetworkListenBinding {
    rawAddr: string;
    boundAddr: string;
    host: string;
    port: number;
    bindsAll: boolean;
    isLoopback: boolean;
    dualStack: boolean;
    warning?: string;
  }

  export interface NetworkInterfaceAddress {
    interfaceName: string;
    ip: string;
    cidr?: string;
    ipVersion: 'ipv4' | 'ipv6';
    category: 'physical_lan' | 'public' | 'vpn_tunnel' | 'virtual' | 'link_local';
    virtualVendor?: string;
    recommended: boolean;
    primaryRoute?: boolean;
    url: string;
    mac?: string;
  }

  export interface NetworkSocks5Summary {
    enabled: boolean;
    unifiedAddr: string;
    port: number;
    effectiveHost: string;
    portPoolMin: number;
    portPoolMax: number;
  }

  export interface NetworkTunnelTlsSummary {
    enabled: boolean;
    addr?: string;
    port?: number;
  }

  export interface FirewallPortStatus {
    port: number;
    protocol: string;
    serviceName: string;
    required: boolean;
    status: 'allowed' | 'blocked' | 'not_allowed' | 'disabled' | 'container_host' | 'unknown';
    reason: string;
    matchedRules?: string[];
  }

  export interface FirewallFixCommand {
    title: string;
    shell: string;
    command: string;
    requiresAdmin: boolean;
    note?: string;
  }

  export interface FirewallReport {
    platform: string;
    inContainer: boolean;
    engine: string;
    active: boolean;
    overallStatus: 'ok' | 'warning' | 'blocked' | 'unknown';
    isAdmin: boolean;
    canAutoAllow: boolean;
    activeProfiles?: string[];
    publicProfileRisk: boolean;
    exePath?: string;
    exeBlocked: boolean;
    ports: FirewallPortStatus[];
    issues: string[];
    fixCommands: FirewallFixCommand[];
  }

  export interface ProxyInterferenceReport {
    envProxies: Record<string, string>;
    winSystemProxyEnabled: boolean;
    winSystemProxyServer?: string;
    winProxyBypass?: string;
    activeVpnInterfaces: string[];
    hasInterference: boolean;
    warnings: string[];
  }

  export interface NetworkSummary {
    listen: NetworkListenBinding;
    externalUrl?: string;
    externalUrlIsLoopback?: boolean;
    recommendedUrl: string;
    recommendedHost: string;
    localDebugUrl?: string;
    accessibleUrls: string[];
    addresses: NetworkInterfaceAddress[];
    socks5: NetworkSocks5Summary;
    tunnelTls?: NetworkTunnelTlsSummary;
    firewall: FirewallReport;
    proxyInterference: ProxyInterferenceReport;
    inContainer: boolean;
    checkedAt: string;
    durationMs: number;
  }

  export interface DiagnosticCheckItem {
    id: string;
    category:
      | 'listen'
      | 'network'
      | 'firewall'
      | 'interference'
      | 'self_probe'
      | 'external'
      | 'outbound'
      | string;
    name: string;
    status: 'pass' | 'warn' | 'fail' | 'skip';
    latencyMs?: number;
    summary: string;
    detail?: string;
    suggestion?: string;
  }

  export interface FullDiagnosticReport {
    summary: NetworkSummary;
    targetUrl?: string;
    overallStatus: 'pass' | 'warn' | 'fail';
    passCount: number;
    warnCount: number;
    failCount: number;
    checks: DiagnosticCheckItem[];
    checkedAt: string;
    durationMs: number;
  }

  export interface FirewallAllowResult {
    applied: boolean;
    needElevation: boolean;
    message: string;
    appliedPorts?: number[];
    firewall: FirewallReport;
  }

  export interface PhoneProbeHit {
    clientIp: string;
    userAgent?: string;
    httpOk: boolean;
    httpLatencyMs?: number;
    wsOk: boolean;
    wsLatencyMs?: number;
    lastSeenAt: string;
  }

  export interface PhoneProbeSession {
    probeId: string;
    targetUrl: string;
    checkPageUrl: string;
    createdAt: string;
    expiresAt: string;
    hits: PhoneProbeHit[];
  }

  export interface DashboardOverview {
    totalDevices: number;
    onlineDevices: number;
    offlineDevices: number;
    cellularReady: number;
    enterpriseDevices: number;
    mcmsBoundDevices: number;
    todayProxyBytes: number;
    unacknowledgedAlert: number;
    activeProxyPorts: number;
    trafficTrend: {
      date: string;
      proxyBytes: number;
      systemBytes: number;
      mobileBytes: number;
    }[];
    versionDistribution: { version: string; count: number }[];
    mcmsDistribution: { status: string; count: number }[];
    recentAlerts: AlertHistory[];
  }

  export interface SettingFieldMeta {
    source: string;
    baseline?: string;
    overridden?: boolean;
  }

  export interface SystemSettingsSite {
    siteName: string;
    siteSubtitle: string;
    siteFooter: string;
    loginShowApkDownload: boolean;
    externalUrl: string;
    socks5PublicHost: string;
    socks5StickyTtlSeconds: number;
  }

  export interface SystemSettingsMap {
    amapEnabled: boolean;
    amapWebJsKey: string;
    hasAmapSecurityJsCode: boolean;
    hasAmapRestKey: boolean;
    defaultCenterLng: number;
    defaultCenterLat: number;
    defaultZoom: number;
  }

  export interface SystemSettingsAuth {
    jwtExpireHours: number;
    rpId: string;
    rpOrigin: string;
    rpDisplayName: string;
  }

  export interface SystemSettingsRetention {
    autoCleanupEnabled: boolean;
    statusHistoryDays: number;
    deviceLogDays: number;
    proxyLogDays: number;
    auditLogDays: number;
    openApiLogDays: number;
    recordingDays: number;
    alertHistoryDays: number;
    appEventDays: number;
  }

  export interface SystemSettingsMeta {
    recommendedExternalUrl?: string;
    recommendedSocks5Host?: string;
    setupFileSynced?: boolean;
    updatedAt?: string;
    fields?: Record<string, SettingFieldMeta>;
  }

  export interface SystemSettingsResponse {
    site: SystemSettingsSite;
    map: SystemSettingsMap;
    auth: SystemSettingsAuth;
    retention: SystemSettingsRetention;
    meta: SystemSettingsMeta;
  }

  export interface SystemSettingsUpdatePayload {
    site?: Partial<SystemSettingsSite>;
    map?: Partial<Omit<SystemSettingsMap, 'hasAmapSecurityJsCode' | 'hasAmapRestKey'>> & {
      amapSecurityJsCode?: string;
      clearAmapSecurityJsCode?: boolean;
      amapRestKey?: string;
      clearAmapRestKey?: boolean;
    };
    auth?: Partial<SystemSettingsAuth>;
    retention?: Partial<SystemSettingsRetention>;
  }

  export interface SystemSettingsResetPayload {
    section?: 'site' | 'map' | 'auth' | 'retention' | 'all' | string;
    keys?: string[];
  }

  export interface MapClientConfig {
    amapEnabled: boolean;
    amapWebJsKey: string;
    securityProxyEnabled: boolean;
    securityServiceHostPath: string;
    hasRestGeocodeKey: boolean;
    defaultCenterLng: number;
    defaultCenterLat: number;
    defaultZoom: number;
  }

  export interface AMapTestPayload {
    amapRestKey?: string;
    lng?: number;
    lat?: number;
  }

  export interface AMapTestResult {
    ok: boolean;
    formattedAddress?: string;
    province?: string;
    city?: string;
    district?: string;
    lng?: number;
    lat?: number;
    latencyMs: number;
    error?: string;
  }

  export interface PurgeStats {
    statusSnapshots: number;
    deviceLogs: number;
    appEvents: number;
    proxyLogs: number;
    alertHistories: number;
    auditLogs: number;
    openApiLogs: number;
    recordings: number;
  }
}
