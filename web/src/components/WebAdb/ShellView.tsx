import { ClearOutlined, CopyOutlined, PlayCircleOutlined } from '@ant-design/icons';
import type { Adb } from '@yume-chan/adb';
import { Button, Input, Space, Typography } from 'antd';
import React, { useState } from 'react';
import { copyText } from '@/utils/format';
import { executeCommand } from '@/utils/webadb/deviceInfoCollector';

interface Props {
  adb: Adb;
}

const COMMON_COMMANDS = [
  'getprop ro.product.model',
  'dumpsys battery',
  'dumpsys meminfo com.mcms.phonemanager.agent',
  'ip addr',
  'df -h /data',
  'pm list packages -3',
  'logcat -d -t 50',
];

const ShellView: React.FC<Props> = ({ adb }) => {
  const [command, setCommand] = useState('dumpsys meminfo com.mcms.phonemanager.agent');
  const [output, setOutput] = useState('');
  const [running, setRunning] = useState(false);
  const [cmdHistory, setCmdHistory] = useState<string[]>([]);

  const run = async (cmd: string) => {
    if (!cmd.trim()) return;
    setRunning(true);
    setOutput((prev) => `${prev}\n$ ${cmd}\n`);
    try {
      const result = await executeCommand(adb, cmd);
      setOutput((prev) => `${prev}${result}\n`);
      setCmdHistory((prev) => [cmd, ...prev.filter((x) => x !== cmd)].slice(0, 15));
    } catch (e: any) {
      setOutput((prev) => `${prev}[Error] ${e?.message || e}\n`);
    } finally {
      setRunning(false);
    }
  };

  return (
    <div>
      <Space.Compact style={{ width: '100%', marginBottom: 10 }}>
        <Input
          value={command}
          onChange={(e) => setCommand(e.target.value)}
          onPressEnter={() => run(command)}
          placeholder="输入 ADB Shell 命令，回车执行"
          disabled={running}
        />
        <Button type="primary" icon={<PlayCircleOutlined />} loading={running} onClick={() => run(command)}>
          执行
        </Button>
      </Space.Compact>

      <div style={{ marginBottom: 10 }}>
        <Typography.Text type="secondary" style={{ fontSize: 12, marginRight: 6 }}>
          快捷诊断命令:
        </Typography.Text>
        <Space size={4} wrap>
          {COMMON_COMMANDS.map((c) => (
            <Button
              key={c}
              size="small"
              type="dashed"
              onClick={() => {
                setCommand(c);
                run(c);
              }}
            >
              {c}
            </Button>
          ))}
        </Space>
      </div>

      <div className="pm-terminal" style={{ height: 'clamp(300px, 54dvh, 520px)' }}>
        {output || '就绪，等待执行 Shell 命令...'}
      </div>

      <Space style={{ marginTop: 10 }}>
        <Button size="small" icon={<ClearOutlined />} onClick={() => setOutput('')}>
          清空终端
        </Button>
        <Button size="small" icon={<CopyOutlined />} onClick={() => copyText(output, '已复制终端输出')}>
          复制输出
        </Button>
      </Space>

      {cmdHistory.length > 0 && (
        <div style={{ marginTop: 10 }}>
          <Typography.Text type="secondary" style={{ fontSize: 12, marginRight: 6 }}>
            最近执行:
          </Typography.Text>
          <Space size={4} wrap>
            {cmdHistory.map((h, i) => (
              <Button key={i} size="small" onClick={() => setCommand(h)}>
                {h}
              </Button>
            ))}
          </Space>
        </div>
      )}
    </div>
  );
};

export default ShellView;
