import {
  BugOutlined,
  ClearOutlined,
  CopyOutlined,
  DashboardOutlined,
  DeleteOutlined,
  DownloadOutlined,
  PauseCircleOutlined,
  PlayCircleOutlined,
  ReloadOutlined,
  SearchOutlined,
  StopOutlined,
  VerticalAlignBottomOutlined,
} from '@ant-design/icons';
import type { Adb } from '@yume-chan/adb';
import {
  Alert,
  Badge,
  Button,
  Input,
  Modal,
  Select,
  Space,
  Spin,
  Switch,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { copyText } from '@/utils/format';
import { reportAuditIfRemote, spawnStreamingCommand } from '@/utils/webadb/adbHelpers';
import { AGENT_PACKAGE, execAdbShell, executeCommand } from '@/utils/webadb/deviceInfoCollector';

export interface LogcatViewProps {
  adb: Adb;
  deviceId?: number | string;
  deviceName?: string;
}

type LogLevel = 'V' | 'D' | 'I' | 'W' | 'E' | 'F';

interface LogEntry {
  id: number;
  raw: string;
  level: LogLevel;
  tag: string;
  pid: string;
  isHeader?: boolean;
}

interface StreamHandle {
  kill: () => Promise<void>;
  exited: Promise<void>;
}

interface SnapshotData {
  topOutput: string;
  topFallbackUsed: boolean;
  meminfoOutput: string;
  ramSummary: {
    totalRam?: string;
    freeRam?: string;
    usedRam?: string;
    agentPss?: string;
  };
  capturedAt: string;
}

const MAX_LOG_LINES = 3000;
const LOGCAT_COMMAND = 'logcat -v time -T 200';

const LEVEL_PRIORITY: Record<LogLevel, number> = {
  V: 0,
  D: 1,
  I: 2,
  W: 3,
  E: 4,
  F: 5,
};

const LEVEL_OPTIONS: { value: LogLevel; label: string }[] = [
  { value: 'V', label: 'V · Verbose (全部)' },
  { value: 'D', label: 'D · Debug+' },
  { value: 'I', label: 'I · Info+' },
  { value: 'W', label: 'W · Warn+' },
  { value: 'E', label: 'E · Error+' },
  { value: 'F', label: 'F · Fatal' },
];

const AGENT_TAG_HINTS = [
  'pm-',
  'phonemanager',
  'agentapp',
  'coremanage',
  'pmtunnel',
  'agentaccessibility',
  'cellularbinder',
  'screenprojection',
  'agentime',
  'enterpriseadmin',
  'keepalivejob',
];

// logcat -v time: "12-28 23:31:28.123 I/TagName( 1234): message"
const TIME_FORMAT_RE =
  /^(\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}\.\d{3})\s+([VDIWEF])\/([^(]+?)\(\s*(\d+)\):\s?(.*)$/;

// 兼容部分 ROM 输出 threadtime: "12-28 23:31:28.123  1234  5678 I TagName : message"
const THREADTIME_FORMAT_RE =
  /^(\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}\.\d{3})\s+(\d+)\s+\d+\s+([VDIWEF])\s+([^:]+?)\s*:\s?(.*)$/;

function parseLogLine(
  line: string,
  id: number,
  prevEntry: LogEntry | null,
): LogEntry {
  const m1 = TIME_FORMAT_RE.exec(line);
  if (m1) {
    return {
      id,
      raw: line,
      level: m1[2] as LogLevel,
      tag: m1[3].trim(),
      pid: m1[4].trim(),
    };
  }
  const m2 = THREADTIME_FORMAT_RE.exec(line);
  if (m2) {
    return {
      id,
      raw: line,
      level: m2[3] as LogLevel,
      tag: m2[4].trim(),
      pid: m2[2].trim(),
    };
  }
  if (line.startsWith('--------- beginning of ')) {
    return {
      id,
      raw: line,
      level: 'V',
      tag: '',
      pid: '',
      isHeader: true,
    };
  }
  // 堆栈续行继承上一行日志级别与 PID/Tag，避免按级别或 Agent 筛选时截断异常堆栈
  return {
    id,
    raw: line,
    level: prevEntry && !prevEntry.isHeader ? prevEntry.level : 'V',
    tag: prevEntry && !prevEntry.isHeader ? prevEntry.tag : '',
    pid: prevEntry && !prevEntry.isHeader ? prevEntry.pid : '',
  };
}

