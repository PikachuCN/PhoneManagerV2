import { apiDelete, apiGet, apiPost } from './api';

export function getBootstrapStatus() {
  return apiGet<API.BootstrapStatus>('/api/v1/auth/bootstrap-status', undefined, {
    silent: true,
  });
}

export function loginByPassword(username: string, password: string) {
  return apiPost<API.LoginResult>('/api/v1/auth/login', { username, password });
}

export function getCurrentUser(silent = false) {
  return apiGet<API.CurrentUser>('/api/v1/auth/me', undefined, { silent });
}

export function changePassword(oldPassword: string, newPassword: string) {
  return apiPost('/api/v1/auth/change-password', { oldPassword, newPassword });
}

export function listPasskeys() {
  return apiGet<API.PasskeyItem[]>('/api/v1/auth/passkeys');
}

export function beginPasskeyRegister() {
  return apiPost<{ sessionId: string; options: any }>('/api/v1/auth/passkeys/register/begin');
}

export function finishPasskeyRegister(sessionId: string, name: string, credential: any) {
  return apiPost<API.PasskeyItem>('/api/v1/auth/passkeys/register/finish', credential, {
    params: { sessionId, name },
  });
}

export function deletePasskey(id: number) {
  return apiDelete(`/api/v1/auth/passkeys/${id}`);
}

export function beginPasskeyLogin(username?: string) {
  return apiPost<{ sessionId: string; options: any }>(
    '/api/v1/auth/passkeys/login/begin',
    username ? { username } : {},
  );
}

export function finishPasskeyLogin(sessionId: string, credential: any) {
  return apiPost<API.LoginResult>('/api/v1/auth/passkeys/login/finish', credential, {
    params: { sessionId },
  });
}
