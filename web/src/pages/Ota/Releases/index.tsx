import {
  CheckCircleOutlined,
  CloudDownloadOutlined,
  DeleteOutlined,
  GithubOutlined,
  RocketOutlined,
  UploadOutlined,
} from '@ant-design/icons';
import {
  ModalForm,
  PageContainer,
  ProCard,
  ProFormRadio,
  ProFormSelect,
  ProFormSwitch,
  ProFormText,
  ProTable,
} from '@ant-design/pro-components';
import type { ActionType, ProColumns } from '@ant-design/pro-components';
import { useAccess } from '@umijs/max';
import {
  Alert,
  Button,
  Col,
  Form,
  Modal,
  Popconfirm,
  Row,
  Select,
  Space,
  Tabs,
  Tag,
  Typography,
  Upload,
  message,
} from 'antd';
import React, { useEffect, useRef, useState } from 'react';
import { listDevices } from '@/services/device';
import { listDeviceGroups } from '@/services/deviceGroup';
import {
  activateApkRelease,
  approveOtaInstall,
  deleteApkRelease,
  getOtaDashboard,
  listApkReleases,
  listOtaTasks,
  pushOtaUpgrade,
  syncGithubRelease,
  uploadApkRelease,
} from '@/services/ota';
import { formatBytes, formatTime } from '@/utils/format';

const PHASE_MAP: Record<string, { text: string; color: string }> = {
  PENDING: { text: '待下发', color: 'default' },
  WAITING_WIFI: { text: '等待 WiFi', color: 'warning' },
  DOWNLOADING: { text: '下载中', color: 'processing' },
  DOWNLOADED: { text: '已下载待确认', color: 'cyan' },
  INSTALLING: { text: '安装中', color: 'blue' },
  INSTALLED: { text: '升级成功', color: 'green' },
  FAILED: { text: '升级失败', color: 'red' },
};

