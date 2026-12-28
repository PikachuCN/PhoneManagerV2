import { history } from '@umijs/max';
import { message } from 'antd';
import { apiDelete, apiGet, apiPost, apiPut, clearToken, getToken } from './api';

export function getOtaAutomationConfig() {
  return apiGet<API.OtaAutomationConfig>('/api/v1/ota/automation-config');
}

export function updateOtaAutomationConfig(data: Partial<API.OtaAutomationConfig>) {
  return apiPut<API.OtaAutomationConfig>('/api/v1/ota/automation-config', data);
}

export function listApkReleases(params?: Record<string, any>) {
  return apiGet<API.ApkRelease[]>('/api/v1/ota/releases', params);
}

export function uploadApkRelease(
  file: File,
  channel: string,
  releaseNotes?: string,
  options?: {
    autoResign?: boolean;
    externalDownloadUrl?: string;
    signatureChecksum?: string;
  },
) {
  const fd = new FormData();
  fd.append('file', file);
  fd.append('channel', channel);
  if (releaseNotes) fd.append('releaseNotes', releaseNotes);
  if (options?.autoResign !== undefined) {
    fd.append('autoResign', options.autoResign ? 'true' : 'false');
  }
  if (options?.externalDownloadUrl?.trim()) {
    fd.append('externalDownloadUrl', options.externalDownloadUrl.trim());
  }
  if (options?.signatureChecksum?.trim()) {
    fd.append('signatureChecksum', options.signatureChecksum.trim());
  }
  return apiPost<API.ApkRelease>('/api/v1/ota/releases', fd);
}

export function updateApkRelease(
  id: number,
  data: {
    channel?: string;
    releaseNotes?: string;
    externalDownloadUrl?: string;
  },
) {
  return apiPut<API.ApkRelease>(`/api/v1/ota/releases/${id}`, data);
}

export function resignApkRelease(id: number) {
  return apiPost<API.ApkRelease>(`/api/v1/ota/releases/${id}/resign`);
}

export function batchResignApkReleases(includeThirdParty = false) {
  return apiPost<API.BatchResignResult>('/api/v1/ota/releases/batch-resign', {
    includeThirdParty,
  });
}

export function syncApkReleaseToCloud(id: number) {
  return apiPost<API.ApkRelease>(`/api/v1/ota/releases/${id}/sync-cloud`);
}

export function cleanupOldApkReleases(payload: {
  keepCount: number;
  packageScope?: 'all' | 'agent' | 'third_party' | string;
  deleteCloud?: boolean;
}) {
  return apiPost<API.CleanupReleasesResult>('/api/v1/ota/releases/cleanup', payload);
}

export function listGitHubReleases(params?: {
  repo?: string;
  token?: string;
  perPage?: number;
}) {
  return apiGet<
    | API.GitHubReleaseCandidate[]
    | {
        repo?: string;
        releases?: API.GitHubReleaseCandidate[];
        list?: API.GitHubReleaseCandidate[];
      }
  >('/api/v1/ota/github/releases', params);
}

export function importGitHubReleaseByTag(payload: {
  tagName: string;
  repo?: string;
  token?: string;
  channel?: string;
  autoActivate?: boolean;
  autoUpgrade?: boolean;
  assetName?: string;
}) {
  return apiPost<any>('/api/v1/ota/github/import', payload);
}

export function syncGithubRelease(payload?: { repo?: string; channel?: string; token?: string }) {
  return apiPost<any>('/api/v1/ota/releases/sync-github', payload || {});
}

export function activateApkRelease(id: number) {
  return apiPost<API.ApkRelease>(`/api/v1/ota/releases/${id}/activate`);
}

export function promoteApkRelease(
  id: number,
  payload?: { targetChannel?: string; triggerAutoUpgrade?: boolean },
) {
  return apiPost<{
    release?: API.ApkRelease;
    sourceReleaseId?: number;
    targetChannel?: string;
    autoUpgradeCreated?: number;
    autoUpgradeDispatched?: number;
  }>(`/api/v1/ota/releases/${id}/promote`, {
    targetChannel: 'stable',
    triggerAutoUpgrade: true,
    ...payload,
  });
}

