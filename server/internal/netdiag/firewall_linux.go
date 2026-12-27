//go:build linux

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

func inspectPlatformFirewall(ctx context.Context, targets []PortTarget, exePath string) (FirewallReport, *winProxySnapshot) {
	if DetectInContainer() {
		rep := EvaluateContainerFirewallReport(targets)
		rep.ExePath = exePath
		return rep, nil
	}

	isRoot := os.Geteuid() == 0

	// 1. Try ufw
	if ufwPath, err := exec.LookPath("ufw"); err == nil {
		out, runErr := runCmdOutput(ctx, 2*time.Second, ufwPath, "status")
		if runErr == nil || strings.Contains(strings.ToLower(out), "status:") {
			rep := ParseUFWStatus(out, isRoot, targets)
			rep.ExePath = exePath
			return rep, nil
		}
		// Non-root fallback: inspect /etc/ufw/ufw.conf if readable
		if raw, err := os.ReadFile("/etc/ufw/ufw.conf"); err == nil {
			if strings.Contains(strings.ToLower(string(raw)), "enabled=no") {
				rep := ParseUFWStatus("Status: inactive", isRoot, targets)
				rep.ExePath = exePath
				return rep, nil
			}
		}
		rep := FirewallReport{
			Platform:      "linux",
			Engine:        "ufw",
			IsAdmin:       isRoot,
			CanAutoAllow:  false,
			OverallStatus: "unknown",
			ExePath:       exePath,
			Issues:        []string{"检测到系统安装了 ufw，但当前非 root 进程无法读取其规则，请使用 sudo ufw status 检查并放行端口。"},
		}
		addLinuxUnknownPortsAndCmds(&rep, "ufw", targets)
		return rep, nil
	}

	// 2. Try firewall-cmd (firewalld)
	if fwdPath, err := exec.LookPath("firewall-cmd"); err == nil {
		stateOut, stateErr := runCmdOutput(ctx, 2*time.Second, fwdPath, "--state")
		if stateErr == nil && strings.Contains(strings.ToLower(stateOut), "running") {
			portsOut, listErr := runCmdOutput(ctx, 2*time.Second, fwdPath, "--list-ports")
			if listErr == nil {
				rep := ParseFirewalldOutput(portsOut, isRoot, targets)
				rep.ExePath = exePath
				return rep, nil
			}
			rep := FirewallReport{
				Platform:      "linux",
				Engine:        "firewalld",
				Active:        true,
				IsAdmin:       isRoot,
				CanAutoAllow:  false,
				OverallStatus: "unknown",
				ExePath:       exePath,
				Issues:        []string{"firewalld 正在运行，但当前权限无法读取放行端口列表，请执行 sudo firewall-cmd --list-ports 检查。"},
			}
			addLinuxUnknownPortsAndCmds(&rep, "firewalld", targets)
			return rep, nil
		}
		if strings.Contains(strings.ToLower(stateOut), "not running") {
			return linuxInactiveFirewallReport("firewalld", isRoot, exePath, targets), nil
		}
	}

	// 3. Try nft / iptables (read-only)
	if nftPath, err := exec.LookPath("nft"); err == nil && isRoot {
		out, runErr := runCmdOutput(ctx, 2*time.Second, nftPath, "list", "ruleset")
		if runErr == nil && strings.TrimSpace(out) == "" {
			return linuxInactiveFirewallReport("nftables", isRoot, exePath, targets), nil
		}
		if runErr == nil {
			rep := evaluateRawLinuxRules("nftables", out, isRoot, exePath, targets)
			return rep, nil
		}
	}

	if iptPath, err := exec.LookPath("iptables"); err == nil && isRoot {
		out, runErr := runCmdOutput(ctx, 2*time.Second, iptPath, "-S", "INPUT")
		if runErr == nil {
			if strings.Contains(out, "-P INPUT ACCEPT") && len(strings.Split(strings.TrimSpace(out), "\n")) <= 1 {
				return linuxInactiveFirewallReport("iptables", isRoot, exePath, targets), nil
			}
			rep := evaluateRawLinuxRules("iptables", out, isRoot, exePath, targets)
			return rep, nil
		}
	}

	if !isRoot {
		rep := FirewallReport{
			Platform:      "linux",
			Engine:        "iptables/nftables",
			IsAdmin:       false,
			CanAutoAllow:  false,
			OverallStatus: "unknown",
			ExePath:       exePath,
			Issues:        []string{"未检测到 ufw/firewalld 且当前为非 root 用户，无法检查底层 iptables/nftables 规则，请确保云安全组与宿主机防火墙已放行服务端口。"},
		}
		addLinuxUnknownPortsAndCmds(&rep, "iptables", targets)
		return rep, nil
	}

	return linuxInactiveFirewallReport("none", isRoot, exePath, targets), nil
}

func linuxInactiveFirewallReport(engine string, isRoot bool, exePath string, targets []PortTarget) FirewallReport {
	rep := FirewallReport{
		Platform:      "linux",
		Engine:        engine,
		Active:        false,
		OverallStatus: "ok",
		IsAdmin:       isRoot,
		CanAutoAllow:  false,
		ExePath:       exePath,
		Ports:         make([]FirewallPortStatus, 0, len(targets)),
		Issues:        make([]string, 0),
		FixCommands:   make([]FirewallFixCommand, 0),
	}
	for _, t := range targets {
		rep.Ports = append(rep.Ports, FirewallPortStatus{
			Port:        t.Port,
			Protocol:    t.Protocol,
			ServiceName: t.ServiceName,
			Required:    t.Required,
			Status:      "disabled",
			Reason:      fmt.Sprintf("未检测到活跃的本机防火墙拦截 (%s)", engine),
		})
	}
	return rep
}