const OtaReleasesPage: React.FC = () => {
  const access = useAccess();
  const relActionRef = useRef<ActionType>();
  const taskActionRef = useRef<ActionType>();

  const [dashboard, setDashboard] = useState<API.OtaDashboard | null>(null);
  const [groups, setGroups] = useState<API.DeviceGroup[]>([]);
  const [devices, setDevices] = useState<API.Device[]>([]);
  const [selectedTaskIds, setSelectedTaskIds] = useState<number[]>([]);

  const [uploadOpen, setUploadOpen] = useState(false);
  const [uploadFile, setUploadFile] = useState<File | null>(null);
  const [uploadChannel, setUploadChannel] = useState('stable');
  const [uploadNotes, setUploadNotes] = useState('');
  const [uploading, setUploading] = useState(false);

  const [githubOpen, setGithubOpen] = useState(false);

  const [pushOpen, setPushOpen] = useState(false);
  const [pushForm] = Form.useForm();
  const [pushTargetRelease, setPushTargetRelease] = useState<API.ApkRelease | null>(null);
  const [dryRunResult, setDryRunResult] = useState<any>(null);
  const [pushing, setPushing] = useState(false);

  const loadMeta = async () => {
    const [dash, grps, devs] = await Promise.all([
      getOtaDashboard().catch(() => null),
      listDeviceGroups().catch(() => []),
      listDevices({ page: 1, pageSize: 200 }).catch(() => ({ list: [], total: 0 })),
    ]);
    setDashboard(dash);
    setGroups(Array.isArray(grps) ? grps : []);
    setDevices(Array.isArray(devs) ? devs : devs?.list || []);
  };

  useEffect(() => {
    loadMeta();
  }, []);

  const activeStable = (dashboard?.activeReleases || []).find((r) => r.channel === 'stable');
  const activeBeta = (dashboard?.activeReleases || []).find((r) => r.channel === 'beta');

  const handleUploadSubmit = async () => {
    if (!uploadFile) {
      message.warning('请先选择 APK 安装包');
      return;
    }
    setUploading(true);
    try {
      await uploadApkRelease(uploadFile, uploadChannel, uploadNotes);
      message.success('APK 版本上传并解析成功');
      setUploadOpen(false);
      setUploadFile(null);
      setUploadNotes('');
      relActionRef.current?.reload();
      loadMeta();
    } finally {
      setUploading(false);
    }
  };

  const openPushModal = (rel: API.ApkRelease) => {
    setPushTargetRelease(rel);
    setDryRunResult(null);
    pushForm.resetFields();
    pushForm.setFieldsValue({
      releaseId: rel.id,
      targetType: 'group',
      installMode: 'confirm',
      allowMetered: false,
    });
    setPushOpen(true);
  };

  const runPush = async (dryRun: boolean) => {
    const values = await pushForm.validateFields();
    setPushing(true);
    try {
      const payload = {
        releaseId: pushTargetRelease?.id || values.releaseId,
        groupId: values.targetType === 'group' ? values.groupId : undefined,
        deviceIds: values.targetType === 'devices' ? values.deviceIds : undefined,
        installMode: values.installMode,
        allowMetered: values.allowMetered,
        dryRun,
      };
      const res = await pushOtaUpgrade(payload);
      if (dryRun) {
        setDryRunResult(res);
      } else {
        message.success(
          `OTA 升级任务已创建 ${res?.targetCount ?? 0} 条（即时推送 ${res?.dispatchedNow ?? 0} 台在线设备）`,
        );
        setPushOpen(false);
        taskActionRef.current?.reload();
        loadMeta();
      }
    } finally {
      setPushing(false);
    }
  };

  const handleBatchApprove = async () => {
    if (selectedTaskIds.length === 0) return;
    const res = await approveOtaInstall(selectedTaskIds);
    message.success(`已批准 ${res?.approved ?? selectedTaskIds.length} 条任务安装（即时通知 ${res?.pushedNow ?? 0} 台）`);
    setSelectedTaskIds([]);
    taskActionRef.current?.reload();
  };

  const releaseColumns: ProColumns<API.ApkRelease>[] = [
    {
      title: '版本号',
      dataIndex: 'versionName',
      width: 155,
      render: (_, r) => (
        <Space>
          <b>v{r.versionName}</b>
          <Tag className="pm-mono">({r.versionCode})</Tag>
        </Space>
      ),
    },
    {
      title: '通道 / 生效态',
      width: 160,
      render: (_, r) => (
        <Space size={4}>
          <Tag color={r.channel === 'stable' ? 'blue' : 'orange'}>{r.channel}</Tag>
          {r.isActive && (
            <Tag color="green" icon={<CheckCircleOutlined />}>
              当前生效
            </Tag>
          )}
        </Space>
      ),
    },
    {
      title: '来源',
      dataIndex: 'source',
      width: 95,
      render: (_, r) =>
        r.source === 'github' ? (
          <Tag icon={<GithubOutlined />} color="geekblue">
            GitHub
          </Tag>
        ) : (
          <Tag>上传</Tag>
        ),
    },
    { title: '包名', dataIndex: 'packageName', width: 220, render: (v) => <span className="pm-mono">{String(v)}</span> },
    { title: '体积', dataIndex: 'fileSize', width: 100, render: (_, r) => formatBytes(r.fileSize) },
    {
      title: 'SHA-256',
      dataIndex: 'sha256',
      width: 165,
      render: (_, r) => (
        <Typography.Text copyable={{ text: r.sha256 }} code>
          {(r.sha256 || '').slice(0, 14)}...
        </Typography.Text>
      ),
    },
    { title: '更新说明', dataIndex: 'releaseNotes', ellipsis: true },
    { title: '发布时间', dataIndex: 'createdAt', width: 160, render: (_, r) => formatTime(r.createdAt) },
    {
      title: '操作',
      valueType: 'option',
      width: 235,
      fixed: 'right',
      render: (_, r) => [
        access.canPushOta && (
          <Button key="push" type="link" size="small" icon={<RocketOutlined />} onClick={() => openPushModal(r)}>
            推送升级
          </Button>
        ),
        access.canPushOta && !r.isActive && (
          <Button
            key="act"
            type="link"
            size="small"
            onClick={async () => {
              await activateApkRelease(r.id);
              message.success(`已将 v${r.versionName} 设为 ${r.channel} 通道生效版本`);
              relActionRef.current?.reload();
              loadMeta();
            }}
          >
            设为生效
          </Button>
        ),
        access.canPushOta && (
          <Popconfirm
            key="del"
            title="确认删除该 APK 版本？"
            onConfirm={async () => {
              await deleteApkRelease(r.id);
              message.success('已删除');
              relActionRef.current?.reload();
              loadMeta();
            }}
          >
            <Button type="link" size="small" danger icon={<DeleteOutlined />}>
              删除
            </Button>
          </Popconfirm>
        ),
      ],
    },
  ];

  const taskColumns: ProColumns<API.OtaTask>[] = [
    { title: '任务 ID', dataIndex: 'id', width: 80 },
    { title: '设备', dataIndex: 'deviceName', width: 170 },
    {
      title: '目标版本',
      width: 140,
      render: (_, r) => (
        <Tag color="blue">
          v{r.targetVersionName || '-'} ({r.targetVersionCode || '-'})
        </Tag>
      ),
    },
    {
      title: '安装模式',
      dataIndex: 'installMode',
      width: 115,
      render: (_, r) =>
        r.installMode === 'silent' ? <Tag color="purple">静默自动装</Tag> : <Tag color="cyan">下载待确认</Tag>,
    },
    {
      title: '当前阶段',
      dataIndex: 'phase',
      width: 135,
      render: (_, r) => {
        const st = PHASE_MAP[r.phase] || { text: r.phase || '-', color: 'default' };
        return (
          <Space size={4}>
            <Tag color={st.color}>{st.text}</Tag>
            {r.progress ? <span style={{ fontSize: 12 }}>{r.progress}%</span> : null}
          </Space>
        );
      },
    },
    { title: '错误信息', dataIndex: 'errorMessage', ellipsis: true },
    { title: '创建时间', dataIndex: 'createdAt', width: 165, render: (_, r) => formatTime(r.createdAt) },
  ];

  return (
    <PageContainer
      title="OTA 版本库与灰度升级中心"
      subTitle="自动解析 APK 二进制 Manifest 与 SHA-256，支持一键同步 GitHub Releases、两段式确认安装与企业专机 100% 真静默升级"
    >
      <Row gutter={[16, 16]} style={{ marginBottom: 16 }}>
        <Col xs={24} md={8}>
          <ProCard bordered title="Stable 稳定通道生效版">
            {activeStable ? (
              <div>
                <Space>
                  <Typography.Title level={4} style={{ margin: 0 }}>
                    v{activeStable.versionName}
                  </Typography.Title>
                  <Tag color="green">Code {activeStable.versionCode}</Tag>
                </Space>
                <div style={{ marginTop: 6, fontSize: 12, color: '#64748b' }}>
                  体积: {formatBytes(activeStable.fileSize)} · 待升级设备: {dashboard?.outdatedDevices ?? 0} 台
                </div>
              </div>
            ) : (
              <Typography.Text type="secondary">尚未设置生效版本</Typography.Text>
            )}
          </ProCard>
        </Col>
        <Col xs={24} md={8}>
          <ProCard bordered title="Beta 灰度通道生效版">
            {activeBeta ? (
              <div>
                <Space>
                  <Typography.Title level={4} style={{ margin: 0 }}>
                    v{activeBeta.versionName}
                  </Typography.Title>
                  <Tag color="orange">Code {activeBeta.versionCode}</Tag>
                </Space>
                <div style={{ marginTop: 6, fontSize: 12, color: '#64748b' }}>
                  体积: {formatBytes(activeBeta.fileSize)} · 已下载待确认: {dashboard?.downloadedTasks ?? 0} 台
                </div>
              </div>
            ) : (
              <Typography.Text type="secondary">尚未设置 Beta 版本</Typography.Text>
            )}
          </ProCard>
        </Col>
        <Col xs={24} md={8}>
          <ProCard bordered title="全网设备版本分布">
            <Space wrap>
              {(dashboard?.versionDistribution || []).length > 0 ? (
                dashboard!.versionDistribution.map((v) => (
                  <Tag key={v.version} color="blue" style={{ padding: '4px 10px' }}>
                    v{v.version || '未知'}: <b>{v.count}</b> 台
                  </Tag>
                ))
              ) : (
                <Typography.Text type="secondary">暂无在线版本分布</Typography.Text>
              )}
            </Space>
          </ProCard>
        </Col>
      </Row>

      <Tabs
        type="card"
        items={[
          {
            key: 'releases',
            label: 'APK 版本库',
            children: (
              <ProTable<API.ApkRelease>
                actionRef={relActionRef}
                rowKey="id"
                search={false}
                scroll={{ x: 1220 }}
                toolBarRender={() => [
                  access.canPushOta && (
                    <Button key="github" icon={<GithubOutlined />} onClick={() => setGithubOpen(true)}>
                      一键同步 GitHub Release
                    </Button>
                  ),
                  access.canPushOta && (
                    <Button key="upload" type="primary" icon={<UploadOutlined />} onClick={() => setUploadOpen(true)}>
                      上传新 APK
                    </Button>
                  ),
                ]}
                request={async () => {
                  const list = await listApkReleases();
                  return { data: Array.isArray(list) ? list : [], success: true };
                }}
                columns={releaseColumns}
                pagination={false}
              />
            ),
          },
          {
            key: 'tasks',
            label: '升级推送任务记录',
            children: (
              <ProTable<API.OtaTask>
                actionRef={taskActionRef}
                rowKey="id"
                search={false}
                rowSelection={{
                  selectedRowKeys: selectedTaskIds,
                  onChange: (keys) => setSelectedTaskIds(keys as number[]),
                }}
                toolBarRender={() => [
                  access.canPushOta && (
                    <Button
                      key="approve"
                      type="primary"
                      disabled={selectedTaskIds.length === 0}
                      onClick={handleBatchApprove}
                    >
                      批量确认安装 ({selectedTaskIds.length})
                    </Button>
                  ),
                ]}
                request={async (params) => {
                  const res = await listOtaTasks({ page: params.current || 1, pageSize: params.pageSize || 20 });
                  const items = Array.isArray(res) ? res : res?.list || [];
                  const total = Array.isArray(res) ? res.length : res?.total ?? items.length;
                  return { data: items, total, success: true };
                }}
                columns={taskColumns}
                pagination={{ defaultPageSize: 20 }}
              />
            ),
          },
        ]}
      />

      <Modal
        title="上传新版 Agent APK"
        open={uploadOpen}
        onCancel={() => setUploadOpen(false)}
        onOk={handleUploadSubmit}
        confirmLoading={uploading}
        destroyOnClose
      >
        <Space direction="vertical" style={{ width: '100%', marginTop: 8 }} size={14}>
          <Upload.Dragger
            accept=".apk"
            maxCount={1}
            beforeUpload={(f) => {
              setUploadFile(f);
              return false;
            }}
            onRemove={() => setUploadFile(null)}
          >
            <p className="ant-upload-drag-icon">
              <CloudDownloadOutlined />
            </p>
            <p className="ant-upload-text">点击或拖拽 APK 文件（后端自动解析 Manifest 版本号与 SHA-256）</p>
          </Upload.Dragger>
          <div>
            <div style={{ marginBottom: 4 }}>发布通道</div>
            <Select
              style={{ width: '100%' }}
              value={uploadChannel}
              onChange={setUploadChannel}
              options={[
                { label: 'stable (正式稳定版)', value: 'stable' },
                { label: 'beta (灰度测试版)', value: 'beta' },
              ]}
            />
          </div>
          <div>
            <div style={{ marginBottom: 4 }}>版本更新说明</div>
            <textarea
              rows={3}
              style={{ width: '100%', padding: 8, borderRadius: 6, border: '1px solid #d9d9d9' }}
              value={uploadNotes}
              onChange={(e) => setUploadNotes(e.target.value)}
              placeholder="填写本次更新内容..."
            />
          </div>
        </Space>
      </Modal>

      <ModalForm
        title="一键从 GitHub Releases 同步最新 APK"
        open={githubOpen}
        onOpenChange={setGithubOpen}
        width={500}
        modalProps={{ destroyOnClose: true }}
        initialValues={{ channel: 'stable' }}
        onFinish={async (values) => {
          await syncGithubRelease(values);
          message.success('已从 GitHub Release 拉取并同步最新 APK 版本！');
          setGithubOpen(false);
          relActionRef.current?.reload();
          loadMeta();
          return true;
        }}
      >
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 14 }}
          message="留空仓库地址将使用服务端 config.yaml 中配置的默认 GitHub 仓库。"
        />
        <ProFormText name="repo" label="GitHub 仓库 (owner/repo，可选)" placeholder="例如: yourorg/PhoneManager" />
        <ProFormSelect
          name="channel"
          label="入库通道"
          options={[
            { label: 'stable', value: 'stable' },
            { label: 'beta', value: 'beta' },
          ]}
        />
        <ProFormText.Password name="token" label="GitHub PAT Token（私有仓库可选）" />
      </ModalForm>

      <Modal
        title={`推送 OTA 升级 — v${pushTargetRelease?.versionName || ''}`}
        open={pushOpen}
        onCancel={() => setPushOpen(false)}
        width={640}
        destroyOnClose
        footer={[
          <Button key="cancel" onClick={() => setPushOpen(false)}>
            取消
          </Button>,
          <Button key="dryrun" loading={pushing} onClick={() => runPush(true)}>
            试算预览 (Dry-Run)
          </Button>,
          <Button key="submit" type="primary" icon={<RocketOutlined />} loading={pushing} onClick={() => runPush(false)}>
            确认下发升级任务
          </Button>,
        ]}
      >
        <Form form={pushForm} layout="vertical" style={{ marginTop: 10 }}>
          <Form.Item name="targetType" label="推送目标范围">
            <ProFormRadio.Group
              fieldProps={{ optionType: 'button', buttonStyle: 'solid' }}
              options={[
                { label: '按设备分组灰度', value: 'group' },
                { label: '指定具体设备', value: 'devices' },
                { label: '全网授权设备', value: 'all' },
              ]}
            />
          </Form.Item>

          <Form.Item noStyle shouldUpdate={(p, c) => p.targetType !== c.targetType}>
            {({ getFieldValue }) => {
              const tt = getFieldValue('targetType');
              if (tt === 'group') {
                return (
                  <Form.Item name="groupId" label="目标分组" rules={[{ required: true, message: '请选择分组' }]}>
                    <Select
                      placeholder="选择一个设备分组"
                      options={groups.map((g) => ({ label: g.name, value: g.id }))}
                    />
                  </Form.Item>
                );
              }
              if (tt === 'devices') {
                return (
                  <Form.Item name="deviceIds" label="目标设备" rules={[{ required: true, message: '请选择设备' }]}>
                    <Select
                      mode="multiple"
                      showSearch
                      placeholder="选择设备"
                      options={devices.map((d) => ({
                        label: `${d.name} (当前 v${d.agentVersionName || '?'})`,
                        value: d.id,
                      }))}
                    />
                  </Form.Item>
                );
              }
              return null;
            }}
          </Form.Item>

          <Row gutter={16}>
            <Col span={14}>
              <ProFormRadio.Group
                name="installMode"
                label="安装模式"
                options={[
                  { label: '两段式 (先静默下载，后台确认再装)', value: 'confirm' },
                  { label: '全自动静默升级 (DO真静默/无障碍辅助)', value: 'silent' },
                ]}
              />
            </Col>
            <Col span={10}>
              <ProFormSwitch
                name="allowMetered"
                label="允许使用 4G 移动网络下载"
                tooltip="关闭时手机会在 WAITING_WIFI 状态等待连接办公 WiFi 后再免流下载"
              />
            </Col>
          </Row>
        </Form>

        {dryRunResult && (
          <Alert
            type="success"
            showIcon
            message={`Dry-Run 试算完成：匹配待升级 ${dryRunResult.targetCount ?? 0} 台，跳过 ${dryRunResult.skippedCount ?? 0} 台（已是最新）`}
          />
        )}
      </Modal>
    </PageContainer>
  );
};

export default OtaReleasesPage;
