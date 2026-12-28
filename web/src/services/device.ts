import { apiDelete, apiGet, apiPost, apiPut, getToken } from './api';

export function listDevices(params?: Record<string, any>) {
  return apiGet<API.PageData<API.Device>>('/api/v1/devices', params);
}

export function getDeviceWall(params?: Record<string, any>) {
  return apiGet<API.DeviceWallResponse>('/api/v1/devices/wall', params);
}

export function captureWallSnapshots(payload?: {
  deviceIds?: number[];
  groupId?: number;
  maxWidth?: number;
  quality?: number;
}) {
  return apiPost<{
    requested: number;
    dispatched: number;
    skippedOffline: number;
    throttled: number;
  }>('/api/v1/devices/wall/capture', {
    maxWidth: 360,
    quality: 55,
    ...payload,
  });
}

export function captureDeviceSnapshot(
  id: number | string,
  payload?: { maxWidth?: number; quality?: number },
) {
  return apiPost(`/api/v1/devices/${id}/snapshot`, {
    maxWidth: 360,
    quality: 55,
    ...payload,
  });
}

export function buildDeviceSnapshotUrl(item: API.DeviceWallItem, bustKey?: number | string): string {
  const base = item.snapshotUrl || `/api/v1/devices/${item.id}/snapshot`;
  const token = getToken();
  const sp = new URLSearchParams();
  if (token) sp.set('token', token);
  const ts = bustKey ? `${item.snapshotAt || ''}_${bustKey}` : item.snapshotAt || '';
  if (ts) sp.set('t', String(ts));
  const sep = base.includes('?') ? '&' : '?';
  return `${base}${sep}${sp.toString()}`;
}

export function getDeviceById(id: number | string) {
  return apiGet<API.Device>(`/api/v1/devices/${id}`);
}

export function updateDevice(id: number | string, data: Partial<API.Device>) {
  return apiPut<API.Device>(`/api/v1/devices/${id}`, data);
}

export function setDeviceQuotaBypass(id: number | string, mode: API.DeviceQuotaBypassMode) {
  return apiPost<API.Device>(`/api/v1/devices/${id}/quota-bypass`, { mode });
}

export function deleteDevice(id: number | string, permanent = false) {
  return apiDelete(`/api/v1/devices/${id}`, { permanent: permanent ? 'true' : 'false' });
}

export function reactivateDevice(id: number | string) {
  return apiPost(`/api/v1/devices/${id}/reactivate`);
}

export function listDeviceLocations(params?: Record<string, any>) {
  return apiGet<API.Device[]>('/api/v1/devices/locations', params);
}

export function listDuplicateDevices() {
  return apiGet<API.DuplicateGroup[]>('/api/v1/devices/duplicates');
}

export function mergeDeviceFrom(winnerId: number, loserId: number) {
  return apiPost(`/api/v1/devices/${winnerId}/merge-from/${loserId}`);
}

export function syncDeviceFromUsb(payload: Record<string, any>) {
  return apiPost<API.Device>('/api/v1/devices/sync-from-usb', payload);
}

export function sendDeviceCommand(
  id: number | string,
  commandType: string,
  payload?: Record<string, any>,
) {
  return apiPost(`/api/v1/devices/${id}/command`, { commandType, payload });
}

export function queryDeviceApps(id: number | string) {
  return apiPost(`/api/v1/devices/${id}/query-apps`);
}

export function sendBatchDeviceCommand(
  deviceIds: number[],
  commandType: string,
  payload?: Record<string, any>,
  groupId?: number,
) {
  return apiPost('/api/v1/devices/batch-command', { deviceIds, commandType, payload, groupId });
}

export function updateEnterprisePolicy(id: number | string, policy: API.EnterprisePolicy) {
  return apiPut(`/api/v1/devices/${id}/enterprise-policy`, policy);
}

export function getDeviceStatusHistory(id: number | string, params?: Record<string, any>) {
  return apiGet<API.DeviceStatusSnapshot[]>(`/api/v1/devices/${id}/status-history`, params);
}

export function getDeviceTraffic(id: number | string, params?: Record<string, any>) {
  return apiGet<API.DeviceTrafficResponse>(`/api/v1/devices/${id}/traffic`, params);
}

export function getDeviceApps(id: number | string, params?: Record<string, any>) {
  return apiGet<API.DeviceApp[]>(`/api/v1/devices/${id}/apps`, params);
}

export function getDeviceAppEvents(id: number | string, params?: Record<string, any>) {
  return apiGet<API.PageData<API.DeviceAppEvent>>(`/api/v1/devices/${id}/app-events`, params);
}

export function getDeviceLogs(id: number | string, params?: Record<string, any>) {
  return apiGet<API.PageData<API.DeviceLog>>(`/api/v1/devices/${id}/logs`, params);
}

export function purgeDeviceData(id: number | string, retentionDays = 0) {
  return apiPost(`/api/v1/devices/${id}/purge`, { retentionDays });
}

export function resetDeviceSecret(id: number | string) {
  return apiPost<{ deviceId: number; deviceUuid: string; deviceSecret: string }>(
    `/api/v1/devices/${id}/reset-secret`,
  );
}

// ======================== 手机端原生后台录屏档案 ========================

export function listDeviceRecordings(
  id: number | string,
  params?: Record<string, any>,
  options?: { silent?: boolean },
) {
  return apiGet<API.DeviceRecordingPageData>(`/api/v1/devices/${id}/recordings`, params, options);
}

export function startDeviceRecording(
  id: number | string,
  payload?: API.StartDeviceRecordingPayload,
) {
  return apiPost<API.DeviceRecording>(`/api/v1/devices/${id}/recordings/start`, payload || {});
}

export function stopDeviceRecording(id: number | string, recordingUid?: string) {
  return apiPost(`/api/v1/devices/${id}/recordings/stop`, recordingUid ? { recordingUid } : {});
}

export function syncDeviceRecordingCloud(id: number | string, recId: number | string) {
  return apiPost<API.DeviceRecording>(`/api/v1/devices/${id}/recordings/${recId}/sync-cloud`);
}

export function deleteDeviceRecording(id: number | string, recId: number | string) {
  return apiDelete(`/api/v1/devices/${id}/recordings/${recId}`);
}

export function buildDeviceRecordingStreamUrl(
  id: number | string,
  recId: number | string,
  download = false,
  source?: 'local',
): string {
  const sp = new URLSearchParams();
  const token = getToken();
  if (token) sp.set('token', token);
  if (download) sp.set('download', '1');
  if (source) sp.set('source', source);
  const qs = sp.toString();
  return `/api/v1/devices/${id}/recordings/${recId}/stream${qs ? `?${qs}` : ''}`;
}
