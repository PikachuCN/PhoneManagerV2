import { history } from '@umijs/max';
import { message } from 'antd';
import { apiDelete, apiGet, apiPost, apiPut, clearToken, getToken } from './api';

function normalizeDeviceQueryParams(params?: Record<string, any>): Record<string, any> | undefined {
  if (!params) return undefined;
  const out: Record<string, any> = {};
  Object.entries(params).forEach(([k, v]) => {
    if (v === undefined || v === null || v === '') return;
    if (k === 'deviceIds' && Array.isArray(v)) {
      const joined = v.map((item) => String(item).trim()).filter(Boolean).join(',');
      if (joined) out[k] = joined;
      return;
    }
    out[k] = v;
  });
  return out;
}

export function listDevices(params?: Record<string, any>) {
  return apiGet<API.PageData<API.Device>>('/api/v1/devices', normalizeDeviceQueryParams(params));
}

export function getDeviceListSummary(options?: { silent?: boolean }) {
  return apiGet<API.DeviceListSummary>('/api/v1/devices/summary', undefined, options);
}

export function getFilteredDeviceIds(params?: Record<string, any>) {
  return apiGet<API.FilteredDeviceIdsResult>(
    '/api/v1/devices/ids',
    normalizeDeviceQueryParams(params),
  );
}

export function batchUpdateDevices(payload: API.BatchUpdateDevicesPayload) {
  return apiPost<API.BatchUpdateDevicesResult>('/api/v1/devices/batch-update', payload);
}

export function batchDeviceLifecycle(payload: API.BatchLifecyclePayload) {
  return apiPost<API.BatchOperationResult>('/api/v1/devices/batch-lifecycle', payload);
}

export function batchUpdateEnterprisePolicy(payload: API.BatchEnterprisePolicyPayload) {
  return apiPost<API.BatchEnterprisePolicyResult>(
    '/api/v1/devices/batch-enterprise-policy',
    payload,
  );
}

export async function exportDevicesCsv(
  params?: Record<string, any>,
): Promise<{ filename: string }> {
  const normalized = normalizeDeviceQueryParams(params);
  const sp = new URLSearchParams();
  if (normalized) {
    Object.entries(normalized).forEach(([k, v]) => {
      if (v === undefined || v === null || v === '') return;
      if (Array.isArray(v)) {
        v.forEach((item) => sp.append(k, String(item)));
      } else {
        sp.append(k, String(v));
      }
    });
  }
  const qs = sp.toString();
  const fullUrl = `/api/v1/devices/export${qs ? `?${qs}` : ''}`;

  const headers: Record<string, string> = {};
  const token = getToken();
  if (token) {
    headers['Authorization'] = `Bearer ${token}`;
  }

  const resp = await fetch(fullUrl, {
    method: 'GET',
    headers,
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
    let errMsg = `导出设备台账失败 (HTTP ${resp.status})`;
    try {
      const json: any = await resp.json();
      if (json?.message) {
        errMsg = String(json.message);
      }
    } catch {
      // keep fallback error message
    }
    message.error(errMsg);
    throw new Error(errMsg);
  }

  const blob = await resp.blob();
  const cd = resp.headers.get('content-disposition') || '';
  const utf8Match = cd.match(/filename\*=UTF-8''([^;\n]+)/i);
  const plainMatch = cd.match(/filename="?([^";\n]+)"?/i);
  const now = new Date();
  const pad = (n: number) => String(n).padStart(2, '0');
  const fallbackFilename = `phonemanager-devices-${now.getFullYear()}${pad(
    now.getMonth() + 1,
  )}${pad(now.getDate())}-${pad(now.getHours())}${pad(now.getMinutes())}${pad(
    now.getSeconds(),
  )}.csv`;
  const rawName = utf8Match?.[1] || plainMatch?.[1];
  let filename = fallbackFilename;
  if (rawName) {
    try {
      filename = decodeURIComponent(rawName.trim());
    } catch {
      filename = rawName.trim();
    }
  }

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

export function getDeviceById(id: number | string, options?: { silent?: boolean }) {
  return apiGet<API.Device>(`/api/v1/devices/${id}`, undefined, options);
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

export function queryDeviceApps(id: number | string, options?: { silent?: boolean }) {
  return apiPost(`/api/v1/devices/${id}/query-apps`, undefined, options);
}

export function reportWebAdbAudit(
  id: number | string,
  payload: API.WebAdbAuditPayload,
) {
  return apiPost<{ recorded: boolean }>(
    `/api/v1/devices/${id}/webadb/audit`,
    payload,
    { silent: true },
  );
}

// ======================== 跨公网无线调试配对 (SPAKE2+ 二维码 / 配对码 / 一键补权) ========================

export function createWirelessAdbPairSession(
  deviceId: number | string,
  payload?: API.WirelessAdbPairSessionPayload,
) {
  return apiPost<API.WirelessAdbPairSession>(
    `/api/v1/devices/${deviceId}/webadb/pair-session`,
    payload || {},
  );
}

export function getWirelessAdbPairSession(
  deviceId: number | string,
  sessionId: string,
  options?: { silent?: boolean },
) {
  return apiGet<API.WirelessAdbPairSession>(
    `/api/v1/devices/${deviceId}/webadb/pair-session/${encodeURIComponent(sessionId)}`,
    undefined,
    { silent: true, ...options },
  );
}

export function cancelWirelessAdbPairSession(
  deviceId: number | string,
  sessionId: string,
) {
  return apiDelete<{ cancelled: boolean }>(
    `/api/v1/devices/${deviceId}/webadb/pair-session/${encodeURIComponent(sessionId)}`,
    undefined,
    { silent: true },
  );
}

export function pairWirelessAdbByCode(
  deviceId: number | string,
  payload: API.WirelessAdbPairCodePayload,
) {
  return apiPost<API.WirelessAdbPairSession>(
    `/api/v1/devices/${deviceId}/webadb/pair-code`,
    payload,
  );
}

export function runWirelessAdbAutoSetup(
  deviceId: number | string,
  payload?: API.WirelessAdbAutoSetupPayload,
) {
  return apiPost<API.WirelessAdbAutoSetupResult>(
    `/api/v1/devices/${deviceId}/webadb/auto-setup`,
    payload || {},
  );
}

export function sendBatchDeviceCommand(
  deviceIds: number[],
  commandType: string,
  payload?: Record<string, any>,
  groupId?: number,
) {
  return apiPost('/api/v1/devices/batch-command', { deviceIds, commandType, payload, groupId });
}

export function pushDeviceClipboard(
  deviceId: number | string,
  payload: API.PushDeviceClipboardPayload,
) {
  return apiPost<API.PushDeviceClipboardResult>(`/api/v1/devices/${deviceId}/clipboard`, payload);
}

export function pushBatchDeviceClipboard(payload: API.PushBatchDeviceClipboardPayload) {
  return apiPost<API.PushBatchDeviceClipboardResult>('/api/v1/devices/batch/clipboard', payload);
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

export function getDeviceApps(
  id: number | string,
  params?: Record<string, any>,
  options?: { silent?: boolean },
) {
  return apiGet<API.DeviceApp[]>(`/api/v1/devices/${id}/apps`, params, options);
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