function getLevelStyle(level: LogLevel, isHeader?: boolean): React.CSSProperties {
  if (isHeader) {
    return { color: '#64748b', fontStyle: 'italic' };
  }
  switch (level) {
    case 'F':
      return {
        color: '#ff6b81',
        fontWeight: 600,
        backgroundColor: 'rgba(239, 68, 68, 0.16)',
      };
    case 'E':
      return {
        color: '#f87171',
        backgroundColor: 'rgba(239, 68, 68, 0.08)',
      };
    case 'W':
      return { color: '#fbbf24' };
    case 'I':
      return { color: '#86efac' };
    case 'D':
      return { color: '#cbd5e1' };
    case 'V':
    default:
      return { color: '#94a3b8' };
  }
}

function extractRamSummary(meminfo: string): SnapshotData['ramSummary'] {
  const totalMatch = meminfo.match(/Total RAM:\s*([^\r\n]+)/i);
  const freeMatch = meminfo.match(/Free RAM:\s*([^\r\n]+)/i);
  const usedMatch = meminfo.match(/Used RAM:\s*([^\r\n]+)/i);
  const agentRegex = new RegExp(`([\\d,]+K):\\s+${AGENT_PACKAGE.replace(/\./g, '\\.')}[^\\r\\n]*`, 'i');
  const agentMatch = meminfo.match(agentRegex);
  return {
    totalRam: totalMatch?.[1]?.trim(),
    freeRam: freeMatch?.[1]?.trim(),
    usedRam: usedMatch?.[1]?.trim(),
    agentPss: agentMatch?.[1]?.trim(),
  };
}

function isTopCommandUnsupported(out: string): boolean {
  const trimmed = (out || '').trim();
  if (!trimmed) return true;
  const lower = trimmed.toLowerCase();
  if (
    lower.includes('[error]') ||
    lower.includes('unknown option') ||
    lower.includes('invalid option') ||
    lower.includes('usage:') ||
    lower.includes('bad -o')
  ) {
    return true;
  }
  const nonEmptyLines = trimmed.split(/\r?\n/).filter((l) => l.trim().length > 0);
  return nonEmptyLines.length < 3;
}

