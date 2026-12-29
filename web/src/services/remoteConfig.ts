import { apiDelete, apiGet, apiPost, apiPut } from './api';

export function listRemoteConfigs(
  params?: Record<string, any>,
  options?: { silent?: boolean },
) {
  return apiGet<API.RemoteConfigItem[]>('/api/v1/remote-configs', params, options);
}

export function getRemoteConfigCatalog() {
  return apiGet<API.RemoteConfigCatalogItem[]>('/api/v1/remote-configs/catalog');
}

export function saveRemoteConfig(data: {
  id?: number;
  groupId?: number;
  cfgKey: string;
  value: string;
  valueType?: string;
  description?: string;
}) {
  if (data.id) {
    return apiPut<API.RemoteConfigItem>(`/api/v1/remote-configs/${data.id}`, {
      value: data.value,
      valueType: data.valueType,
      description: data.description,
    });
  }
  return apiPost<API.RemoteConfigItem>('/api/v1/remote-configs', {
    groupId: data.groupId || 0,
    cfgKey: data.cfgKey,
    value: data.value,
    valueType: data.valueType || 'string',
    description: data.description,
  });
}

export function deleteRemoteConfig(id: number) {
  return apiDelete(`/api/v1/remote-configs/${id}`);
}

export function batchSaveRemoteConfigs(payload: {
  groupId: number;
  items: Array<{
    cfgKey: string;
    value: string;
    valueType?: string;
    description?: string;
  }>;
  deleteKeys?: string[];
}) {
  return apiPost<API.RemoteConfigBatchResult>('/api/v1/remote-configs/batch', payload);
}

export function listWallpapers() {
  return apiGet<API.WallpaperItem[]>('/api/v1/wallpapers');
}

export function uploadWallpaper(file: File, name?: string) {
  const fd = new FormData();
  fd.append('file', file);
  if (name) fd.append('name', name);
  return apiPost<API.WallpaperItem>('/api/v1/wallpapers', fd);
}

export function deleteWallpaper(id: number) {
  return apiDelete(`/api/v1/wallpapers/${id}`);
}

export function dispatchWallpaper(payload: {
  assetId: number;
  deviceIds?: number[];
  groupId?: number;
  target?: 'both' | 'home' | 'lock';
}) {
  return apiPost('/api/v1/wallpapers/dispatch', payload);
}
