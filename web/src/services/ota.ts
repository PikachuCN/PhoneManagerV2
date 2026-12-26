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
