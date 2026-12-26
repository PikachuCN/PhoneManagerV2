import { apiDelete, apiGet, apiPost, apiPut } from './api';

export function getOtaAutomationConfig() {
  return apiGet<API.OtaAutomationConfig>('/api/v1/ota/automation-config');
}

export function updateOtaAutomationConfig(data: Partial<API.OtaAutomationConfig>) {
  return apiPut<API.OtaAutomationConfig>('/api/v1/ota/automation-config', data);
}

export function listApkReleases(params?: Record<string, any>) {
  return apiGet<API.ApkRelease[]>('/api/v1/ota/releases', params);
}

export function uploadApkRelease(file: File, channel: string, releaseNotes?: string) {
  const fd = new FormData();
  fd.append('file', file);
  fd.append('channel', channel);
  if (releaseNotes) fd.append('releaseNotes', releaseNotes);
  return apiPost<API.ApkRelease>('/api/v1/ota/releases', fd);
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
