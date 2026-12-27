import {
  CheckCircleFilled,
  CloseCircleFilled,
  CopyOutlined,
  ExclamationCircleFilled,
  GlobalOutlined,
  LoadingOutlined,
  MinusCircleOutlined,
  SafetyCertificateOutlined,
  ThunderboltOutlined,
} from '@ant-design/icons';
import {
  Alert,
  Button,
  Col,
  Divider,
  Input,
  Radio,
  Row,
  Space,
  Steps,
  Tag,
  Typography,
} from 'antd';
import React, { useCallback, useEffect, useRef, useState } from 'react';
import AdaptiveDescriptions from '@/components/Layout/AdaptiveDescriptions';
import WorkspaceModal from '@/components/Layout/WorkspaceModal';
import { testDeviceProxy } from '@/services/proxy';
import { copyText, formatBytes } from '@/utils/format';
import { buildPortConnectionStrings, hasAllocatedPort } from './proxyHelpers';

export interface ProxyTestModalProps {
  open: boolean;
  record: API.DeviceProxyPort | null;
  host: string;
  policy?: API.DedicatedProxyPolicy | null;
  onClose: () => void;
  onTested?: () => void;
}

const TARGET_PRESETS: { label: string; value: string }[] = [
  { label: '仅测4G公网出口', value: '' },
  { label: 'https://www.baidu.com', value: 'https://www.baidu.com' },
  { label: 'https://www.qq.com', value: 'https://www.qq.com' },
  { label: 'https://www.google.com', value: 'https://www.google.com' },
];

const DEFAULT_PENDING_STEPS: API.ProxyDiagnosticStep[] = [
  {
    key: 'local_port',
    title: '本地专属端口监听与协议鉴权握手',
    status: 'pending',
    durationMs: 0,
    detail: '正在拨测本地专属端口并执行协议鉴权握手...',
  },
  {
    key: 'tunnel',
    title: 'PM-Tunnel 反向隧道会话与建流检查',
    status: 'pending',
    durationMs: 0,
    detail: '等待建立 Smux v2 0x01 代理转发流...',
  },
  {
    key: 'cellular_exit',
    title: '手机 4G/5G 蜂窝网卡绑定与公网出口探测',
    status: 'pending',
    durationMs: 0,
    detail: '等待手机蜂窝网卡解析域名并探测真实公网出口 IP...',
  },
  {
    key: 'target_url',
    title: '防泄漏校验与目标网址连通性验证',
    status: 'pending',
    durationMs: 0,
    detail: '等待比对服务端公网 IP 与校验目标网址响应...',
  },
];

function renderStepIcon(status: string, testing: boolean) {
  if (testing && status === 'pending') {
    return <LoadingOutlined style={{ color: '#1677ff' }} />;
  }
  switch (status) {
    case 'ok':
      return <CheckCircleFilled style={{ color: '#16a34a' }} />;
    case 'warning':
      return <ExclamationCircleFilled style={{ color: '#d97706' }} />;
    case 'failed':
      return <CloseCircleFilled style={{ color: '#dc2626' }} />;
    default:
      return <MinusCircleOutlined style={{ color: '#94a3b8' }} />;
  }
}

function renderStepTag(status: string) {
  switch (status) {
    case 'ok':
      return <Tag color="success">通过</Tag>;
    case 'warning':
      return <Tag color="warning">告警</Tag>;
    case 'failed':
      return <Tag color="error">失败</Tag>;
    case 'skipped':
      return <Tag color="default">跳过</Tag>;
    default:
      return <Tag color="processing">检测中</Tag>;
  }
}

