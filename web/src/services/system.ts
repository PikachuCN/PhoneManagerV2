import { apiDelete, apiGet, apiPost, apiPut, downloadWithAuth } from './api';

export function getSystemVersion(silent = true) {
  return apiGet<API.VersionInfo>('/api/v1/system/version', undefined, { silent });
}

export function getServerInfo() {
  return apiGet<API.ServerInfo>('/api/v1/system/server-info');
}

export function getNetworkSummary(silent = false) {
  return apiGet<API.NetworkSummary>('/api/v1/system/network-summary', undefined, { silent });
}

export function runNetworkDiagnostics(targetUrl?: string) {
  const payload = targetUrl?.trim() ? { targetUrl: targetUrl.trim() } : {};
  return apiPost<API.FullDiagnosticReport>('/api/v1/system/network-diagnostics', payload);
}

export function applyFirewallAllow(ports?: number[]) {
  const payload = ports && ports.length > 0 ? { ports } : {};
  return apiPost<API.FirewallAllowResult>('/api/v1/system/firewall/allow', payload);
}

export function createPhoneProbe(targetUrl?: string) {
  const payload = targetUrl?.trim() ? { targetUrl: targetUrl.trim() } : {};
  return apiPost<API.PhoneProbeSession>('/api/v1/system/phone-probe', payload);
}

export function getPhoneProbeStatus(probeId: string, silent = true) {
  return apiGet<API.PhoneProbeSession>(
    `/api/v1/system/phone-probe/${encodeURIComponent(probeId)}`,
    undefined,
    { silent },
  );
}

export function getGeoStatus() {
  return apiGet<API.GeoDBStatus>('/api/v1/system/geo-status');
}

export function downloadGeoDb(target: 'all' | 'country' | 'asn' | 'qqwry' = 'all') {
  return apiPost<API.GeoDBStatus>('/api/v1/system/geo-download', { target });
}

export function uploadGeoDb(kind: 'country' | 'asn' | 'qqwry', file: File) {
  const fd = new FormData();
  fd.append('kind', kind);
  fd.append('file', file);
  return apiPost<API.GeoDBStatus>('/api/v1/system/geo-upload', fd);
}

export function purgeSystemData(payload: { confirm: string; retentionDays?: number }) {
  return apiPost<API.PurgeStats>('/api/v1/system/purge', payload);
}

// System Settings & Map Config
export function getSystemSettings() {
  return apiGet<API.SystemSettingsResponse>('/api/v1/system/settings');
}

export function updateSystemSettings(data: API.SystemSettingsUpdatePayload) {
  return apiPut<API.SystemSettingsResponse>('/api/v1/system/settings', data);
}

export function resetSystemSettings(data: API.SystemSettingsResetPayload) {
  return apiPost<API.SystemSettingsResponse>('/api/v1/system/settings/reset', data);
}

export function testAMapGeocode(data?: API.AMapTestPayload) {
  return apiPost<API.AMapTestResult>('/api/v1/system/settings/test-amap', data ?? {});
}

export function runRetentionCleanupNow() {
  return apiPost<API.PurgeStats>('/api/v1/system/settings/run-retention', {});
}

export function getMapClientConfig(silent = true) {
  return apiGet<API.MapClientConfig>('/api/v1/system/map-config', undefined, { silent });
}

// Users
export function listUsers() {
  return apiGet<API.CurrentUser[]>('/api/v1/users');
}

export function getUserById(id: number) {
  return apiGet<API.CurrentUser>(`/api/v1/users/${id}`);
}

export function createUser(data: Record<string, any>) {
  return apiPost<API.CurrentUser>('/api/v1/users', data);
}

export function updateUser(id: number, data: Record<string, any>) {
  return apiPut<API.CurrentUser>(`/api/v1/users/${id}`, data);
}

export function deleteUser(id: number) {
  return apiDelete(`/api/v1/users/${id}`);
}

export function resetUserPassword(id: number, newPassword: string) {
  return apiPost(`/api/v1/users/${id}/reset-password`, { newPassword });
}

// Roles & Permissions
export function listRoles() {
  return apiGet<API.SysRole[]>('/api/v1/roles');
}

export function getRoleById(id: number) {
  return apiGet<API.SysRole>(`/api/v1/roles/${id}`);
}

export function createRole(data: Partial<API.SysRole>) {
  return apiPost<API.SysRole>('/api/v1/roles', data);
}

export function updateRole(id: number, data: Partial<API.SysRole>) {
  return apiPut<API.SysRole>(`/api/v1/roles/${id}`, data);
}

export function deleteRole(id: number) {
  return apiDelete(`/api/v1/roles/${id}`);
}

export function listPermissions() {
  return apiGet<API.PermissionItem[]>('/api/v1/permissions');
}

// Alerts
export function listAlertRules() {
  return apiGet<API.AlertRule[]>('/api/v1/alerts/rules');
}

export function getAlertRuleById(id: number) {
  return apiGet<API.AlertRule>(`/api/v1/alerts/rules/${id}`);
}

export function createAlertRule(data: Partial<API.AlertRule>) {
  return apiPost<API.AlertRule>('/api/v1/alerts/rules', data);
}

export function updateAlertRule(id: number, data: Partial<API.AlertRule>) {
  return apiPut<API.AlertRule>(`/api/v1/alerts/rules/${id}`, data);
}

export function deleteAlertRule(id: number) {
  return apiDelete(`/api/v1/alerts/rules/${id}`);
}

export function testAlertRule(id: number) {
  return apiPost(`/api/v1/alerts/rules/${id}/test`);
}

export function listAlertHistory(params?: Record<string, any>) {
  return apiGet<API.PageData<API.AlertHistory>>('/api/v1/alerts/history', params);
}

export function ackAlertHistory(id: number) {
  return apiPost(`/api/v1/alerts/history/${id}/ack`);
}

// Market Names
export function listMarketNames(params?: Record<string, any>) {
  return apiGet<API.MarketNameItem[]>('/api/v1/market-names', params);
}

export function getMarketNameById(id: number) {
  return apiGet<API.MarketNameItem>(`/api/v1/market-names/${id}`);
}

export function createMarketName(data: Partial<API.MarketNameItem>) {
  return apiPost<API.MarketNameItem>('/api/v1/market-names', data);
}

export function updateMarketName(id: number, data: Partial<API.MarketNameItem>) {
  return apiPut<API.MarketNameItem>(`/api/v1/market-names/${id}`, data);
}

export function deleteMarketName(id: number) {
  return apiDelete(`/api/v1/market-names/${id}`);
}

// Backups
export function listBackups() {
  return apiGet<API.BackupItem[]>('/api/v1/backups');
}

export function createBackup() {
  return apiPost<API.BackupItem>('/api/v1/backups');
}

export function deleteBackup(fileName: string) {
  return apiDelete(`/api/v1/backups/${encodeURIComponent(fileName)}`);
}

export function downloadBackup(fileName: string) {
  return downloadWithAuth(
    `/api/v1/backups/${encodeURIComponent(fileName)}/download`,
    fileName,
  );
}

// Audit Logs
export function listAuditLogs(params?: Record<string, any>) {
  return apiGet<API.PageData<API.AuditLog>>('/api/v1/audit-logs', params);
}
