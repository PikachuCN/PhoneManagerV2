import { CheckOutlined, PlusOutlined } from '@ant-design/icons';
import {
  PageContainer,
  ProFormDigit,
  ProFormSelect,
  ProFormSwitch,
  ProFormText,
  ProFormTextArea,
  ProTable,
} from '@ant-design/pro-components';
import type { ActionType, ProColumns } from '@ant-design/pro-components';
import { Badge, Button, Popconfirm, Space, Tabs, Tag, Tooltip, message } from 'antd';
import React, { useEffect, useRef, useState } from 'react';
import { WorkspaceModalForm } from '@/components/Layout/WorkspaceModal';
import { listDeviceGroups } from '@/services/deviceGroup';
import {
  ackAlertHistory,
  createAlertRule,
  deleteAlertRule,
  getAlertRuleById,
  listAlertHistory,
  listAlertRules,
  testAlertRule,
  updateAlertRule,
} from '@/services/system';
import { formatTime } from '@/utils/format';

const ALERT_TYPES = [
  { label: '设备离线 (DeviceOffline)', value: 'DeviceOffline' },
  { label: '电量过低 (LowBattery)', value: 'LowBattery' },
  { label: 'SIM / 4G 蜂窝异常 (SimAbnormal)', value: 'SimAbnormal' },
  { label: '代理端口/隧道掉线 (ProxyDown)', value: 'ProxyDown' },
  { label: '月流量超额 (TrafficExceeded)', value: 'TrafficExceeded' },
];

const CHANNEL_TYPES = [
  { label: '企业微信机器人 (WeCom)', value: 'wecom' },
  { label: '钉钉群机器人 (DingTalk)', value: 'dingtalk' },
  { label: '自定义 Webhook', value: 'webhook' },
  { label: '仅记录不推送 (none)', value: 'none' },
];

