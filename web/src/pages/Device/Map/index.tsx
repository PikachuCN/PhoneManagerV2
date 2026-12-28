import {
  CompassOutlined,
  EnvironmentOutlined,
  EyeOutlined,
  ReloadOutlined,
  SettingOutlined,
} from '@ant-design/icons';
import { PageContainer, ProCard } from '@ant-design/pro-components';
import { history, useAccess } from '@umijs/max';
import {
  Alert,
  Badge,
  Button,
  Col,
  Empty,
  List,
  Row,
  Segmented,
  Select,
  Space,
  Spin,
  Tag,
  Typography,
} from 'antd';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useDeviceWorkspace } from '@/components/Device/DeviceWorkspaceModals';
import { listDeviceLocations } from '@/services/device';
import { listDeviceGroups } from '@/services/deviceGroup';
import { getMapClientConfig } from '@/services/system';
import { formatRelativeTime } from '@/utils/format';

declare global {
  interface Window {
    AMap?: any;
    _AMapSecurityConfig?: {
      serviceHost?: string;
      securityJsCode?: string;
    };
    __pmAmapLoadedKey?: string;
    __pmAmapLoadedServiceHost?: string;
  }
}

type MapViewMode = 'amap' | 'offline';

function removeInjectedAmapScripts() {
  const scripts = document.querySelectorAll(
    'script[data-pm-amap="true"], script[src*="webapi.amap.com/maps"]',
  );
  scripts.forEach((node) => node.parentNode?.removeChild(node));
}

