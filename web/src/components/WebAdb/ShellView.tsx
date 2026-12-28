import {
  ClearOutlined,
  CopyOutlined,
  DownloadOutlined,
  HistoryOutlined,
  PlayCircleOutlined,
  StopOutlined,
} from '@ant-design/icons';
import type { Adb } from '@yume-chan/adb';
import {
  Badge,
  Button,
  Input,
  Segmented,
  Space,
  Switch,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { copyText, formatBytes } from '@/utils/format';
import {
  reportAuditIfRemote,
  spawnStreamingCommand,
} from '@/utils/webadb/adbHelpers';

export interface ShellViewProps {
  adb: Adb;
  deviceId?: number | string;
}

type StreamingHandle = Awaited<ReturnType<typeof spawnStreamingCommand>>;

interface QuickCommandItem {
  label: string;
  cmd: string;
}

interface QuickCommandCategory {
  key: string;
  label: string;
  items: QuickCommandItem[];
}

const HISTORY_STORAGE_KEY = 'pm_webadb_shell_history';
const MAX_HISTORY_COUNT = 30;
const MAX_OUTPUT_CHARS = 200 * 1024;
const TRIM_NOTICE = '[...早期输出超过 200KB 已自动裁切...]\n';

const QUICK_COMMAND_CATEGORIES: QuickCommandCategory[] = [
  {
    key: 'agent',
    label: 'Agent 诊断',
    items: [
      { label: 'Agent 内存占用', cmd: 'dumpsys meminfo com.mcms.phonemanager.agent' },
      { label: 'Agent 进程状态', cmd: 'ps -A | grep phonemanager' },
      {
        label: '配机参数查询',
        cmd: 'content query --uri content://com.mcms.phonemanager.agent.provisioning/device',
      },
      {
        label: '安装未知应用权限',
        cmd: 'appops get com.mcms.phonemanager.agent REQUEST_INSTALL_PACKAGES',
      },
      { label: '省电白名单检查', cmd: 'dumpsys deviceidle whitelist | grep phonemanager' },
      { label: 'Agent 服务状态', cmd: 'dumpsys activity services com.mcms.phonemanager.agent' },
    ],
  },
  {
    key: 'network',
    label: '网络与代理',
    items: [
      { label: '网卡与 IP', cmd: 'ip addr' },
      { label: '路由表', cmd: 'ip route' },
      {
        label: '网络连通状态',
        cmd: 'dumpsys connectivity | grep -E "Active|NetworkAgentInfo|VALIDATED" | head -n 30',
      },
      {
        label: 'Wi-Fi 详情',
        cmd: 'dumpsys wifi | grep -E "mWifiInfo|SSID|RSSI|ipAddress" | head -n 15',
      },
      { label: 'Ping 连通性测试', cmd: 'ping -c 4 223.5.5.5' },
      { label: 'DNS 属性', cmd: 'getprop | grep dns' },
    ],
  },
  {
    key: 'system',
    label: '系统与硬件',
    items: [
      { label: '设备型号', cmd: 'getprop ro.product.model' },
      { label: 'Android 版本', cmd: 'getprop ro.build.version.release' },
      { label: '电池状态', cmd: 'dumpsys battery' },
      { label: '分辨率与 DPI', cmd: 'wm size && wm density' },
      { label: '运行时长', cmd: 'uptime' },
      { label: 'Android ID', cmd: 'settings get secure android_id' },
    ],
  },
  {
    key: 'apps',
    label: '应用包管理',
    items: [
      { label: '第三方应用列表', cmd: 'pm list packages -3' },
      { label: '已停用应用', cmd: 'pm list packages -d' },
      {
        label: '当前前台 Activity',
        cmd: 'dumpsys activity activities | grep -E "mResumedActivity|topResumedActivity"',
      },
      {
        label: '当前焦点窗口',
        cmd: 'dumpsys window | grep -E "mCurrentFocus|mFocusedApp"',
      },
      { label: '最近 50 行日志', cmd: 'logcat -d -t 50' },
    ],
  },
  {
    key: 'perf',
    label: '存储与性能',
    items: [
      { label: '磁盘占用', cmd: 'df -h /data /sdcard' },
      { label: '内存概览', cmd: 'free -m' },
      { label: 'CPU 平均负载', cmd: 'cat /proc/loadavg' },
      { label: '进程 CPU 快照', cmd: 'top -n 1 -b | head -n 25' },
      { label: '温控状态', cmd: 'dumpsys thermalservice' },
    ],
  },
];

function appendOutputWithCap(prev: string, chunk: string): string {
  if (!chunk) return prev;
  const combined = prev + chunk;
  if (combined.length <= MAX_OUTPUT_CHARS) {
    return combined;
  }
  const keepLen = MAX_OUTPUT_CHARS - TRIM_NOTICE.length;
  let sliced = combined.slice(combined.length - keepLen);
  const firstNl = sliced.indexOf('\n');
  if (firstNl > 0 && firstNl < 4096) {
    sliced = sliced.slice(firstNl + 1);
  }
  return TRIM_NOTICE + sliced;
}

function loadShellHistory(): string[] {
  try {
    const raw = window.localStorage.getItem(HISTORY_STORAGE_KEY);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed
      .filter((item): item is string => typeof item === 'string' && item.trim().length > 0)
      .slice(0, MAX_HISTORY_COUNT);
  } catch {
    return [];
  }
}

function saveShellHistory(list: string[]): void {
  try {
    window.localStorage.setItem(
      HISTORY_STORAGE_KEY,
      JSON.stringify(list.slice(0, MAX_HISTORY_COUNT)),
    );
  } catch {
    // 忽略隐私模式或存储配额异常
  }
}

const ShellView: React.FC<ShellViewProps> = ({ adb, deviceId }) => {
  const [command, setCommand] = useState('dumpsys meminfo com.mcms.phonemanager.agent');
  const [output, setOutput] = useState('');
  const [running, setRunning] = useState(false);
  const [autoScroll, setAutoScroll] = useState(true);
  const [activeCategory, setActiveCategory] = useState<string>('agent');
  const [cmdHistory, setCmdHistory] = useState<string[]>(() => loadShellHistory());

  const terminalRef = useRef<HTMLDivElement>(null);
  const handleRef = useRef<StreamingHandle | null>(null);
  const runSeqRef = useRef(0);
  const mountedRef = useRef(true);
  const pendingChunksRef = useRef<string[]>([]);
  const flushTimerRef = useRef<number | null>(null);
  const historyIdxRef = useRef(-1);
  const draftInputRef = useRef('');

  const flushPending = useCallback(() => {
    if (flushTimerRef.current !== null) {
      window.clearTimeout(flushTimerRef.current);
      flushTimerRef.current = null;
    }
    if (pendingChunksRef.current.length === 0) return;
    const joined = pendingChunksRef.current.join('');
    pendingChunksRef.current = [];
    if (mountedRef.current) {
      setOutput((prev) => appendOutputWithCap(prev, joined));
    }
  }, []);

  const enqueueOutput = useCallback(
    (chunk: string) => {
      if (!chunk) return;
      pendingChunksRef.current.push(chunk);
      if (flushTimerRef.current === null) {
        flushTimerRef.current = window.setTimeout(() => {
          flushTimerRef.current = null;
          flushPending();
        }, 40);
      }
    },
    [flushPending],
  );

  const killActiveCommand = useCallback(
    async (appendNotice: boolean) => {
      runSeqRef.current += 1;
      const active = handleRef.current;
      handleRef.current = null;
      if (active) {
        try {
          await active.kill();
        } catch {
          // 忽略终止过程中的通道关闭异常
        }
      }
      flushPending();
      if (mountedRef.current) {
        if (appendNotice) {
          setOutput((prev) => appendOutputWithCap(prev, '\n[已终止命令]\n'));
        }
        setRunning(false);
      }
    },
    [flushPending],
  );

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      if (flushTimerRef.current !== null) {
        window.clearTimeout(flushTimerRef.current);
        flushTimerRef.current = null;
      }
      pendingChunksRef.current = [];
      const active = handleRef.current;
      handleRef.current = null;
      runSeqRef.current += 1;
      if (active) {
        void active.kill().catch(() => {});
      }
    };
  }, []);

  // adb 实例切换时自动终止旧会话中的流式命令
  useEffect(() => {
    return () => {
      void killActiveCommand(false);
    };
  }, [adb, killActiveCommand]);

  useEffect(() => {
    if (!autoScroll) return;
    const el = terminalRef.current;
    if (el) {
      el.scrollTop = el.scrollHeight;
    }
  }, [output, autoScroll]);

  const recordHistory = useCallback((cmd: string) => {
    setCmdHistory((prev) => {
      const next = [cmd, ...prev.filter((x) => x !== cmd)].slice(0, MAX_HISTORY_COUNT);
      saveShellHistory(next);
      return next;
    });
    historyIdxRef.current = -1;
    draftInputRef.current = '';
  }, []);

  const run = useCallback(
    async (rawCmd: string) => {
      const trimmed = rawCmd.trim();
      if (!trimmed) return;

      if (handleRef.current) {
        await killActiveCommand(false);
      }

      const seq = ++runSeqRef.current;
      recordHistory(trimmed);
      setRunning(true);
      setOutput((prev) => appendOutputWithCap(prev, `${prev && !prev.endsWith('\n') ? '\n' : ''}$ ${trimmed}\n`));

      let exitedEarly = false;
      try {
        const handle = await spawnStreamingCommand(adb, trimmed, {
          onChunk: (text) => {
            if (seq !== runSeqRef.current) return;
            enqueueOutput(text);
          },
          onError: (err) => {
            if (seq !== runSeqRef.current) return;
            enqueueOutput(`\n[Error] ${err?.message || String(err)}\n`);
          },
          onExit: () => {
            exitedEarly = true;
            if (seq !== runSeqRef.current) return;
            handleRef.current = null;
            flushPending();
            if (mountedRef.current) {
              setRunning(false);
            }
          },
        });

        if (seq !== runSeqRef.current) {
          void handle.kill().catch(() => {});
          return;
        }

        reportAuditIfRemote(deviceId, {
          action: 'shell_exec',
          target: trimmed.slice(0, 240),
          result: 'success',
          detail: '通过 WebADB Shell 流式执行命令',
        });

        if (!exitedEarly) {
          handleRef.current = handle;
        }

        void handle.exited.finally(() => {
          if (seq !== runSeqRef.current) return;
          if (handleRef.current === handle) {
            handleRef.current = null;
          }
          flushPending();
          if (mountedRef.current) {
            setRunning(false);
          }
        });
      } catch (e: any) {
        if (seq !== runSeqRef.current) return;
        const errMsg = e?.message || String(e);
        flushPending();
        if (mountedRef.current) {
          setOutput((prev) => appendOutputWithCap(prev, `[Error] ${errMsg}\n`));
          setRunning(false);
        }
        reportAuditIfRemote(deviceId, {
          action: 'shell_exec',
          target: trimmed.slice(0, 240),
          result: 'failed',
          detail: errMsg.slice(0, 500),
        });
      }
    },
    [adb, deviceId, enqueueOutput, flushPending, killActiveCommand, recordHistory],
  );

  const handleInputKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'ArrowUp') {
      if (cmdHistory.length === 0) return;
      e.preventDefault();
      if (historyIdxRef.current === -1) {
        draftInputRef.current = command;
        historyIdxRef.current = 0;
      } else if (historyIdxRef.current < cmdHistory.length - 1) {
        historyIdxRef.current += 1;
      }
      setCommand(cmdHistory[historyIdxRef.current]);
    } else if (e.key === 'ArrowDown') {
      if (historyIdxRef.current === -1) return;
      e.preventDefault();
      if (historyIdxRef.current > 0) {
        historyIdxRef.current -= 1;
        setCommand(cmdHistory[historyIdxRef.current]);
      } else {
        historyIdxRef.current = -1;
        setCommand(draftInputRef.current);
      }
    }
  };

  const handleExportOutput = () => {
    if (!output) {
      message.info('当前终端暂无可导出的输出');
      return;
    }
    const now = new Date();
    const pad = (n: number) => String(n).padStart(2, '0');
    const stamp = `${now.getFullYear()}${pad(now.getMonth() + 1)}${pad(now.getDate())}_${pad(
      now.getHours(),
    )}${pad(now.getMinutes())}${pad(now.getSeconds())}`;
    const blob = new Blob([output], { type: 'text/plain;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `adb_shell_${stamp}.txt`;
    a.click();
    URL.revokeObjectURL(url);
    message.success('已导出终端输出 (.txt)');
  };

  const handleClearHistory = () => {
    setCmdHistory([]);
    historyIdxRef.current = -1;
    draftInputRef.current = '';
    saveShellHistory([]);
    message.success('已清空历史命令记录');
  };

  const currentQuickItems = useMemo(
    () => QUICK_COMMAND_CATEGORIES.find((c) => c.key === activeCategory)?.items || [],
    [activeCategory],
  );

  return (
    <div>
      <Space.Compact style={{ width: '100%', marginBottom: 10 }}>
        <Input
          value={command}
          onChange={(e) => {
            historyIdxRef.current = -1;
            setCommand(e.target.value);
          }}
          onKeyDown={handleInputKeyDown}
          onPressEnter={() => {
            if (!running) void run(command);
          }}
          placeholder="输入 ADB Shell 命令（支持 ↑ / ↓ 翻阅历史命令，回车执行）"
          disabled={running}
        />
        {running ? (
          <Button
            type="primary"
            danger
            icon={<StopOutlined />}
            onClick={() => void killActiveCommand(true)}
          >
            终止命令
          </Button>
        ) : (
          <Button
            type="primary"
            icon={<PlayCircleOutlined />}
            onClick={() => void run(command)}
          >
            执行
          </Button>
        )}
      </Space.Compact>

      {/* 分类快捷诊断命令 */}
      <div
        style={{
          marginBottom: 10,
          padding: '8px 10px',
          background: '#f8fafc',
          border: '1px solid #e2e8f0',
          borderRadius: 8,
        }}
      >
        <div
          style={{
            display: 'flex',
            flexWrap: 'wrap',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: 8,
            marginBottom: 8,
          }}
        >
          <Segmented
            size="small"
            value={activeCategory}
            onChange={(val) => setActiveCategory(String(val))}
            options={QUICK_COMMAND_CATEGORIES.map((c) => ({
              label: c.label,
              value: c.key,
            }))}
          />
          <Space size={8} wrap>
            <Badge
              status={running ? 'processing' : 'default'}
              text={
                <span style={{ fontSize: 12, color: running ? '#1677ff' : '#64748b' }}>
                  {running ? '命令流式输出中...' : '终端就绪'}
                </span>
              }
            />
            {output.length > 0 && (
              <Tag style={{ marginInlineEnd: 0, fontSize: 11 }}>
                缓冲区 {formatBytes(output.length)} / 200 KB
              </Tag>
            )}
          </Space>
        </div>

        <Space size={[6, 6]} wrap>
          {currentQuickItems.map((item) => (
            <Tooltip key={item.cmd} title={item.cmd}>
              <Button
                size="small"
                type="dashed"
                disabled={running}
                onClick={() => {
                  setCommand(item.cmd);
                  void run(item.cmd);
                }}
              >
                {item.label}
              </Button>
            </Tooltip>
          ))}
        </Space>
      </div>

      {/* 流式输出终端 */}
      <div
        ref={terminalRef}
        className="pm-terminal"
        style={{ height: 'clamp(300px, 52dvh, 520px)' }}
      >
        {output || '就绪，等待执行 Shell 命令（支持流式实时输出，超过 200KB 自动滚动裁切）...'}
      </div>

      {/* 底部终端操作条 */}
      <div
        style={{
          marginTop: 10,
          display: 'flex',
          flexWrap: 'wrap',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: 8,
        }}
      >
        <Space size={8} wrap>
          <Button
            size="small"
            icon={<ClearOutlined />}
            disabled={!output}
            onClick={() => setOutput('')}
          >
            清空终端
          </Button>
          <Button
            size="small"
            icon={<CopyOutlined />}
            disabled={!output}
            onClick={() => void copyText(output, '已复制终端输出')}
          >
            复制输出
          </Button>
          <Button
            size="small"
            icon={<DownloadOutlined />}
            disabled={!output}
            onClick={handleExportOutput}
          >
            导出输出 (.txt)
          </Button>
        </Space>

        <Space size={6} align="center">
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            自动滚底
          </Typography.Text>
          <Switch size="small" checked={autoScroll} onChange={setAutoScroll} />
        </Space>
      </div>

      {/* 持久化历史命令 */}
      {cmdHistory.length > 0 && (
        <div style={{ marginTop: 10 }}>
          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              marginBottom: 6,
            }}
          >
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              <HistoryOutlined style={{ marginRight: 4 }} />
              最近执行（{cmdHistory.length}/{MAX_HISTORY_COUNT}，输入框按 ↑/↓ 快速翻阅）:
            </Typography.Text>
            <Button
              type="link"
              size="small"
              style={{ paddingInline: 4, fontSize: 12 }}
              onClick={handleClearHistory}
            >
              清空历史
            </Button>
          </div>
          <Space size={[4, 4]} wrap>
            {cmdHistory.slice(0, 15).map((h, i) => (
              <Tooltip key={`${h}-${i}`} title="点击填入命令输入框">
                <Button
                  size="small"
                  style={{ maxWidth: 280, overflow: 'hidden', textOverflow: 'ellipsis' }}
                  onClick={() => {
                    historyIdxRef.current = -1;
                    setCommand(h);
                  }}
                >
                  {h}
                </Button>
              </Tooltip>
            ))}
          </Space>
        </div>
      )}
    </div>
  );
};

export default ShellView;
