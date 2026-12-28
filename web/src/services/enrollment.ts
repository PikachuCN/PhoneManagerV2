import { apiDelete, apiGet, apiPost, apiPut } from './api';

export function listEnrollmentTokens() {
  return apiGet<API.EnrollmentToken[]>('/api/v1/enrollment-tokens');
}

export function createEnrollmentToken(data: Partial<API.EnrollmentToken>) {
  return apiPost<API.EnrollmentToken>('/api/v1/enrollment-tokens', data);
}

export function updateEnrollmentToken(id: number, data: Partial<API.EnrollmentToken>) {
  return apiPut<API.EnrollmentToken>(`/api/v1/enrollment-tokens/${id}`, data);
}

export function deleteEnrollmentToken(id: number) {
  return apiDelete(`/api/v1/enrollment-tokens/${id}`);
}

export function generateEnterpriseQr(payload: {
  serverUrl?: string;
  serverUrls?: string[];
  enrollmentToken?: string;
  tokenId?: number;
  releaseId?: number;
  downloadSource?: 'auto' | 'cloud' | 'local';
  downloadUrl?: string;
  signatureChecksum?: string;
  wifiSsid?: string;
  wifiPassword?: string;
  wifiSecurityType?: 'WPA' | 'WEP' | 'NONE' | 'EAP' | string;
  wifiHidden?: boolean;
}) {
  return apiPost<API.EnterpriseQrResult>('/api/v1/enrollment-tokens/enterprise-qr', payload);
}
