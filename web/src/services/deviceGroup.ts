import { apiDelete, apiGet, apiPost, apiPut } from './api';

export function listDeviceGroups() {
  return apiGet<API.DeviceGroup[]>('/api/v1/device-groups');
}

export function createDeviceGroup(data: Partial<API.DeviceGroup>) {
  return apiPost<API.DeviceGroup>('/api/v1/device-groups', data);
}

export function updateDeviceGroup(id: number, data: Partial<API.DeviceGroup>) {
  return apiPut<API.DeviceGroup>(`/api/v1/device-groups/${id}`, data);
}

export function deleteDeviceGroup(id: number) {
  return apiDelete(`/api/v1/device-groups/${id}`);
}
