import {
  ArrowUpOutlined,
  CopyOutlined,
  DeleteOutlined,
  DownloadOutlined,
  EditOutlined,
  EyeOutlined,
  FileImageOutlined,
  FileOutlined,
  FileTextOutlined,
  FolderAddOutlined,
  FolderOutlined,
  InboxOutlined,
  LinkOutlined,
  ReloadOutlined,
  SearchOutlined,
  UploadOutlined,
} from '@ant-design/icons';
import type { Adb } from '@yume-chan/adb';
import { LinuxFileType } from '@yume-chan/adb';
import {
  Breadcrumb,
  Button,
  Input,
  Modal,
  Popconfirm,
  Progress,
  Segmented,
  Space,
  Spin,
  Table,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { copyText, formatBytes, formatTime } from '@/utils/format';
import {
  pushBytesToDevice,
  reportAuditIfRemote,
  shellQuote,
} from '@/utils/webadb/adbHelpers';
import { executeCommand } from '@/utils/webadb/deviceInfoCollector';

export interface FileManagerViewProps {
  adb: Adb;
  deviceId?: number | string;
}

interface FileItem {
  name: string;
  type: 'dir' | 'file' | 'link' | 'other';
  size: number;
  mtime: number;
}

interface UploadProgressState {
  active: boolean;
  fileName: string;
  currentIndex: number;
  totalCount: number;
  transferred: number;
  total: number;
  percent: number;
}

interface PreviewState {
  open: boolean;
  file: FileItem | null;
  fullPath: string;
  kind: 'text' | 'image';
  loading: boolean;
  loadedBytes: number;
  error: string;
  textContent: string;
  imageUrl: string;
}

const BOOKMARKS: Array<{ label: string; path: string }> = [
  { label: '/sdcard', path: '/sdcard' },
  { label: '/sdcard/Download', path: '/sdcard/Download' },
  { label: '/sdcard/DCIM/Camera', path: '/sdcard/DCIM/Camera' },
  { label: '/sdcard/Pictures', path: '/sdcard/Pictures' },
  { label: '/data/local/tmp', path: '/data/local/tmp' },
];

const TEXT_PREVIEW_EXTS = new Set([
  '.txt',
  '.log',
  '.json',
  '.xml',
  '.prop',
  '.sh',
  '.conf',
  '.ini',
  '.csv',
  '.md',
  '.yaml',
  '.yml',
]);

const IMAGE_PREVIEW_EXTS = new Set(['.png', '.jpg', '.jpeg', '.webp', '.gif']);

const IMAGE_MIME_MAP: Record<string, string> = {
  '.png': 'image/png',
  '.jpg': 'image/jpeg',
  '.jpeg': 'image/jpeg',
  '.webp': 'image/webp',
  '.gif': 'image/gif',
};

const MAX_TEXT_PREVIEW_BYTES = 512 * 1024;
const MAX_IMAGE_PREVIEW_BYTES = 10 * 1024 * 1024;
const CMD_OK_MARKER = '__PM_CMD_OK__';

function getFileExt(name: string): string {
  const dot = name.lastIndexOf('.');
  if (dot <= 0 || dot === name.length - 1) return '';
  return name.slice(dot).toLowerCase();
}

function getPreviewKind(file: FileItem): 'text' | 'image' | null {
  if (file.type !== 'file') return null;
  const ext = getFileExt(file.name);
  if (TEXT_PREVIEW_EXTS.has(ext) && file.size <= MAX_TEXT_PREVIEW_BYTES) {
    return 'text';
  }
  if (IMAGE_PREVIEW_EXTS.has(ext) && file.size <= MAX_IMAGE_PREVIEW_BYTES) {
    return 'image';
  }
  return null;
}

function joinRemotePath(dir: string, name: string): string {
  const cleanDir = dir === '/' ? '' : dir.replace(/\/+$/, '');
  return `${cleanDir}/${name}`;
}

function normalizeRemotePath(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return '/';
  const normalized = trimmed.replace(/\/+/g, '/');
  return normalized.length > 1 ? normalized.replace(/\/+$/, '') : normalized;
}

function formatFileMtime(mtime: number): string {
  if (!mtime || !Number.isFinite(mtime) || mtime <= 0) return '-';
  const ms = mtime > 1e12 ? mtime : mtime * 1000;
  return formatTime(ms, 'YYYY-MM-DD HH:mm:ss');
}

function validateEntryName(name: string): string | null {
  const trimmed = name.trim();
  if (!trimmed) return '名称不能为空';
  if (trimmed === '.' || trimmed === '..') return '名称不能为 . 或 ..';
  if (trimmed.includes('/') || trimmed.includes('\0')) return '名称不能包含斜杠 / 或非法字符';
  return null;
}

function concatUint8Arrays(chunks: Uint8Array[]): Uint8Array {
  let total = 0;
  for (const c of chunks) total += c.byteLength;
  const out = new Uint8Array(total);
  let offset = 0;
  for (const c of chunks) {
    out.set(c, offset);
    offset += c.byteLength;
  }
  return out;
}

const TYPE_META: Record<FileItem['type'], { label: string; color: string }> = {
  dir: { label: '目录', color: 'blue' },
  file: { label: '文件', color: 'default' },
  link: { label: '链接', color: 'purple' },
  other: { label: '其他', color: 'orange' },
};

const FileManagerView: React.FC<FileManagerViewProps> = ({ adb, deviceId }) => {
  const [path, setPath] = useState('/sdcard');
  const [pathInput, setPathInput] = useState('/sdcard');
  const pathRef = useRef('/sdcard');
  const [files, setFiles] = useState<FileItem[]>([]);
  const [loading, setLoading] = useState(false);

  // 筛选与多选状态
  const [searchKeyword, setSearchKeyword] = useState('');
  const [typeFilter, setTypeFilter] = useState<'all' | 'dir' | 'file' | 'other'>('all');
  const [selectedRowKeys, setSelectedRowKeys] = useState<React.Key[]>([]);
  const [batchDeleting, setBatchDeleting] = useState(false);

  // 上传与拖拽状态
  const [isDragOver, setIsDragOver] = useState(false);
  const [uploadState, setUploadState] = useState<UploadProgressState | null>(null);
  const dragDepthRef = useRef(0);
  const fileInputRef = useRef<HTMLInputElement>(null);

  // 新建文件夹弹窗
  const [mkdirOpen, setMkdirOpen] = useState(false);
  const [mkdirName, setMkdirName] = useState('');
  const [mkdirLoading, setMkdirLoading] = useState(false);

  // 重命名弹窗
  const [renameTarget, setRenameTarget] = useState<FileItem | null>(null);
  const [renameValue, setRenameValue] = useState('');
  const [renameLoading, setRenameLoading] = useState(false);

  // 文件预览弹窗
  const [previewState, setPreviewState] = useState<PreviewState>({
    open: false,
    file: null,
    fullPath: '',
    kind: 'text',
    loading: false,
    loadedBytes: 0,
    error: '',
    textContent: '',
    imageUrl: '',
  });
  const previewSeqRef = useRef(0);
  const previewBlobUrlRef = useRef<string>('');
  const previewBlobRef = useRef<Blob | null>(null);
  const mountedRef = useRef(true);

  const revokePreviewBlobUrl = useCallback(() => {
    if (previewBlobUrlRef.current) {
      URL.revokeObjectURL(previewBlobUrlRef.current);
      previewBlobUrlRef.current = '';
    }
    previewBlobRef.current = null;
  }, []);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      previewSeqRef.current += 1;
      revokePreviewBlobUrl();
    };
  }, [revokePreviewBlobUrl]);

  const load = useCallback(
    async (rawPath: string) => {
      const targetPath = normalizeRemotePath(rawPath);
      setLoading(true);
      try {
        const sync = await adb.sync();
        try {
          const list: FileItem[] = [];
          for await (const entry of sync.opendir(targetPath)) {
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
          if (!mountedRef.current) return;
          setFiles(list);
          if (pathRef.current !== targetPath) {
            setSearchKeyword('');
          }
          pathRef.current = targetPath;
          setPath(targetPath);
          setPathInput(targetPath);
          setSelectedRowKeys([]);
        } finally {
          await sync.dispose();
        }
      } catch (e: any) {
        message.error('读取目录失败: ' + (e?.message || e));
      } finally {
        if (mountedRef.current) {
          setLoading(false);
        }
      }
    },
    [adb],
  );

  useEffect(() => {
    previewSeqRef.current += 1;
    revokePreviewBlobUrl();
    setPreviewState((prev) => ({ ...prev, open: false, imageUrl: '', textContent: '' }));
    void load('/sdcard');
  }, [adb, load, revokePreviewBlobUrl]);

  const enterDir = (name: string) => {
    void load(joinRemotePath(path, name));
  };

  const goUp = () => {
    if (path === '/') return;
    const parent = path.substring(0, path.lastIndexOf('/')) || '/';
    void load(parent);
  };

  const downloadFile = async (file: FileItem, targetFullPath?: string) => {
    const fullPath = targetFullPath || joinRemotePath(path, file.name);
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
      message.success(`下载完成: ${file.name}`);
    } catch (e: any) {
      hide();
      message.error('下载失败: ' + (e?.message || e));
    }
  };

  const uploadFiles = async (fileList: File[]) => {
    if (!fileList.length) return;
    if (uploadState?.active) {
      message.warning('当前正在上传文件，请稍候完成后再试');
      return;
    }

    const totalCount = fileList.length;
    const succeeded: string[] = [];
    const failed: string[] = [];

    for (let i = 0; i < fileList.length; i += 1) {
      const file = fileList[i];
      const safeName = file.name.replace(/[/\\]/g, '_') || `upload_${Date.now()}`;
      const remotePath = joinRemotePath(path, safeName);

      if (mountedRef.current) {
        setUploadState({
          active: true,
          fileName: safeName,
          currentIndex: i + 1,
          totalCount,
          transferred: 0,
          total: file.size,
          percent: 0,
        });
      }

      try {
        const bytes = new Uint8Array(await file.arrayBuffer());
        await pushBytesToDevice(adb, remotePath, bytes, (transferred, total) => {
          if (!mountedRef.current) return;
          const pct = total > 0 ? Math.min(100, Math.round((transferred / total) * 100)) : 100;
          setUploadState({
            active: true,
            fileName: safeName,
            currentIndex: i + 1,
            totalCount,
            transferred,
            total,
            percent: pct,
          });
        });
        succeeded.push(safeName);
      } catch (e: any) {
        failed.push(`${safeName} (${e?.message || e})`);
      }
    }

    if (mountedRef.current) {
      setUploadState(null);
    }

    if (succeeded.length > 0 && failed.length === 0) {
      message.success(
        totalCount === 1
          ? `已上传 ${succeeded[0]}`
          : `批量上传完成，共成功 ${succeeded.length} 个文件`,
      );
      reportAuditIfRemote(deviceId, {
        action: 'file_upload',
        target: totalCount === 1 ? joinRemotePath(path, succeeded[0]) : path,
        result: 'success',
        detail:
          totalCount === 1
            ? `上传文件至 ${joinRemotePath(path, succeeded[0])}`
            : `批量上传 ${succeeded.length} 个文件至 ${path}: ${succeeded.slice(0, 10).join(', ')}`,
      });
    } else if (succeeded.length > 0 && failed.length > 0) {
      message.warning(`上传完成：成功 ${succeeded.length} 个，失败 ${failed.length} 个`);
      reportAuditIfRemote(deviceId, {
        action: 'file_upload',
        target: path,
        result: 'warning',
        detail: `成功 ${succeeded.length} 个，失败 ${failed.length} 个: ${failed.slice(0, 5).join('; ')}`,
      });
    } else {
      message.error(`上传失败: ${failed[0] || '未知错误'}`);
      reportAuditIfRemote(deviceId, {
        action: 'file_upload',
        target: totalCount === 1 ? joinRemotePath(path, fileList[0].name) : path,
        result: 'failed',
        detail: failed.slice(0, 5).join('; ').slice(0, 500),
      });
    }

    if (succeeded.length > 0) {
      await load(path);
    }
  };

  const handleDropZoneDragEnter = (e: React.DragEvent) => {
    if (!e.dataTransfer?.types?.includes('Files')) return;
    e.preventDefault();
    e.stopPropagation();
    dragDepthRef.current += 1;
    setIsDragOver(true);
  };

  const handleDropZoneDragOver = (e: React.DragEvent) => {
    if (!e.dataTransfer?.types?.includes('Files')) return;
    e.preventDefault();
    e.stopPropagation();
    e.dataTransfer.dropEffect = 'copy';
  };

  const handleDropZoneDragLeave = (e: React.DragEvent) => {
    if (!e.dataTransfer?.types?.includes('Files')) return;
    e.preventDefault();
    e.stopPropagation();
    dragDepthRef.current = Math.max(0, dragDepthRef.current - 1);
    if (dragDepthRef.current === 0) {
      setIsDragOver(false);
    }
  };

  const handleDropZoneDrop = (e: React.DragEvent) => {
    e.preventDefault();
    e.stopPropagation();
    dragDepthRef.current = 0;
    setIsDragOver(false);
    const dropped = Array.from(e.dataTransfer?.files || []);
    if (dropped.length > 0) {
      void uploadFiles(dropped);
    }
  };

  const handleCreateFolder = async () => {
    if (mkdirLoading) return;
    const err = validateEntryName(mkdirName);
    if (err) {
      message.warning(err);
      return;
    }
    const cleanName = mkdirName.trim();
    const targetPath = joinRemotePath(path, cleanName);
    setMkdirLoading(true);
    try {
      const out = await executeCommand(
        adb,
        `mkdir -p ${shellQuote(targetPath)} && echo ${CMD_OK_MARKER}`,
      );
      if (out.includes(CMD_OK_MARKER)) {
        message.success(`已新建文件夹: ${cleanName}`);
        reportAuditIfRemote(deviceId, {
          action: 'file_mkdir',
          target: targetPath,
          result: 'success',
          detail: `新建目录 ${targetPath}`,
        });
        setMkdirOpen(false);
        setMkdirName('');
        await load(path);
      } else {
        const detail = out.trim() || '设备返回创建目录失败';
        message.error(`新建文件夹失败: ${detail}`);
        reportAuditIfRemote(deviceId, {
          action: 'file_mkdir',
          target: targetPath,
          result: 'failed',
          detail: detail.slice(0, 500),
        });
      }
    } finally {
      if (mountedRef.current) {
        setMkdirLoading(false);
      }
    }
  };

  const openRenameModal = (file: FileItem) => {
    setRenameTarget(file);
    setRenameValue(file.name);
  };

  const handleRenameSubmit = async () => {
    if (!renameTarget || renameLoading) return;
    const err = validateEntryName(renameValue);
    if (err) {
      message.warning(err);
      return;
    }
    const nextName = renameValue.trim();
    if (nextName === renameTarget.name) {
      setRenameTarget(null);
      return;
    }
    const oldPath = joinRemotePath(path, renameTarget.name);
    const newPath = joinRemotePath(path, nextName);
    setRenameLoading(true);
    try {
      const out = await executeCommand(
        adb,
        `mv ${shellQuote(oldPath)} ${shellQuote(newPath)} && echo ${CMD_OK_MARKER}`,
      );
      if (out.includes(CMD_OK_MARKER)) {
        message.success(`已重命名为 ${nextName}`);
        reportAuditIfRemote(deviceId, {
          action: 'file_rename',
          target: oldPath,
          result: 'success',
          detail: `重命名为 ${newPath}`,
        });
        setRenameTarget(null);
        await load(path);
      } else {
        const detail = out.trim() || '设备返回重命名失败';
        message.error(`重命名失败: ${detail}`);
        reportAuditIfRemote(deviceId, {
          action: 'file_rename',
          target: oldPath,
          result: 'failed',
          detail: detail.slice(0, 500),
        });
      }
    } finally {
      if (mountedRef.current) {
        setRenameLoading(false);
      }
    }
  };

  const deleteFile = async (file: FileItem) => {
    const fullPath = joinRemotePath(path, file.name);
    const cmd =
      file.type === 'dir'
        ? `rm -rf ${shellQuote(fullPath)} && echo ${CMD_OK_MARKER}`
        : `rm -f ${shellQuote(fullPath)} && echo ${CMD_OK_MARKER}`;
    const out = await executeCommand(adb, cmd);
    if (out.includes(CMD_OK_MARKER)) {
      message.success(`已删除 ${file.name}`);
      reportAuditIfRemote(deviceId, {
        action: 'file_delete',
        target: fullPath,
        result: 'success',
        detail: `删除${file.type === 'dir' ? '目录' : '文件'} ${fullPath}`,
      });
      await load(path);
    } else {
      const detail = out.trim() || '删除失败';
      message.error(`删除失败: ${detail}`);
      reportAuditIfRemote(deviceId, {
        action: 'file_delete',
        target: fullPath,
        result: 'failed',
        detail: detail.slice(0, 500),
      });
    }
  };

  const handleBatchDelete = async () => {
    const names = selectedRowKeys.map(String);
    if (names.length === 0) return;
    setBatchDeleting(true);
    try {
      const fullPaths = names.map((n) => joinRemotePath(path, n));
      const chunkSize = 25;
      const errors: string[] = [];
      for (let i = 0; i < fullPaths.length; i += chunkSize) {
        const chunk = fullPaths.slice(i, i + chunkSize);
        const args = chunk.map((p) => shellQuote(p)).join(' ');
        const out = await executeCommand(adb, `rm -rf ${args} && echo ${CMD_OK_MARKER}`);
        if (!out.includes(CMD_OK_MARKER)) {
          errors.push(out.trim() || '部分条目删除失败');
        }
      }

      if (errors.length === 0) {
        message.success(`已批量删除 ${names.length} 项`);
        reportAuditIfRemote(deviceId, {
          action: 'file_delete',
          target: path,
          result: 'success',
          detail: `批量删除 ${names.length} 项: ${names.slice(0, 12).join(', ')}`,
        });
      } else {
        message.warning(`批量删除完成，但存在异常: ${errors[0]}`);
        reportAuditIfRemote(deviceId, {
          action: 'file_delete',
          target: path,
          result: 'warning',
          detail: `批量删除 ${names.length} 项部分异常: ${errors.join('; ').slice(0, 400)}`,
        });
      }
      setSelectedRowKeys([]);
      await load(path);
    } finally {
      if (mountedRef.current) {
        setBatchDeleting(false);
      }
    }
  };

  const closePreviewModal = () => {
    previewSeqRef.current += 1;
    revokePreviewBlobUrl();
    setPreviewState((prev) => ({
      ...prev,
      open: false,
      loading: false,
      imageUrl: '',
      textContent: '',
      error: '',
    }));
  };

  const openPreviewModal = async (file: FileItem) => {
    const kind = getPreviewKind(file);
    if (!kind) return;

    const seq = ++previewSeqRef.current;
    revokePreviewBlobUrl();
    const fullPath = joinRemotePath(path, file.name);
    const maxBytes = kind === 'text' ? MAX_TEXT_PREVIEW_BYTES : MAX_IMAGE_PREVIEW_BYTES;

    setPreviewState({
      open: true,
      file,
      fullPath,
      kind,
      loading: true,
      loadedBytes: 0,
      error: '',
      textContent: '',
      imageUrl: '',
    });

    try {
      const sync = await adb.sync();
      const chunks: Uint8Array[] = [];
      let received = 0;
      let truncated = false;
      try {
        const reader = sync.read(fullPath).getReader();
        while (true) {
          if (seq !== previewSeqRef.current) {
            await reader.cancel().catch(() => {});
            return;
          }
          const { done, value } = await reader.read();
          if (done) break;
          if (!value) continue;
          received += value.byteLength;
          if (received > maxBytes) {
            truncated = true;
            await reader.cancel().catch(() => {});
            break;
          }
          chunks.push(value);
          if (mountedRef.current && seq === previewSeqRef.current) {
            setPreviewState((prev) => ({ ...prev, loadedBytes: received }));
          }
        }
      } finally {
        await sync.dispose();
      }

      if (!mountedRef.current || seq !== previewSeqRef.current) return;

      if (truncated) {
        setPreviewState((prev) => ({
          ...prev,
          loading: false,
          error: `文件实际体积超出预览上限 (${formatBytes(maxBytes)})，请直接点击下载查看。`,
        }));
        return;
      }

      const merged = concatUint8Arrays(chunks);
      if (kind === 'text') {
        const decoded = new TextDecoder('utf-8', { fatal: false }).decode(merged);
        previewBlobRef.current = new Blob([merged as BlobPart], {
          type: 'text/plain;charset=utf-8',
        });
        setPreviewState((prev) => ({
          ...prev,
          loading: false,
          loadedBytes: merged.byteLength,
          textContent: decoded,
        }));
      } else {
        const mime = IMAGE_MIME_MAP[getFileExt(file.name)] || 'application/octet-stream';
        const blob = new Blob([merged as BlobPart], { type: mime });
        const url = URL.createObjectURL(blob);
        previewBlobUrlRef.current = url;
        previewBlobRef.current = blob;
        setPreviewState((prev) => ({
          ...prev,
          loading: false,
          loadedBytes: merged.byteLength,
          imageUrl: url,
        }));
      }
    } catch (e: any) {
      if (!mountedRef.current || seq !== previewSeqRef.current) return;
      setPreviewState((prev) => ({
        ...prev,
        loading: false,
        error: `读取预览失败: ${e?.message || e}`,
      }));
    }
  };

  const handleDownloadFromPreview = () => {
    if (!previewState.file) return;
    if (previewBlobRef.current) {
      const url = URL.createObjectURL(previewBlobRef.current);
      const a = document.createElement('a');
      a.href = url;
      a.download = previewState.file.name;
      a.click();
      URL.revokeObjectURL(url);
      message.success(`下载完成: ${previewState.file.name}`);
      return;
    }
    void downloadFile(previewState.file, previewState.fullPath);
  };

  const filteredFiles = useMemo(() => {
    const kw = searchKeyword.trim().toLowerCase();
    return files.filter((item) => {
      if (typeFilter === 'dir' && item.type !== 'dir') return false;
      if (typeFilter === 'file' && item.type !== 'file') return false;
      if (typeFilter === 'other' && item.type !== 'link' && item.type !== 'other') return false;
      if (kw && !item.name.toLowerCase().includes(kw)) return false;
      return true;
    });
  }, [files, searchKeyword, typeFilter]);

  const renderEntryIcon = (item: FileItem) => {
    if (item.type === 'dir') {
      return <FolderOutlined style={{ marginRight: 6, color: '#2563eb' }} />;
    }
    if (item.type === 'link') {
      return <LinkOutlined style={{ marginRight: 6, color: '#7c3aed' }} />;
    }
    const ext = getFileExt(item.name);
    if (IMAGE_PREVIEW_EXTS.has(ext)) {
      return <FileImageOutlined style={{ marginRight: 6, color: '#059669' }} />;
    }
    if (TEXT_PREVIEW_EXTS.has(ext)) {
      return <FileTextOutlined style={{ marginRight: 6, color: '#0284c7' }} />;
    }
    return <FileOutlined style={{ marginRight: 6, color: '#64748b' }} />;
  };

  const columns: ColumnsType<FileItem> = [
    {
      title: '名称',
      dataIndex: 'name',
      ellipsis: true,
      sorter: (a, b) => a.name.localeCompare(b.name),
      render: (name: string, r: FileItem) =>
        r.type === 'dir' ? (
          <a onClick={() => enterDir(name)}>
            {renderEntryIcon(r)}
            {name}
          </a>
        ) : (
          <span>
            {renderEntryIcon(r)}
            {name}
          </span>
        ),
    },
    {
      title: '类型',
      dataIndex: 'type',
      width: 74,
      render: (t: FileItem['type']) => {
        const meta = TYPE_META[t] || TYPE_META.other;
        return (
          <Tag color={meta.color} style={{ marginInlineEnd: 0 }}>
            {meta.label}
          </Tag>
        );
      },
    },
    {
      title: '大小',
      dataIndex: 'size',
      width: 96,
      sorter: (a, b) => a.size - b.size,
      render: (s: number, r: FileItem) => (r.type === 'dir' ? '-' : formatBytes(s)),
    },
    {
      title: '修改时间',
      dataIndex: 'mtime',
      width: 158,
      sorter: (a, b) => a.mtime - b.mtime,
      render: (m: number) => (
        <span className="pm-mono" style={{ fontSize: 12, color: '#475569' }}>
          {formatFileMtime(m)}
        </span>
      ),
    },
    {
      title: '操作',
      key: 'actions',
      width: 260,
      fixed: 'right',
      render: (_: unknown, r: FileItem) => {
        const fullPath = joinRemotePath(path, r.name);
        const previewKind = getPreviewKind(r);
        return (
          <Space size={2} wrap={false}>
            {previewKind && (
              <Button
                type="link"
                size="small"
                style={{ paddingInline: 4 }}
                onClick={() => void openPreviewModal(r)}
              >
                预览
              </Button>
            )}
            {r.type === 'file' && (
              <Button
                type="link"
                size="small"
                style={{ paddingInline: 4 }}
                onClick={() => void downloadFile(r)}
              >
                下载
              </Button>
            )}
            <Button
              type="link"
              size="small"
              style={{ paddingInline: 4 }}
              onClick={() => openRenameModal(r)}
            >
              重命名
            </Button>
            <Tooltip title={`复制完整路径: ${fullPath}`}>
              <Button
                type="link"
                size="small"
                style={{ paddingInline: 4 }}
                onClick={() => void copyText(fullPath, `已复制路径: ${fullPath}`)}
              >
                复制路径
              </Button>
            </Tooltip>
            <Popconfirm
              title={`确认删除 ${r.name}？`}
              description={r.type === 'dir' ? '将递归删除该目录下全部内容，操作不可恢复。' : undefined}
              okText="确认删除"
              okButtonProps={{ danger: true }}
              onConfirm={() => void deleteFile(r)}
            >
              <Button type="link" size="small" danger style={{ paddingInline: 4 }}>
                删除
              </Button>
            </Popconfirm>
          </Space>
        );
      },
    },
  ];

  return (
    <div
      style={{ position: 'relative' }}
      onDragEnter={handleDropZoneDragEnter}
      onDragOver={handleDropZoneDragOver}
      onDragLeave={handleDropZoneDragLeave}
      onDrop={handleDropZoneDrop}
    >
      {/* 快捷目录书签条 */}
      <div
        style={{
          display: 'flex',
          flexWrap: 'wrap',
          alignItems: 'center',
          gap: 6,
          marginBottom: 10,
        }}
      >
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          快捷书签:
        </Typography.Text>
        {BOOKMARKS.map((bm) => {
          const isActive = path === bm.path;
          return (
            <Button
              key={bm.path}
              size="small"
              type={isActive ? 'primary' : 'default'}
              ghost={isActive}
              onClick={() => void load(bm.path)}
            >
              {bm.label}
            </Button>
          );
        })}
      </div>

      {/* 导航与操作工具栏 */}
      <Space wrap style={{ marginBottom: 10, width: '100%' }}>
        <Button icon={<ArrowUpOutlined />} disabled={path === '/' || loading} onClick={goUp}>
          上级目录
        </Button>
        <Button icon={<ReloadOutlined />} loading={loading} onClick={() => void load(path)}>
          刷新
        </Button>
        <Space.Compact style={{ width: 'min(340px, 100%)' }}>
          <Input
            value={pathInput}
            onChange={(e) => setPathInput(e.target.value)}
            onPressEnter={() => void load(pathInput)}
            placeholder="输入设备路径后回车跳转"
          />
          <Button onClick={() => void load(pathInput)}>跳转</Button>
        </Space.Compact>
        <Button
          icon={<FolderAddOutlined />}
          onClick={() => {
            setMkdirName('');
            setMkdirOpen(true);
          }}
        >
          新建文件夹
        </Button>
        <input
          ref={fileInputRef}
          type="file"
          multiple
          style={{ display: 'none' }}
          onChange={(e) => {
            const list = Array.from(e.target.files || []);
            if (list.length > 0) void uploadFiles(list);
            e.target.value = '';
          }}
        />
        <Button
          type="primary"
          icon={<UploadOutlined />}
          disabled={Boolean(uploadState?.active)}
          onClick={() => fileInputRef.current?.click()}
        >
          上传文件（可多选）
        </Button>
      </Space>

      {/* 多文件拖拽上传条 */}
      <div
        role="button"
        tabIndex={0}
        onClick={() => {
          if (!uploadState?.active) fileInputRef.current?.click();
        }}
        onKeyDown={(e) => {
          if ((e.key === 'Enter' || e.key === ' ') && !uploadState?.active) {
            e.preventDefault();
            fileInputRef.current?.click();
          }
        }}
        style={{
          marginBottom: 10,
          padding: '8px 12px',
          borderRadius: 8,
          border: isDragOver ? '1.5px dashed #1677ff' : '1px dashed #cbd5e1',
          background: isDragOver ? '#eff6ff' : '#f8fafc',
          cursor: uploadState?.active ? 'not-allowed' : 'pointer',
          transition: 'all 0.15s ease',
        }}
      >
        {uploadState?.active ? (
          <div>
            <div
              style={{
                display: 'flex',
                justifyContent: 'space-between',
                alignItems: 'center',
                gap: 8,
                fontSize: 12,
                marginBottom: 4,
              }}
            >
              <span style={{ color: '#0f172a', fontWeight: 500 }}>
                正在上传 ({uploadState.currentIndex}/{uploadState.totalCount}):{' '}
                <span className="pm-mono">{uploadState.fileName}</span>
              </span>
              <span className="pm-mono" style={{ color: '#1677ff' }}>
                {formatBytes(uploadState.transferred)} / {formatBytes(uploadState.total)} (
                {uploadState.percent}%)
              </span>
            </div>
            <Progress percent={uploadState.percent} size="small" status="active" style={{ margin: 0 }} />
          </div>
        ) : (
          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'center',
              gap: 8,
              color: isDragOver ? '#1677ff' : '#64748b',
              fontSize: 12,
            }}
          >
            <InboxOutlined style={{ fontSize: 16 }} />
            <span>
              {isDragOver
                ? `松开鼠标即可批量上传至 ${path}`
                : `拖放一个或多个文件到此处（或任意列表区域）即可上传至 ${path}，点击亦可多选文件`}
            </span>
          </div>
        )}
      </div>

      {/* 面包屑 + 当前目录筛选栏 */}
      <div
        style={{
          display: 'flex',
          flexWrap: 'wrap',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: 8,
          marginBottom: 10,
        }}
      >
        <Space size={6} wrap>
          <Breadcrumb
            items={[
              { title: <a onClick={() => void load('/')}>/</a> },
              ...path
                .split('/')
                .filter(Boolean)
                .map((seg, i, arr) => ({
                  title: (
                    <a onClick={() => void load('/' + arr.slice(0, i + 1).join('/'))}>{seg}</a>
                  ),
                })),
            ]}
          />
          <Tooltip title="复制当前目录路径">
            <Button
              type="text"
              size="small"
              icon={<CopyOutlined />}
              onClick={() => void copyText(path, `已复制目录路径: ${path}`)}
            />
          </Tooltip>
        </Space>

        <Space size={8} wrap>
          <Segmented
            size="small"
            value={typeFilter}
            onChange={(val) => setTypeFilter(val as 'all' | 'dir' | 'file' | 'other')}
            options={[
              { label: `全部 (${files.length})`, value: 'all' },
              { label: '目录', value: 'dir' },
              { label: '文件', value: 'file' },
              { label: '其他', value: 'other' },
            ]}
          />
          <Input
            size="small"
            allowClear
            prefix={<SearchOutlined style={{ color: '#94a3b8' }} />}
            placeholder="按名称筛选当前目录..."
            value={searchKeyword}
            onChange={(e) => setSearchKeyword(e.target.value)}
            style={{ width: 200 }}
          />
        </Space>
      </div>

      {/* 批量操作条 */}
      {selectedRowKeys.length > 0 && (
        <div
          style={{
            marginBottom: 10,
            padding: '6px 12px',
            borderRadius: 8,
            background: '#eff6ff',
            border: '1px solid #bfdbfe',
            display: 'flex',
            flexWrap: 'wrap',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: 8,
          }}
        >
          <Typography.Text style={{ fontSize: 12.5 }}>
            已选中 <strong>{selectedRowKeys.length}</strong> 项
          </Typography.Text>
          <Space size={8}>
            <Button size="small" onClick={() => setSelectedRowKeys([])}>
              取消选择
            </Button>
            <Popconfirm
              title={`确认批量删除选中的 ${selectedRowKeys.length} 项？`}
              description="将执行 rm -rf 递归删除所选文件与目录，操作不可恢复。"
              okText="确认批量删除"
              okButtonProps={{ danger: true }}
              onConfirm={() => void handleBatchDelete()}
            >
              <Button
                size="small"
                type="primary"
                danger
                icon={<DeleteOutlined />}
                loading={batchDeleting}
              >
                批量删除 ({selectedRowKeys.length})
              </Button>
            </Popconfirm>
          </Space>
        </div>
      )}

      {/* 目录文件列表 */}
      <Table<FileItem>
        rowKey="name"
        dataSource={filteredFiles}
        loading={loading}
        size="small"
        scroll={{ x: 880 }}
        pagination={{ pageSize: 20, showSizeChanger: true, pageSizeOptions: ['20', '50', '100'] }}
        rowSelection={{
          selectedRowKeys,
          onChange: (keys) => setSelectedRowKeys(keys),
        }}
        columns={columns}
      />

      {/* 新建文件夹居中弹窗 */}
      <Modal
        title={
          <Space size={6}>
            <FolderAddOutlined />
            <span>新建文件夹</span>
          </Space>
        }
        open={mkdirOpen}
        centered
        destroyOnClose
        okText="创建"
        cancelText="取消"
        confirmLoading={mkdirLoading}
        onOk={() => void handleCreateFolder()}
        onCancel={() => {
          if (!mkdirLoading) setMkdirOpen(false);
        }}
      >
        <div style={{ marginBottom: 8, fontSize: 12, color: '#64748b' }}>
          目标路径：<span className="pm-mono">{path}</span>
        </div>
        <Input
          autoFocus
          value={mkdirName}
          onChange={(e) => setMkdirName(e.target.value)}
          onPressEnter={() => void handleCreateFolder()}
          placeholder="请输入新文件夹名称（不含 /）"
        />
      </Modal>

      {/* 重命名居中弹窗 */}
      <Modal
        title={
          <Space size={6}>
            <EditOutlined />
            <span>重命名{renameTarget?.type === 'dir' ? '文件夹' : '文件'}</span>
          </Space>
        }
        open={Boolean(renameTarget)}
        centered
        destroyOnClose
        okText="确认重命名"
        cancelText="取消"
        confirmLoading={renameLoading}
        onOk={() => void handleRenameSubmit()}
        onCancel={() => {
          if (!renameLoading) setRenameTarget(null);
        }}
      >
        <div style={{ marginBottom: 8, fontSize: 12, color: '#64748b' }}>
          原路径：
          <span className="pm-mono">
            {renameTarget ? joinRemotePath(path, renameTarget.name) : ''}
          </span>
        </div>
        <Input
          autoFocus
          value={renameValue}
          onChange={(e) => setRenameValue(e.target.value)}
          onPressEnter={() => void handleRenameSubmit()}
          placeholder="请输入新名称（不含 /）"
        />
      </Modal>

      {/* 文本 / 图片预览居中弹窗 */}
      <Modal
        title={
          <Space size={8} wrap>
            <EyeOutlined />
            <span>{previewState.kind === 'image' ? '图片预览' : '文本预览'}</span>
            {previewState.file && (
              <Tag color="blue" style={{ marginInlineEnd: 0 }}>
                {previewState.file.name}
              </Tag>
            )}
            {previewState.file && (
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                {formatBytes(previewState.file.size)}
              </Typography.Text>
            )}
          </Space>
        }
        open={previewState.open}
        centered
        destroyOnClose
        width="min(820px, 92vw)"
        onCancel={closePreviewModal}
        footer={
          <Space wrap>
            <Button
              icon={<CopyOutlined />}
              onClick={() =>
                void copyText(previewState.fullPath, `已复制路径: ${previewState.fullPath}`)
              }
            >
              复制路径
            </Button>
            {previewState.kind === 'text' && !previewState.loading && !previewState.error && (
              <Button
                icon={<CopyOutlined />}
                onClick={() => void copyText(previewState.textContent, '已复制文件内容')}
              >
                复制内容
              </Button>
            )}
            <Button
              type="primary"
              icon={<DownloadOutlined />}
              disabled={previewState.loading}
              onClick={handleDownloadFromPreview}
            >
              下载文件
            </Button>
            <Button onClick={closePreviewModal}>关闭</Button>
          </Space>
        }
      >
        <div style={{ marginBottom: 8, fontSize: 12, color: '#64748b' }}>
          设备路径：<span className="pm-mono">{previewState.fullPath}</span>
        </div>

        {previewState.loading ? (
          <div style={{ textAlign: 'center', padding: '48px 0' }}>
            <Spin
              tip={`正在流式读取文件... (${formatBytes(previewState.loadedBytes)})`}
            />
          </div>
        ) : previewState.error ? (
          <div style={{ padding: '24px 0', color: '#ef4444', fontSize: 13 }}>
            {previewState.error}
          </div>
        ) : previewState.kind === 'image' ? (
          <div
            style={{
              display: 'flex',
              justifyContent: 'center',
              alignItems: 'center',
              background: '#0f172a',
              borderRadius: 8,
              padding: 12,
              minHeight: 220,
              maxHeight: '62dvh',
              overflow: 'auto',
            }}
          >
            {previewState.imageUrl && (
              <img
                src={previewState.imageUrl}
                alt={previewState.file?.name || '预览图片'}
                style={{
                  maxWidth: '100%',
                  maxHeight: '58dvh',
                  objectFit: 'contain',
                  borderRadius: 4,
                }}
              />
            )}
          </div>
        ) : (
          <pre
            className="pm-mono"
            style={{
              margin: 0,
              padding: 12,
              background: '#0f172a',
              color: '#e2e8f0',
              borderRadius: 8,
              fontSize: 12,
              lineHeight: 1.55,
              maxHeight: '62dvh',
              overflow: 'auto',
              whiteSpace: 'pre-wrap',
              wordBreak: 'break-word',
            }}
          >
            {previewState.textContent || '(空文件)'}
          </pre>
        )}
      </Modal>
    </div>
  );
};

export default FileManagerView;
