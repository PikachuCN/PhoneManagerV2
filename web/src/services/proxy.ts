import { apiDelete, apiGet, apiPost, apiPut } from './api';

export function getProxyOverview(options?: { silent?: boolean }) {
  return apiGet<API.ProxyOverview>('/api/v1/proxy/overview', undefined, options);
}

export function getProxyPolicy() {
  return apiGet<API.DedicatedProxyPolicy>('/api/v1/proxy/policy');
}

export function updateProxyPolicy(
  data: Partial<API.DedicatedProxyPolicy> & { applyToExisting?: boolean },
) {
  return apiPut<{ policy: API.DedicatedProxyPolicy; updatedCount?: number }>(
    '/api/v1/proxy/policy',
    data,
  );
}

export function listProxyAccounts(params?: Record<string, any>) {
  return apiGet<API.ProxyAccount[]>('/api/v1/proxy/accounts', params);
}

export function getProxyAccountById(id: number) {
  return apiGet<API.ProxyAccount>(`/api/v1/proxy/accounts/${id}`);
}

export function createProxyAccount(data: Partial<API.ProxyAccount>) {
  return apiPost<API.ProxyAccount>('/api/v1/proxy/accounts', data);
}

export function updateProxyAccount(id: number, data: Partial<API.ProxyAccount>) {
  return apiPut<API.ProxyAccount>(`/api/v1/proxy/accounts/${id}`, data);
}

export function deleteProxyAccount(id: number) {
  return apiDelete(`/api/v1/proxy/accounts/${id}`);
}

export function listProxyPorts(params?: Record<string, any>) {
  return apiGet<API.DeviceProxyPort[]>('/api/v1/proxy/ports', params);
}

export function assignProxyPorts(payload: {
  deviceId?: number;
  deviceIds: number[];
  port?: number;
  authMode?: string;
  authRequired?: boolean;
  username?: string;
  password?: string;
  ipWhitelist?: string;
  networkPolicy?: string;
  enabled?: boolean;
}) {
  return apiPost('/api/v1/proxy/ports/assign', payload);
}

export function updateProxyPort(deviceId: number, data: Partial<API.DeviceProxyPort>) {
  return apiPut<API.DeviceProxyPort>(`/api/v1/proxy/ports/${deviceId}`, data);
}

export function deleteProxyPort(deviceId: number) {
  return apiDelete(`/api/v1/proxy/ports/${deviceId}`);
}

export function toggleProxyPort(deviceId: number, enabled?: boolean) {
  return apiPost(
    `/api/v1/proxy/ports/${deviceId}/toggle`,
    enabled !== undefined ? { enabled } : {},
  );
}

export function batchManageProxyPorts(payload: API.BatchProxyPortsPayload) {
  return apiPost<API.BatchOperationResult>('/api/v1/proxy/ports/batch', payload);
}

export function testDeviceProxy(
  deviceId: number,
  payload?: string | { protocol?: string; networkPolicy?: string; targetUrl?: string },
) {
  const body = typeof payload === 'string' ? { networkPolicy: payload } : payload || {};
  return apiPost<API.ProxyTestResult>(`/api/v1/proxy/test/${deviceId}`, body);
}

export function testBatchDeviceProxy(payload?: {
  deviceIds?: number[];
  onlyOnline?: boolean;
  protocol?: string;
  targetUrl?: string;
}) {
  return apiPost<API.BatchProxyTestResult>('/api/v1/proxy/test-batch', payload || {});
}

export function listProxyLogs(params?: Record<string, any>) {
  return apiGet<API.PageData<API.ProxyAccessLog> | API.ProxyAccessLog[]>(
    '/api/v1/proxy/logs',
    params,
  );
}

export function clearProxyLogs(deviceId?: number) {
  return apiDelete<{ deleted?: number }>(
    '/api/v1/proxy/logs',
    deviceId ? { deviceId } : undefined,
  );
}
