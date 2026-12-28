import dayjs from 'dayjs';
import relativeTime from 'dayjs/plugin/relativeTime';
import 'dayjs/locale/zh-cn';
import { message } from 'antd';

dayjs.extend(relativeTime);
dayjs.locale('zh-cn');

export function formatBytes(bytes?: number | null, decimals = 1): string {
  if (bytes == null || isNaN(bytes) || bytes < 0) return '-';
  if (bytes === 0) return '0 B';
  const k = 1024;
  const sizes = ['B', 'KB', 'MB', 'GB', 'TB'];
  const i = Math.min(Math.floor(Math.log(bytes) / Math.log(k)), sizes.length - 1);
  return `${(bytes / Math.pow(k, i)).toFixed(i === 0 ? 0 : decimals)} ${sizes[i]}`;
}

export function formatSizeMB(mb?: number | null): string {
  if (mb == null || isNaN(mb) || mb <= 0) return '-';
  if (mb >= 1024) return `${(mb / 1024).toFixed(1)} GB`;
  return `${Math.round(mb)} MB`;
}

export function formatTime(val?: string | number | null, fmt = 'YYYY-MM-DD HH:mm:ss'): string {
  if (!val) return '-';
  const d = dayjs(val);
  return d.isValid() ? d.format(fmt) : String(val);
}

export function formatRelativeTime(val?: string | number | null): string {
  if (!val) return '-';
  const d = dayjs(val);
  return d.isValid() ? d.fromNow() : String(val);
}

export function formatUptime(seconds?: number | null): string {
  if (!seconds || seconds < 0) return '-';
  const d = Math.floor(seconds / 86400);
  const h = Math.floor((seconds % 86400) / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  const s = Math.floor(seconds % 60);
  const parts: string[] = [];
  if (d > 0) parts.push(`${d}天`);
  if (h > 0) parts.push(`${h}小时`);
  if (m > 0) parts.push(`${m}分`);
  if (parts.length === 0) parts.push(`${s}秒`);
  return parts.join(' ');
}

export async function copyText(text: string, tip = '已复制到剪贴板'): Promise<boolean> {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      if (tip) message.success(tip);
      return true;
    }
  } catch {
    // fallback below
  }
  const previousFocus = document.activeElement as HTMLElement | null;
  const ta = document.createElement('textarea');
  ta.value = text;
  ta.setAttribute('readonly', '');
  ta.style.cssText = 'position:fixed;inset-block-start:0;opacity:0;pointer-events:none;';
  document.body.appendChild(ta);
  ta.select();
  let ok = false;
  try {
    ok = document.execCommand('copy');
  } catch {
    ok = false;
  } finally {
    document.body.removeChild(ta);
    previousFocus?.focus?.({ preventScroll: true });
  }
  if (ok) {
    if (tip) message.success(tip);
  } else {
    message.warning('自动复制到剪贴板失败，请手动选中复制');
  }
  return ok;
}

export const MCMS_STATUS_MAP: Record<string, { text: string; color: string }> = {
  in_stock: { text: '在库闲置', color: 'blue' },
  in_use: { text: '在用领用', color: 'green' },
  repairing: { text: '维修中', color: 'orange' },
  lost: { text: '已遗失', color: 'red' },
  retired: { text: '已报废', color: 'default' },
};

export const IP_RISK_COLOR: Record<string, string> = {
  low: 'green',
  medium: 'orange',
  high: 'red',
  clean: 'green',
  unknown: 'default',
};

export function parseDeviceCustomFields(
  raw?: string | API.DeviceCustomField[] | null,
): API.DeviceCustomField[] {
  if (!raw) return [];
  let parsed: unknown = raw;
  if (typeof raw === 'string') {
    const trimmed = raw.trim();
    if (!trimmed) return [];
    try {
      parsed = JSON.parse(trimmed);
    } catch {
      return [];
    }
  }
  if (!Array.isArray(parsed)) return [];
  return parsed
    .map((item: any) => ({
      label: String(item?.label ?? '').trim(),
      value: String(item?.value ?? '').trim(),
    }))
    .filter((item) => item.label || item.value)
    .slice(0, 12);
}

export function serializeDeviceCustomFields(items?: API.DeviceCustomField[] | null): string {
  if (!Array.isArray(items) || items.length === 0) return '[]';
  const cleaned = items
    .map((item) => ({
      label: String(item?.label ?? '').trim(),
      value: String(item?.value ?? '').trim(),
    }))
    .filter((item) => item.label && item.value)
    .slice(0, 12);
  return JSON.stringify(cleaned);
}
