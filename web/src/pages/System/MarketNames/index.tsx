import { DeleteOutlined, EditOutlined, PlusOutlined } from '@ant-design/icons';
import { ModalForm, PageContainer, ProFormText, ProTable } from '@ant-design/pro-components';
import type { ActionType, ProColumns } from '@ant-design/pro-components';
import { Button, Popconfirm, Tag, message } from 'antd';
import React, { useRef, useState } from 'react';
import {
  createMarketName,
  deleteMarketName,
  getMarketNameById,
  listMarketNames,
  updateMarketName,
} from '@/services/system';

const MarketNamesPage: React.FC = () => {
  const actionRef = useRef<ActionType>();
  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<API.MarketNameItem | null>(null);

  const columns: ProColumns<API.MarketNameItem>[] = [
    {
      title: '搜索',
      dataIndex: 'keyword',
      hideInTable: true,
      fieldProps: { placeholder: '型号代号 / 市场名称 / 处理器 / 品牌' },
    },
    {
      title: '品牌',
      dataIndex: 'brand',
      width: 120,
      search: false,
      render: (_, r) => (r.brand ? <Tag>{r.brand}</Tag> : '-'),
    },
    {
      title: '内部型号 (modelKey)',
      dataIndex: 'modelKey',
      width: 200,
      ellipsis: true,
      search: false,
      render: (_, r) => <b className="pm-mono pm-nowrap-code">{r.modelKey}</b>,
    },
    { title: '市场销售名称', dataIndex: 'marketName', width: 220, ellipsis: true, search: false },
    { title: '处理器型号 (SoC)', dataIndex: 'cpuMarketName', width: 160, ellipsis: true, search: false },
    {
      title: '操作',
      valueType: 'option',
      width: 175,
      fixed: 'right',
      render: (_, r) => [
        <Button
          key="edit"
          type="link"
          size="small"
          icon={<EditOutlined />}
          onClick={async () => {
            const fresh = await getMarketNameById(r.id);
            setEditing(fresh);
            setModalOpen(true);
          }}
        >
          编辑
        </Button>,
        <Popconfirm
          key="del"
          title="确认删除该机型映射？"
          onConfirm={async () => {
            await deleteMarketName(r.id);
            message.success('已删除');
            actionRef.current?.reload();
          }}
        >
          <Button type="link" size="small" danger icon={<DeleteOutlined />}>
            删除
          </Button>
        </Popconfirm>,
      ],
    },
  ];

  return (
    <PageContainer
      title="机型市场名称映射字典"
      subTitle="将底层 ro.product.model 代号（如 23116PN5BC）自动翻译为易读机型名（如 小米 14）与处理器名称"
    >
      <ProTable<API.MarketNameItem>
        actionRef={actionRef}
        rowKey="id"
        search={{ labelWidth: 'auto' }}
        scroll={{ x: 920 }}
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
            新增映射
          </Button>,
        ]}
        request={async (params) => {
          const list = await listMarketNames({ keyword: params.keyword });
          const items = Array.isArray(list) ? list : [];
          return { data: items, total: items.length, success: true };
        }}
        columns={columns}
        pagination={{ defaultPageSize: 20, showSizeChanger: true }}
      />

      <ModalForm
        title={editing ? '编辑机型映射' : '新增机型映射'}
        open={modalOpen}
        onOpenChange={setModalOpen}
        initialValues={editing || undefined}
        width="min(500px, 94vw)"
        modalProps={{ destroyOnClose: true }}
        onFinish={async (values) => {
          if (editing) {
            await updateMarketName(editing.id, values);
            message.success('映射已更新');
          } else {
            await createMarketName(values);
            message.success('映射已新增');
          }
          setModalOpen(false);
          actionRef.current?.reload();
          return true;
        }}
      >
        <ProFormText name="brand" label="品牌" placeholder="如：Xiaomi / HONOR / OPPO / vivo" />
        <ProFormText name="modelKey" label="底层型号代号 (modelKey)" rules={[{ required: true }]} placeholder="如：23116PN5BC" />
        <ProFormText name="marketName" label="市场销售名称" rules={[{ required: true }]} placeholder="如：小米 14" />
        <ProFormText name="cpuMarketName" label="处理器名称 (可选)" placeholder="如：骁龙 8 Gen 3" />
      </ModalForm>
    </PageContainer>
  );
};

export default MarketNamesPage;