const AlertsPage: React.FC = () => {
  const ruleActionRef = useRef<ActionType>();
  const histActionRef = useRef<ActionType>();
  const [groups, setGroups] = useState<API.DeviceGroup[]>([]);
  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<API.AlertRule | null>(null);

  useEffect(() => {
    listDeviceGroups()
      .then((g) => setGroups(Array.isArray(g) ? g : []))
      .catch(() => {});
  }, []);

  const ruleColumns: ProColumns<API.AlertRule>[] = [
    { title: '规则名称', dataIndex: 'name', width: 128, ellipsis: true },
    {
      title: '告警类型',
      dataIndex: 'ruleType',
      width: 135,
      ellipsis: true,
      render: (_, r) => (
        <Tooltip title={r.ruleType}>
          <Tag color="orange" className="pm-tag-ellipsis" style={{ maxWidth: 120, marginInlineEnd: 0 }}>
            {r.ruleType}
          </Tag>
        </Tooltip>
      ),
    },
    {
      title: '状态',
      dataIndex: 'enabled',
      width: 64,
      render: (_, r) =>
        r.enabled ? (
          <Tag color="green" style={{ marginInlineEnd: 0 }}>
            启用
          </Tag>
        ) : (
          <Tag style={{ marginInlineEnd: 0 }}>停用</Tag>
        ),
    },
    { title: '阈值', dataIndex: 'threshold', width: 64 },
    { title: '冷却(分)', dataIndex: 'cooldownMinutes', width: 82 },
    {
      title: '推送通道',
      dataIndex: 'channel',
      width: 88,
      render: (_, r) => (
        <Tag color="blue" style={{ marginInlineEnd: 0 }}>
          {r.channel}
        </Tag>
      ),
    },
    { title: 'Webhook URL', dataIndex: 'webhookUrl', width: 184, ellipsis: true },
    {
      title: '操作',
      valueType: 'option',
      width: 148,
      render: (_, r) => [
        <Space key="actions" size={4} style={{ whiteSpace: 'nowrap' }}>
          <Button
            type="link"
            size="small"
            style={{ paddingInline: 3 }}
            onClick={async () => {
              await testAlertRule(r.id);
              message.success('测试通知已推送至 Webhook');
            }}
          >
            测试
          </Button>
          <Button
            type="link"
            size="small"
            style={{ paddingInline: 3 }}
            onClick={async () => {
              const fresh = await getAlertRuleById(r.id);
              setEditing(fresh);
              setModalOpen(true);
            }}
          >
            编辑
          </Button>
          <Popconfirm
            title="确认删除该告警规则？"
            onConfirm={async () => {
              await deleteAlertRule(r.id);
              message.success('已删除');
              ruleActionRef.current?.reload();
            }}
          >
            <Button type="link" size="small" danger style={{ paddingInline: 3 }}>
              删除
            </Button>
          </Popconfirm>
        </Space>,
      ],
    },
  ];

  const historyColumns: ProColumns<API.AlertHistory>[] = [
    {
      title: '触发时间',
      dataIndex: 'createdAt',
      width: 150,
      render: (_, r) => (
        <span style={{ fontSize: 12, whiteSpace: 'nowrap' }}>{formatTime(r.createdAt)}</span>
      ),
    },
    {
      title: '级别 / 类型',
      width: 150,
      render: (_, r) => (
        <Space size={4} style={{ whiteSpace: 'nowrap' }}>
          <Badge status={r.level === 'critical' ? 'error' : 'warning'} />
          <Tag style={{ marginInlineEnd: 0 }}>{r.ruleType}</Tag>
        </Space>
      ),
    },
    { title: '设备', dataIndex: 'deviceName', width: 130, ellipsis: true },
    { title: '告警内容', dataIndex: 'message', width: 224, ellipsis: true },
    {
      title: '通知状态',
      dataIndex: 'notifyStatus',
      width: 105,
      render: (_, r) =>
        r.notifyStatus === 'sent' ? (
          <Tag color="green" style={{ marginInlineEnd: 0 }}>
            已推送
          </Tag>
        ) : r.notifyStatus === 'failed' ? (
          <Tooltip title={r.notifyError || '推送失败'}>
            <Tag color="red" className="pm-tag-ellipsis" style={{ maxWidth: 90, marginInlineEnd: 0 }}>
              {r.notifyError || '推送失败'}
            </Tag>
          </Tooltip>
        ) : (
          <Tag style={{ marginInlineEnd: 0 }}>{r.notifyStatus || '仅记录'}</Tag>
        ),
    },
    {
      title: '确认状态',
      width: 92,
      render: (_, r) =>
        r.acknowledged ? (
          <Tag color="default" style={{ marginInlineEnd: 0 }}>
            已确认
          </Tag>
        ) : (
          <Button
            type="link"
            size="small"
            style={{ paddingInline: 4 }}
            icon={<CheckOutlined />}
            onClick={async () => {
              await ackAlertHistory(r.id);
              message.success('告警已确认');
              histActionRef.current?.reload();
            }}
          >
            确认
          </Button>
        ),
    },
  ];

  return (
    <PageContainer title="告警规则与推送历史" subTitle="每分钟自动巡检离线、低电量、SIM 掉线与代理异常，推送至企业微信/钉钉/Webhook">
      <Tabs
        type="card"
        items={[
          {
            key: 'rules',
            label: '告警规则配置',
            children: (
              <ProTable<API.AlertRule>
                actionRef={ruleActionRef}
                rowKey="id"
                search={false}
                tableLayout="fixed"
                scroll={{ x: 900 }}
                toolBarRender={() => [
                  <Button
                    key="add"
                    type="primary"
                    icon={<PlusOutlined />}
                    onClick={() => {
                      setEditing(null);
                      setModalOpen(true);
                    }}
                  >
                    新建告警规则
                  </Button>,
                ]}
                request={async () => {
                  const list = await listAlertRules();
                  return { data: Array.isArray(list) ? list : [], success: true };
                }}
                columns={ruleColumns}
                pagination={false}
              />
            ),
          },
          {
            key: 'history',
            label: '告警历史记录',
            children: (
              <ProTable<API.AlertHistory>
                actionRef={histActionRef}
                rowKey="id"
                search={false}
                tableLayout="fixed"
                scroll={{ x: 860 }}
                request={async (params) => {
                  const res = await listAlertHistory({ page: params.current || 1, pageSize: params.pageSize || 20 });
                  const items = Array.isArray(res) ? res : res?.list || [];
                  const total = Array.isArray(res) ? res.length : res?.total ?? items.length;
                  return { data: items, total, success: true };
                }}
                columns={historyColumns}
                pagination={{ defaultPageSize: 20 }}
              />
            ),
          },
        ]}
      />

      <WorkspaceModalForm
        title={editing ? `编辑告警规则 — ${editing.name}` : '新建告警规则'}
        open={modalOpen}
        onOpenChange={setModalOpen}
        initialValues={editing || { enabled: true, threshold: 15, cooldownMinutes: 30, channel: 'wecom', groupId: 0 }}
        grid
        rowProps={{ gutter: 16 }}
        defaultWidth="min(780px, 94vw)"
        allowFullscreen
        onFinish={async (values) => {
          if (editing) {
            await updateAlertRule(editing.id, values);
            message.success('告警规则已更新');
          } else {
            await createAlertRule(values);
            message.success('告警规则已创建');
          }
          setModalOpen(false);
          ruleActionRef.current?.reload();
          return true;
        }}
      >
        <ProFormText name="name" label="规则名称" colProps={{ xs: 24, sm: 12 }} rules={[{ required: true }]} />
        <ProFormSelect
          name="ruleType"
          label="告警类型"
          colProps={{ xs: 24, sm: 12 }}
          options={ALERT_TYPES}
          rules={[{ required: true }]}
        />
        <ProFormDigit
          name="threshold"
          label="触发阈值"
          tooltip="按规则类型分别对应分钟、电量百分比或流量 MB"
          colProps={{ xs: 24, sm: 12, md: 8 }}
          min={0}
        />
        <ProFormDigit
          name="cooldownMinutes"
          label="静默冷却 (分钟)"
          colProps={{ xs: 24, sm: 12, md: 8 }}
          min={1}
        />
        <ProFormSelect
          name="groupId"
          label="限定设备分组"
          colProps={{ xs: 24, sm: 12, md: 8 }}
          options={[
            { label: '全部分组', value: 0 },
            ...groups.map((g) => ({ label: g.name, value: g.id })),
          ]}
        />
        <ProFormSelect
          name="channel"
          label="推送通道"
          colProps={{ xs: 24, sm: 12, md: 8 }}
          options={CHANNEL_TYPES}
          rules={[{ required: true }]}
        />
        <ProFormText name="webhookUrl" label="Webhook 机器人地址" colProps={{ xs: 24, sm: 24, md: 16 }} />
        <ProFormText.Password name="webhookSecret" label="加签密钥 (钉钉可选)" colProps={{ xs: 24, sm: 12 }} />
        <ProFormSwitch name="enabled" label="启用规则" colProps={{ xs: 24, sm: 12 }} />
        <ProFormTextArea name="description" label="规则描述" colProps={{ span: 24 }} />
      </WorkspaceModalForm>
    </PageContainer>
  );
};

export default AlertsPage;
