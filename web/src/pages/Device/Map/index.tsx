import {
  CompassOutlined,
  EnvironmentOutlined,
  EyeOutlined,
  ReloadOutlined,
} from '@ant-design/icons';
import { PageContainer, ProCard } from '@ant-design/pro-components';
import {
  Alert,
  Badge,
  Button,
  Col,
  Empty,
  Input,
  List,
  Row,
  Select,
  Space,
  Tag,
  Typography,
} from 'antd';
import React, { useEffect, useMemo, useRef, useState } from 'react';
import { useDeviceWorkspace } from '@/components/Device/DeviceWorkspaceModals';
import { listDeviceLocations } from '@/services/device';
import { listDeviceGroups } from '@/services/deviceGroup';
import { formatRelativeTime } from '@/utils/format';

declare global {
  interface Window {
    AMap?: any;
  }
}

const DeviceMapPage: React.FC = () => {
  const [devices, setDevices] = useState<API.Device[]>([]);
  const [groups, setGroups] = useState<API.DeviceGroup[]>([]);
  const [loading, setLoading] = useState(false);
  const [groupId, setGroupId] = useState<number | undefined>();
  const [onlineFilter, setOnlineFilter] = useState<string>('all');
  const [amapKey, setAmapKey] = useState<string>(() => localStorage.getItem('pm_amap_js_key') || '');
  const [amapLoaded, setAmapLoaded] = useState(false);
  const [selectedDevice, setSelectedDevice] = useState<API.Device | null>(null);

  const mapContainerRef = useRef<HTMLDivElement>(null);
  const mapInstanceRef = useRef<any>(null);
  const { openDetail, workspaceModals } = useDeviceWorkspace(() => {
    load();
  });

  const load = async () => {
    setLoading(true);
    try {
      const [locRes, gRes] = await Promise.all([
        listDeviceLocations({
          groupId,
          online: onlineFilter === 'all' ? undefined : onlineFilter,
        }).catch(() => []),
        listDeviceGroups().catch(() => []),
      ]);
      setDevices(Array.isArray(locRes) ? locRes : []);
      setGroups(Array.isArray(gRes) ? gRes : []);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [groupId, onlineFilter]);

  const locatedDevices = useMemo(
    () => devices.filter((d) => typeof d.latitude === 'number' && typeof d.longitude === 'number' && (d.latitude !== 0 || d.longitude !== 0)),
    [devices],
  );

  // 动态加载高德地图 JS API (若配置了 Key)
  const loadAmapScript = (key: string) => {
    if (!key.trim()) return;
    localStorage.setItem('pm_amap_js_key', key.trim());
    if (window.AMap) {
      setAmapLoaded(true);
      return;
    }
    const script = document.createElement('script');
    script.src = `https://webapi.amap.com/maps?v=2.0&key=${encodeURIComponent(key.trim())}`;
    script.onload = () => setAmapLoaded(true);
    document.head.appendChild(script);
  };

  useEffect(() => {
    if (amapKey) loadAmapScript(amapKey);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    if (!amapLoaded || !window.AMap || !mapContainerRef.current) return;
    if (!mapInstanceRef.current) {
      mapInstanceRef.current = new window.AMap.Map(mapContainerRef.current, {
        zoom: 5,
        center: [114.3, 30.6],
      });
    }
    const map = mapInstanceRef.current;
    map.clearMap();
    const markers = locatedDevices.map((d) => {
      const marker = new window.AMap.Marker({
        position: [d.longitude, d.latitude],
        title: d.name,
      });
      marker.on('click', () => setSelectedDevice(d));
      return marker;
    });
    if (markers.length > 0) {
      map.add(markers);
      map.setFitView(markers);
    }
  }, [amapLoaded, locatedDevices]);

  // 无高德 JS Key 时的内置坐标分布可视化投影
  const svgPoints = useMemo(() => {
    if (locatedDevices.length === 0) return [];
    const lats = locatedDevices.map((d) => d.latitude!);
    const lngs = locatedDevices.map((d) => d.longitude!);
    const minLat = Math.min(...lats);
    const maxLat = Math.max(...lats);
    const minLng = Math.min(...lngs);
    const maxLng = Math.max(...lngs);
    const spanLat = Math.max(0.02, maxLat - minLat);
    const spanLng = Math.max(0.02, maxLng - minLng);

    return locatedDevices.map((d) => ({
      device: d,
      x: 10 + ((d.longitude! - minLng) / spanLng) * 80,
      y: 88 - ((d.latitude! - minLat) / spanLat) * 76,
    }));
  }, [locatedDevices]);

  return (
    <PageContainer
      title="高德设备定位地图"
      subTitle="展示已上报经纬度及高德逆地理编码地址的设备分布，支持按分组与在线态筛选"
      extra={[
        <Select
          key="group"
          allowClear
          placeholder="全部分组"
          style={{ width: 150 }}
          value={groupId}
          onChange={setGroupId}
          options={groups.map((g) => ({ label: g.name, value: g.id }))}
        />,
        <Select
          key="online"
          style={{ width: 120 }}
          value={onlineFilter}
          onChange={setOnlineFilter}
          options={[
            { label: '全部状态', value: 'all' },
            { label: '仅在线', value: 'true' },
            { label: '仅离线', value: 'false' },
          ]}
        />,
        <Button key="reload" icon={<ReloadOutlined />} loading={loading} onClick={load}>
          刷新定位
        </Button>,
      ]}
    >
      <Row gutter={[16, 16]}>
        <Col xs={24} xl={15}>
          <ProCard
            title={
              <Space size={6} style={{ minWidth: 0 }}>
                <CompassOutlined style={{ color: '#1677ff' }} />
                <span>设备空间分布视图（已定位 {locatedDevices.length} / {devices.length} 台）</span>
              </Space>
            }
            bordered
            headStyle={{ flexWrap: 'wrap', gap: 8 }}
            bodyStyle={{ padding: '12px 16px' }}
            extra={
              <Space.Compact size="small" style={{ maxWidth: '100%' }}>
                <Input
                  style={{ width: 'min(168px, 100%)' }}
                  placeholder="可选：高德 Web JS Key"
                  value={amapKey}
                  onChange={(e) => setAmapKey(e.target.value)}
                />
                <Button type="primary" onClick={() => loadAmapScript(amapKey)}>
                  加载高德底图
                </Button>
              </Space.Compact>
            }
          >
            {amapLoaded ? (
              <div
                ref={mapContainerRef}
                style={{ width: '100%', height: 'clamp(300px, 48dvh, 520px)', borderRadius: 8 }}
              />
            ) : (
              <div>
                <div
                  style={{
                    marginBottom: 8,
                    padding: '5px 10px',
                    borderRadius: 6,
                    background: '#eff6ff',
                    border: '1px solid #bfdbfe',
                    color: '#1e40af',
                    fontSize: 12,
                    lineHeight: 1.45,
                  }}
                >
                  当前使用内置离线坐标分布视图；填写高德 Web 端 JS API Key 后可切换实时高德矢量底图。
                </div>
                <div
                  style={{
                    position: 'relative',
                    height: 'clamp(300px, 48dvh, 520px)',
                    borderRadius: 10,
                    background: 'linear-gradient(135deg, #0f172a 0%, #1e293b 100%)',
                    overflow: 'hidden',
                  }}
                >
                  {svgPoints.length === 0 ? (
                    <div
                      style={{
                        height: '100%',
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'center',
                        color: '#94a3b8',
                      }}
                    >
                      暂无设备上报 GPS 经纬度数据
                    </div>
                  ) : (
                    svgPoints.map(({ device, x, y }) => (
                      <div
                        key={device.id}
                        onClick={() => setSelectedDevice(device)}
                        style={{
                          position: 'absolute',
                          left: `${x}%`,
                          top: `${y}%`,
                          transform: 'translate(-50%, -50%)',
                          cursor: 'pointer',
                          textAlign: 'center',
                        }}
                      >
                        <div
                          style={{
                            width: 14,
                            height: 14,
                            borderRadius: '50%',
                            background: device.isOnline ? '#22c55e' : '#94a3b8',
                            border: '2px solid #fff',
                            boxShadow: '0 0 12px rgba(34, 197, 94, 0.7)',
                            margin: '0 auto',
                          }}
                        />
                        <div
                          style={{
                            marginTop: 4,
                            padding: '1px 6px',
                            borderRadius: 4,
                            background: 'rgba(15, 23, 42, 0.85)',
                            color: '#f8fafc',
                            fontSize: 11,
                            whiteSpace: 'nowrap',
                          }}
                        >
                          {device.name}
                        </div>
                      </div>
                    ))
                  )}
                </div>
              </div>
            )}

            {selectedDevice && (
              <Alert
                style={{ marginTop: 10, padding: '8px 12px' }}
                type="success"
                showIcon
                icon={<EnvironmentOutlined />}
                message={
                  <Space wrap size={6}>
                    <b>{selectedDevice.name}</b>
                    <Tag color={selectedDevice.isOnline ? 'green' : 'default'} style={{ marginInlineEnd: 0 }}>
                      {selectedDevice.isOnline ? '在线' : '离线'}
                    </Tag>
                    <a onClick={() => openDetail(selectedDevice.id)}>查看详情</a>
                  </Space>
                }
                description={
                  <div style={{ fontSize: 12, overflowWrap: 'anywhere' }}>
                    <div>地址：{selectedDevice.locationAddress || '逆地理编码解析中'}</div>
                    <div style={{ color: '#64748b' }}>
                      经纬度：{selectedDevice.longitude?.toFixed(6)}, {selectedDevice.latitude?.toFixed(6)} · 更新于{' '}
                      {formatRelativeTime(selectedDevice.locationUpdatedAt)}
                    </div>
                  </div>
                }
              />
            )}
          </ProCard>
        </Col>

        <Col xs={24} xl={9}>
          <ProCard title="逆地理编码地址卡片列表" bordered bodyStyle={{ padding: '12px 16px' }}>
            <List
              loading={loading}
              style={{ maxHeight: 'clamp(320px, 52dvh, 540px)', overflow: 'auto' }}
              dataSource={devices}
              locale={{ emptyText: <Empty description="暂无定位记录" /> }}
              renderItem={(d) => (
                <List.Item
                  style={{
                    cursor: 'pointer',
                    background: selectedDevice?.id === d.id ? '#eff6ff' : undefined,
                    paddingInline: 10,
                    borderRadius: 6,
                  }}
                  onClick={() => {
                    setSelectedDevice(d);
                    if (mapInstanceRef.current && d.longitude && d.latitude) {
                      mapInstanceRef.current.setCenter([d.longitude, d.latitude]);
                      mapInstanceRef.current.setZoom(14);
                    }
                  }}
                  actions={[
                    <Button
                      key="detail"
                      type="link"
                      size="small"
                      icon={<EyeOutlined />}
                      onClick={(e) => {
                        e.stopPropagation();
                        openDetail(d.id);
                      }}
                    >
                      详情
                    </Button>,
                  ]}
                >
                  <List.Item.Meta
                    title={
                      <Space size={6} wrap>
                        <Badge status={d.isOnline ? 'success' : 'default'} />
                        <span>{d.name}</span>
                        {d.groupName && <Tag color="blue" style={{ marginInlineEnd: 0 }}>{d.groupName}</Tag>}
                      </Space>
                    }
                    description={
                      <div style={{ fontSize: 12, overflowWrap: 'anywhere' }}>
                        <div>
                          <EnvironmentOutlined style={{ marginRight: 4, color: '#ef4444' }} />
                          {d.locationAddress || (d.latitude ? `${d.latitude.toFixed(5)}, ${d.longitude?.toFixed(5)}` : '未上报坐标')}
                        </div>
                        <Typography.Text type="secondary" style={{ fontSize: 11 }}>
                          更新: {formatRelativeTime(d.locationUpdatedAt)} · 公网 IP: {d.publicIp || '-'}
                        </Typography.Text>
                      </div>
                    }
                  />
                </List.Item>
              )}
            />
          </ProCard>
        </Col>
      </Row>

      {workspaceModals}
    </PageContainer>
  );
};

export default DeviceMapPage;
