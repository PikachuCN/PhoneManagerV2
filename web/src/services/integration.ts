import { apiDelete, apiGet, apiPost, apiPut } from './api';

export function getMcmsConfig() {
  return apiGet<API.McmsConfig>('/api/v1/integration/mcms/config');
}

export function updateMcmsConfig(data: Partial<API.McmsConfig>) {
  return apiPut<API.McmsConfig>('/api/v1/integration/mcms/config', data);
}

export function testMcmsConnection(data?: Partial<API.McmsConfig>) {
  return apiPost<{ connected: boolean; remoteTotal: number }>(
    '/api/v1/integration/mcms/test',
    data || {},
  );
}

export function triggerMcmsSync() {
  return apiPost<API.McmsSyncLog>('/api/v1/integration/mcms/sync');
}

export function listMcmsSyncLogs(params?: Record<string, any>) {
  return apiGet<API.PageData<API.McmsSyncLog>>('/api/v1/integration/mcms/logs', params);
}

export function listOpenApiPermissions() {
  return apiGet<API.OpenApiPermissionDef[]>('/api/v1/openapi-keys/permissions');
}

export function listOpenApiKeys() {
  return apiGet<API.OpenApiKey[]>('/api/v1/openapi-keys');
}

export function getOpenApiKeyById(id: number) {
  return apiGet<API.OpenApiKey>(`/api/v1/openapi-keys/${id}`);
}

export function createOpenApiKey(data: {
  name: string;
  permissions: string[];
  enabled?: boolean;
  expiresAt?: string;
  remark?: string;
}) {
  return apiPost<{ key: API.OpenApiKey; accessKey: string; secretKey: string }>(
    '/api/v1/openapi-keys',
    data,
  );
}

export function updateOpenApiKey(
  id: number,
  data: {
    name?: string;
    permissions?: string[];
    enabled?: boolean;
    expiresAt?: string;
    remark?: string;
  },
) {
  return apiPut<API.OpenApiKey>(`/api/v1/openapi-keys/${id}`, data);
}

export function refreshOpenApiKeySecret(id: number) {
  return apiPost<{ accessKey: string; secretKey: string }>(
    `/api/v1/openapi-keys/${id}/refresh-secret`,
  );
}

export function deleteOpenApiKey(id: number) {
  return apiDelete(`/api/v1/openapi-keys/${id}`);
}

export function listOpenApiLogs(params?: Record<string, any>) {
  return apiGet<API.PageData<API.OpenApiLog>>('/api/v1/openapi-keys/logs', params);
}
