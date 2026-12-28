import {
  AndroidOutlined,
  BellOutlined,
  BulbOutlined,
  CameraOutlined,
  DesktopOutlined,
  EyeOutlined,
  GlobalOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
  ThunderboltFilled,
  UnorderedListOutlined,
  WifiOutlined,
} from '@ant-design/icons';
import { PageContainer } from '@ant-design/pro-components';
import { history, useAccess } from '@umijs/max';
import {
  Button,
  Empty,
  Input,
  Segmented,
  Select,
  Space,
  Spin,
  Switch,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useDeviceWorkspace } from '@/components/Device/DeviceWorkspaceModals';
import OsBadge from '@/components/Device/OsBadge';
import { useResponsiveLayout } from '@/hooks/useResponsiveLayout';
import {
  buildDeviceSnapshotUrl,
  captureDeviceSnapshot,
  captureWallSnapshots,
  getDeviceWall,
  sendDeviceCommand,
} from '@/services/device';
import { listDeviceGroups } from '@/services/deviceGroup';
import { formatRelativeTime } from '@/utils/format';

type WallSize = 'compact' | 'standard' | 'large';

const SIZE_WIDTH_MAP: Record<WallSize, number> = {
  compact: 174,
  standard: 216,
  large: 264,
};

const SignalBars: React.FC<{ strength?: number; ready?: boolean }> = ({ strength, ready }) => {
  const level = useMemo(() => {
    if (!ready) return 1;
    if (strength == null || strength === 0) return 3;
    // dBm (例如 -75) 或 0-4 格或百分比
    if (strength < 0) {
      if (strength >= -80) return 4;
      if (strength >= -95) return 3;
      if (strength >= -108) return 2;
      return 1;
    }
    if (strength <= 4) return Math.max(1, strength);
    return Math.min(4, Math.max(1, Math.ceil(strength / 25)));
  }, [strength, ready]);

  return (
    <span style={{ display: 'inline-flex', alignItems: 'flex-end', gap: 1.5, height: 10 }}>
      {[1, 2, 3, 4].map((bar) => (
        <span
          key={bar}
          style={{
            width: 2.2,
            height: 2.5 + bar * 1.9,
            borderRadius: 1,
            background: bar <= level ? (ready ? '#38bdf8' : '#94a3b8') : 'rgba(148,163,184,0.28)',
          }}
        />
      ))}
    </span>
  );
};

