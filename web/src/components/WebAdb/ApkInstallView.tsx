import { AndroidOutlined, InboxOutlined } from '@ant-design/icons';
import type { Adb } from '@yume-chan/adb';
import { ReadableStream } from '@yume-chan/stream-extra';
import { Alert, List, Progress, Space, Tag, Typography, Upload } from 'antd';
import type { UploadFile } from 'antd/es/upload/interface';
import React, { useState } from 'react';
import { formatBytes } from '@/utils/format';
import { executeCommand } from '@/utils/webadb/deviceInfoCollector';

interface Props {
  adb: Adb;
}

interface InstallTask {
  name: string;
  size: number;
  status: 'pending' | 'pushing' | 'installing' | 'success' | 'failed';
  message?: string;
  progress?: number;
}

const ApkInstallView: React.FC<Props> = ({ adb }) => {
  const [tasks, setTasks] = useState<InstallTask[]>([]);
  const [installing, setInstalling] = useState(false);

  const updateTask = (name: string, patch: Partial<InstallTask>) => {
    setTasks((prev) => prev.map((t) => (t.name === name ? { ...t, ...patch } : t)));
  };

  const installApk = async (file: File) => {
    const remotePath = `/data/local/tmp/${Date.now()}_${file.name.replace(/[^a-zA-Z0-9._-]/g, '_')}`;
    updateTask(file.name, { status: 'pushing', progress: 20 });

    try {
      const sync = await adb.sync();
      try {
        const buffer = await file.arrayBuffer();
        const stream = new ReadableStream<Uint8Array>({
          start(controller) {
            controller.enqueue(new Uint8Array(buffer));
            controller.close();
          },
        });
        await sync.write({ filename: remotePath, file: stream as any });
      } finally {
        await sync.dispose();
      }

      updateTask(file.name, { status: 'installing', progress: 65 });
      const result = await executeCommand(adb, `pm install -r "${remotePath}"`);
      if (result.toLowerCase().includes('success')) {
        updateTask(file.name, { status: 'success', progress: 100, message: '安装成功' });
      } else {
        updateTask(file.name, { status: 'failed', message: result || '安装失败' });
      }
      executeCommand(adb, `rm -f "${remotePath}"`).catch(() => {});
    } catch (e: any) {
      updateTask(file.name, { status: 'failed', message: e?.message || String(e) });
    }
  };

  const handleUpload = async (fileList: UploadFile[]) => {
    setTasks(fileList.map((f) => ({ name: f.name, size: f.size || 0, status: 'pending' })));
    setInstalling(true);
    for (const f of fileList) {
      if (f.originFileObj) {
        await installApk(f.originFileObj);
      }
    }
    setInstalling(false);
  };

  const statusColor = (s: InstallTask['status']) =>
    ({ pending: 'default', pushing: 'blue', installing: 'processing', success: 'success', failed: 'error' } as const)[s];
  const statusText = (s: InstallTask['status']) =>
    ({ pending: '排队中', pushing: '推送中', installing: '安装中', success: '成功', failed: '失败' })[s];

  return (
    <div>
      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 12 }}
        message="拖放或选择 APK 直接通过 ADB 推送至 /data/local/tmp/ 并静默执行 pm install -r"
      />
      <Upload.Dragger
        multiple
        accept=".apk"
        showUploadList={false}
        beforeUpload={() => false}
        onChange={({ fileList }) => {
          if (fileList.length > 0 && !installing) handleUpload(fileList);
        }}
        disabled={installing}
      >
        <p className="ant-upload-drag-icon">
          <InboxOutlined />
        </p>
        <p className="ant-upload-text">点击或拖放 APK 安装包到此区域</p>
        <p className="ant-upload-hint">支持批量队列安装，安装后自动清理临时文件</p>
      </Upload.Dragger>

      {tasks.length > 0 && (
        <List
          style={{ marginTop: 16 }}
          bordered
          dataSource={tasks}
          renderItem={(t) => (
            <List.Item>
              <List.Item.Meta
                avatar={<AndroidOutlined style={{ fontSize: 22, color: '#16a34a' }} />}
                title={
                  <Space>
                    <Typography.Text>{t.name}</Typography.Text>
                    <Tag color={statusColor(t.status)}>{statusText(t.status)}</Tag>
                  </Space>
                }
                description={
                  <div>
                    <div>{formatBytes(t.size)}</div>
                    {t.message && (
                      <div style={{ color: t.status === 'failed' ? '#ef4444' : '#64748b' }}>{t.message}</div>
                    )}
                    {(t.status === 'pushing' || t.status === 'installing') && (
                      <Progress percent={t.progress || 0} size="small" />
                    )}
                  </div>
                }
              />
            </List.Item>
          )}
        />
      )}
    </div>
  );
};

export default ApkInstallView;