const ProxyTestModal: React.FC<ProxyTestModalProps> = ({
  open,
  record,
  host,
  policy,
  onClose,
  onTested,
}) => {
  const [protocol, setProtocol] = useState<'socks5' | 'http'>('socks5');
  const [targetUrl, setTargetUrl] = useState<string>('');
  const [testing, setTesting] = useState(false);
  const [result, setResult] = useState<API.ProxyTestResult | null>(null);
  const reqSeqRef = useRef(0);

  const runTest = useCallback(
    async (nextProto: 'socks5' | 'http', nextTarget: string) => {
      if (!record?.deviceId) return;
      const seq = ++reqSeqRef.current;
      setTesting(true);
      try {
        const res = await testDeviceProxy(record.deviceId, {
          protocol: nextProto,
          networkPolicy: record.networkPolicy || policy?.defaultNetPolicy || 'cellular_strict',
          targetUrl: nextTarget.trim() || undefined,
        });
        if (seq !== reqSeqRef.current) return;
        setResult(res);
        onTested?.();
      } catch (err: any) {
        if (seq !== reqSeqRef.current) return;
        setResult({
          success: false,
          deviceId: record.deviceId,
          protocol: nextProto,
          targetUrl: nextTarget.trim() || undefined,
          error: err?.message || '实测请求失败',
        });
      } finally {
        if (seq === reqSeqRef.current) {
          setTesting(false);
        }
      }
    },
    [record, policy, onTested],
  );

  useEffect(() => {
    if (open && record?.deviceId) {
      setProtocol('socks5');
      setTargetUrl('');
      setResult(null);
      runTest('socks5', '');
    } else if (!open) {
      reqSeqRef.current += 1;
      setTesting(false);
    }
  }, [open, record?.deviceId]); // eslint-disable-line react-hooks/exhaustive-deps

  const stepsToRender: API.ProxyDiagnosticStep[] = (() => {
    if (result?.steps && result.steps.length > 0) {
      return result.steps;
    }
    if (testing) {
      return DEFAULT_PENDING_STEPS;
    }
    if (result) {
      return [
        {
          key: 'local_port',
          title: '本地专属端口监听与协议鉴权握手',
          status: result.listening === false ? 'warning' : result.success ? 'ok' : 'failed',
          durationMs: 0,
          detail:
            result.listening === false
              ? '专属端口未处于监听状态'
              : `使用 ${(result.protocol || protocol).toUpperCase()} 协议发起检测`,
        },
        {
          key: 'cellular_exit',
          title: '手机 4G/5G 蜂窝网卡出网探测',
          status: result.success ? 'ok' : 'failed',
          durationMs: result.latencyMs || 0,
          detail: result.success
            ? `成功获取蜂窝公网出口 IP: ${result.exitIp || '-'}`
            : result.error || '探测失败',
        },
      ];
    }
    return DEFAULT_PENDING_STEPS;
  })();

  const hasPort = hasAllocatedPort(record);
  const connStrings =
    record && hasPort ? buildPortConnectionStrings(host, record, policy) : null;

  return (
    <WorkspaceModal
      title={
        <Space wrap>
          <ThunderboltOutlined style={{ color: '#1677ff' }} />
          <span>
            4G 代理四步全链路实测与诊断 — {record?.deviceName || `设备 #${record?.deviceId ?? ''}`}
          </span>
          {hasPort && (
            <Tag color={record?.listening ? 'green' : 'default'} className="pm-mono">
              :{record?.port}
            </Tag>
          )}
        </Space>
      }
      open={open}
      onCancel={onClose}
      footer={[
        <Button key="close" onClick={onClose}>
          关闭
        </Button>,
      ]}
      defaultWidth="min(940px, 94vw)"
      allowFullscreen
    >
      <div
        style={{
          background: '#f8fafc',
          border: '1px solid #e2e8f0',
          borderRadius: 8,
          padding: 12,
          marginBottom: 16,
        }}
      >
        <Row gutter={[12, 10]} align="middle">
          <Col xs={24} lg={10}>
            <Radio.Group
              value={protocol}
              optionType="button"
              buttonStyle="solid"
              disabled={testing}
              onChange={(e) => {
                const next = e.target.value as 'socks5' | 'http';
                setProtocol(next);
                runTest(next, targetUrl);
              }}
            >
              <Radio.Button value="socks5">SOCKS5 协议</Radio.Button>
              <Radio.Button value="http">HTTP/HTTPS 代理协议</Radio.Button>
            </Radio.Group>
          </Col>
          <Col xs={24} lg={14}>
            <Space.Compact style={{ width: '100%' }}>
              <Input
                allowClear
                value={targetUrl}
                onChange={(e) => setTargetUrl(e.target.value)}
                onPressEnter={() => runTest(protocol, targetUrl)}
                placeholder="可选：输入 http(s):// 目标业务网址测试连通性（留空仅测4G出口）"
              />
              <Button
                type="primary"
                icon={<ThunderboltOutlined />}
                loading={testing}
                onClick={() => runTest(protocol, targetUrl)}
              >
                重新实测
              </Button>
            </Space.Compact>
          </Col>
          <Col span={24}>
            <Space size={6} wrap>
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                快捷测试目标：
              </Typography.Text>
              {TARGET_PRESETS.map((preset) => {
                const active = targetUrl.trim() === preset.value;
                return (
                  <Tag
                    key={preset.label}
                    color={active ? 'blue' : 'default'}
                    style={{ cursor: testing ? 'not-allowed' : 'pointer', marginInlineEnd: 0 }}
                    onClick={() => {
                      if (testing) return;
                      setTargetUrl(preset.value);
                      runTest(protocol, preset.value);
                    }}
                  >
                    {preset.label}
                  </Tag>
                );
              })}
            </Space>
          </Col>
        </Row>
      </div>

      {result && !result.success && (
        <Alert
          type="error"
          showIcon
          style={{ marginBottom: 16 }}
          message={
            <span>
              全链路代理实测未通过
              {result.errorCode ? (
                <Tag color="red" style={{ marginLeft: 8 }} className="pm-mono">
                  {result.errorCode}
                </Tag>
              ) : null}
            </span>
          }
          description={result.error || '请根据下方四步诊断定位异常环节（如手机移动数据未开启或专属端口已停用）'}
        />
      )}

      {result && result.success && (
        <div
          style={{
            background: '#f0fdf4',
            border: '1px solid #bbf7d0',
            borderRadius: 8,
            padding: 14,
            marginBottom: 16,
          }}
        >
          <Space align="center" wrap style={{ marginBottom: 10 }}>
            <GlobalOutlined style={{ color: '#16a34a', fontSize: 18 }} />
            <span style={{ fontWeight: 600, fontSize: 15, color: '#15803d' }}>
              真实 4G/5G 出口公网 IP：
            </span>
            <Tag color="green" className="pm-mono" style={{ fontSize: 15, padding: '2px 10px' }}>
              {result.exitIp || '-'}
            </Tag>
            {result.latencyMs != null && (
              <Tag color={result.latencyMs < 300 ? 'green' : 'blue'}>{result.latencyMs} ms</Tag>
            )}
            {result.ipIsolated ? (
              <Tag color="success" icon={<SafetyCertificateOutlined />}>
                ✅ 已确认走手机 4G 独立出口（未泄漏服务端 IP
                {result.serverPublicIp ? ` ${result.serverPublicIp}` : ''}）
              </Tag>
            ) : result.serverPublicIp && result.exitIp === result.serverPublicIp ? (
              <Tag color="error">
                ⚠️ 警告：出口 IP 与服务端公网 IP ({result.serverPublicIp}) 一致，请检查严格蜂窝策略
              </Tag>
            ) : (
              <Tag color="processing">ℹ️ 已通过手机蜂窝通道出网</Tag>
            )}
          </Space>

          <AdaptiveDescriptions
            size="small"
            maxColumns={3}
            twoColMinWidth={560}
            threeColMinWidth={760}
          >
            <AdaptiveDescriptions.Item label="运营商 / ISP">
              <b>{result.isp || record?.carrier || '-'}</b>
            </AdaptiveDescriptions.Item>
            <AdaptiveDescriptions.Item label="地理归属">
              <b>{result.location || '-'}</b>
            </AdaptiveDescriptions.Item>
            <AdaptiveDescriptions.Item label="实测协议">
              <Tag color="blue">{(result.protocol || protocol).toUpperCase()}</Tag>
            </AdaptiveDescriptions.Item>
            {result.targetUrl ? (
              <AdaptiveDescriptions.Item label="目标网址响应" span={3}>
                <Space size={8} wrap>
                  <span className="pm-mono">{result.targetUrl}</span>
                  {result.targetStatus ? (
                    <Tag
                      color={
                        result.targetStatus >= 200 && result.targetStatus < 400
                          ? 'success'
                          : 'warning'
                      }
                    >
                      HTTP {result.targetStatus}
                    </Tag>
                  ) : null}
                  {result.targetLatencyMs != null && (
                    <Tag color="blue">耗时 {result.targetLatencyMs} ms</Tag>
                  )}
                  {result.targetBytes != null && result.targetBytes > 0 && (
                    <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                      读取 {formatBytes(result.targetBytes)}
                    </Typography.Text>
                  )}
                  {result.targetError && (
                    <Typography.Text type="danger" style={{ fontSize: 12 }}>
                      {result.targetError}
                    </Typography.Text>
                  )}
                </Space>
              </AdaptiveDescriptions.Item>
            ) : null}
          </AdaptiveDescriptions>
        </div>
      )}

      <div style={{ marginBottom: 12 }}>
        <Typography.Text strong style={{ display: 'block', marginBottom: 10 }}>
          四步全链路诊断明细
        </Typography.Text>
        <Steps
          direction="vertical"
          size="small"
          items={stepsToRender.map((step) => ({
            key: step.key,
            icon: renderStepIcon(step.status, testing),
            title: (
              <Space size={8} wrap>
                <span style={{ fontWeight: 600 }}>{step.title}</span>
                {renderStepTag(step.status)}
                {step.durationMs > 0 || step.status === 'ok' ? (
                  <Typography.Text type="secondary" style={{ fontSize: 12 }} className="pm-mono">
                    {step.durationMs} ms
                  </Typography.Text>
                ) : null}
              </Space>
            ),
            description: (
              <div style={{ color: step.status === 'failed' ? '#dc2626' : '#475569', fontSize: 13 }}>
                {step.detail}
              </div>
            ),
          }))}
        />
      </div>

      {connStrings && (
        <>
          <Divider style={{ margin: '12px 0' }} />
          <div
            style={{
              background: '#f8fafc',
              borderRadius: 8,
              padding: '10px 12px',
              fontSize: 12,
            }}
          >
            <div style={{ fontWeight: 600, marginBottom: 8, color: '#334155' }}>
              即拿即用代理配置（同端口同时支持 SOCKS5 与 HTTP/HTTPS）：
            </div>
            <Space direction="vertical" size={6} style={{ width: '100%' }}>
              <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8, flexWrap: 'wrap' }}>
                <Space size={6} wrap>
                  <Tag color="cyan" style={{ marginInlineEnd: 0 }}>免密直连 IP:端口</Tag>
                  <Typography.Text code>{connStrings.hostPort}</Typography.Text>
                </Space>
                <Button
                  size="small"
                  icon={<CopyOutlined />}
                  onClick={() => copyText(connStrings.hostPort, '已复制 IP:端口')}
                >
                  复制 IP:端口
                </Button>
              </div>
              <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8, flexWrap: 'wrap' }}>
                <Space size={6} wrap>
                  <Tag color="blue" style={{ marginInlineEnd: 0 }}>SOCKS5</Tag>
                  <Typography.Text code style={{ wordBreak: 'break-all' }}>
                    {connStrings.socks5Uri}
                  </Typography.Text>
                </Space>
                <Button
                  size="small"
                  icon={<CopyOutlined />}
                  onClick={() => copyText(connStrings.socks5Uri, '已复制 SOCKS5 连接串')}
                >
                  复制 SOCKS5
                </Button>
              </div>
              <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8, flexWrap: 'wrap' }}>
                <Space size={6} wrap>
                  <Tag color="geekblue" style={{ marginInlineEnd: 0 }}>HTTP</Tag>
                  <Typography.Text code style={{ wordBreak: 'break-all' }}>
                    {connStrings.httpUri}
                  </Typography.Text>
                </Space>
                <Button
                  size="small"
                  icon={<CopyOutlined />}
                  onClick={() => copyText(connStrings.httpUri, '已复制 HTTP 代理连接串')}
                >
                  复制 HTTP
                </Button>
              </div>
              <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8, flexWrap: 'wrap' }}>
                <Space size={6} wrap>
                  <Tag style={{ marginInlineEnd: 0 }}>curl</Tag>
                  <Typography.Text code style={{ wordBreak: 'break-all' }}>
                    {connStrings.curlCommand}
                  </Typography.Text>
                </Space>
                <Button
                  size="small"
                  icon={<CopyOutlined />}
                  onClick={() => copyText(connStrings.curlCommand, '已复制 curl 实测命令')}
                >
                  复制 curl
                </Button>
              </div>
            </Space>
          </div>
        </>
      )}
    </WorkspaceModal>
  );
};

export default ProxyTestModal;