export function deleteApkRelease(id: number) {
  return apiDelete(`/api/v1/ota/releases/${id}`);
}

export function getOtaDashboard() {
  return apiGet<API.OtaDashboard>('/api/v1/ota/dashboard');
}

export function pushOtaUpgrade(payload: {
  releaseId: number;
  deviceIds?: number[];
  groupId?: number;
  installMode: 'confirm' | 'silent';
  allowMetered?: boolean;
  dryRun?: boolean;
}) {
  return apiPost<{
    release?: API.ApkRelease;
    targetCount: number;
    skippedCount: number;
    dispatchedNow: number;
    tasks?: API.OtaTask[];
    preview?: any[];
  }>('/api/v1/ota/push', payload);
}

export function approveOtaInstall(taskIds: number[]) {
  return apiPost<{ approved: number; pushedNow: number }>('/api/v1/ota/approve-install', {
    taskIds,
  });
}

export function listOtaTasks(params?: Record<string, any>) {
  return apiGet<API.PageData<API.OtaTask>>('/api/v1/ota/tasks', params);
}

// ======================== Agent Source Auto-Build & Managed Keystore ========================

export function getSourceBuildConfig() {
  return apiGet<API.SourceBuildConfig>('/api/v1/ota/source-build/config');
}

export function updateSourceBuildConfig(data: Partial<API.SourceBuildConfig>) {
  return apiPut<API.SourceBuildConfig>('/api/v1/ota/source-build/config', data);
}

export function getSourceBuildEnv() {
  return apiGet<API.BuildEnvStatus>('/api/v1/ota/source-build/env');
}

export function triggerSourceBuild(payload?: {
  force?: boolean;
  branch?: string;
  targetChannel?: string;
  engine?: string;
}) {
  return apiPost<{
    triggered?: boolean;
    skipped?: boolean;
    reason?: string;
    commitSha?: string;
    task?: API.AgentBuildTask;
  }>('/api/v1/ota/source-build/trigger', payload || {});
}

export function listSourceBuildTasks(params?: Record<string, any>) {
  return apiGet<API.PageData<API.AgentBuildTask>>('/api/v1/ota/source-build/tasks', params);
}

export function getSourceBuildTask(id: number, silent = false) {
  return apiGet<API.AgentBuildTask>(`/api/v1/ota/source-build/tasks/${id}`, undefined, { silent });
}

export function cancelSourceBuildTask(id: number) {
  return apiPost(`/api/v1/ota/source-build/tasks/${id}/cancel`);
}

export function getKeystoreInfo() {
  return apiGet<API.KeystoreInfo>('/api/v1/ota/keystore');
}

export function uploadKeystore(formData: FormData) {
  return apiPost<API.KeystoreInfo>('/api/v1/ota/keystore/upload', formData);
}

export function generateKeystore(payload?: {
  alias?: string;
  storePassword?: string;
  keyPassword?: string;
  commonName?: string;
  organization?: string;
  orgUnit?: string;
  locality?: string;
  state?: string;
  country?: string;
  validityDays?: number;
  force?: boolean;
}) {
  return apiPost<API.KeystoreInfo>('/api/v1/ota/keystore/generate', payload || {});
}

export async function exportKeystoreBackup(confirmPassword: string): Promise<{ filename: string }> {
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
  };
  const token = getToken();
  if (token) {
    headers['Authorization'] = `Bearer ${token}`;
  }

  const resp = await fetch('/api/v1/ota/keystore/export', {
    method: 'POST',
    headers,
    body: JSON.stringify({ confirmPassword }),
  });

  if (resp.status === 401) {
    clearToken();
    const pathname = window.location.pathname;
    if (pathname !== '/login' && pathname !== '/setup') {
      history.push('/login');
    }
    const errMsg = '登录已过期，请重新登录';
    message.warning(errMsg);
    throw new Error(errMsg);
  }

  if (!resp.ok) {
    let errMsg = `导出密钥备份失败 (HTTP ${resp.status})`;
    try {
      const errJson = await resp.json();
      if (errJson?.message) {
        errMsg = errJson.message;
      }
    } catch {
      // ignore non-json error response
    }
    message.error(errMsg);
    throw new Error(errMsg);
  }

  const blob = await resp.blob();
  const cd = resp.headers.get('content-disposition') || '';
  const match = cd.match(/filename\*?=(?:UTF-8'')?"?([^";]+)"?/i);
  const filename = match ? decodeURIComponent(match[1]) : 'phonemanager-enterprise-keystore-backup.zip';
  const objUrl = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = objUrl;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  document.body.removeChild(a);
  URL.revokeObjectURL(objUrl);
  return { filename };
}

