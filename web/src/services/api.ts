import { history } from '@umijs/max';
import { message } from 'antd';

export const TOKEN_KEY = 'pm_v2_token';

export function getToken(): string {
  return localStorage.getItem(TOKEN_KEY) || '';
}

export function setToken(token: string) {
  localStorage.setItem(TOKEN_KEY, token);
}

export function clearToken() {
  localStorage.removeItem(TOKEN_KEY);
}

export interface RequestOptions extends Omit<RequestInit, 'body'> {
  params?: Record<string, any>;
  data?: any;
  body?: BodyInit | null;
  silent?: boolean;
  rawResponse?: boolean;
}

function buildUrl(url: string, params?: Record<string, any>): string {
  if (!params) return url;
  const sp = new URLSearchParams();
  Object.entries(params).forEach(([k, v]) => {
    if (v === undefined || v === null || v === '') return;
    if (Array.isArray(v)) {
      v.forEach((item) => sp.append(k, String(item)));
    } else {
      sp.append(k, String(v));
    }
  });
  const qs = sp.toString();
  if (!qs) return url;
  return url.includes('?') ? `${url}&${qs}` : `${url}?${qs}`;
}

export async function apiRequest<T = any>(
  url: string,
  options: RequestOptions = {},
): Promise<T> {
  const { params, data, body, silent, rawResponse, headers: customHeaders, ...rest } = options;
  const fullUrl = buildUrl(url, params);

  const headers: Record<string, string> = {};
  const token = getToken();
  if (token) {
    headers['Authorization'] = `Bearer ${token}`;
  }

  let fetchBody: BodyInit | undefined = body ?? undefined;
  if (data !== undefined) {
    if (data instanceof FormData) {
      fetchBody = data;
    } else {
      headers['Content-Type'] = 'application/json';
      fetchBody = JSON.stringify(data);
    }
  }

  const mergedHeaders = {
    ...headers,
    ...(customHeaders as Record<string, string> | undefined),
  };

  const resp = await fetch(fullUrl, {
    ...rest,
    headers: mergedHeaders,
    body: fetchBody,
  });

  if (resp.status === 401) {
    clearToken();
    const pathname = window.location.pathname;
    if (pathname !== '/login' && pathname !== '/setup') {
      history.push('/login');
    }
    const errMsg = '登录已过期，请重新登录';
    if (!silent) message.warning(errMsg);
    throw new Error(errMsg);
  }

  if (rawResponse) {
    if (resp.status === 503) {
      try {
        const clone = resp.clone();
        const errJson: any = await clone.json();
        const isSetupReq = Boolean(
          errJson?.setupRequired ||
            errJson?.data?.setupRequired ||
            (typeof errJson?.message === 'string' && errJson.message.includes('初始化')),
        );
        if (isSetupReq) {
          clearToken();
          if (window.location.pathname !== '/setup') {
            history.replace('/setup');
          }
        }
      } catch {
        // ignore non-json 503
      }
    }
    if (!resp.ok) {
      throw new Error(`HTTP ${resp.status}`);
    }
    return resp as unknown as T;
  }

  let json: API.Response<T> & { setupRequired?: boolean };
  try {
    json = await resp.json();
  } catch {
    const errMsg = `服务响应异常 (HTTP ${resp.status})`;
    if (!silent) message.error(errMsg);
    throw new Error(errMsg);
  }

  if (resp.status === 503) {
    const isSetupRequired = Boolean(
      json?.setupRequired ||
        (json?.data as any)?.setupRequired ||
        (typeof json?.message === 'string' && json.message.includes('初始化')),
    );
    if (isSetupRequired) {
      clearToken();
      if (window.location.pathname !== '/setup') {
        history.replace('/setup');
      }
      const errMsg = json?.message || '系统尚未完成初始化，请先完成首次启动配置';
      if (!silent) message.info(errMsg);
      throw new Error(errMsg);
    }
  }

  if (!resp.ok || (typeof json.code === 'number' && json.code !== 0)) {
    const errMsg = json.message || `请求失败 (HTTP ${resp.status})`;
    if (!silent) message.error(errMsg);
    throw new Error(errMsg);
  }

  return json.data;
}

export function apiGet<T = any>(
  url: string,
  params?: Record<string, any>,
  options?: Omit<RequestOptions, 'params' | 'method'>,
) {
  return apiRequest<T>(url, { ...options, method: 'GET', params });
}

export function apiPost<T = any>(
  url: string,
  data?: any,
  options?: Omit<RequestOptions, 'data' | 'method'>,
) {
  return apiRequest<T>(url, { ...options, method: 'POST', data });
}

export function apiPut<T = any>(
  url: string,
  data?: any,
  options?: Omit<RequestOptions, 'data' | 'method'>,
) {
  return apiRequest<T>(url, { ...options, method: 'PUT', data });
}

export function apiDelete<T = any>(
  url: string,
  params?: Record<string, any>,
  options?: Omit<RequestOptions, 'params' | 'method'>,
) {
  return apiRequest<T>(url, { ...options, method: 'DELETE', params });
}

export function buildWsUrl(path: string, query: Record<string, string | number | undefined> = {}): string {
  const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
  const sp = new URLSearchParams();
  const token = getToken();
  if (token && !query.token) {
    sp.set('token', token);
  }
  Object.entries(query).forEach(([k, v]) => {
    if (v !== undefined && v !== null && v !== '') {
      sp.set(k, String(v));
    }
  });
  const qs = sp.toString();
  return `${proto}//${window.location.host}${path}${qs ? `?${qs}` : ''}`;
}

export async function downloadWithAuth(url: string, fallbackFilename: string) {
  const resp = await apiRequest<Response>(url, { method: 'GET', rawResponse: true });
  const blob = await resp.blob();
  const cd = resp.headers.get('content-disposition') || '';
  const match = cd.match(/filename\*?=(?:UTF-8'')?"?([^";]+)"?/i);
  const filename = match ? decodeURIComponent(match[1]) : fallbackFilename;
  const objUrl = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = objUrl;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  document.body.removeChild(a);
  URL.revokeObjectURL(objUrl);
}
