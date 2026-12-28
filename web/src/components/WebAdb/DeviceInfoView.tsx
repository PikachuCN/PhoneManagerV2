import { CloudUploadOutlined, ReloadOutlined } from '@ant-design/icons';
import type { Adb } from '@yume-chan/adb';
import { Button, Descriptions, Space, Spin, Tag, message } from 'antd';
import React, { useEffect, useRef, useState } from 'react';
import OsBadge from '@/components/Device/OsBadge';
import AdaptiveDescriptions from '@/components/Layout/AdaptiveDescriptions';
import { formatSizeMB } from '@/utils/format';
import { collectDeviceInfo } from '@/utils/webadb/deviceInfoCollector';
import type { UsbDeviceInfo } from '@/utils/webadb/parsers';

interface Props {
  adb: Adb;
  onInfoLoaded?: (info: UsbDeviceInfo) => void;
  onSyncToServer?: (info: UsbDeviceInfo) => Promise<void>;
}

const DeviceInfoView: React.FC<Props> = ({ adb, onInfoLoaded, onSyncToServer }) => {
  const [info, setInfo] = useState<UsbDeviceInfo | null>(null);
  const [loading, setLoading] = useState(true);
  const [syncing, setSyncing] = useState(false);
  const loadedAdbRef = useRef<Adb | null>(null);

  const load = async () => {
    setLoading(true);
    try {
      const data = await collectDeviceInfo(adb);
      setInfo(data);
      onInfoLoaded?.(data);
    } catch (e: any) {
      message.error('采集硬件信息失败: ' + (e?.message || e));
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    if (loadedAdbRef.current === adb) return;
    loadedAdbRef.current = adb;
    load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [adb]);

  const handleSync = async () => {
    if (!info || !onSyncToServer) return;
    setSyncing(true);
    try {
      await onSyncToServer(info);
      message.success('硬件信息已同步入库');
    } finally {
      setSyncing(false);
    }
  };

  if (loading || !info) {
    return (
      <div style={{ textAlign: 'center', padding: 56 }}>
        <Spin size="large" tip="正在通过 ADB 采集硬件指纹与 Agent 状态..." />
      </div>
    );
  }

  return (
    <div>
      <Space style={{ marginBottom: 14 }}>
        <Button icon={<ReloadOutlined />} onClick={load}>
          重新采集
        </Button>
        {onSyncToServer && (
          <Button type="primary" icon={<CloudUploadOutlined />} loading={syncing} onClick={handleSync}>
            同步入库后端
          </Button>
        )}
      </Space>

      <AdaptiveDescriptions title="PhoneManager Agent v2" maxColumns={3} bordered size="small" style={{ marginBottom: 14 }}>
        <Descriptions.Item label="设备 UUID" span={2}>
          {info.deviceUUID ? (
            <Tag
              color="blue"
              className="pm-mono"
              style={{ whiteSpace: 'normal', overflowWrap: 'anywhere', marginInlineEnd: 0 }}
            >
              {info.deviceUUID}
            </Tag>
          ) : (
            <Tag color="warning">Agent 未安装或尚未启动</Tag>
          )}
        </Descriptions.Item>
        <Descriptions.Item label="Agent 版本">{info.agentVersion || '-'}</Descriptions.Item>
        <Descriptions.Item label="绑定状态">
          {info.agentEnrolled ? <Tag color="green">已注册绑定</Tag> : <Tag>未绑定</Tag>}
        </Descriptions.Item>
        <Descriptions.Item label="企业模式 (Device Owner)" span={2}>
          {info.isEnterpriseMode ? <Tag color="purple">企业专机模式</Tag> : <Tag>标准托管模式</Tag>}
        </Descriptions.Item>
      </AdaptiveDescriptions>

      <AdaptiveDescriptions title="硬件与系统" maxColumns={3} bordered size="small" style={{ marginBottom: 14 }}>
        <Descriptions.Item label="品牌 / 型号">
          {[info.brand, info.model].filter(Boolean).join(' ') || '-'}
        </Descriptions.Item>
        <Descriptions.Item label="操作系统 / SDK">
          <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
            <Space size={6} wrap>
              <OsBadge
                size="sm"
                osName={info.osName}
                osVersion={info.osVersion}
                osBuild={info.osBuild}
                androidVersion={info.androidVersion}
                sdkInt={info.sdkVersion ? Number(info.sdkVersion) : undefined}
              />
              <span style={{ fontSize: 12, color: '#64748b' }}>
                Android {info.androidVersion || '-'} (API {info.sdkVersion || '-'})
              </span>
            </Space>
            {info.osBuild && (
              <span
                className="pm-mono"
                style={{ fontSize: 11.5, color: '#64748b', overflowWrap: 'anywhere' }}
              >
                {info.osBuild}
              </span>
            )}
          </div>
        </Descriptions.Item>
        <Descriptions.Item label="序列号 (SN)">
          <span className="pm-mono pm-nowrap-code">{info.serialNumber || '-'}</span>
        </Descriptions.Item>
        <Descriptions.Item label="IMEI (卡1)">
          {info.imei ? (
            <Tag color="blue" className="pm-mono pm-nowrap-code" style={{ marginInlineEnd: 0 }}>
              {info.imei}
            </Tag>
          ) : (
            '-'
          )}
        </Descriptions.Item>
        <Descriptions.Item label="IMEI (卡2)">
          {info.imei2 ? (
            <Tag color="cyan" className="pm-mono pm-nowrap-code" style={{ marginInlineEnd: 0 }}>
              {info.imei2}
            </Tag>
          ) : (
            '-'
          )}
        </Descriptions.Item>
        <Descriptions.Item label="MEID">{info.meid || '-'}</Descriptions.Item>
        <Descriptions.Item label="运营商 / SIM">
          {info.carrier || '-'} ({info.simState || '-'})
        </Descriptions.Item>
        <Descriptions.Item label="内存 RAM">
          {formatSizeMB(info.ramTotal)} (可用 {formatSizeMB(info.ramFree)})
        </Descriptions.Item>
        <Descriptions.Item label="存储 ROM">
          {formatSizeMB(info.storageTotal)} (可用 {formatSizeMB(info.storageFree)})
        </Descriptions.Item>
        <Descriptions.Item label="分辨率 / DPI">
          {info.resolution || '-'} / {info.density || '-'}
        </Descriptions.Item>
        <Descriptions.Item label="电池">
          {info.batteryLevel != null ? `${info.batteryLevel}%` : '-'} ({info.batteryStatus || '-'},{' '}
          {info.batteryTemperature != null ? `${info.batteryTemperature}°C` : '-'})
        </Descriptions.Item>
        <Descriptions.Item label="WiFi">
          {info.wifiSSID || '-'} ({info.wifiIP || '-'})
        </Descriptions.Item>
      </AdaptiveDescriptions>
    </div>
  );
};

export default DeviceInfoView;
