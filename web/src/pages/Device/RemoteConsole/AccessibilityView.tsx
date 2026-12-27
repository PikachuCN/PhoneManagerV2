import {
  ApartmentOutlined,
  AppstoreOutlined,
  BellOutlined,
  DisconnectOutlined,
  HomeOutlined,
  LockOutlined,
  PlayCircleOutlined,
  ReloadOutlined,
  RollbackOutlined,
  SendOutlined,
  SettingOutlined,
  WifiOutlined,
} from '@ant-design/icons';
import {
  Alert,
  Badge,
  Button,
  Empty,
  Input,
  Select,
  Space,
  Switch,
  Tag,
  Tooltip,
  Tree,
  Typography,
  message,
} from 'antd';
import type { DataNode } from 'antd/es/tree';
import React, { useCallback, useEffect, useRef, useState } from 'react';
import { useResponsiveLayout } from '@/hooks/useResponsiveLayout';
import { buildWsUrl } from '@/services/api';

interface Props {
  deviceId: number | string;
}

export interface UiNode {
  id?: string;
  viewId?: string;
  className?: string;
  text?: string;
  contentDesc?: string;
  clickable?: boolean;
  editable?: boolean;
  bounds?: [number, number, number, number] | { left: number; top: number; right: number; bottom: number };
  children?: UiNode[];
}

function normalizeBounds(b: UiNode['bounds']): [number, number, number, number] | null {
  if (!b) return null;
  if (Array.isArray(b) && b.length === 4) return b;
  if (typeof b === 'object' && 'left' in b) {
    return [b.left, b.top, b.right, b.bottom];
  }
  return null;
}

