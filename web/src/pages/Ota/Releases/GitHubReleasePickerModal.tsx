import {
  CheckCircleOutlined,
  CloudDownloadOutlined,
  GithubOutlined,
  LinkOutlined,
  ReloadOutlined,
} from '@ant-design/icons';
import {
  Alert,
  Button,
  Input,
  Select,
  Space,
  Switch,
  Table,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import React, { useCallback, useEffect, useState } from 'react';
import WorkspaceModal from '@/components/Layout/WorkspaceModal';
import { importGitHubReleaseByTag, listGitHubReleases } from '@/services/ota';
import { formatBytes, formatRelativeTime, formatTime } from '@/utils/format';

export interface GitHubReleasePickerModalProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  defaultRepo?: string;
  onImported: () => void | Promise<void>;
}

function getApkAssets(rel: API.GitHubReleaseCandidate): API.GitHubReleaseAsset[] {
  if (Array.isArray(rel.apkAssets)) {
    return rel.apkAssets;
  }
  if (Array.isArray(rel.assets)) {
    return rel.assets.filter((a) => (a.name || '').toLowerCase().endsWith('.apk'));
  }
  return [];
}

function isReleaseImported(rel: API.GitHubReleaseCandidate): boolean {
  if (rel.imported) return true;
  if ((rel.importedCount || 0) > 0) return true;
  if (Array.isArray(rel.importedReleaseIds) && rel.importedReleaseIds.length > 0) return true;
  const apks = getApkAssets(rel);
  return apks.length > 0 && apks.some((a) => Boolean(a.imported || a.importedReleaseId || a.releaseId));
}

