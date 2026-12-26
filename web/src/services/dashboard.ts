import { apiGet } from './api';

export function getDashboardOverview() {
  return apiGet<API.DashboardOverview>('/api/v1/dashboard/overview');
}
