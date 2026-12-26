import { apiDelete, apiGet, apiPost, apiPut } from './api';

export function getProxyOverview() {
  return apiGet<API.ProxyOverview>('/api/v1/proxy/overview');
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
  deviceIds: number[];
  port?: number;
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
  return apiPost(`/api/v1/proxy/ports/${deviceId}/toggle`, enabled !== undefined ? { enabled } : {});
}

export function testDeviceProxy(deviceId: number, networkPolicy?: string) {
  return apiPost<API.ProxyTestResult>(
    `/api/v1/proxy/test/${deviceId}`,
    networkPolicy ? { networkPolicy } : {},
  );
}
