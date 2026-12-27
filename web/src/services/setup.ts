import { apiGet, apiPost } from './api';

export function getSetupStatus(silent = true) {
  return apiGet<API.SetupStatus>('/api/v1/setup/status', undefined, { silent });
}

export function testSetupDatabase(payload: API.SetupTestDbPayload, silent = true) {
  return apiPost<API.SetupTestDbResult>('/api/v1/setup/test-db', payload, { silent });
}

export function completeSetup(payload: API.SetupCompletePayload, silent = false) {
  return apiPost<API.SetupCompleteResult>('/api/v1/setup/complete', payload, { silent });
}