const DeviceWallPage: React.FC = () => {
  const access = useAccess();
  const { isCompactDesktop, isShortViewport } = useResponsiveLayout();
  const userPickedSizeRef = useRef(false);
  const [groups, setGroups] = useState<API.DeviceGroup[]>([]);
  const [items, setItems] = useState<API.DeviceWallItem[]>([]);
  const [summary, setSummary] = useState({ total: 0, online: 0, withSnapshot: 0, cellularReady: 0 });
  const [loading, setLoading] = useState(false);
  const [capturingAll, setCapturingAll] = useState(false);
  const [capturingId, setCapturingId] = useState<number | null>(null);

  // 筛选与巡检参数（小屏/720p 矮屏默认采用紧凑机身，首屏即见完整手机卡片）
  const [groupId, setGroupId] = useState<number | undefined>();
  const [statusFilter, setStatusFilter] = useState<'all' | 'online' | 'offline' | 'cellular'>('all');
  const [keyword, setKeyword] = useState('');
  const [wallSize, setWallSize] = useState<WallSize>(() =>
    isCompactDesktop || isShortViewport ? 'compact' : 'standard',
  );
  const [darkNoc, setDarkNoc] = useState<boolean>(false);
  const [pollSec, setPollSec] = useState<number>(0);
  const [bustTick, setBustTick] = useState<number>(() => Date.now());
  const [failedImages, setFailedImages] = useState<Record<number, boolean>>({});

  useEffect(() => {
    if (userPickedSizeRef.current) return;
    setWallSize(isCompactDesktop || isShortViewport ? 'compact' : 'standard');
  }, [isCompactDesktop, isShortViewport]);

  useEffect(() => {
    listDeviceGroups()
      .then((g) => setGroups(Array.isArray(g) ? g : []))
      .catch(() => {});
  }, []);

  const loadWall = useCallback(
    async (silent = false) => {
      if (!silent) setLoading(true);
      try {
        const params: Record<string, any> = {};
        if (groupId) params.groupId = groupId;
        if (keyword.trim()) params.keyword = keyword.trim();
        if (statusFilter === 'online') params.online = 'true';
        if (statusFilter === 'offline') params.online = 'false';
        if (statusFilter === 'cellular') params.cellularReady = 'true';

        const res = await getDeviceWall(params);
        const list = Array.isArray(res) ? res : res?.list || [];
        setItems(list);
        if (res?.summary) {
          setSummary(res.summary);
        } else {
          setSummary({
            total: list.length,
            online: list.filter((d) => d.isOnline).length,
            withSnapshot: list.filter((d) => d.hasSnapshot).length,
            cellularReady: list.filter((d) => d.cellularReady).length,
          });
        }
        setFailedImages({});
        setBustTick(Date.now());
      } finally {
        if (!silent) setLoading(false);
      }
    },
    [groupId, keyword, statusFilter],
  );

  useEffect(() => {
    loadWall();
  }, [loadWall]);

  useEffect(() => {
    if (!pollSec || pollSec <= 0) return;
    const timer = window.setInterval(() => {
      loadWall(true);
    }, pollSec * 1000);
    return () => window.clearInterval(timer);
  }, [pollSec, loadWall]);

  const handleCaptureAll = async () => {
    setCapturingAll(true);
    try {
      const visibleOnlineIds = items.filter((d) => d.isOnline).map((d) => d.id);
      const res = await captureWallSnapshots({
        deviceIds: visibleOnlineIds.length > 0 ? visibleOnlineIds : undefined,
        groupId,
        maxWidth: 360,
        quality: 55,
      });
      message.success(
        `已向 ${res?.dispatched ?? 0} 台在线手机下发低流量抓拍指令（跳过离线 ${res?.skippedOffline ?? 0} 台）`,
      );
      window.setTimeout(() => loadWall(true), 1800);
    } finally {
      setCapturingAll(false);
    }
  };

  const handleCaptureSingle = async (dev: API.DeviceWallItem) => {
    if (!dev.isOnline) {
      message.warning('设备当前离线，无法抓拍新画面');
      return;
    }
    setCapturingId(dev.id);
    try {
      await captureDeviceSnapshot(dev.id, { maxWidth: 360, quality: 55 });
      message.success(`已向「${dev.name}」发送截屏指令`);
      window.setTimeout(() => loadWall(true), 1500);
    } finally {
      setCapturingId(null);
    }
  };

  const handleRing = async (dev: API.DeviceWallItem) => {
    await sendDeviceCommand(dev.id, 'ring');
    message.success(`已向「${dev.name}」下发响铃找机`);
  };

  const { openDetail, openRemote, workspaceModals } = useDeviceWorkspace(() => {
    loadWall(true);
  });

  const minColWidth = SIZE_WIDTH_MAP[wallSize];

  return (
    <PageContainer
      title="仿真手机设备墙"
      subTitle="9:19.5 仿真机身矩阵巡检大屏 — 有截图实时呈现手机画面，无截图自动优雅降级为数字基础信息屏（空闲 0 流量开销）"
      extra={[
        <Button
          key="list"
          icon={<UnorderedListOutlined />}
          onClick={() => history.push('/devices/list')}
        >
          切换列表视图
        </Button>,
        <Button
          key="refresh"
          icon={<ReloadOutlined />}
          loading={loading}
          onClick={() => loadWall()}
        >
          刷新状态
        </Button>,
        <Button
          key="capture"
          type="primary"
          icon={<CameraOutlined />}
          loading={capturingAll}
          onClick={handleCaptureAll}
        >
          一键抓拍全墙画面
        </Button>,
      ]}
    >
      {/* 顶部紧凑统计 / 筛选 / 密度控制栏 */}
      <div
        style={{
          background: '#ffffff',
          border: '1px solid #e2e8f0',
          borderRadius: 10,
          padding: '8px 12px',
          marginBottom: 12,
          display: 'flex',
          flexWrap: 'wrap',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: 8,
        }}
      >
        <Space wrap size={6}>
          <Tag color="blue" style={{ padding: '1px 8px', borderRadius: 999, margin: 0, fontSize: 12 }}>
            总数 <b>{summary.total}</b>
          </Tag>
          <Tag color="green" style={{ padding: '1px 8px', borderRadius: 999, margin: 0, fontSize: 12 }}>
            在线 <b>{summary.online}</b>
          </Tag>
          <Tag color="cyan" style={{ padding: '1px 8px', borderRadius: 999, margin: 0, fontSize: 12 }}>
            4G <b>{summary.cellularReady}</b>
          </Tag>
          <Tag color="purple" style={{ padding: '1px 8px', borderRadius: 999, margin: 0, fontSize: 12 }}>
            画面 <b>{summary.withSnapshot}</b>
          </Tag>

          <Select
            size="small"
            allowClear
            placeholder="全部分组"
            style={{ width: 120 }}
            value={groupId}
            onChange={setGroupId}
            options={groups.map((g) => ({ label: g.name, value: g.id }))}
          />
          <Select
            size="small"
            style={{ width: 106 }}
            value={statusFilter}
            onChange={setStatusFilter}
            options={[
              { label: '全部状态', value: 'all' },
              { label: '仅在线', value: 'online' },
              { label: '仅离线', value: 'offline' },
              { label: '4G 就绪', value: 'cellular' },
            ]}
          />
          <Input.Search
            size="small"
            allowClear
            placeholder="名称 / 资产号 / IP"
            style={{ width: 'min(176px, 100%)' }}
            value={keyword}
            onChange={(e) => setKeyword(e.target.value)}
            onSearch={() => loadWall()}
          />
        </Space>

        <Space wrap size={8}>
          <Segmented
            size="small"
            value={wallSize}
            onChange={(v) => {
              userPickedSizeRef.current = true;
              setWallSize(v as WallSize);
            }}
            options={[
              { label: '紧凑', value: 'compact' },
              { label: '标准', value: 'standard' },
              { label: '大屏', value: 'large' },
            ]}
          />
          <Select
            size="small"
            style={{ width: 112 }}
            value={pollSec}
            onChange={setPollSec}
            options={[
              { label: '手动刷新', value: 0 },
              { label: '15秒自动', value: 15 },
              { label: '30秒自动', value: 30 },
              { label: '60秒自动', value: 60 },
            ]}
          />
          <Tooltip title="切换深色机房监控背景">
            <Space size={4}>
              <BulbOutlined style={{ color: darkNoc ? '#facc15' : '#64748b' }} />
              <Switch
                size="small"
                checked={darkNoc}
                onChange={setDarkNoc}
                checkedChildren="深色"
                unCheckedChildren="浅色"
              />
            </Space>
          </Tooltip>
        </Space>
      </div>

      {/* 手机机身平铺矩阵区 */}
      <div
        className={`pm-wall-stage ${darkNoc ? 'is-dark' : 'is-light'}`}
        style={{ padding: wallSize === 'compact' ? 12 : 16 }}
      >
        <Spin spinning={loading}>
          {items.length === 0 ? (
            <div style={{ padding: '72px 0' }}>
              <Empty
                description={
                  <span style={{ color: darkNoc ? '#94a3b8' : undefined }}>
                    当前筛选条件下暂无业务手机
                  </span>
                }
              />
            </div>
          ) : (
            <div
              style={{
                display: 'grid',
                gridTemplateColumns: `repeat(auto-fill, minmax(min(${minColWidth}px, 100%), 1fr))`,
                gap: wallSize === 'compact' ? 14 : 20,
              }}
            >
              {items.map((dev) => {
                const showScreenshot = Boolean(dev.hasSnapshot && !failedImages[dev.id]);
                const assetLabel = dev.mcmsAssetCode || dev.assetCode;
                const modelLabel =
                  dev.marketName || `${dev.brand || ''} ${dev.model || ''}`.trim() || 'Android 终端';
                const carrierLabel =
                  dev.carrier ||
                  dev.publicIpIsp ||
                  (dev.cellularReady ? '4G/5G' : dev.wifiSsid ? 'WiFi' : '待命');
                const battery = dev.batteryLevel ?? 0;
                const batteryColor =
                  battery <= 20 ? '#ef4444' : dev.isCharging ? '#22c55e' : '#e2e8f0';

                return (
                  <div
                    key={dev.id}
                    className={`pm-phone-bezel ${dev.isOnline ? '' : 'is-offline'}`}
                  >
                    <div className="pm-phone-screen">
                      {/* 顶部听筒微槽 */}
                      <div className="pm-phone-notch" />

                      {/* 手机顶部仿真状态栏 */}
                      <div className="pm-phone-statusbar">
                        <Space size={5}>
                          <span className={dev.isOnline ? 'pm-online-dot' : 'pm-offline-dot'} />
                          <span
                            style={{
                              color: '#e2e8f0',
                              fontWeight: 500,
                              maxWidth: 78,
                              overflow: 'hidden',
                              textOverflow: 'ellipsis',
                              whiteSpace: 'nowrap',
                            }}
                          >
                            {carrierLabel}
                          </span>
                        </Space>

                        <Space size={5}>
                          {dev.isEnterpriseMode && (
                            <span
                              style={{
                                background: 'rgba(139, 92, 246, 0.85)',
                                color: '#fff',
                                padding: '1px 4px',
                                borderRadius: 4,
                                fontSize: 9,
                                fontWeight: 700,
                              }}
                            >
                              DO
                            </span>
                          )}
                          <SignalBars strength={dev.signalStrength} ready={dev.cellularReady} />
                          <span style={{ color: batteryColor, fontWeight: 600 }}>
                            {dev.batteryLevel != null ? `${dev.batteryLevel}%` : '--'}
                            {dev.isCharging && (
                              <ThunderboltFilled style={{ color: '#4ade80', marginLeft: 1 }} />
                            )}
                          </span>
                        </Space>
                      </div>

                      {/* 主屏幕内容：有截图铺满展示 WebP vs 无截图展示高对比数字基础信息屏 */}
                      {showScreenshot ? (
                        <div style={{ position: 'relative', flex: 1, overflow: 'hidden' }}>
                          <img
                            src={buildDeviceSnapshotUrl(dev, bustTick)}
                            alt={dev.name}
                            onError={() =>
                              setFailedImages((prev) => ({ ...prev, [dev.id]: true }))
                            }
                            onClick={() =>
                              access.canRemoteControl ? openRemote(dev.id) : openDetail(dev.id)
                            }
                            style={{
                              width: '100%',
                              height: '100%',
                              objectFit: 'cover',
                              cursor: 'pointer',
                              display: 'block',
                            }}
                          />

                          {!dev.isOnline && (
                            <div
                              style={{
                                position: 'absolute',
                                top: 8,
                                right: 8,
                                background: 'rgba(15, 23, 42, 0.82)',
                                color: '#fbbf24',
                                fontSize: 10,
                                padding: '2px 7px',
                                borderRadius: 999,
                                border: '1px solid rgba(251, 191, 36, 0.35)',
                              }}
                            >
                              离线前画面
                            </div>
                          )}

                          {/* 底部磨砂信息浮层 */}
                          <div
                            style={{
                              position: 'absolute',
                              left: 6,
                              right: 6,
                              bottom: 4,
                              padding: '7px 9px',
                              borderRadius: 12,
                              background: 'rgba(15, 23, 42, 0.78)',
                              backdropFilter: 'blur(8px)',
                              border: '1px solid rgba(255, 255, 255, 0.12)',
                            }}
                          >
                            <div
                              style={{
                                display: 'flex',
                                alignItems: 'center',
                                justifyContent: 'space-between',
                                gap: 4,
                              }}
                            >
                              <Typography.Text
                                ellipsis
                                style={{ color: '#f8fafc', fontWeight: 600, fontSize: 12 }}
                              >
                                {dev.name || modelLabel}
                              </Typography.Text>
                              {assetLabel && (
                                <span
                                  className="pm-mono"
                                  style={{
                                    fontSize: 10,
                                    color: '#93c5fd',
                                    background: 'rgba(37, 99, 235, 0.28)',
                                    padding: '1px 5px',
                                    borderRadius: 4,
                                    flexShrink: 0,
                                  }}
                                >
                                  {assetLabel}
                                </span>
                              )}
                            </div>
                            <div
                              style={{
                                display: 'flex',
                                justifyContent: 'space-between',
                                alignItems: 'center',
                                gap: 4,
                                fontSize: 10.5,
                                color: '#cbd5e1',
                                marginTop: 3,
                              }}
                            >
                              <OsBadge
                                size="xs"
                                theme="dark"
                                osName={dev.osName}
                                osVersion={dev.osVersion}
                                osBuild={dev.osBuild}
                                androidVersion={dev.androidVersion}
                                sdkInt={dev.sdkInt}
                                style={{ maxWidth: '58%' }}
                              />
                              <span
                                className="pm-mono"
                                style={{
                                  minWidth: 0,
                                  overflow: 'hidden',
                                  textOverflow: 'ellipsis',
                                  whiteSpace: 'nowrap',
                                  textAlign: 'right',
                                }}
                              >
                                {dev.publicIp || '待探测 IP'}
                              </span>
                            </div>
                            <div
                              style={{
                                display: 'flex',
                                justifyContent: 'flex-end',
                                fontSize: 9.5,
                                color: '#94a3b8',
                                marginTop: 1,
                              }}
                            >
                              <span>{dev.snapshotAt ? formatRelativeTime(dev.snapshotAt) : '实时'}</span>
                            </div>
                          </div>
                        </div>
                      ) : (
                        /* 无截图优雅降级：仿真数字基础信息屏 */
                        <div
                          onClick={() => openDetail(dev.id)}
                          style={{
                            flex: 1,
                            padding: wallSize === 'compact' ? '8px 9px 4px' : '12px 12px 6px',
                            display: 'flex',
                            flexDirection: 'column',
                            justifyContent: 'space-between',
                            cursor: 'pointer',
                          }}
                        >
                          {/* 设备头部标识 */}
                          <div>
                            <div
                              style={{
                                display: 'flex',
                                alignItems: 'center',
                                justifyContent: 'space-between',
                                gap: 4,
                              }}
                            >
                              <span
                                style={{
                                  fontSize: 10,
                                  padding: '1.5px 6px',
                                  borderRadius: 999,
                                  whiteSpace: 'nowrap',
                                  flexShrink: 0,
                                  background: dev.isOnline
                                    ? 'rgba(34, 197, 94, 0.18)'
                                    : 'rgba(148, 163, 184, 0.16)',
                                  color: dev.isOnline ? '#4ade80' : '#94a3b8',
                                  border: `1px solid ${
                                    dev.isOnline
                                      ? 'rgba(34, 197, 94, 0.35)'
                                      : 'rgba(148, 163, 184, 0.25)'
                                  }`,
                                }}
                              >
                                {dev.isOnline ? '在线运行' : '当前离线'}
                              </span>
                              {assetLabel && (
                                <span
                                  className="pm-mono"
                                  style={{
                                    fontSize: 10,
                                    color: '#93c5fd',
                                    background: 'rgba(30, 58, 138, 0.55)',
                                    padding: '1px 6px',
                                    borderRadius: 4,
                                    maxWidth: '50%',
                                    overflow: 'hidden',
                                    textOverflow: 'ellipsis',
                                    whiteSpace: 'nowrap',
                                  }}
                                >
                                  {assetLabel}
                                </span>
                              )}
                            </div>

                            <div
                              style={{
                                marginTop: 8,
                                fontWeight: 700,
                                fontSize: wallSize === 'compact' ? 13 : 14.5,
                                color: '#f8fafc',
                                whiteSpace: 'nowrap',
                                overflow: 'hidden',
                                textOverflow: 'ellipsis',
                              }}
                            >
                              {dev.name || `设备 #${dev.id}`}
                            </div>
                            <div
                              style={{
                                fontSize: 11,
                                color: '#94a3b8',
                                whiteSpace: 'nowrap',
                                overflow: 'hidden',
                                textOverflow: 'ellipsis',
                              }}
                            >
                              <AndroidOutlined style={{ color: '#38bdf8', marginRight: 4 }} />
                              {modelLabel}
                              {dev.groupName ? ` · ${dev.groupName}` : ''}
                            </div>
                            <div style={{ marginTop: 4 }}>
                              <OsBadge
                                size="xs"
                                theme="dark"
                                osName={dev.osName}
                                osVersion={dev.osVersion}
                                osBuild={dev.osBuild}
                                androidVersion={dev.androidVersion}
                                sdkInt={dev.sdkInt}
                              />
                            </div>
                          </div>

                          {/* 中部核心公网出口 IP 卡片 */}
                          <div
                            style={{
                              background: 'rgba(30, 41, 59, 0.68)',
                              border: '1px solid rgba(56, 189, 248, 0.22)',
                              borderRadius: 11,
                              padding: wallSize === 'compact' ? '7px 8px' : '9px 10px',
                              margin: '6px 0',
                            }}
                          >
                            <div
                              style={{
                                fontSize: 10,
                                color: '#7dd3fc',
                                display: 'flex',
                                justifyContent: 'space-between',
                              }}
                            >
                              <span>
                                <GlobalOutlined style={{ marginRight: 4 }} />
                                4G/5G 出口 IP
                              </span>
                              {dev.cellularReady && <span style={{ color: '#34d399' }}>蜂窝就绪</span>}
                            </div>
                            <div
                              className="pm-mono"
                              style={{
                                fontSize: wallSize === 'compact' ? 12 : 13,
                                fontWeight: 600,
                                color: '#f8fafc',
                                marginTop: 3,
                                wordBreak: 'break-all',
                              }}
                            >
                              {dev.publicIp || '待上报公网 IP'}
                            </div>
                            <div
                              style={{
                                fontSize: 10.5,
                                color: '#94a3b8',
                                marginTop: 2,
                                whiteSpace: 'nowrap',
                                overflow: 'hidden',
                                textOverflow: 'ellipsis',
                              }}
                            >
                              {[dev.publicIpLocation, dev.publicIpIsp || dev.carrier]
                                .filter(Boolean)
                                .join(' · ') || '离线 GeoIP / 纯真库待解析'}
                            </div>
                          </div>

                          {/* 2x2 状态微指标网格 */}
                          <div
                            style={{
                              display: 'grid',
                              gridTemplateColumns: '1fr 1fr',
                              gap: 5,
                              fontSize: 10.5,
                            }}
                          >
                            <div
                              style={{
                                minWidth: 0,
                                background: 'rgba(15, 23, 42, 0.58)',
                                border: '1px solid rgba(148, 163, 184, 0.14)',
                                borderRadius: 8,
                                padding: '5px 7px',
                              }}
                            >
                              <div style={{ color: '#64748b', fontSize: 9.5 }}>SOCKS5 端口</div>
                              <div
                                className="pm-mono"
                                style={{
                                  color: '#e2e8f0',
                                  fontWeight: 600,
                                  overflow: 'hidden',
                                  textOverflow: 'ellipsis',
                                  whiteSpace: 'nowrap',
                                }}
                              >
                                {dev.proxyPort ? `:${dev.proxyPort}` : '统一 :1080'}
                              </div>
                            </div>
                            <div
                              style={{
                                minWidth: 0,
                                background: 'rgba(15, 23, 42, 0.58)',
                                border: '1px solid rgba(148, 163, 184, 0.14)',
                                borderRadius: 8,
                                padding: '5px 7px',
                              }}
                            >
                              <div style={{ color: '#64748b', fontSize: 9.5 }}>电量 / 温度</div>
                              <div
                                style={{
                                  color: '#e2e8f0',
                                  fontWeight: 600,
                                  overflow: 'hidden',
                                  textOverflow: 'ellipsis',
                                  whiteSpace: 'nowrap',
                                }}
                              >
                                {dev.batteryLevel != null ? `${dev.batteryLevel}%` : '-'}
                                {dev.batteryTemp ? ` · ${dev.batteryTemp.toFixed(0)}°C` : ''}
                              </div>
                            </div>
                            <div
                              style={{
                                minWidth: 0,
                                background: 'rgba(15, 23, 42, 0.58)',
                                border: '1px solid rgba(148, 163, 184, 0.14)',
                                borderRadius: 8,
                                padding: '5px 7px',
                              }}
                            >
                              <div style={{ color: '#64748b', fontSize: 9.5 }}>远控就绪</div>
                              <div
                                style={{
                                  color: '#cbd5e1',
                                  overflow: 'hidden',
                                  textOverflow: 'ellipsis',
                                  whiteSpace: 'nowrap',
                                }}
                              >
                                {dev.accessibilityEnabled
                                  ? '无障碍已开'
                                  : dev.adbdListening
                                  ? 'WebADB'
                                  : '基础心跳'}
                              </div>
                            </div>
                            <div
                              style={{
                                minWidth: 0,
                                background: 'rgba(15, 23, 42, 0.58)',
                                border: '1px solid rgba(148, 163, 184, 0.14)',
                                borderRadius: 8,
                                padding: '5px 7px',
                              }}
                            >
                              <div style={{ color: '#64748b', fontSize: 9.5 }}>Agent 版本</div>
                              <div
                                className="pm-mono"
                                style={{
                                  color: '#cbd5e1',
                                  overflow: 'hidden',
                                  textOverflow: 'ellipsis',
                                  whiteSpace: 'nowrap',
                                }}
                              >
                                v{dev.agentVersionName || '2.0.0'}
                              </div>
                            </div>
                          </div>

                          <div
                            style={{
                              textAlign: 'center',
                              fontSize: 10,
                              color: '#64748b',
                              marginTop: 2,
                              overflow: 'hidden',
                              textOverflow: 'ellipsis',
                              whiteSpace: 'nowrap',
                            }}
                          >
                            {dev.isOnline ? (
                              <span>
                                <WifiOutlined style={{ marginRight: 4, color: '#38bdf8' }} />
                                最近心跳 {formatRelativeTime(dev.lastHeartbeatAt)}
                              </span>
                            ) : (
                              <span>
                                <SafetyCertificateOutlined style={{ marginRight: 4 }} />
                                最近心跳 {formatRelativeTime(dev.lastHeartbeatAt)}
                              </span>
                            )}
                          </div>
                        </div>
                      )}

                      {/* 常驻底部轻量操作栏（兼顾桌面端与平板/触屏零悬停点击，不遮挡手机画面） */}
                      <div
                        style={{
                          display: 'flex',
                          alignItems: 'center',
                          justifyContent: 'space-around',
                          gap: 2,
                          padding: wallSize === 'compact' ? '3px 4px 2px' : '4px 6px 3px',
                          background: 'rgba(15, 23, 42, 0.92)',
                          borderTop: '1px solid rgba(148, 163, 184, 0.16)',
                          flexShrink: 0,
                          zIndex: 4,
                        }}
                      >
                        {access.canRemoteControl && (
                          <Tooltip title="远程控制台">
                            <Button
                              type="text"
                              size="small"
                              aria-label="远程控制台"
                              icon={<DesktopOutlined style={{ color: '#38bdf8', fontSize: 13 }} />}
                              style={{ padding: '0 6px', height: 22, minWidth: 26 }}
                              onClick={(e) => {
                                e.stopPropagation();
                                openRemote(dev.id);
                              }}
                            />
                          </Tooltip>
                        )}
                        <Tooltip title="设备详情">
                          <Button
                            type="text"
                            size="small"
                            aria-label="设备详情"
                            icon={<EyeOutlined style={{ color: '#e2e8f0', fontSize: 13 }} />}
                            style={{ padding: '0 6px', height: 22, minWidth: 26 }}
                            onClick={(e) => {
                              e.stopPropagation();
                              openDetail(dev.id);
                            }}
                          />
                        </Tooltip>
                        <Tooltip title="即时抓拍">
                          <Button
                            type="text"
                            size="small"
                            aria-label="即时抓拍"
                            loading={capturingId === dev.id}
                            icon={<CameraOutlined style={{ color: '#cbd5e1', fontSize: 13 }} />}
                            style={{ padding: '0 6px', height: 22, minWidth: 26 }}
                            onClick={(e) => {
                              e.stopPropagation();
                              handleCaptureSingle(dev);
                            }}
                          />
                        </Tooltip>
                        <Tooltip title="响铃找机">
                          <Button
                            type="text"
                            size="small"
                            aria-label="响铃找机"
                            icon={<BellOutlined style={{ color: '#fbbf24', fontSize: 13 }} />}
                            style={{ padding: '0 6px', height: 22, minWidth: 26 }}
                            onClick={(e) => {
                              e.stopPropagation();
                              handleRing(dev);
                            }}
                          />
                        </Tooltip>
                      </div>

                      {/* 底部全面屏手势横条 */}
                      <div className="pm-phone-homebar" />
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </Spin>
      </div>

      {workspaceModals}
    </PageContainer>
  );
};

export default DeviceWallPage;
