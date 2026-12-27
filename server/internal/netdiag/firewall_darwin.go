//go:build darwin

package netdiag

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

const socketFilterFW = "/usr/libexec/ApplicationFirewall/socketfilterfw"

func inspectPlatformFirewall(ctx context.Context, targets []PortTarget, exePath string) (FirewallReport, *winProxySnapshot) {
	isRoot := os.Geteuid() == 0
	rep := FirewallReport{
		Platform:     "darwin",
		InContainer:  false,
		Engine:       "macOS Application Firewall",
		IsAdmin:      isRoot,
		CanAutoAllow: isRoot,
		ExePath:      exePath,
		Ports:        make([]FirewallPortStatus, 0, len(targets)),
		Issues:       make([]string, 0),
		FixCommands:  make([]FirewallFixCommand, 0),
	}

	stateOut, err := runDarwinCmd(ctx, 2*time.Second, socketFilterFW, "--getglobalstate")
	if err != nil {
		rep.OverallStatus = "unknown"
		rep.Issues = append(rep.Issues, "无法读取 macOS 应用防火墙状态，请前往「系统设置 → 网络 → 防火墙」核实。")
		for _, t := range targets {
			rep.Ports = append(rep.Ports, FirewallPortStatus{
				Port:        t.Port,
				Protocol:    t.Protocol,
				ServiceName: t.ServiceName,
				Required:    t.Required,
				Status:      "unknown",
				Reason:      "未能读取 macOS 防火墙状态",
			})
		}
		return rep, nil
	}

	lowerState := strings.ToLower(stateOut)
	enabled := strings.Contains(lowerState, "enabled") || strings.Contains(lowerState, "state = 1") || strings.Contains(lowerState, "state = 2")
	rep.Active = enabled

	if !enabled {
		rep.OverallStatus = "ok"
		for _, t := range targets {
			rep.Ports = append(rep.Ports, FirewallPortStatus{
				Port:        t.Port,
				Protocol:    t.Protocol,
				ServiceName: t.ServiceName,
				Required:    t.Required,
				Status:      "disabled",
				Reason:      "macOS 应用防火墙当前未开启",
			})
		}
		return rep, nil
	}

	appBlocked := false
	appAllowed := false
	if strings.TrimSpace(exePath) != "" {
		if out, err := runDarwinCmd(ctx, 2*time.Second, socketFilterFW, "--getappblocked", exePath); err == nil {
			lo := strings.ToLower(out)
			if strings.Contains(lo, "blocked") && !strings.Contains(lo, "permitted") && !strings.Contains(lo, "not blocked") {
				appBlocked = true
			} else if strings.Contains(lo, "permitted") || strings.Contains(lo, "allowed") {
				appAllowed = true
			}
		}
	}
	rep.ExeBlocked = appBlocked

	for _, t := range targets {
		ps := FirewallPortStatus{
			Port:        t.Port,
			Protocol:    t.Protocol,
			ServiceName: t.ServiceName,
			Required:    t.Required,
		}
		switch {
		case appBlocked:
			ps.Status = "blocked"
			ps.Reason = "macOS 应用防火墙正在阻止当前服务端二进制接收传入连接"
		case appAllowed:
			ps.Status = "allowed"
			ps.Reason = "macOS 应用防火墙已允许当前服务端接收传入连接"
		default:
			ps.Status = "not_allowed"
			ps.Reason = "macOS 应用防火墙已开启，但当前程序未在显式放行列表中"
		}
		rep.Ports = append(rep.Ports, ps)
	}

	switch {
	case appBlocked:
		rep.OverallStatus = "blocked"
		rep.Issues = append(rep.Issues, "macOS 防火墙已阻止当前程序接收传入连接。")
	case appAllowed:
		rep.OverallStatus = "ok"
	default:
		rep.OverallStatus = "warning"
		rep.Issues = append(rep.Issues, "macOS 应用防火墙已启用，建议将当前服务端程序添加到允许入站列表。")
	}

	if !appAllowed && strings.TrimSpace(exePath) != "" {
		rep.FixCommands = append(rep.FixCommands, FirewallFixCommand{
			Title:         "macOS 终端放行当前服务端程序",
			Shell:         "bash",
			Command:       fmt.Sprintf("sudo %s --add %q && sudo %s --unblockapp %q", socketFilterFW, exePath, socketFilterFW, exePath),
			RequiresAdmin: true,
		})
	}
	return rep, nil
}

func applyPlatformFirewallAllow(ctx context.Context, targets []PortTarget, exePath string) FirewallAllowResult {
	current, _ := inspectPlatformFirewall(ctx, targets, exePath)
	if os.Geteuid() != 0 {
		return FirewallAllowResult{
			Applied:       false,
			NeedElevation: true,
			Message:       "当前服务端非 root 权限，请复制下方命令使用 sudo 放行 macOS 防火墙。",
			Firewall:      current,
		}
	}
	if strings.TrimSpace(exePath) == "" {
		return FirewallAllowResult{
			Applied:  false,
			Message:  "无法定位服务端可执行文件路径",
			Firewall: current,
		}
	}
	_, _ = runDarwinCmd(ctx, 3*time.Second, socketFilterFW, "--add", exePath)
	if _, err := runDarwinCmd(ctx, 3*time.Second, socketFilterFW, "--unblockapp", exePath); err != nil {
		return FirewallAllowResult{
			Applied:  false,
			Message:  fmt.Sprintf("放行 macOS 应用防火墙失败：%v", err),
			Firewall: current,
		}
	}
	updated, _ := inspectPlatformFirewall(ctx, targets, exePath)
	ports := make([]int, 0, len(targets))
	for _, t := range targets {
		ports = append(ports, t.Port)
	}
	return FirewallAllowResult{
		Applied:      true,
		Message:      "已将服务端程序加入 macOS 应用防火墙放行列表",
		AppliedPorts: ports,
		Firewall:     updated,
	}
}

func runDarwinCmd(ctx context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, name, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return out.String(), err
}
