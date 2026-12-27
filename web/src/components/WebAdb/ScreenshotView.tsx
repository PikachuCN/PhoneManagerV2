import { CameraOutlined, DownloadOutlined, ExpandOutlined } from '@ant-design/icons';
import type { Adb } from '@yume-chan/adb';
import { Alert, Button, Empty, Image, Space, Spin, Tooltip, message } from 'antd';
import React, { useEffect, useState } from 'react';
import { formatBytes } from '@/utils/format';

interface Props {
  adb: Adb;
}

const ScreenshotView: React.FC<Props> = ({ adb }) => {
  const [loading, setLoading] = useState(false);
  const [imgUrl, setImgUrl] = useState('');
  const [imgSize, setImgSize] = useState(0);
  const [capturedAt, setCapturedAt] = useState('');
  const [err, setErr] = useState('');
  const [previewOpen, setPreviewOpen] = useState(false);

  const capture = async () => {
    setLoading(true);
    setErr('');
    try {
      const b64 = await adb.subprocess.noneProtocol.spawnWaitText('screencap -p | base64');
      if (!b64) {
        throw new Error('截屏输出为空，可能设备拒绝截屏或锁屏保护');
      }
      const clean = b64.replace(/\s+/g, '');
      const binStr = atob(clean);
      const out = new Uint8Array(binStr.length);
      for (let i = 0; i < binStr.length; i++) out[i] = binStr.charCodeAt(i);

      if (out[0] !== 0x89 || out[1] !== 0x50 || out[2] !== 0x4e || out[3] !== 0x47) {
        throw new Error('返回数据不是有效的 PNG 图像');
      }
      const blob = new Blob([out.buffer.slice(out.byteOffset, out.byteOffset + out.byteLength)], {
        type: 'image/png',
      });
      const url = URL.createObjectURL(blob);
      setImgUrl((prev) => {
        if (prev) URL.revokeObjectURL(prev);
        return url;
      });
      setImgSize(out.length);
      setCapturedAt(new Date().toLocaleTimeString());
    } catch (e: any) {
      const msg = e?.message || String(e);
      setErr(msg);
      message.error('截图失败: ' + msg);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    return () => {
      if (imgUrl) URL.revokeObjectURL(imgUrl);
    };
  }, [imgUrl]);

  const download = () => {
    if (!imgUrl) return;
    const a = document.createElement('a');
    a.href = imgUrl;
    a.download = `screenshot-${Date.now()}.png`;
    a.click();
  };

  return (
    <div>
      <Space style={{ marginBottom: 12 }} wrap>
        <Button type="primary" icon={<CameraOutlined />} loading={loading} onClick={capture}>
          {loading ? '正在截取...' : '立即截屏'}
        </Button>
        <Button icon={<DownloadOutlined />} disabled={!imgUrl} onClick={download}>
          下载 PNG
        </Button>
        <Tooltip title="弹窗放大预览原图（支持缩放与旋转）">
          <Button
            icon={<ExpandOutlined />}
            disabled={!imgUrl}
            onClick={() => imgUrl && setPreviewOpen(true)}
          >
            大图预览
          </Button>
        </Tooltip>
        {imgUrl && (
          <span style={{ color: '#64748b', fontSize: 12 }}>
            {capturedAt} · {formatBytes(imgSize)}
          </span>
        )}
      </Space>

      {err && (
        <Alert type="error" showIcon closable style={{ marginBottom: 12 }} message="截图失败" description={err} />
      )}

      <div
        style={{
          border: '1px solid #e2e8f0',
          borderRadius: 8,
          background: '#f8fafc',
          height: 'clamp(300px, 54dvh, 520px)',
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'center',
          padding: 12,
          overflow: 'hidden',
        }}
      >
        {loading ? (
          <Spin size="large" tip="正在通过 ADB 抓取屏幕..." />
        ) : imgUrl ? (
          <Image
            src={imgUrl}
            alt="screenshot"
            style={{
              maxWidth: '100%',
              maxHeight: 'clamp(268px, 48dvh, 488px)',
              objectFit: 'contain',
              borderRadius: 6,
            }}
            preview={{
              visible: previewOpen,
              onVisibleChange: (v) => setPreviewOpen(v),
            }}
          />
        ) : (
          <Empty description="点击「立即截屏」抓取手机当前画面" />
        )}
      </div>
    </div>
  );
};

export default ScreenshotView;
