import {
  DeleteOutlined,
  PictureOutlined,
  SendOutlined,
  UploadOutlined,
} from '@ant-design/icons';
import {
  ModalForm,
  PageContainer,
  ProFormRadio,
  ProFormSelect,
} from '@ant-design/pro-components';
import {
  Button,
  Card,
  Col,
  Empty,
  Input,
  Modal,
  Popconfirm,
  Row,
  Space,
  Typography,
  Upload,
  message,
} from 'antd';
import React, { useEffect, useState } from 'react';
import { listDevices } from '@/services/device';
import { listDeviceGroups } from '@/services/deviceGroup';
import {
  deleteWallpaper,
  dispatchWallpaper,
  listWallpapers,
  uploadWallpaper,
} from '@/services/remoteConfig';
import { formatBytes, formatTime } from '@/utils/format';

const WallpapersPage: React.FC = () => {
  const [items, setItems] = useState<API.WallpaperItem[]>([]);
  const [loading, setLoading] = useState(false);
  const [groups, setGroups] = useState<API.DeviceGroup[]>([]);
  const [devices, setDevices] = useState<API.Device[]>([]);

  // 上传弹窗
  const [uploadOpen, setUploadOpen] = useState(false);
  const [wpName, setWpName] = useState('');
  const [wpFile, setWpFile] = useState<File | null>(null);
  const [uploading, setUploading] = useState(false);

  // 下发弹窗
  const [dispatchTarget, setDispatchTarget] = useState<API.WallpaperItem | null>(null);

  const load = async () => {
    setLoading(true);
    try {
      const [list, gList, dRes] = await Promise.all([
        listWallpapers().catch(() => []),
        listDeviceGroups().catch(() => []),
        listDevices({ page: 1, pageSize: 200 }).catch(() => ({ list: [], total: 0 })),
      ]);
      setItems(Array.isArray(list) ? list : []);
      setGroups(Array.isArray(gList) ? gList : []);
      setDevices(Array.isArray(dRes) ? dRes : dRes?.list || []);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    load();
  }, []);

  const handleUpload = async () => {
    if (!wpFile) {
      message.warning('请选择图片文件');
      return;
    }
    setUploading(true);
    try {
      await uploadWallpaper(wpFile, wpName.trim() || wpFile.name);
      message.success('壁纸已上传');
      setUploadOpen(false);
      setWpFile(null);
      setWpName('');
      load();
    } finally {
      setUploading(false);
    }
  };

  return (
    <PageContainer
      title="远程企业壁纸管理与批量下发"
      subTitle="统一分发公司资产编号标识壁纸或锁屏提示图，便于机房与运营团队快速辨识设备"
      extra={[
        <Button key="upload" type="primary" icon={<UploadOutlined />} onClick={() => setUploadOpen(true)}>
          上传新壁纸
        </Button>,
      ]}
    >
      {items.length === 0 && !loading ? (
        <Card>
          <Empty description="暂未上传任何壁纸素材" />
        </Card>
      ) : (
        <Row gutter={[16, 16]}>
          {items.map((wp) => (
            <Col key={wp.id} xs={24} sm={12} md={8} xl={6}>
              <Card
                hoverable
                style={{ height: '100%' }}
                cover={
                  <div
                    style={{
                      height: 220,
                      background: '#0f172a',
                      display: 'flex',
                      alignItems: 'center',
                      justifyContent: 'center',
                      overflow: 'hidden',
                    }}
                  >
                    <img
                      src={wp.url}
                      alt={wp.name}
                      style={{ maxWidth: '100%', maxHeight: '100%', objectFit: 'cover' }}
                    />
                  </div>
                }
                actions={[
                  <Button
                    key="send"
                    type="link"
                    size="small"
                    icon={<SendOutlined />}
                    onClick={() => setDispatchTarget(wp)}
                  >
                    下发至设备
                  </Button>,
                  <Popconfirm
                    key="del"
                    title="确认删除该壁纸？"
                    onConfirm={async () => {
                      await deleteWallpaper(wp.id);
                      message.success('已删除');
                      load();
                    }}
                  >
                    <Button type="link" size="small" danger icon={<DeleteOutlined />}>
                      删除
                    </Button>
                  </Popconfirm>,
                ]}
              >
                <Card.Meta
                  title={
                    <Typography.Text
                      strong
                      ellipsis={{ tooltip: wp.name }}
                      style={{ display: 'block', width: '100%' }}
                    >
                      {wp.name}
                    </Typography.Text>
                  }
                  description={
                    <Typography.Text
                      type="secondary"
                      ellipsis
                      style={{ display: 'block', fontSize: 12 }}
                    >
                      {formatBytes(wp.fileSize)} · {formatTime(wp.createdAt, 'MM-DD HH:mm')}
                    </Typography.Text>
                  }
                />
              </Card>
            </Col>
          ))}
        </Row>
      )}

      <Modal
        title="上传企业壁纸"
        open={uploadOpen}
        onCancel={() => setUploadOpen(false)}
        onOk={handleUpload}
        confirmLoading={uploading}
        width="min(520px, 94vw)"
        centered
        destroyOnClose
      >
        <Space direction="vertical" style={{ width: '100%', marginTop: 8 }} size={12}>
          <Input
            placeholder="壁纸名称（如：直播专机桌面标识）"
            value={wpName}
            onChange={(e) => setWpName(e.target.value)}
          />
          <Upload.Dragger
            accept="image/png,image/jpeg,image/webp"
            maxCount={1}
            beforeUpload={(f) => {
              setWpFile(f);
              if (!wpName) setWpName(f.name);
              return false;
            }}
            onRemove={() => setWpFile(null)}
          >
            <p className="ant-upload-drag-icon">
              <PictureOutlined />
            </p>
            <p className="ant-upload-text">点击或拖放 PNG / JPG / WebP 壁纸图片</p>
          </Upload.Dragger>
        </Space>
      </Modal>

      <ModalForm
        title={`批量下发壁纸 — ${dispatchTarget?.name || ''}`}
        open={!!dispatchTarget}
        onOpenChange={(o) => !o && setDispatchTarget(null)}
        width="min(560px, 94vw)"
        modalProps={{ destroyOnClose: true, centered: true }}
        initialValues={{ target: 'both' }}
        onFinish={async (values) => {
          if (!dispatchTarget) return false;
          await dispatchWallpaper({
            assetId: dispatchTarget.id,
            groupId: values.groupId,
            deviceIds: values.deviceIds,
            target: values.target,
          });
          message.success('壁纸下发指令已发送');
          setDispatchTarget(null);
          return true;
        }}
      >
        <ProFormSelect
          name="groupId"
          label="按设备分组下发（可选）"
          options={groups.map((g) => ({ label: g.name, value: g.id }))}
        />
        <ProFormSelect
          name="deviceIds"
          label="或指定具体设备（可选）"
          mode="multiple"
          options={devices.map((d) => ({ label: d.name, value: d.id }))}
        />
        <ProFormRadio.Group
          name="target"
          label="应用位置"
          options={[
            { label: '同时设置桌面与锁屏', value: 'both' },
            { label: '仅主屏幕桌面', value: 'home' },
            { label: '仅锁屏界面', value: 'lock' },
          ]}
        />
      </ModalForm>
    </PageContainer>
  );
};

export default WallpapersPage;
