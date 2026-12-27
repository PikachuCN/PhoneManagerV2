//go:build windows

package netdiag

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const winInspectScript = `
$ErrorActionPreference = 'SilentlyContinue'
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
$isAdmin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
$inet = Get-ItemProperty -Path 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Internet Settings'
$proxy = [ordered]@{
  enabled = ([int]($inet.ProxyEnable) -eq 1)
  server  = [string]$inet.ProxyServer
  bypass  = [string]$inet.ProxyOverride
}
$fw = New-Object -ComObject HNetCfg.FwPolicy2
$activeMask = [int]$fw.CurrentProfileTypes
$profiles = @()
foreach ($bit in @(1, 2, 4)) {
  $profiles += [ordered]@{
    bit                 = $bit
    active              = (($activeMask -band $bit) -ne 0)
    enabled             = [bool]$fw.FirewallEnabled($bit)
    defaultInboundBlock = ([int]$fw.DefaultInboundAction($bit) -eq 0)
    blockAllInbound     = [bool]$fw.BlockAllInboundTraffic($bit)
  }
}
$netProfiles = @(Get-NetConnectionProfile | ForEach-Object {
  [ordered]@{
    name           = [string]$_.Name
    interfaceAlias = [string]$_.InterfaceAlias
    category       = [string]$_.NetworkCategory
  }
})
$exeNorm = ''
if ($env:PM_DIAG_EXE) {
  $exeNorm = $env:PM_DIAG_EXE.Trim().Replace('/', '\').ToLowerInvariant()
}
$rules = @()
foreach ($r in $fw.Rules) {
  if (-not $r.Enabled) { continue }
  if ([int]$r.Direction -ne 1) { continue }
  $proto = [int]$r.Protocol
  if ($proto -ne 6 -and $proto -ne 256) { continue }
  $appRaw = [string]$r.ApplicationName
  $appNorm = ''
  if (-not [string]::IsNullOrEmpty($appRaw)) {
    $appNorm = [Environment]::ExpandEnvironmentVariables($appRaw).Trim().Replace('/', '\').ToLowerInvariant()
    if ($exeNorm -eq '' -or $appNorm -ne $exeNorm) { continue }
  }
  $rules += [ordered]@{
    name            = [string]$r.Name
    action          = [int]$r.Action
    profiles        = [int]$r.Profiles
    protocol        = $proto
    localPorts      = [string]$r.LocalPorts
    remoteAddresses = [string]$r.RemoteAddresses
    app             = $appNorm
  }
}
[ordered]@{
  isAdmin     = $isAdmin
  activeMask  = $activeMask
  profiles    = $profiles
  netProfiles = $netProfiles
  rules       = $rules
  proxy       = $proxy
} | ConvertTo-Json -Depth 4 -Compress
`

const winAllowScript = `
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
if ($env:PM_DIAG_EXE) {
  $exe = $env:PM_DIAG_EXE.Trim()
  Get-NetFirewallApplicationFilter -Program $exe -ErrorAction SilentlyContinue |
    Get-NetFirewallRule -ErrorAction SilentlyContinue |
    Where-Object { $_.Direction -eq 'Inbound' -and $_.Action -eq 'Block' } |
    Remove-NetFirewallRule -ErrorAction SilentlyContinue
}
$ports = ($env:PM_DIAG_PORTS -split ',') | Where-Object { $_ -match '^\d+$' }
foreach ($p in $ports) {
  $ruleName = "PhoneManagerV2-TCP-$p"
  Get-NetFirewallRule -DisplayName $ruleName -ErrorAction SilentlyContinue | Remove-NetFirewallRule -ErrorAction SilentlyContinue
  New-NetFirewallRule -DisplayName $ruleName -Direction Inbound -Action Allow -Protocol TCP -LocalPort ([int]$p) -Profile Any -Description 'PhoneManager v2 inbound service port' | Out-Null
}
`

