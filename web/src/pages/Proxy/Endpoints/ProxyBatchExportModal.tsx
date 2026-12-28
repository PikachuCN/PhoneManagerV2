import { CopyOutlined, DownloadOutlined } from '@ant-design/icons';
import { Alert, Button, Col, Input, Radio, Row, Select, Space, Tag, Typography } from 'antd';
import React, { useEffect, useMemo, useState } from 'react';
import WorkspaceModal from '@/components/Layout/WorkspaceModal';
import { copyText } from '@/utils/format';
import {
  buildPortConnectionStrings,
  hasAllocatedPort,
  resolvePortCredentials,
} from './proxyHelpers';

export interface ProxyBatchExportModalProps {
  open: boolean;
  onClose: () => void;
  ports: API.DeviceProxyPort[];
  host: string;
  policy?: API.DedicatedProxyPolicy | null;
  selectedDeviceIds?: number[];
}

type ExportScope = 'selected' | 'online_4g' | 'all_enabled';
type ExportProtocol = 'socks5' | 'http';
type ExportAuthFormat = 'no_auth' | 'with_auth';
type ExportTemplate =
  | 'ip_port'
  | 'fingerprint'
  | 'socks5_uri'
  | 'http_uri'
  | 'csv'
  | 'clash_yaml';

function csvEscape(val: string | number | undefined | null): string {
  const s = String(val ?? '');
  if (s.includes(',') || s.includes('"') || s.includes('\n')) {
    return `"${s.replace(/"/g, '""')}"`;
  }
  return s;
}

function yamlEscape(val: string): string {
  return `"${val.replace(/\\/g, '\\\\').replace(/"/g, '\\"')}"`;
}