// ======================== OSS / Cloudflare R2 Cloud Storage ========================

export function getOtaStorageConfig() {
  return apiGet<API.OtaStorageConfig>('/api/v1/ota/storage-config');
}

export function updateOtaStorageConfig(data: Partial<API.OtaStorageConfig>) {
  return apiPut<API.OtaStorageConfig>('/api/v1/ota/storage-config', data);
}

export function testOtaStorageConfig(data?: Partial<API.OtaStorageConfig>) {
  return apiPost<API.OtaStorageTestResult>('/api/v1/ota/storage-config/test', data || {});
}

// ======================== Bootstrapped APK Injection & Short Links ========================

export function getBootstrapPreset() {
  return apiGet<API.BootstrapPresetResponse>('/api/v1/ota/bootstrap/preset');
}

export function saveBootstrapPreset(data: Partial<API.BootstrapPreset>) {
  return apiPut<API.BootstrapPreset>('/api/v1/ota/bootstrap/preset', data);
}

export async function downloadBootstrappedApk(
  payload: API.BootstrapBuildPayload,
): Promise<{
  filename: string;
  sha256: string;
  signatureChecksum: string;
  versionName: string;
  versionCode: number;
  fileSize: number;
}> {
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
  };
  const token = getToken();
  if (token) {
    headers['Authorization'] = `Bearer ${token}`;
  }

  const resp = await fetch('/api/v1/ota/bootstrap/download', {
    method: 'POST',
    headers,
    body: JSON.stringify(payload),
  });

  if (resp.status === 401) {
    clearToken();
    const pathname = window.location.pathname;
    if (pathname !== '/login' && pathname !== '/setup') {
      history.push('/login');
    }
    const errMsg = '登录已过期，请重新登录';
    message.warning(errMsg);
    throw new Error(errMsg);
  }

  if (!resp.ok) {
    let errMsg = `生成预配置 APK 失败 (HTTP ${resp.status})`;
    try {
      const errJson = await resp.json();
      if (errJson?.message) {
        errMsg = errJson.message;
      }
    } catch {
      // ignore non-json error response
    }
    message.error(errMsg);
    throw new Error(errMsg);
  }

  const blob = await resp.blob();
  const cd = resp.headers.get('content-disposition') || '';
  const match = cd.match(/filename\*?=(?:UTF-8'')?"?([^";]+)"?/i);
  const filename = match ? decodeURIComponent(match[1]) : 'phonemanager-agent-bootstrap.apk';
  const sha256 = resp.headers.get('x-apk-sha256') || '';
  const signatureChecksum = resp.headers.get('x-apk-signature-checksum') || '';
  const versionName = resp.headers.get('x-apk-version-name') || '';
  const versionCode = Number(resp.headers.get('x-apk-version-code') || '0') || 0;

  const objUrl = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = objUrl;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  document.body.removeChild(a);
  URL.revokeObjectURL(objUrl);

  return {
    filename,
    sha256,
    signatureChecksum,
    versionName,
    versionCode,
    fileSize: blob.size,
  };
}

export function createBootstrapLink(payload: API.BootstrapBuildPayload) {
  return apiPost<API.BootstrapDownloadLink>('/api/v1/ota/bootstrap/links', payload);
}

export function listBootstrapLinks() {
  return apiGet<API.BootstrapDownloadLink[]>('/api/v1/ota/bootstrap/links');
}

export function revokeBootstrapLink(token: string) {
  return apiDelete(`/api/v1/ota/bootstrap/links/${encodeURIComponent(token)}`);
}