func inspectPlatformFirewall(ctx context.Context, targets []PortTarget, exePath string) (FirewallReport, *winProxySnapshot) {
	runCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	cmd := exec.CommandContext(runCtx, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-Command", winInspectScript,
	)
	cmd.Env = append(os.Environ(), "PM_DIAG_EXE="+exePath)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return fallbackWindowsUnknownReport(targets, exePath, fmt.Sprintf("Windows 防火墙快速检测超时或失败：%v", err)), nil
	}

	raw := bytes.TrimSpace(stdout.Bytes())
	// Strip UTF-8 BOM if emitted
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	if len(raw) == 0 {
		return fallbackWindowsUnknownReport(targets, exePath, "Windows 防火墙探测返回空结果"), nil
	}

	rep, proxySnap, err := EvaluateWindowsFirewallJSON(raw, exePath, targets)
	if err != nil {
		return fallbackWindowsUnknownReport(targets, exePath, fmt.Sprintf("解析 Windows 防火墙状态失败：%v", err)), nil
	}
	return rep, proxySnap
}

func fallbackWindowsUnknownReport(targets []PortTarget, exePath, reason string) FirewallReport {
	rep := FirewallReport{
		Platform:      "windows",
		InContainer:   false,
		Engine:        "Windows Defender Firewall",
		OverallStatus: "unknown",
		ExePath:       exePath,
		Ports:         make([]FirewallPortStatus, 0, len(targets)),
		Issues:        []string{reason},
		FixCommands:   make([]FirewallFixCommand, 0, 1),
	}
	var lines []string
	for _, t := range targets {
		rep.Ports = append(rep.Ports, FirewallPortStatus{
			Port:        t.Port,
			Protocol:    t.Protocol,
			ServiceName: t.ServiceName,
			Required:    t.Required,
			Status:      "unknown",
			Reason:      "未能自动读取 Windows 防火墙状态，请手动确认端口已放行",
		})
		ruleName := fmt.Sprintf("PhoneManagerV2-TCP-%d", t.Port)
		lines = append(lines, fmt.Sprintf("New-NetFirewallRule -DisplayName '%s' -Direction Inbound -Action Allow -Protocol TCP -LocalPort %d -Profile Any", ruleName, t.Port))
	}
	if len(lines) > 0 {
		rep.FixCommands = append(rep.FixCommands, FirewallFixCommand{
			Title:         "管理员 PowerShell 放行服务端口",
			Shell:         "powershell",
			Command:       strings.Join(lines, "\n"),
			RequiresAdmin: true,
		})
	}
	return rep
}

func applyPlatformFirewallAllow(ctx context.Context, targets []PortTarget, exePath string) FirewallAllowResult {
	current, _ := inspectPlatformFirewall(ctx, targets, exePath)
	if !current.IsAdmin {
		return FirewallAllowResult{
			Applied:       false,
			NeedElevation: true,
			Message:       "当前服务端未以管理员权限运行，无法直接修改 Windows 防火墙。请复制下方 PowerShell 命令，在「以管理员身份运行」的终端中粘贴执行。",
			Firewall:      current,
		}
	}

	ports := make([]int, 0, len(targets))
	portStrs := make([]string, 0, len(targets))
	for _, t := range targets {
		if t.Port > 0 && t.Port <= 65535 {
			ports = append(ports, t.Port)
			portStrs = append(portStrs, strconv.Itoa(t.Port))
		}
	}
	if len(ports) == 0 {
		return FirewallAllowResult{
			Applied:  false,
			Message:  "没有需要放行的有效端口",
			Firewall: current,
		}
	}

	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(runCtx, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-Command", winAllowScript,
	)
	cmd.Env = append(os.Environ(),
		"PM_DIAG_EXE="+exePath,
		"PM_DIAG_PORTS="+strings.Join(portStrs, ","),
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return FirewallAllowResult{
			Applied:  false,
			Message:  fmt.Sprintf("执行防火墙放行规则失败：%v %s", err, strings.TrimSpace(stderr.String())),
			Firewall: current,
		}
	}

	updated, _ := inspectPlatformFirewall(ctx, targets, exePath)
	return FirewallAllowResult{
		Applied:       true,
		NeedElevation: false,
		Message:       fmt.Sprintf("已清理冲突阻止规则并成功放行 TCP 端口：%s", strings.Join(portStrs, ", ")),
		AppliedPorts:  ports,
		Firewall:      updated,
	}
}