const ProxyBatchExportModal: React.FC<ProxyBatchExportModalProps> = ({
  open,
  onClose,
  ports,
  host,
  policy,
  selectedDeviceIds,
}) => {
  const selectedIdSet = useMemo(() => {
    const set = new Set<number>();
    (selectedDeviceIds || []).forEach((id) => {
      const n = Number(id);
      if (Number.isInteger(n) && n > 0) set.add(n);
    });
    return set;
  }, [selectedDeviceIds]);
  const hasSelectedDevices = selectedIdSet.size > 0;

  const [scope, setScope] = useState<ExportScope>(() =>
    hasSelectedDevices ? 'selected' : 'online_4g',
  );
  const [protocol, setProtocol] = useState<ExportProtocol>('socks5');
  const [authFormat, setAuthFormat] = useState<ExportAuthFormat>('with_auth');
  const [template, setTemplate] = useState<ExportTemplate>('fingerprint');
  const [customHost, setCustomHost] = useState<string>(host);
  const [isFullscreen, setIsFullscreen] = useState<boolean>(false);

  useEffect(() => {
    if (open) {
      setCustomHost(host);
      setScope(hasSelectedDevices ? 'selected' : 'online_4g');
    }
  }, [open, host, hasSelectedDevices]);

  const selectedMatchedCount = useMemo(() => {
    if (!hasSelectedDevices) return 0;
    return ports.filter(
      (p) => selectedIdSet.has(p.deviceId) && hasAllocatedPort(p) && p.enabled,
    ).length;
  }, [ports, hasSelectedDevices, selectedIdSet]);

  const matchedPorts = useMemo(() => {
    return ports.filter((p) => {
      if (!hasAllocatedPort(p) || !p.enabled) return false;
      if (scope === 'selected' && hasSelectedDevices) {
        return selectedIdSet.has(p.deviceId);
      }
      if (scope === 'online_4g') {
        return Boolean(p.isOnline && p.cellularReady);
      }
      return true;
    });
  }, [ports, scope, hasSelectedDevices, selectedIdSet]);

  const effectiveHost = (customHost || host || '127.0.0.1').trim();

  const previewText = useMemo(() => {
    if (matchedPorts.length === 0) return '';

    if (template === 'csv') {
      const header =
        '设备名称,资产编号,代理服务器,专属端口,协议,用户名,密码,运营商,最近出口IP,归属地';
      const rows = matchedPorts.map((p) => {
        const cred = resolvePortCredentials(p, policy);
        const useCred = authFormat === 'with_auth' && cred.hasCredentials;
        return [
          csvEscape(p.deviceName || `设备#${p.deviceId}`),
          csvEscape(p.assetCode || ''),
          csvEscape(effectiveHost),
          csvEscape(p.port),
          csvEscape(protocol),
          csvEscape(useCred ? cred.username : ''),
          csvEscape(useCred ? cred.password : ''),
          csvEscape(p.lastExitIsp || p.carrier || ''),
          csvEscape(p.lastExitIp || p.devicePublicIp || ''),
          csvEscape(p.lastExitLocation || p.devicePublicIpLocation || ''),
        ].join(',');
      });
      return [header, ...rows].join('\n');
    }

    if (template === 'clash_yaml') {
      const lines = ['proxies:'];
      matchedPorts.forEach((p) => {
        const cred = resolvePortCredentials(p, policy);
        const useCred = authFormat === 'with_auth' && cred.hasCredentials;
        const name = `${p.deviceName || `Phone-${p.deviceId}`}-${p.port}`;
        const type = protocol === 'http' ? 'http' : 'socks5';
        const parts = [
          `  - { name: ${yamlEscape(name)}`,
          `type: ${type}`,
          `server: ${yamlEscape(effectiveHost)}`,
          `port: ${p.port}`,
        ];
        if (useCred && cred.username) {
          parts.push(`username: ${yamlEscape(cred.username)}`);
          parts.push(`password: ${yamlEscape(cred.password || '')}`);
        }
        if (type === 'socks5') {
          parts.push('udp: false');
        }
        lines.push(`${parts.join(', ')} }`);
      });
      return lines.join('\n');
    }

    return matchedPorts
      .map((p) => {
        const conn = buildPortConnectionStrings(effectiveHost, p, policy, authFormat);
        switch (template) {
          case 'ip_port':
            return conn.hostPort;
          case 'fingerprint':
            return conn.fingerprintLine;
          case 'socks5_uri':
            return authFormat === 'no_auth' ? conn.socks5NoAuthUri : conn.socks5Uri;
          case 'http_uri':
            return authFormat === 'no_auth' ? conn.httpNoAuthUri : conn.httpUri;
          default:
            return conn.hostPort;
        }
      })
      .join('\n');
  }, [matchedPorts, template, effectiveHost, policy, authFormat, protocol]);

  const handleDownload = () => {
    if (!previewText) return;
    const ext =
      template === 'csv' ? 'csv' : template === 'clash_yaml' ? 'yaml' : 'txt';
    const content = template === 'csv' ? `\uFEFF${previewText}` : previewText;
    const mime =
      template === 'csv'
        ? 'text/csv;charset=utf-8'
        : 'text/plain;charset=utf-8';
    const blob = new Blob([content], { type: mime });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `phonemanager-4g-proxies.${ext}`;
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    URL.revokeObjectURL(url);
  };

  const fieldLabelStyle: React.CSSProperties = {
    fontSize: 12,
    lineHeight: '20px',
    color: '#475569',
    marginBottom: 4,
    whiteSpace: 'nowrap',
    overflow: 'hidden',
    textOverflow: 'ellipsis',
  };

  return (
    <WorkspaceModal
      title="批量导出手机 4G/5G 专属代理列表"
      open={open}
      onCancel={onClose}
      destroyOnClose
      defaultWidth="min(1080px, 94vw)"
      allowFullscreen
      onFullscreenChange={setIsFullscreen}
      footer={[
        <Button key="close" onClick={onClose}>
          关闭
        </Button>,
        <Button
          key="download"
          icon={<DownloadOutlined />}
          disabled={!previewText}
          onClick={handleDownload}
        >
          下载文件
        </Button>,
        <Button
          key="copy"
          type="primary"
          icon={<CopyOutlined />}
          disabled={!previewText}
          onClick={() =>
            copyText(previewText, `已复制 ${matchedPorts.length} 条专属代理配置`)
          }
        >
          一键复制全部 ({matchedPorts.length})
        </Button>,
      ]}
    >
      <Row gutter={[16, 12]} style={{ marginBottom: 12 }}>
        <Col xs={24} xl={hasSelectedDevices ? 14 : 12}>
          <div style={fieldLabelStyle}>筛选手机范围</div>
          <Radio.Group
            value={scope}
            onChange={(e) => setScope(e.target.value)}
            style={{ width: '100%' }}
          >
            {hasSelectedDevices && (
              <Radio.Button value="selected">
                当前已勾选设备（含已启用专属端口 {selectedMatchedCount}/{selectedIdSet.size}）
              </Radio.Button>
            )}
            <Radio.Button value="online_4g">仅在线且 4G 就绪</Radio.Button>
            <Radio.Button value="all_enabled">全部已启用专属端口</Radio.Button>
          </Radio.Group>
        </Col>
        <Col xs={24} xl={hasSelectedDevices ? 10 : 12}>
          <div style={fieldLabelStyle}>连接凭据模式</div>
          <Radio.Group
            value={authFormat}
            onChange={(e) => setAuthFormat(e.target.value)}
            style={{ width: '100%' }}
          >
            <Radio.Button value="no_auth">内网免密直连格式</Radio.Button>
            <Radio.Button value="with_auth">携带账密格式（公网/通用）</Radio.Button>
          </Radio.Group>
        </Col>
        <Col xs={24} md={10}>
          <div style={fieldLabelStyle}>导出格式模板</div>
          <Select
            style={{ width: '100%' }}
            value={template}
            onChange={(val) => {
              setTemplate(val);
              if (val === 'ip_port') {
                setAuthFormat('no_auth');
              } else if (val === 'fingerprint') {
                setAuthFormat('with_auth');
              } else if (val === 'socks5_uri') {
                setProtocol('socks5');
              } else if (val === 'http_uri') {
                setProtocol('http');
              }
            }}
            options={[
              { label: '纯地址列表 (IP:Port — 内网免密直连)', value: 'ip_port' },
              {
                label: '指纹浏览器批量格式 (IP:Port:User:Pass — AdsPower/比特)',
                value: 'fingerprint',
              },
              { label: 'SOCKS5 标准连接串 (socks5h://...)', value: 'socks5_uri' },
              { label: 'HTTP 代理连接串 (http://...)', value: 'http_uri' },
              { label: 'CSV 表格 (.csv — 含设备名/运营商/出口IP)', value: 'csv' },
              { label: 'Clash / Mihomo 节点配置 (YAML proxies)', value: 'clash_yaml' },
            ]}
          />
        </Col>
        <Col xs={24} sm={12} md={5}>
          <div style={fieldLabelStyle}>协议标识</div>
          <Select
            style={{ width: '100%' }}
            value={protocol}
            onChange={(val) => {
              setProtocol(val);
              if (template === 'socks5_uri' && val === 'http') setTemplate('http_uri');
              if (template === 'http_uri' && val === 'socks5') setTemplate('socks5_uri');
            }}
            options={[
              { label: 'SOCKS5', value: 'socks5' },
              { label: 'HTTP / HTTPS', value: 'http' },
            ]}
          />
        </Col>
        <Col xs={24} sm={12} md={9}>
          <div style={fieldLabelStyle} title="外部软件访问本服务的 IP 或域名（可按需修改）">
            代理服务器 IP / 域名
          </div>
          <Input
            value={customHost}
            onChange={(e) => setCustomHost(e.target.value)}
            placeholder="外部软件访问本服务的 IP 或域名（可按需修改）"
          />
        </Col>
      </Row>

      <Space size={8} wrap style={{ marginBottom: 8 }}>
        <Tag color="blue">当前匹配：{matchedPorts.length} 台手机端口</Tag>
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          提示：同一个专属端口原生同时支持 SOCKS5 与 HTTP/HTTPS 接入。
        </Typography.Text>
      </Space>

      {matchedPorts.length === 0 ? (
        <Alert
          type="warning"
          showIcon
          message="当前筛选条件下没有可导出的手机专属端口"
          description={
            scope === 'selected' && hasSelectedDevices
              ? `当前已勾选的 ${selectedIdSet.size} 台设备中尚无已启用的专属端口，可先批量分配并启用端口，或切换为「全部已启用专属端口」。`
              : '可切换为「全部已启用专属端口」查看离线或尚未就绪的手机端口。'
          }
        />
      ) : (
        <Input.TextArea
          readOnly
          rows={isFullscreen ? 22 : 12}
          value={previewText}
          className="pm-mono"
          style={{
            fontSize: 12,
            lineHeight: 1.6,
            background: '#0f172a',
            color: '#e2e8f0',
            whiteSpace: 'pre',
            overflowX: 'auto',
          }}
        />
      )}
    </WorkspaceModal>
  );
};

export default ProxyBatchExportModal;