const GitHubReleasePickerModal: React.FC<GitHubReleasePickerModalProps> = ({
  open,
  onOpenChange,
  defaultRepo,
  onImported,
}) => {
  const [repo, setRepo] = useState(defaultRepo || 'PikachuCN/PhoneManagerV2');
  const [token, setToken] = useState('');
  const [channelMode, setChannelMode] = useState<'auto' | 'stable' | 'beta'>('auto');
  const [autoActivate, setAutoActivate] = useState(true);
  const [autoUpgrade, setAutoUpgrade] = useState(false);

  const [loading, setLoading] = useState(false);
  const [errorMsg, setErrorMsg] = useState('');
  const [releases, setReleases] = useState<API.GitHubReleaseCandidate[]>([]);
  const [importingTag, setImportingTag] = useState<string>('');

  const fetchReleases = useCallback(
    async (targetRepo?: string, targetToken?: string) => {
      const cleanRepo = (targetRepo ?? repo).trim() || 'PikachuCN/PhoneManagerV2';
      setLoading(true);
      setErrorMsg('');
      try {
        const res = await listGitHubReleases({
          repo: cleanRepo,
          token: (targetToken ?? token).trim() || undefined,
          perPage: 20,
        });
        const list = Array.isArray(res)
          ? res
          : Array.isArray(res?.releases)
          ? res.releases
          : Array.isArray(res?.list)
          ? res.list
          : [];
        setReleases(list);
      } catch (e: any) {
        setReleases([]);
        setErrorMsg(e?.message || '拉取 GitHub Releases 列表失败');
      } finally {
        setLoading(false);
      }
    },
    [repo, token],
  );

  useEffect(() => {
    if (open) {
      const nextRepo = defaultRepo || 'PikachuCN/PhoneManagerV2';
      setRepo(nextRepo);
      fetchReleases(nextRepo, token);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, defaultRepo]);

  const handleImportTag = async (rel: API.GitHubReleaseCandidate) => {
    const targetChannel =
      channelMode === 'auto'
        ? rel.suggestedChannel || (rel.prerelease ? 'beta' : 'stable')
        : channelMode;
    setImportingTag(rel.tagName);
    try {
      const res = await importGitHubReleaseByTag({
        tagName: rel.tagName,
        repo: repo.trim() || 'PikachuCN/PhoneManagerV2',
        token: token.trim() || undefined,
        channel: targetChannel,
        autoActivate,
        autoUpgrade,
      });
      const importedCount = Array.isArray(res?.imported)
        ? res.imported.length
        : res?.release
        ? 1
        : 0;
      const skippedCount = Array.isArray(res?.skipped) ? res.skipped.length : 0;
      if (importedCount > 0) {
        message.success(
          `已拉取 ${rel.tagName}（导入 ${importedCount} 个 APK，自动完成企业统一重签名并按策略同步云存储）`,
        );
      } else if (skippedCount > 0) {
        message.info(
          res?.message || `${rel.tagName} 中的 APK 已存在于本地版本库（已幂等跳过重复拉取）`,
        );
      } else {
        message.success(res?.message || `已处理 ${rel.tagName} 导入请求`);
      }
      await onImported();
      await fetchReleases(repo, token);
    } finally {
      setImportingTag('');
    }
  };

  const columns: ColumnsType<API.GitHubReleaseCandidate> = [
    {
      title: 'Release Tag / 名称',
      dataIndex: 'tagName',
      width: 220,
      render: (_, r) => (
        <div>
          <Space size={6} wrap>
            <Typography.Text strong className="pm-mono pm-nowrap-code">
              {r.tagName}
            </Typography.Text>
            {r.prerelease ? (
              <Tag color="orange" style={{ marginInlineEnd: 0 }}>
                Pre-release
              </Tag>
            ) : (
              <Tag color="blue" style={{ marginInlineEnd: 0 }}>
                正式版
              </Tag>
            )}
            {r.htmlUrl && (
              <Tooltip title="在 GitHub 查看 Release 详情">
                <a href={r.htmlUrl} target="_blank" rel="noreferrer">
                  <LinkOutlined />
                </a>
              </Tooltip>
            )}
          </Space>
          {r.name && r.name !== r.tagName && (
            <div style={{ fontSize: 12, color: '#475569', marginTop: 2 }}>{r.name}</div>
          )}
          {r.body && (
            <Tooltip title={<div style={{ whiteSpace: 'pre-wrap', maxHeight: 260, overflow: 'auto' }}>{r.body}</div>}>
              <Typography.Text
                type="secondary"
                style={{ fontSize: 11, display: 'block', maxWidth: 205, marginTop: 2 }}
                ellipsis
              >
                {r.body.replace(/\s+/g, ' ').trim()}
              </Typography.Text>
            </Tooltip>
          )}
        </div>
      ),
    },
    {
      title: '发布时间',
      dataIndex: 'publishedAt',
      width: 150,
      render: (val) =>
        val ? (
          <div style={{ fontSize: 12 }}>
            <div>{formatTime(val, 'YYYY-MM-DD HH:mm')}</div>
            <div style={{ color: '#64748b', fontSize: 11 }}>{formatRelativeTime(val)}</div>
          </div>
        ) : (
          '-'
        ),
    },
    {
      title: 'APK 资产列表与体积',
      key: 'assets',
      render: (_, r) => {
        const apks = getApkAssets(r);
        if (apks.length === 0) {
          return <Typography.Text type="secondary">无 .apk 附件</Typography.Text>;
        }
        return (
          <Space direction="vertical" size={4} style={{ width: '100%' }}>
            {apks.map((a) => (
              <Space key={a.name} size={6} wrap>
                <Typography.Text code className="pm-mono pm-nowrap-code" style={{ fontSize: 12 }}>
                  {a.name}
                </Typography.Text>
                <Tag style={{ marginInlineEnd: 0 }}>{formatBytes(a.size)}</Tag>
                {(a.imported || a.importedReleaseId || a.releaseId) && (
                  <Tag color="green" icon={<CheckCircleOutlined />} style={{ marginInlineEnd: 0 }}>
                    已导入
                  </Tag>
                )}
              </Space>
            ))}
          </Space>
        );
      },
    },
    {
      title: '入库状态',
      key: 'imported',
      width: 100,
      render: (_, r) =>
        isReleaseImported(r) ? (
          <Tag color="green" icon={<CheckCircleOutlined />}>
            已导入
          </Tag>
        ) : (
          <Tag>未导入</Tag>
        ),
    },
    {
      title: '操作',
      key: 'action',
      width: 145,
      render: (_, r) => {
        const apks = getApkAssets(r);
        const imported = isReleaseImported(r);
        return (
          <Button
            type={imported ? 'default' : 'primary'}
            size="small"
            icon={<CloudDownloadOutlined />}
            disabled={apks.length === 0}
            loading={importingTag === r.tagName}
            onClick={() => handleImportTag(r)}
          >
            {imported ? '重新拉取重签' : '拉取重签入库'}
          </Button>
        );
      },
    },
  ];

  return (
    <WorkspaceModal
      title={
        <Space>
          <GithubOutlined />
          <span>从 GitHub Releases 浏览选版拉取并企业重签名</span>
        </Space>
      }
      open={open}
      onCancel={() => onOpenChange(false)}
      footer={null}
      defaultWidth="min(1180px, 94vw)"
      allowFullscreen
    >
      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 14 }}
        message="所选 Release 的 Agent APK 拉取后将自动剥离上游签名，使用本服务器托管企业密钥重签 v1+v2+v3 签名并刷新 SHA-256；若已启用 OSS/R2 将自动同步至云存储加速。"
      />

      {/* 仓库与拉取选项栏 */}
      <div
        style={{
          background: '#f8fafc',
          border: '1px solid #e2e8f0',
          borderRadius: 8,
          padding: '12px 14px',
          marginBottom: 14,
        }}
      >
        <Space wrap size={[12, 10]} style={{ width: '100%', justifyContent: 'space-between' }}>
          <Space wrap size={10} style={{ maxWidth: '100%' }}>
            <Input
              addonBefore="仓库"
              value={repo}
              onChange={(e) => setRepo(e.target.value)}
              onPressEnter={() => fetchReleases(repo, token)}
              style={{ width: 'min(260px, 100%)' }}
              placeholder="PikachuCN/PhoneManagerV2"
            />
            <Input.Password
              addonBefore="临时 PAT"
              value={token}
              onChange={(e) => setToken(e.target.value)}
              style={{ width: 'min(220px, 100%)' }}
              placeholder="可选（默认复用策略中配置）"
            />
            <Button
              icon={<ReloadOutlined />}
              loading={loading}
              onClick={() => fetchReleases(repo, token)}
            >
              刷新列表
            </Button>
          </Space>

          <Space wrap size={14}>
            <Space size={6}>
              <span style={{ fontSize: 12, color: '#475569' }}>目标通道：</span>
              <Select
                size="small"
                value={channelMode}
                onChange={setChannelMode}
                style={{ width: 'min(170px, 100%)' }}
                options={[
                  { label: '自动按 Pre-release 判定', value: 'auto' },
                  { label: 'stable 正式通道', value: 'stable' },
                  { label: 'beta 灰度通道', value: 'beta' },
                ]}
              />
            </Space>
            <Space size={6}>
              <span style={{ fontSize: 12, color: '#475569' }}>自动激活：</span>
              <Switch size="small" checked={autoActivate} onChange={setAutoActivate} />
            </Space>
            <Space size={6}>
              <span style={{ fontSize: 12, color: '#475569' }}>触发自动升级：</span>
              <Switch size="small" checked={autoUpgrade} onChange={setAutoUpgrade} />
            </Space>
          </Space>
        </Space>
      </div>

      {errorMsg && (
        <Alert
          type="error"
          showIcon
          style={{ marginBottom: 14 }}
          message={errorMsg}
          description="若遭遇 GitHub API 匿名限流 (60次/小时)，请在「自动同步与升级策略」中配置 GitHub PAT Token 或在上方临时填入。"
        />
      )}

      <Table<API.GitHubReleaseCandidate>
        rowKey="tagName"
        size="small"
        loading={loading}
        dataSource={releases}
        columns={columns}
        scroll={{ x: 'max-content' }}
        pagination={{ pageSize: 10, showSizeChanger: false, showTotal: (t) => `共 ${t} 个 Release` }}
        locale={{
          emptyText: loading ? '正在加载 GitHub Releases...' : '当前仓库暂无可选的 GitHub Releases',
        }}
      />
    </WorkspaceModal>
  );
};

export default GitHubReleasePickerModal;