const AccessibilityView: React.FC<Props> = ({ deviceId }) => {
  const { isNarrowScreen } = useResponsiveLayout();
  const wsRef = useRef<WebSocket | null>(null);
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const imgRef = useRef<HTMLImageElement | null>(null);
  const dragStartRef = useRef<{ x: number; y: number; time: number } | null>(null);

  const [connected, setConnected] = useState(false);
  const [connecting, setConnecting] = useState(false);
  const [err, setErr] = useState('');
  const [fpsSetting, setFpsSetting] = useState(4);
  const [qualitySetting, setQualitySetting] = useState(65);
  const [actualFps, setActualFps] = useState(0);
  const frameCountRef = useRef(0);

  const [screenSize, setScreenSize] = useState({ w: 1080, h: 2400 });
  const [uiTree, setUiTree] = useState<UiNode | null>(null);
  const [selectedNode, setSelectedNode] = useState<UiNode | null>(null);
  const [showOverlay, setShowOverlay] = useState(true);
  const [inputText, setInputText] = useState('');

  const drawCanvas = useCallback(
    (highlight?: UiNode | null) => {
      const canvas = canvasRef.current;
      if (!canvas) return;
      const ctx = canvas.getContext('2d');
      if (!ctx) return;

      if (imgRef.current) {
        if (canvas.width !== imgRef.current.naturalWidth || canvas.height !== imgRef.current.naturalHeight) {
          canvas.width = imgRef.current.naturalWidth || screenSize.w;
          canvas.height = imgRef.current.naturalHeight || screenSize.h;
        }
        ctx.clearRect(0, 0, canvas.width, canvas.height);
        ctx.drawImage(imgRef.current, 0, 0, canvas.width, canvas.height);
      }

      const target = highlight !== undefined ? highlight : selectedNode;
      if (showOverlay && target) {
        const b = normalizeBounds(target.bounds);
        if (b && screenSize.w > 0 && screenSize.h > 0) {
          const sx = canvas.width / screenSize.w;
          const sy = canvas.height / screenSize.h;
          ctx.save();
          ctx.strokeStyle = '#ef4444';
          ctx.lineWidth = Math.max(2, canvas.width / 220);
          ctx.fillStyle = 'rgba(239, 68, 68, 0.16)';
          const rx = b[0] * sx;
          const ry = b[1] * sy;
          const rw = (b[2] - b[0]) * sx;
          const rh = (b[3] - b[1]) * sy;
          ctx.fillRect(rx, ry, rw, rh);
          ctx.strokeRect(rx, ry, rw, rh);
          ctx.restore();
        }
      }
    },
    [selectedNode, showOverlay, screenSize],
  );

  useEffect(() => {
    drawCanvas(selectedNode);
  }, [selectedNode, showOverlay, drawCanvas]);

  const sendAction = useCallback((cmd: Record<string, any>) => {
    const ws = wsRef.current;
    if (!ws || ws.readyState !== WebSocket.OPEN) {
      message.warning('无障碍远控会话未连接');
      return;
    }
    ws.send(JSON.stringify(cmd));
  }, []);

  const disconnect = useCallback(() => {
    if (wsRef.current) {
      try {
        wsRef.current.close();
      } catch {}
      wsRef.current = null;
    }
    setConnected(false);
    setConnecting(false);
  }, []);

  const connect = useCallback(() => {
    disconnect();
    setConnecting(true);
    setErr('');

    const url = buildWsUrl(`/api/v1/devices/${deviceId}/accessibility/ws`, {
      fps: fpsSetting,
      quality: qualitySetting,
    });
    const ws = new WebSocket(url);
    ws.binaryType = 'arraybuffer';
    wsRef.current = ws;

    ws.onopen = () => {
      setConnected(true);
      setConnecting(false);
      ws.send(
        JSON.stringify({
          type: 'acc_session_start',
          payload: { fps: fpsSetting, quality: qualitySetting, maxWidth: 720 },
        }),
      );
    };

    ws.onmessage = (ev) => {
      if (ev.data instanceof ArrayBuffer) {
        // 原始二进制 WebP / JPEG 帧
        const blob = new Blob([ev.data], { type: 'image/webp' });
        const objUrl = URL.createObjectURL(blob);
        const img = new Image();
        img.onload = () => {
          imgRef.current = img;
          frameCountRef.current += 1;
          drawCanvas();
          URL.revokeObjectURL(objUrl);
        };
        img.src = objUrl;
        return;
      }

      if (typeof ev.data === 'string') {
        try {
          const msg = JSON.parse(ev.data);
          const msgType = msg.type || msg.event;
          if (msgType === 'acc_frame' || msgType === 'frame') {
            const payload = msg.payload ?? msg;
            if (payload.screenWidth && payload.screenHeight) {
              setScreenSize({ w: payload.screenWidth, h: payload.screenHeight });
            } else if (payload.width && payload.height) {
              setScreenSize({ w: payload.width, h: payload.height });
            }
            const b64 = payload.data || payload.image || payload.frame;
            if (b64) {
              const mime = payload.mime || 'image/webp';
              const img = new Image();
              img.onload = () => {
                imgRef.current = img;
                frameCountRef.current += 1;
                drawCanvas();
              };
              img.src = b64.startsWith('data:') ? b64 : `data:${mime};base64,${b64}`;
            }
          } else if (msgType === 'acc_tree' || msgType === 'tree') {
            const payload = msg.payload ?? msg;
            if (Array.isArray(payload.nodes)) {
              setUiTree({
                id: 'root',
                className: 'ScreenRoot',
                text: `界面根节点 (${payload.nodes.length})`,
                children: payload.nodes,
              });
            } else {
              setUiTree(payload.root || payload.tree || payload);
            }
            if (payload.width && payload.height) {
              setScreenSize({ w: payload.width, h: payload.height });
            }
          } else if (msgType === 'acc_state') {
            const payload = msg.payload ?? msg;
            if (payload.streaming === false && payload.message) {
              setErr(payload.message);
            }
          } else if (msgType === 'error') {
            setErr(msg.message || msg.error || '远控会话异常');
          }
        } catch {}
      }
    };

    ws.onerror = () => {
      setErr('无障碍 WebSocket 连接异常，请确认设备在线且已开启无障碍服务');
      setConnecting(false);
    };

    ws.onclose = (ev) => {
      setConnected(false);
      setConnecting(false);
      if (ev.code !== 1000 && ev.reason) {
        setErr(ev.reason);
      }
    };
  }, [deviceId, disconnect, drawCanvas, fpsSetting, qualitySetting]);

  useEffect(() => {
    return () => disconnect();
  }, [disconnect]);

  useEffect(() => {
    if (!connected) return;
    const t = window.setInterval(() => {
      setActualFps(frameCountRef.current);
      frameCountRef.current = 0;
    }, 1000);
    return () => window.clearInterval(t);
  }, [connected]);

  const toDeviceCoords = (e: React.MouseEvent<HTMLCanvasElement>) => {
    const canvas = canvasRef.current;
    if (!canvas) return null;
    const rect = canvas.getBoundingClientRect();
    if (!rect.width || !rect.height) return null;
    return {
      x: Math.round(((e.clientX - rect.left) / rect.width) * screenSize.w),
      y: Math.round(((e.clientY - rect.top) / rect.height) * screenSize.h),
    };
  };

  const handleMouseDown = (e: React.MouseEvent<HTMLCanvasElement>) => {
    if (e.button !== 0 || !connected) return;
    const pt = toDeviceCoords(e);
    if (!pt) return;
    dragStartRef.current = { ...pt, time: Date.now() };
  };

  const handleMouseUp = (e: React.MouseEvent<HTMLCanvasElement>) => {
    const start = dragStartRef.current;
    dragStartRef.current = null;
    if (!start || !connected) return;
    const end = toDeviceCoords(e);
    if (!end) return;

    const dx = Math.abs(end.x - start.x);
    const dy = Math.abs(end.y - start.y);
    const duration = Math.max(80, Math.min(2000, Date.now() - start.time));

    if (dx < 16 && dy < 16) {
      if (duration >= 550) {
        sendAction({ type: 'acc_cmd', payload: { action: 'long_press', x: end.x, y: end.y, durationMs: duration } });
      } else {
        sendAction({ type: 'acc_cmd', payload: { action: 'tap', x: end.x, y: end.y } });
      }
    } else {
      sendAction({
        type: 'acc_cmd',
        payload: {
          action: 'swipe',
          x: start.x,
          y: start.y,
          x2: end.x,
          y2: end.y,
          durationMs: Math.max(150, Math.min(800, duration)),
        },
      });
    }
  };

  const nodeMapRef = useRef<Map<string, UiNode>>(new Map());
  const buildTreeData = (root: UiNode | null): DataNode[] => {
    nodeMapRef.current.clear();
    if (!root) return [];
    let counter = 0;
    const convert = (node: UiNode): DataNode => {
      const key = `n_${counter++}`;
      nodeMapRef.current.set(key, node);
      const shortClass = (node.className || 'View').split('.').pop();
      const label = node.text || node.contentDesc || node.viewId || shortClass;
      return {
        key,
        title: (
          <Space size={4} style={{ fontSize: 12 }}>
            <span style={{ color: '#0284c7' }}>{shortClass}</span>
            {label && label !== shortClass && (
              <Typography.Text ellipsis style={{ maxWidth: 180 }}>
                “{label}”
              </Typography.Text>
            )}
            {node.clickable && <Tag color="green" style={{ fontSize: 10, lineHeight: '14px' }}>可点</Tag>}
          </Space>
        ),
        children: (node.children || []).map(convert),
      };
    };
    return [convert(root)];
  };

  const treeData = buildTreeData(uiTree);

  const clickSelectedNode = () => {
    if (!selectedNode) return;
    const b = normalizeBounds(selectedNode.bounds);
    if (!b) return;
    const cx = Math.round((b[0] + b[2]) / 2);
    const cy = Math.round((b[1] + b[3]) / 2);
    sendAction({
      type: 'acc_cmd',
      payload: { action: 'tap', x: cx, y: cy, nodeId: selectedNode.viewId || selectedNode.id },
    });
    message.success(`已点击控件中心 (${cx}, ${cy})`);
  };

  const sendTextInput = () => {
    if (!inputText.trim()) return;
    sendAction({
      type: 'acc_cmd',
      payload: {
        action: 'input_text',
        text: inputText,
        nodeId: selectedNode?.viewId || selectedNode?.id,
      },
    });
    message.success('已向焦点输入框写入文本');
    setInputText('');
  };

  const stageHeight = isNarrowScreen
    ? 'clamp(320px, 50dvh, 480px)'
    : 'clamp(360px, 64dvh, 660px)';

  return (
    <div>
      {err && (
        <Alert
          type="error"
          showIcon
          closable
          style={{ marginBottom: 10 }}
          message="无障碍远控连接提示"
          description={err}
          onClose={() => setErr('')}
        />
      )}

      {/* >=960px 左右双栏一屏同显；<960px 自动上下堆叠 */}
      <div
        style={{
          display: 'flex',
          flexDirection: isNarrowScreen ? 'column' : 'row',
          gap: 12,
          alignItems: 'stretch',
        }}
      >
        {/* 左侧：竖屏手机实时 WebP 交互画布舞台 */}
        <div
          className="pm-remote-stage"
          style={{
            flex: isNarrowScreen ? 'none' : '1 1 44%',
            minWidth: 0,
            height: stageHeight,
            padding: '10px 10px 8px',
            flexDirection: 'column',
            justifyContent: 'space-between',
          }}
        >
          {/* 顶部紧凑状态条 */}
          <div
            style={{
              width: '100%',
              display: 'flex',
              justifyContent: 'space-between',
              alignItems: 'center',
              flexWrap: 'wrap',
              gap: 6,
              minHeight: 22,
            }}
          >
            <Space size={5}>
              <Badge status={connected ? 'success' : connecting ? 'processing' : 'default'} />
              <span style={{ color: '#cbd5e1', fontSize: 11.5 }}>
                {connected ? '无障碍实时画面' : connecting ? '正在建立会话...' : '静默零开销态'}
              </span>
            </Space>
            {connected && (
              <Space size={4} wrap>
                <Tag color="green" style={{ marginInlineEnd: 0, fontSize: 11, lineHeight: '18px' }}>
                  {actualFps} fps
                </Tag>
                <Tag color="blue" style={{ marginInlineEnd: 0, fontSize: 11, lineHeight: '18px' }}>
                  {screenSize.w}×{screenSize.h}
                </Tag>
              </Space>
            )}
          </div>

          {/* 中央实时画布 */}
          <div
            style={{
              flex: 1,
              minHeight: 0,
              width: '100%',
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'center',
              overflow: 'hidden',
              paddingBlock: 4,
            }}
          >
            {!connected ? (
              <div style={{ color: '#94a3b8', textAlign: 'center', padding: '16px 20px' }}>
                <SettingOutlined style={{ fontSize: 32, marginBottom: 10 }} />
                <div style={{ fontSize: 13, color: '#e2e8f0', marginBottom: 6 }}>
                  免 ADB 无障碍看屏与触控（Android 11+ 免弹窗）
                </div>
                <div style={{ fontSize: 11.5, marginBottom: 14 }}>
                  支持左键单击、长按(&gt;0.5s)、拖拽滑动，以及右侧 UI 控件树精准点击
                </div>
                <Button
                  type="primary"
                  icon={<PlayCircleOutlined />}
                  loading={connecting}
                  onClick={connect}
                >
                  连接无障碍远程桌面
                </Button>
              </div>
            ) : (
              <canvas
                ref={canvasRef}
                onMouseDown={handleMouseDown}
                onMouseUp={handleMouseUp}
                onContextMenu={(e) => {
                  e.preventDefault();
                  sendAction({ type: 'acc_cmd', payload: { action: 'global', globalAction: 'back' } });
                }}
                style={{
                  maxWidth: '100%',
                  maxHeight: '100%',
                  objectFit: 'contain',
                  cursor: 'crosshair',
                  borderRadius: 6,
                }}
              />
            )}
          </div>

          <div
            style={{
              width: '100%',
              textAlign: 'center',
              fontSize: 11,
              color: '#94a3b8',
              whiteSpace: 'nowrap',
              overflow: 'hidden',
              textOverflow: 'ellipsis',
            }}
          >
            左键单击 / 长按(&gt;0.5s) / 拖拽滑动 · 右键返回
          </div>
        </div>

        {/* 右侧：操控面板 + UI 控件树工作台 */}
        <div
          style={{
            flex: isNarrowScreen ? 'none' : '1 1 56%',
            minWidth: 0,
            height: isNarrowScreen ? 'auto' : stageHeight,
            display: 'flex',
            flexDirection: 'column',
            gap: 10,
          }}
        >
          {/* 上半区：连接流控 + 物理导航键 + 快捷文本 */}
          <div
            style={{
              border: '1px solid #e2e8f0',
              borderRadius: 10,
              padding: '10px 12px',
              background: '#ffffff',
              flexShrink: 0,
              display: 'flex',
              flexDirection: 'column',
              gap: 8,
            }}
          >
            {/* 会话连接与画质帧率 */}
            <Space wrap size={6} style={{ width: '100%', justifyContent: 'space-between' }}>
              <Space wrap size={6}>
                {!connected ? (
                  <Button
                    size="small"
                    type="primary"
                    icon={<PlayCircleOutlined />}
                    loading={connecting}
                    onClick={connect}
                  >
                    连接会话
                  </Button>
                ) : (
                  <Tooltip title="断开后手机端自动恢复零开销静默态">
                    <Button size="small" danger icon={<DisconnectOutlined />} onClick={disconnect}>
                      断开会话
                    </Button>
                  </Tooltip>
                )}

                <Select
                  size="small"
                  style={{ width: 104 }}
                  value={fpsSetting}
                  onChange={(v) => {
                    setFpsSetting(v);
                    if (connected) {
                      sendAction({
                        type: 'acc_cmd',
                        payload: { action: 'stream_config', fps: v, quality: qualitySetting, maxWidth: 720 },
                      });
                    }
                  }}
                  options={[
                    { label: '2 FPS 省流', value: 2 },
                    { label: '4 FPS 均衡', value: 4 },
                    { label: '8 FPS 流畅', value: 8 },
                    { label: '12 FPS 高刷', value: 12 },
                  ]}
                />

                <Select
                  size="small"
                  style={{ width: 96 }}
                  value={qualitySetting}
                  onChange={(v) => {
                    setQualitySetting(v);
                    if (connected) {
                      sendAction({
                        type: 'acc_cmd',
                        payload: { action: 'stream_config', fps: fpsSetting, quality: v, maxWidth: 720 },
                      });
                    }
                  }}
                  options={[
                    { label: '画质 45%', value: 45 },
                    { label: '画质 65%', value: 65 },
                    { label: '画质 85%', value: 85 },
                  ]}
                />
              </Space>

              <Button
                size="small"
                icon={<WifiOutlined />}
                disabled={!connected}
                onClick={() => {
                  sendAction({ type: 'acc_cmd', payload: { action: 'open_wireless_debug' } });
                  message.info('已通知手机打开「开发者选项 / 无线调试」设置页');
                }}
              >
                无线调试设置
              </Button>
            </Space>

            {/* 物理导航与系统动作键 */}
            <div
              style={{
                display: 'grid',
                gridTemplateColumns: 'repeat(auto-fit, minmax(74px, 1fr))',
                gap: 6,
              }}
            >
              <Button
                size="small"
                icon={<RollbackOutlined />}
                disabled={!connected}
                onClick={() => sendAction({ type: 'acc_cmd', payload: { action: 'global', globalAction: 'back' } })}
              >
                返回
              </Button>
              <Button
                size="small"
                icon={<HomeOutlined />}
                disabled={!connected}
                onClick={() => sendAction({ type: 'acc_cmd', payload: { action: 'global', globalAction: 'home' } })}
              >
                桌面
              </Button>
              <Button
                size="small"
                icon={<AppstoreOutlined />}
                disabled={!connected}
                onClick={() => sendAction({ type: 'acc_cmd', payload: { action: 'global', globalAction: 'recents' } })}
              >
                多任务
              </Button>
              <Button
                size="small"
                icon={<BellOutlined />}
                disabled={!connected}
                onClick={() => sendAction({ type: 'acc_cmd', payload: { action: 'global', globalAction: 'notifications' } })}
              >
                通知
              </Button>
              <Button
                size="small"
                icon={<LockOutlined />}
                disabled={!connected}
                onClick={() => sendAction({ type: 'acc_cmd', payload: { action: 'global', globalAction: 'lock_screen' } })}
              >
                锁屏
              </Button>
            </div>

            {/* 快捷文本输入（支持中文） */}
            <Space.Compact style={{ width: '100%' }}>
              <Input
                size="small"
                placeholder="向当前聚焦的安卓输入框写入文本（支持中文）..."
                value={inputText}
                onChange={(e) => setInputText(e.target.value)}
                onPressEnter={sendTextInput}
                disabled={!connected}
              />
              <Button
                size="small"
                type="primary"
                icon={<SendOutlined />}
                disabled={!connected}
                onClick={sendTextInput}
              >
                发送文本
              </Button>
            </Space.Compact>
          </div>

          {/* 下半区：UI 控件树 Layout Inspector（自适应占满剩余高度） */}
          <div
            style={{
              flex: 1,
              minHeight: isNarrowScreen ? 300 : 0,
              maxHeight: isNarrowScreen ? 420 : undefined,
              border: '1px solid #e2e8f0',
              borderRadius: 10,
              padding: '10px 12px',
              background: '#ffffff',
              display: 'flex',
              flexDirection: 'column',
            }}
          >
            <div
              style={{
                display: 'flex',
                justifyContent: 'space-between',
                alignItems: 'center',
                flexWrap: 'wrap',
                gap: 8,
                marginBottom: 8,
                flexShrink: 0,
              }}
            >
              <Space size={6}>
                <ApartmentOutlined style={{ color: '#1677ff' }} />
                <b style={{ fontSize: 13 }}>UI 控件树 (Layout Inspector)</b>
              </Space>
              <Space size={8}>
                <span style={{ fontSize: 12, color: '#64748b' }}>红框高亮</span>
                <Switch size="small" checked={showOverlay} onChange={setShowOverlay} />
                <Button
                  size="small"
                  type="primary"
                  icon={<ReloadOutlined />}
                  disabled={!connected}
                  onClick={() => sendAction({ type: 'acc_cmd', payload: { action: 'dump_tree' } })}
                >
                  拉取控件树
                </Button>
              </Space>
            </div>

            {selectedNode && (
              <Alert
                type="info"
                style={{ marginBottom: 8, padding: '6px 10px', flexShrink: 0 }}
                message={
                  <div
                    style={{
                      display: 'flex',
                      justifyContent: 'space-between',
                      alignItems: 'center',
                      flexWrap: 'wrap',
                      gap: 6,
                    }}
                  >
                    <span className="pm-mono" style={{ fontSize: 11.5, overflowWrap: 'anywhere' }}>
                      {selectedNode.viewId || selectedNode.className}
                    </span>
                    <Button size="small" type="primary" onClick={clickSelectedNode}>
                      精准点击
                    </Button>
                  </div>
                }
                description={
                  <div style={{ fontSize: 11.5, overflowWrap: 'anywhere' }}>
                    文本: {selectedNode.text || selectedNode.contentDesc || '-'} · 坐标:{' '}
                    {JSON.stringify(normalizeBounds(selectedNode.bounds))}
                  </div>
                }
              />
            )}

            <div
              style={{
                flex: 1,
                minHeight: 0,
                overflow: 'auto',
                borderTop: '1px solid #f1f5f9',
                paddingTop: 6,
              }}
            >
              {treeData.length > 0 ? (
                <Tree
                  showLine
                  defaultExpandAll
                  treeData={treeData}
                  onSelect={(keys) => {
                    const k = keys[0] as string;
                    setSelectedNode(k ? nodeMapRef.current.get(k) || null : null);
                  }}
                />
              ) : (
                <Empty
                  image={Empty.PRESENTED_IMAGE_SIMPLE}
                  style={{ marginBlock: 28 }}
                  description="连接会话后点击「拉取控件树」检视屏幕 UI 节点并精准操作"
                />
              )}
            </div>
          </div>
        </div>
      </div>
    </div>
  );
};

export default AccessibilityView;