func evaluateRawLinuxRules(engine, rulesText string, isRoot bool, exePath string, targets []PortTarget) FirewallReport {
	rep := FirewallReport{
		Platform:      "linux",
		Engine:        engine,
		Active:        true,
		IsAdmin:       isRoot,
		CanAutoAllow:  false,
		ExePath:       exePath,
		Ports:         make([]FirewallPortStatus, 0, len(targets)),
		Issues:        make([]string, 0),
		FixCommands:   make([]FirewallFixCommand, 0),
	}
	defaultAccept := strings.Contains(rulesText, "-P INPUT ACCEPT") || strings.Contains(rulesText, "policy accept")
	var needAllow []int
	for _, t := range targets {
		pStr := strconv.Itoa(t.Port)
		if strings.Contains(rulesText, "--dport "+pStr) || strings.Contains(rulesText, "dport "+pStr) {
			rep.Ports = append(rep.Ports, FirewallPortStatus{
				Port:        t.Port,
				Protocol:    t.Protocol,
				ServiceName: t.ServiceName,
				Required:    t.Required,
				Status:      "allowed",
				Reason:      fmt.Sprintf("在 %s 规则中检测到端口 %d 相关条目", engine, t.Port),
			})
		} else if defaultAccept {
			rep.Ports = append(rep.Ports, FirewallPortStatus{
				Port:        t.Port,
				Protocol:    t.Protocol,
				ServiceName: t.ServiceName,
				Required:    t.Required,
				Status:      "allowed",
				Reason:      fmt.Sprintf("%s INPUT 默认策略为 ACCEPT", engine),
			})
		} else {
			needAllow = append(needAllow, t.Port)
			rep.Ports = append(rep.Ports, FirewallPortStatus{
				Port:        t.Port,
				Protocol:    t.Protocol,
				ServiceName: t.ServiceName,
				Required:    t.Required,
				Status:      "not_allowed",
				Reason:      fmt.Sprintf("%s 默认阻止入站且未匹配到端口 %d 的放行规则", engine, t.Port),
			})
		}
	}
	if len(needAllow) > 0 {
		rep.OverallStatus = "warning"
		rep.Issues = append(rep.Issues, fmt.Sprintf("%s 检测到未显式放行的端口，请核实入站规则。", engine))
		cmds := make([]string, 0, len(needAllow))
		for _, p := range needAllow {
			cmds = append(cmds, fmt.Sprintf("sudo iptables -I INPUT -p tcp --dport %d -j ACCEPT", p))
		}
		rep.FixCommands = append(rep.FixCommands, FirewallFixCommand{
			Title:         "放行服务端口 (iptables)",
			Shell:         "bash",
			Command:       strings.Join(cmds, " && "),
			RequiresAdmin: true,
		})
	} else {
		rep.OverallStatus = "ok"
	}
	return rep
}

func applyPlatformFirewallAllow(ctx context.Context, targets []PortTarget, exePath string) FirewallAllowResult {
	current, _ := inspectPlatformFirewall(ctx, targets, exePath)
	if current.InContainer {
		return FirewallAllowResult{
			Applied:       false,
			NeedElevation: false,
			Message:       "当前运行在容器内，无法直接修改宿主机防火墙；请在宿主机执行下方放行命令。",
			Firewall:      current,
		}
	}
	if os.Geteuid() != 0 {
		return FirewallAllowResult{
			Applied:       false,
			NeedElevation: true,
			Message:       "当前服务端非 root 权限运行，无法直接修改 Linux 防火墙；请复制下方命令通过 sudo 执行。",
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

	switch current.Engine {
	case "ufw":
		for _, p := range ports {
			if _, err := runCmdOutput(ctx, 3*time.Second, "ufw", "allow", fmt.Sprintf("%d/tcp", p)); err != nil {
				return FirewallAllowResult{
					Applied:  false,
					Message:  fmt.Sprintf("ufw 放行端口 %d 失败：%v", p, err),
					Firewall: current,
				}
			}
		}
	case "firewalld":
		for _, p := range ports {
			if _, err := runCmdOutput(ctx, 3*time.Second, "firewall-cmd", "--permanent", fmt.Sprintf("--add-port=%d/tcp", p)); err != nil {
				return FirewallAllowResult{
					Applied:  false,
					Message:  fmt.Sprintf("firewalld 放行端口 %d 失败：%v", p, err),
					Firewall: current,
				}
			}
		}
		if _, err := runCmdOutput(ctx, 3*time.Second, "firewall-cmd", "--reload"); err != nil {
			return FirewallAllowResult{
				Applied:  false,
				Message:  fmt.Sprintf("firewalld 重载失败：%v", err),
				Firewall: current,
			}
		}
	default:
		return FirewallAllowResult{
			Applied:  false,
			Message:  fmt.Sprintf("防火墙引擎 %s 不支持自动修改，请参考下方命令手动配置。", current.Engine),
			Firewall: current,
		}
	}

	updated, _ := inspectPlatformFirewall(ctx, targets, exePath)
	return FirewallAllowResult{
		Applied:       true,
		NeedElevation: false,
		Message:       fmt.Sprintf("已通过 %s 成功放行 TCP 端口：%s", current.Engine, strings.Join(portStrs, ", ")),
		AppliedPorts:  ports,
		Firewall:      updated,
	}
}

func runCmdOutput(ctx context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, name, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return out.String(), err
}
