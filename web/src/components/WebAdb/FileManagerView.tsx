import {
  ArrowUpOutlined,
  DeleteOutlined,
  DownloadOutlined,
  FileOutlined,
  FolderOutlined,
  ReloadOutlined,
  UploadOutlined,
} from '@ant-design/icons';
import type { Adb } from '@yume-chan/adb';
import { LinuxFileType } from '@yume-chan/adb';
import { ReadableStream } from '@yume-chan/stream-extra';
import { Breadcrumb, Button, Input, Popconfirm, Space, Table, Tag, message } from 'antd';
import React, { useEffect, useRef, useState } from 'react';
import { formatBytes } from '@/utils/format';
import { executeCommand } from '@/utils/webadb/deviceInfoCollector';

interface Props {
  adb: Adb;
}

interface FileItem {
  name: string;
  type: 'dir' | 'file' | 'link' | 'other';
  size: number;
  mtime: number;
}

const FileManagerView: React.FC<Props> = ({ adb }) => {
  const [path, setPath] = useState('/sdcard');
  const [files, setFiles] = useState<FileItem[]>([]);
  const [loading, setLoading] = useState(false);
  const fileInputRef = useRef<HTMLInputElement>(null);

  const load = async (p: string) => {
    setLoading(true);
    try {
      const sync = await adb.sync();
      try {
        const list: FileItem[] = [];
        for await (const entry of sync.opendir(p)) {
          if (entry.name === '.' || entry.name === '..') continue;
          let type: FileItem['type'] = 'other';
          if (entry.type === LinuxFileType.Directory) type = 'dir';
          else if (entry.type === LinuxFileType.File) type = 'file';
          else if (entry.type === LinuxFileType.Link) type = 'link';
          list.push({
            name: entry.name,
            type,
            size: Number(entry.size),
            mtime: Number(entry.mtime),
          });
        }
        list.sort((a, b) => {
          if (a.type === 'dir' && b.type !== 'dir') return -1;
          if (a.type !== 'dir' && b.type === 'dir') return 1;
          return a.name.localeCompare(b.name);
        });
        setFiles(list);
        setPath(p);
      } finally {
        await sync.dispose();
      }
    } catch (e: any) {
      message.error('读取目录失败: ' + (e?.message || e));
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    load('/sdcard');
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [adb]);

  const enterDir = (name: string) => {
    load(path === '/' ? `/${name}` : `${path}/${name}`);
  };

  const goUp = () => {
    if (path === '/') return;
    load(path.substring(0, path.lastIndexOf('/')) || '/');
  };

  const downloadFile = async (file: FileItem) => {
    const fullPath = path === '/' ? `/${file.name}` : `${path}/${file.name}`;
    const hide = message.loading(`正在下载 ${file.name}...`, 0);
    try {
      const sync = await adb.sync();
      try {
        const chunks: Uint8Array[] = [];
        const reader = sync.read(fullPath).getReader();
        while (true) {
          const { done, value } = await reader.read();
          if (done) break;
          chunks.push(value);
        }
        const blob = new Blob(chunks as BlobPart[]);
        const url = URL.createObjectURL(blob);
        const a = document.createElement('a');
        a.href = url;
        a.download = file.name;
        a.click();
        URL.revokeObjectURL(url);
      } finally {
        await sync.dispose();
      }
      hide();
      message.success('下载完成');
    } catch (e: any) {
      hide();
      message.error('下载失败: ' + (e?.message || e));
    }
  };

  const uploadFile = async (file: File) => {
    const remotePath = path === '/' ? `/${file.name}` : `${path}/${file.name}`;
    const hide = message.loading(`正在上传 ${file.name}...`, 0);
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
      hide();
      message.success('上传成功');
      load(path);
    } catch (e: any) {
      hide();
      message.error('上传失败: ' + (e?.message || e));
    }
  };

  const deleteFile = async (file: FileItem) => {
    const fullPath = path === '/' ? `/${file.name}` : `${path}/${file.name}`;
    await executeCommand(adb, file.type === 'dir' ? `rm -rf "${fullPath}"` : `rm -f "${fullPath}"`);
    message.success('已删除');
    load(path);
  };

  return (
    <div>
      <Space wrap style={{ marginBottom: 12 }}>
        <Button icon={<ArrowUpOutlined />} disabled={path === '/'} onClick={goUp}>
          上级目录
        </Button>
        <Button icon={<ReloadOutlined />} onClick={() => load(path)}>
          刷新
        </Button>
        <Input
          style={{ width: 'min(320px, 100%)' }}
          value={path}
          onChange={(e) => setPath(e.target.value)}
          onPressEnter={() => load(path)}
        />
        <input
          ref={fileInputRef}
          type="file"
          style={{ display: 'none' }}
          onChange={(e) => {
            const f = e.target.files?.[0];
            if (f) uploadFile(f);
            e.target.value = '';
          }}
        />
        <Button icon={<UploadOutlined />} onClick={() => fileInputRef.current?.click()}>
          上传到此目录
        </Button>
      </Space>

      <Breadcrumb
        style={{ marginBottom: 12 }}
        items={[
          { title: <a onClick={() => load('/')}>/</a> },
          ...path
            .split('/')
            .filter(Boolean)
            .map((seg, i, arr) => ({
              title: <a onClick={() => load('/' + arr.slice(0, i + 1).join('/'))}>{seg}</a>,
            })),
        ]}
      />

      <Table
        rowKey="name"
        dataSource={files}
        loading={loading}
        size="small"
        scroll={{ x: 660 }}
        pagination={{ pageSize: 20 }}
        columns={[
          {
            title: '名称',
            dataIndex: 'name',
            ellipsis: true,
            render: (name: string, r: FileItem) =>
              r.type === 'dir' ? (
                <a onClick={() => enterDir(name)}>
                  <FolderOutlined style={{ marginRight: 6 }} />
                  {name}
                </a>
              ) : (
                <span>
                  <FileOutlined style={{ marginRight: 6, color: '#64748b' }} />
                  {name}
                </span>
              ),
          },
          {
            title: '类型',
            dataIndex: 'type',
            width: 80,
            render: (t: string) => <Tag>{t}</Tag>,
          },
          {
            title: '大小',
            dataIndex: 'size',
            width: 110,
            render: (s: number, r: FileItem) => (r.type === 'dir' ? '-' : formatBytes(s)),
          },
          {
            title: '操作',
            width: 165,
            fixed: 'right',
            render: (_: any, r: FileItem) => (
              <Space size="small">
                {r.type === 'file' && (
                  <Button
                    type="link"
                    size="small"
                    icon={<DownloadOutlined />}
                    onClick={() => downloadFile(r)}
                  >
                    下载
                  </Button>
                )}
                <Popconfirm title={`确认删除 ${r.name}？`} onConfirm={() => deleteFile(r)}>
                  <Button type="link" size="small" danger icon={<DeleteOutlined />}>
                    删除
                  </Button>
                </Popconfirm>
              </Space>
            ),
          },
        ]}
      />
    </div>
  );
};

export default FileManagerView;