const DeviceMapPage: React.FC = () => {
  const access = useAccess();
  const [devices, setDevices] = useState<API.Device[]>([]);
  const [groups, setGroups] = useState<API.DeviceGroup[]>([]);
  const [loading, setLoading] = useState(false);
  const [groupId, setGroupId] = useState<number | undefined>();
  const [onlineFilter, setOnlineFilter] = useState<string>('all');

  const [mapConfig, setMapConfig] = useState<API.MapClientConfig | null>(null);
  const [configLoaded, setConfigLoaded] = useState(false);
  const [viewMode, setViewMode] = useState<MapViewMode>('offline');
  const [amapLoaded, setAmapLoaded] = useState(false);
  const [amapLoading, setAmapLoading] = useState(false);
  const [amapError, setAmapError] = useState('');
  const [reloadNonce, setReloadNonce] = useState(0);

  const [selectedDevice, setSelectedDevice] = useState<API.Device | null>(null);

  const mapContainerRef = useRef<HTMLDivElement>(null);
  const mapInstanceRef = useRef<any>(null);

  const load = useCallback(async () => {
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
  }, [groupId, onlineFilter]);

  const { openDetail, workspaceModals } = useDeviceWorkspace(() => {
    load();
  });

  useEffect(() => {
    load();
  }, [load]);

  // 页面挂载加载服务端统一高德地图配置
  const loadMapConfig = useCallback(async () => {
    try {
      const cfg = await getMapClientConfig(true);
      setMapConfig(cfg);
      if (cfg?.amapWebJsKey?.trim() && cfg.amapEnabled !== false) {
        setViewMode('amap');
      } else {
        setViewMode('offline');
      }
    } catch {
      setMapConfig(null);
      setViewMode('offline');
    } finally {
      setConfigLoaded(true);
    }
  }, []);

  useEffect(() => {
    loadMapConfig();
  }, [loadMapConfig]);

  const hasAmapKey = Boolean(mapConfig?.amapWebJsKey?.trim());
  const effectiveServiceHost = useMemo(() => {
    if (!mapConfig?.securityProxyEnabled || !mapConfig.securityServiceHostPath) {
      return '';
    }
    return `${window.location.origin}${mapConfig.securityServiceHostPath}`;
  }, [mapConfig?.securityProxyEnabled, mapConfig?.securityServiceHostPath]);

  const destroyMapInstance = useCallback(() => {
    if (mapInstanceRef.current) {
      try {
        mapInstanceRef.current.destroy?.();
      } catch {
        // ignore amap destroy errors
      }
      mapInstanceRef.current = null;
    }
  }, []);

  // 按需动态加载高德 JS API v2.0（切换 Key 或安全代理路径时自动清理旧脚本/实例重载）
  useEffect(() => {
    let cancelled = false;

    if (viewMode !== 'amap' || !hasAmapKey || !mapConfig) {
      destroyMapInstance();
      return () => {
        cancelled = true;
      };
    }

    const key = mapConfig.amapWebJsKey.trim();
    const needsReload =
      !window.AMap ||
      window.__pmAmapLoadedKey !== key ||
      window.__pmAmapLoadedServiceHost !== effectiveServiceHost;

    if (!needsReload) {
      setAmapError('');
      setAmapLoading(false);
      setAmapLoaded(true);
      return () => {
        cancelled = true;
      };
    }

    destroyMapInstance();
    removeInjectedAmapScripts();
    try {
      delete window.AMap;
    } catch {
      window.AMap = undefined;
    }
    window.__pmAmapLoadedKey = undefined;
    window.__pmAmapLoadedServiceHost = undefined;

    // 必须在加载高德脚本前配置 _AMapSecurityConfig
    window._AMapSecurityConfig = effectiveServiceHost
      ? { serviceHost: effectiveServiceHost }
      : undefined;

    setAmapLoaded(false);
    setAmapError('');
    setAmapLoading(true);

    const script = document.createElement('script');
    script.setAttribute('data-pm-amap', 'true');
    script.async = true;
    script.src = `https://webapi.amap.com/maps?v=2.0&key=${encodeURIComponent(key)}`;
    script.onload = () => {
      if (cancelled) return;
      if (window.AMap) {
        window.__pmAmapLoadedKey = key;
        window.__pmAmapLoadedServiceHost = effectiveServiceHost;
        setAmapLoaded(true);
        setAmapError('');
      } else {
        setAmapLoaded(false);
        setAmapError('高德地图脚本已下载但未能初始化 AMap 对象，请检查 Web JS Key 是否有效');
      }
      setAmapLoading(false);
    };
    script.onerror = () => {
      if (cancelled) return;
      setAmapLoaded(false);
      setAmapLoading(false);
      setAmapError('高德地图 JS API 脚本加载失败，请检查网络连接或密钥配置');
    };
    document.head.appendChild(script);

    return () => {
      cancelled = true;
    };
  }, [viewMode, hasAmapKey, mapConfig, effectiveServiceHost, destroyMapInstance, reloadNonce]);

  useEffect(() => {
    return () => {
      destroyMapInstance();
    };
  }, [destroyMapInstance]);

  const locatedDevices = useMemo(
    () =>
      devices.filter(
        (d) =>
          typeof d.latitude === 'number' &&
          typeof d.longitude === 'number' &&
          (d.latitude !== 0 || d.longitude !== 0),
      ),
    [devices],
  );

  // 初始化高德地图并刷新设备标记点
  useEffect(() => {
    if (viewMode !== 'amap' || !amapLoaded || !window.AMap || !mapContainerRef.current) {
      return;
    }

    const defaultLng =
      typeof mapConfig?.defaultCenterLng === 'number' && Number.isFinite(mapConfig.defaultCenterLng)
        ? mapConfig.defaultCenterLng
        : 114.3;
    const defaultLat =
      typeof mapConfig?.defaultCenterLat === 'number' && Number.isFinite(mapConfig.defaultCenterLat)
        ? mapConfig.defaultCenterLat
        : 30.6;
    const defaultZoom =
      typeof mapConfig?.defaultZoom === 'number' && mapConfig.defaultZoom >= 3
        ? mapConfig.defaultZoom
        : 5;

    if (!mapInstanceRef.current) {
      mapInstanceRef.current = new window.AMap.Map(mapContainerRef.current, {
        zoom: defaultZoom,
        center: [defaultLng, defaultLat],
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
    } else {
      map.setZoomAndCenter(defaultZoom, [defaultLng, defaultLat]);
    }
  }, [
    viewMode,
    amapLoaded,
    locatedDevices,
    mapConfig?.defaultCenterLng,
    mapConfig?.defaultCenterLat,
    mapConfig?.defaultZoom,
  ]);

  // 内置离线坐标分布可视化投影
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

  const showAmapCanvas = viewMode === 'amap' && hasAmapKey;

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
                <span>
                  设备空间分布视图（已定位 {locatedDevices.length} / {devices.length} 台）
                </span>
              </Space>
            }
            bordered
            headStyle={{ flexWrap: 'wrap', gap: 8 }}
            bodyStyle={{ padding: '12px 16px' }}
            extra={
              <Space size={8} wrap>
                {hasAmapKey && (
                  <Segmented
                    size="small"
                    value={viewMode}
                    onChange={(val) => setViewMode(val as MapViewMode)}
                    options={[
                      { label: '高德矢量底图', value: 'amap' },
                      { label: '离线坐标视图', value: 'offline' },
                    ]}
                  />
                )}
                {access.canManageSystemSettings && (
                  <Button
                    size="small"
                    icon={<SettingOutlined />}
                    onClick={() => history.push('/system/settings?tab=map')}
                  >
                    地图设置
                  </Button>
                )}
              </Space>
            }
          >
            {showAmapCanvas ? (
              <div>
                {amapError && (
                  <Alert
                    type="warning"
                    showIcon
                    style={{ marginBottom: 10 }}
                    message={amapError}
                    action={
                      <Space size={6}>
                        <Button
                          size="small"
                          onClick={() => setReloadNonce((n) => n + 1)}
                        >
                          重试加载
                        </Button>
                        <Button size="small" onClick={() => setViewMode('offline')}>
                          切换离线视图
                        </Button>
                      </Space>
                    }
                  />
                )}
                <Spin spinning={amapLoading} tip="正在加载高德地图矢量底图...">
                  <div
                    ref={mapContainerRef}
                    style={{
                      width: '100%',
                      height: 'clamp(300px, 48dvh, 520px)',
                      borderRadius: 8,
                      background: '#f1f5f9',
                    }}
                  />
                </Spin>
              </div>
            ) : (
              <div>
                {configLoaded && !hasAmapKey ? (
                  <Alert
                    type="info"
                    showIcon
                    style={{ marginBottom: 10, padding: '8px 12px' }}
                    message={
                      access.canManageSystemSettings
                        ? '当前使用内置离线坐标分布视图；系统尚未配置全局高德 Web 端 JS API Key。'
                        : '当前使用内置离线坐标分布视图；如需开启高德矢量底图，请联系系统管理员在「系统设置」中配置高德地图密钥。'
                    }
                    action={
                      access.canManageSystemSettings ? (
                        <Button
                          size="small"
                          type="primary"
                          onClick={() => history.push('/system/settings?tab=map')}
                        >
                          前往系统设置配置高德密钥
                        </Button>
                      ) : undefined
                    }
                  />
                ) : (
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
                    当前已切换至内置离线坐标分布视图，可通过右上角切换器随时切回高德矢量底图。
                  </div>
                )}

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
                    <Tag
                      color={selectedDevice.isOnline ? 'green' : 'default'}
                      style={{ marginInlineEnd: 0 }}
                    >
                      {selectedDevice.isOnline ? '在线' : '离线'}
                    </Tag>
                    <a onClick={() => openDetail(selectedDevice.id)}>查看详情</a>
                  </Space>
                }
                description={
                  <div style={{ fontSize: 12, overflowWrap: 'anywhere' }}>
                    <div>地址：{selectedDevice.locationAddress || '逆地理编码解析中'}</div>
                    <div style={{ color: '#64748b' }}>
                      经纬度：{selectedDevice.longitude?.toFixed(6)},{' '}
                      {selectedDevice.latitude?.toFixed(6)} · 更新于{' '}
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
                    if (
                      viewMode === 'amap' &&
                      mapInstanceRef.current &&
                      d.longitude &&
                      d.latitude
                    ) {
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
                        {d.groupName && (
                          <Tag color="blue" style={{ marginInlineEnd: 0 }}>
                            {d.groupName}
                          </Tag>
                        )}
                      </Space>
                    }
                    description={
                      <div style={{ fontSize: 12, overflowWrap: 'anywhere' }}>
                        <div>
                          <EnvironmentOutlined style={{ marginRight: 4, color: '#ef4444' }} />
                          {d.locationAddress ||
                            (d.latitude
                              ? `${d.latitude.toFixed(5)}, ${d.longitude?.toFixed(5)}`
                              : '未上报坐标')}
                        </div>
                        <Typography.Text type="secondary" style={{ fontSize: 11 }}>
                          更新: {formatRelativeTime(d.locationUpdatedAt)} · 公网 IP:{' '}
                          {d.publicIp || '-'}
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