const LogcatView: React.FC<LogcatViewProps> = ({ adb, deviceId, deviceName }) => {
  const [capturing, setCapturing] = useState(false);
  const [starting, setStarting] = useState(false);
  const [autoScroll, setAutoScroll] = useState(true);
  const [onlyAgent, setOnlyAgent] = useState(false);
  const [agentPids, setAgentPids] = useState<string[]>([]);
  const [probingPid, setProbingPid] = useState(false);
  const [minLevel, setMinLevel] = useState<LogLevel>('V');
  const [keyword, setKeyword] = useState('');
  const [entries, setEntries] = useState<LogEntry[]>([]);
  const [droppedCount, setDroppedCount] = useState(0);
  const [clearingBuffer, setClearingBuffer] = useState(false);
  const [streamError, setStreamError] = useState('');

  // Top 进程与内存快照 Modal
  const [snapshotOpen, setSnapshotOpen] = useState(false);
  const [snapshotLoading, setSnapshotLoading] = useState(false);
  const [snapshotData, setSnapshotData] = useState<SnapshotData | null>(null);

  const mountedRef = useRef(true);
  const streamRef = useRef<StreamHandle | null>(null);
  const sessionIdRef = useRef(0);
  const ringRef = useRef<LogEntry[]>([]);
  const droppedRef = useRef(0);
  const nextIdRef = useRef(1);
  const partialLineRef = useRef('');
  const flushTimerRef = useRef<number | null>(null);
  const terminalRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const cancelPendingFlush = useCallback(() => {
    if (flushTimerRef.current !== null) {
      window.clearTimeout(flushTimerRef.current);
      flushTimerRef.current = null;
    }
  }, []);

  const scheduleFlush = useCallback(() => {
    if (flushTimerRef.current !== null) return;
    flushTimerRef.current = window.setTimeout(() => {
      flushTimerRef.current = null;
      if (!mountedRef.current) return;
      setEntries(ringRef.current.slice());
      setDroppedCount(droppedRef.current);
    }, 100);
  }, []);

  const stopCapture = useCallback(async () => {
    sessionIdRef.current += 1;
    cancelPendingFlush();
    const handle = streamRef.current;
    streamRef.current = null;
    if (mountedRef.current) {
      setCapturing(false);
      setStarting(false);
    }
    if (handle) {
      try {
        await handle.kill();
      } catch {
        // ignore kill error if process already exited
      }
    }
  }, [cancelPendingFlush]);

  // 卸载或 adb 变更时自动 kill 清理设备端 logcat 进程
  useEffect(() => {
    ringRef.current = [];
    droppedRef.current = 0;
    partialLineRef.current = '';
    setEntries([]);
    setDroppedCount(0);
    setStreamError('');
    setAgentPids([]);
    setSnapshotOpen(false);
    setSnapshotData(null);

    return () => {
      void stopCapture();
    };
  }, [adb, stopCapture]);

  const probeAgentPids = useCallback(async (): Promise<string[]> => {
    setProbingPid(true);
    try {
      const raw = (await execAdbShell(adb, `pidof ${AGENT_PACKAGE}`)).trim();
      let pids = raw
        .split(/\s+/)
        .map((s) => s.trim())
        .filter((s) => /^\d+$/.test(s));

      if (pids.length === 0) {
        const psOut = await execAdbShell(
          adb,
          `ps -A 2>/dev/null || ps 2>/dev/null`,
        );
        const found: string[] = [];
        for (const line of (psOut || '').split(/\r?\n/)) {
          if (line.includes(AGENT_PACKAGE)) {
            const cols = line.trim().split(/\s+/);
            if (cols.length >= 2 && /^\d+$/.test(cols[1])) {
              found.push(cols[1]);
            }
          }
        }
        pids = Array.from(new Set(found));
      }

      if (mountedRef.current) {
        setAgentPids(pids);
      }
      return pids;
    } catch {
      if (mountedRef.current) {
        setAgentPids([]);
      }
      return [];
    } finally {
      if (mountedRef.current) {
        setProbingPid(false);
      }
    }
  }, [adb]);

  const handleToggleOnlyAgent = async (checked: boolean) => {
    setOnlyAgent(checked);
    if (checked) {
      const pids = await probeAgentPids();
      if (pids.length === 0) {
        message.info('当前未检测到运行中的 Agent PID，将按包名与 Agent Tag 兜底过滤');
      }
    }
  };

  const ingestChunk = useCallback(
    (chunk: string) => {
      if (!chunk) return;
      const combined = partialLineRef.current + chunk.replace(/\r\n/g, '\n').replace(/\r/g, '\n');
      const parts = combined.split('\n');
      partialLineRef.current = parts.pop() || '';
      if (parts.length === 0) return;

      const buf = ringRef.current;
      let prev: LogEntry | null = buf.length > 0 ? buf[buf.length - 1] : null;
      for (const rawLine of parts) {
        if (!rawLine) continue;
        const entry = parseLogLine(rawLine, nextIdRef.current++, prev);
        buf.push(entry);
        prev = entry;
      }

      if (buf.length > MAX_LOG_LINES) {
        const overflow = buf.length - MAX_LOG_LINES;
        ringRef.current = buf.slice(overflow);
        droppedRef.current += overflow;
      }
      scheduleFlush();
    },
    [scheduleFlush],
  );

  const startCapture = useCallback(async () => {
    if (capturing || starting) return;
    setStarting(true);
    setStreamError('');

    const mySessionId = ++sessionIdRef.current;
    partialLineRef.current = '';

    if (onlyAgent) {
      void probeAgentPids();
    }

    try {
      const handle = await spawnStreamingCommand(adb, LOGCAT_COMMAND, {
        onChunk: (text) => {
          if (sessionIdRef.current !== mySessionId) return;
          ingestChunk(text);
        },
        onError: (err) => {
          if (sessionIdRef.current !== mySessionId || !mountedRef.current) return;
          setStreamError(err?.message || String(err));
          setCapturing(false);
          setStarting(false);
          streamRef.current = null;
        },
        onExit: () => {
          if (sessionIdRef.current !== mySessionId || !mountedRef.current) return;
          // 刷新可能残留的最后半行
          if (partialLineRef.current.trim()) {
            const lastBuf = ringRef.current;
            const prev = lastBuf.length > 0 ? lastBuf[lastBuf.length - 1] : null;
            lastBuf.push(parseLogLine(partialLineRef.current, nextIdRef.current++, prev));
            partialLineRef.current = '';
            if (lastBuf.length > MAX_LOG_LINES) {
              const overflow = lastBuf.length - MAX_LOG_LINES;
              ringRef.current = lastBuf.slice(overflow);
              droppedRef.current += overflow;
            }
          }
          cancelPendingFlush();
          setEntries(ringRef.current.slice());
          setDroppedCount(droppedRef.current);
          setCapturing(false);
          setStarting(false);
          streamRef.current = null;
        },
      });

      if (sessionIdRef.current !== mySessionId || !mountedRef.current) {
        await handle.kill().catch(() => {});
        return;
      }

      streamRef.current = handle;
      setCapturing(true);
      setStarting(false);
      reportAuditIfRemote(deviceId, {
        action: 'logcat_start_stream',
        target: LOGCAT_COMMAND,
        result: 'success',
        detail: onlyAgent ? '开启实时 Logcat（仅看 Agent）' : '开启实时 Logcat 流',
      });
    } catch (err: any) {
      if (sessionIdRef.current !== mySessionId || !mountedRef.current) return;
      const msg = err?.message || String(err);
      setStreamError(msg);
      setStarting(false);
      setCapturing(false);
      message.error(`启动 Logcat 实时抓取失败: ${msg}`);
    }
  }, [adb, cancelPendingFlush, capturing, deviceId, ingestChunk, onlyAgent, probeAgentPids, starting]);

  const handleClearPanel = () => {
    cancelPendingFlush();
    ringRef.current = [];
    droppedRef.current = 0;
    partialLineRef.current = '';
    setEntries([]);
    setDroppedCount(0);
    message.success('已清空当前日志面板');
  };

  const handleClearDeviceBuffer = async () => {
    setClearingBuffer(true);
    try {
      const out = (await executeCommand(adb, 'logcat -c')).trim();
      if (out.includes('[Error]')) {
        message.error(`清空手机日志缓冲失败: ${out}`);
        reportAuditIfRemote(deviceId, {
          action: 'logcat_clear_buffer',
          target: 'logcat -c',
          result: 'failed',
          detail: out,
        });
        return;
      }
      cancelPendingFlush();
      ringRef.current = [];
      droppedRef.current = 0;
      partialLineRef.current = '';
      setEntries([]);
      setDroppedCount(0);
      message.success('已清空手机端 Logcat 缓冲区 (logcat -c)');
      reportAuditIfRemote(deviceId, {
        action: 'logcat_clear_buffer',
        target: 'logcat -c',
        result: 'success',
        detail: '已清空设备 Logcat 缓冲',
      });
    } finally {
      if (mountedRef.current) {
        setClearingBuffer(false);
      }
    }
  };

  const agentPidSet = useMemo(() => new Set(agentPids), [agentPids]);

  const filteredEntries = useMemo(() => {
    const minPrio = LEVEL_PRIORITY[minLevel];
    const kw = keyword.trim().toLowerCase();
    return entries.filter((entry) => {
      if (entry.isHeader) {
        return !onlyAgent && !kw && minLevel === 'V';
      }
      if (LEVEL_PRIORITY[entry.level] < minPrio) {
        return false;
      }
      if (onlyAgent) {
        const pidMatch = agentPidSet.size > 0 && Boolean(entry.pid) && agentPidSet.has(entry.pid);
        const rawLower = entry.raw.toLowerCase();
        const pkgMatch = rawLower.includes(AGENT_PACKAGE);
        const tagLower = entry.tag.toLowerCase();
        const tagMatch =
          agentPidSet.size === 0 && AGENT_TAG_HINTS.some((hint) => tagLower.includes(hint));
        if (!pidMatch && !pkgMatch && !tagMatch) {
          return false;
        }
      }
      if (kw) {
        const hit =
          entry.tag.toLowerCase().includes(kw) ||
          entry.pid.includes(kw) ||
          entry.raw.toLowerCase().includes(kw);
        if (!hit) return false;
      }
      return true;
    });
  }, [agentPidSet, entries, keyword, minLevel, onlyAgent]);

  // 自动贴底滚动
  useEffect(() => {
    if (!autoScroll) return;
    const el = terminalRef.current;
    if (!el) return;
    el.scrollTop = el.scrollHeight;
  }, [filteredEntries, autoScroll]);

  const handleExportLog = () => {
    const targetList = filteredEntries.length > 0 ? filteredEntries : entries;
    if (targetList.length === 0) {
      message.warning('当前没有可导出的日志内容');
      return;
    }
    const content = targetList.map((e) => e.raw).join('\n') + '\n';
    const blob = new Blob([content], { type: 'text/plain;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const safeName = (deviceName || (deviceId ? `device_${deviceId}` : 'android'))
      .replace(/[^a-zA-Z0-9\u4e00-\u9fa5_-]+/g, '_')
      .slice(0, 40);
    const ts = new Date().toISOString().replace(/[:.]/g, '-').slice(0, 19);
    const a = document.createElement('a');
    a.href = url;
    a.download = `${safeName}_logcat_${ts}.log`;
    a.click();
    URL.revokeObjectURL(url);
    message.success(`已导出 ${targetList.length} 行日志`);
  };

  // Top 进程与内存快照
  const loadSnapshot = useCallback(async () => {
    setSnapshotLoading(true);
    try {
      const [primaryTop, meminfo] = await Promise.all([
        executeCommand(adb, 'top -b -n 1 -o %CPU,%MEM,RES,ARGS'),
        executeCommand(adb, 'dumpsys meminfo'),
      ]);

      let topOutput = primaryTop.trim();
      let topFallbackUsed = false;
      if (isTopCommandUnsupported(topOutput)) {
        topFallbackUsed = true;
        topOutput = (await executeCommand(adb, 'top -b -n 1')).trim();
      }

      if (!mountedRef.current) return;
      const cleanMem = meminfo.trim() || '(无输出)';
      setSnapshotData({
        topOutput: topOutput || '(无输出)',
        topFallbackUsed,
        meminfoOutput: cleanMem,
        ramSummary: extractRamSummary(cleanMem),
        capturedAt: new Date().toLocaleTimeString(),
      });
    } catch (err: any) {
      message.error(`采集 Top 与内存快照失败: ${err?.message || err}`);
    } finally {
      if (mountedRef.current) {
        setSnapshotLoading(false);
      }
    }
  }, [adb]);

  const handleOpenSnapshotModal = () => {
    setSnapshotOpen(true);
    void loadSnapshot();
  };

  return (
    <div style={{ minWidth: 0 }}>
      {/* 主控制工具栏 */}
      <Space wrap size={[8, 8]} style={{ marginBottom: 10, width: '100%' }}>
        {!capturing ? (
          <Button
            type="primary"
            icon={<PlayCircleOutlined />}
            loading={starting}
            onClick={startCapture}
          >
            开始实时抓取
          </Button>
        ) : (
          <Button danger icon={<StopOutlined />} onClick={() => void stopCapture()}>
            停止抓取
          </Button>
        )}

        <Button
          icon={autoScroll ? <PauseCircleOutlined /> : <VerticalAlignBottomOutlined />}
          type={autoScroll ? 'default' : 'primary'}
          ghost={!autoScroll}
          onClick={() => setAutoScroll((prev) => !prev)}
        >
          {autoScroll ? '暂停滚屏' : '恢复自动贴底'}
        </Button>

        <Space
          size={6}
          style={{
            padding: '2px 8px',
            borderRadius: 6,
            background: '#f8fafc',
            border: '1px solid #e2e8f0',
          }}
        >
          <BugOutlined style={{ color: onlyAgent ? '#1677ff' : '#64748b' }} />
          <span style={{ fontSize: 12.5 }}>仅看 Agent 进程</span>
          <Switch
            size="small"
            checked={onlyAgent}
            loading={probingPid}
            onChange={handleToggleOnlyAgent}
          />
          {onlyAgent && (
            <Tooltip title="点击重新检测 Agent 进程 PID">
              <Tag
                color={agentPids.length > 0 ? 'blue' : 'warning'}
                style={{ marginInlineEnd: 0, cursor: 'pointer' }}
                onClick={() => void probeAgentPids()}
              >
                {agentPids.length > 0 ? `PID: ${agentPids.join(',')}` : '未检测到 PID'}
              </Tag>
            </Tooltip>
          )}
        </Space>

        <Select<LogLevel>
          size="middle"
          style={{ width: 158 }}
          value={minLevel}
          onChange={(val) => setMinLevel(val)}
          options={LEVEL_OPTIONS}
        />

        <Input
          style={{ width: 'min(220px, 100%)' }}
          allowClear
          prefix={<SearchOutlined style={{ color: '#94a3b8' }} />}
          placeholder="过滤 Tag / PID / 关键字"
          value={keyword}
          onChange={(e) => setKeyword(e.target.value)}
        />

        <Button icon={<ClearOutlined />} onClick={handleClearPanel} disabled={entries.length === 0}>
          清空面板
        </Button>

        <Tooltip title="在设备端执行 logcat -c 清除手机历史日志缓存">
          <Button
            icon={<DeleteOutlined />}
            loading={clearingBuffer}
            onClick={handleClearDeviceBuffer}
          >
            清空手机缓冲
          </Button>
        </Tooltip>

        <Button
          icon={<DownloadOutlined />}
          onClick={handleExportLog}
          disabled={entries.length === 0}
        >
          导出 .log
        </Button>

        <Button icon={<DashboardOutlined />} onClick={handleOpenSnapshotModal}>
          Top 进程与内存快照
        </Button>
      </Space>

      {/* 状态汇总条 */}
      <div
        style={{
          display: 'flex',
          flexWrap: 'wrap',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: 8,
          marginBottom: 8,
          fontSize: 12,
          color: '#64748b',
        }}
      >
        <Space size={12} wrap>
          <Badge
            status={capturing ? 'processing' : 'default'}
            text={capturing ? '正在实时流式抓取 (logcat -v time -T 200)' : '已停止抓取'}
          />
          <span>
            环形缓存：<strong className="pm-mono">{entries.length}</strong> / {MAX_LOG_LINES} 行
          </span>
          <span>
            当前显示：<strong className="pm-mono">{filteredEntries.length}</strong> 行
          </span>
          {droppedCount > 0 && (
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              （已自动淘汰最旧 {droppedCount} 行防止卡顿）
            </Typography.Text>
          )}
        </Space>
        <Space size={6} wrap>
          <span style={{ color: '#f87171' }}>● E/F 错误</span>
          <span style={{ color: '#d97706' }}>● W 告警</span>
          <span style={{ color: '#16a34a' }}>● I 信息</span>
          <span style={{ color: '#64748b' }}>● D/V 调试</span>
        </Space>
      </div>

      {streamError && (
        <Alert
          type="error"
          showIcon
          closable
          onClose={() => setStreamError('')}
          style={{ marginBottom: 10 }}
          message="Logcat 实时流中断"
          description={streamError}
        />
      )}

      {/* 深色等宽日志终端区 */}
      <div
        ref={terminalRef}
        className="pm-terminal"
        style={{
          height: 'clamp(320px, 56dvh, 560px)',
          color: '#e2e8f0',
          padding: '10px 12px',
          lineHeight: 1.5,
        }}
      >
        {filteredEntries.length === 0 ? (
          <div style={{ color: '#64748b', paddingTop: 12 }}>
            {entries.length === 0
              ? capturing
                ? '已连接设备 Logcat 流，等待新日志输出...'
                : '点击「开始实时抓取」拉取最近 200 行并持续追踪设备 Logcat 实时日志。'
              : '当前筛选条件下暂无匹配的日志行，可放宽日志级别或清空关键字过滤。'}
          </div>
        ) : (
          filteredEntries.map((entry) => (
            <div
              key={entry.id}
              style={{
                ...getLevelStyle(entry.level, entry.isHeader),
                paddingInline: 4,
                borderRadius: 2,
              }}
            >
              {entry.raw}
            </div>
          ))
        )}
      </div>

      {/* 居中 Modal：Top 进程与内存快照 */}
      <Modal
        title="Top 进程与系统内存快照"
        open={snapshotOpen}
        onCancel={() => setSnapshotOpen(false)}
        centered
        destroyOnClose
        width="min(940px, 94vw)"
        footer={
          <Space wrap>
            {snapshotData?.capturedAt && (
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                采集时间：{snapshotData.capturedAt}
              </Typography.Text>
            )}
            <Button
              icon={<ReloadOutlined />}
              loading={snapshotLoading}
              onClick={() => void loadSnapshot()}
            >
              刷新快照
            </Button>
            <Button
              icon={<CopyOutlined />}
              disabled={!snapshotData || snapshotLoading}
              onClick={() => {
                if (!snapshotData) return;
                copyText(
                  `=== TOP 进程 ===\n${snapshotData.topOutput}\n\n=== DUMPSYS MEMINFO ===\n${snapshotData.meminfoOutput}`,
                  '已复制完整进程与内存快照',
                );
              }}
            >
              复制全部
            </Button>
            <Button type="primary" onClick={() => setSnapshotOpen(false)}>
              关闭
            </Button>
          </Space>
        }
      >
        <Spin spinning={snapshotLoading} tip="正在执行 top 与 dumpsys meminfo 采样...">
          <Space direction="vertical" size={12} style={{ width: '100%' }}>
            {snapshotData?.ramSummary && (
              <Space wrap size={[6, 6]}>
                {snapshotData.ramSummary.totalRam && (
                  <Tag color="blue">总内存: {snapshotData.ramSummary.totalRam}</Tag>
                )}
                {snapshotData.ramSummary.usedRam && (
                  <Tag color="orange">已用: {snapshotData.ramSummary.usedRam}</Tag>
                )}
                {snapshotData.ramSummary.freeRam && (
                  <Tag color="green">可用: {snapshotData.ramSummary.freeRam}</Tag>
                )}
                {snapshotData.ramSummary.agentPss && (
                  <Tag color="purple">Agent PSS: {snapshotData.ramSummary.agentPss}</Tag>
                )}
                {snapshotData.topFallbackUsed && (
                  <Tag color="default">已自动兼容回退 top -b -n 1</Tag>
                )}
              </Space>
            )}

            <div>
              <div
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  marginBottom: 6,
                }}
              >
                <Typography.Text strong>
                  CPU / 内存占用 Top 进程（
                  {snapshotData?.topFallbackUsed
                    ? 'top -b -n 1'
                    : 'top -b -n 1 -o %CPU,%MEM,RES,ARGS'}
                  ）
                </Typography.Text>
                <Button
                  size="small"
                  type="link"
                  icon={<CopyOutlined />}
                  disabled={!snapshotData}
                  onClick={() => copyText(snapshotData?.topOutput || '', '已复制 Top 进程输出')}
                >
                  复制 Top
                </Button>
              </div>
              <div className="pm-terminal" style={{ maxHeight: '28vh', color: '#e2e8f0' }}>
                {snapshotData?.topOutput || '等待采集...'}
              </div>
            </div>

            <div>
              <div
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  marginBottom: 6,
                }}
              >
                <Typography.Text strong>系统内存汇总 (dumpsys meminfo)</Typography.Text>
                <Button
                  size="small"
                  type="link"
                  icon={<CopyOutlined />}
                  disabled={!snapshotData}
                  onClick={() =>
                    copyText(snapshotData?.meminfoOutput || '', '已复制 dumpsys meminfo 输出')
                  }
                >
                  复制 Meminfo
                </Button>
              </div>
              <div className="pm-terminal" style={{ maxHeight: '30vh', color: '#bae6fd' }}>
                {snapshotData?.meminfoOutput || '等待采集...'}
              </div>
            </div>
          </Space>
        </Spin>
      </Modal>
    </div>
  );
};

export default LogcatView;
