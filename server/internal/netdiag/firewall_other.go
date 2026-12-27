//go:build !windows && !linux && !darwin

package netdiag

import (
	"context"
	"runtime"
)

func inspectPlatformFirewall(_ context.Context, targets []PortTarget, exePath string) (FirewallReport, *winProxySnapshot) {
	rep := FirewallReport{
		Platform:      runtime.GOOS,
		InContainer:   DetectInContainer(),
		Engine:        "unknown",
		Active:        false,
		OverallStatus: "unknown",
		IsAdmin:       false,
		CanAutoAllow:  false,
		ExePath:       exePath,
		Ports:         make([]FirewallPortStatus, 0, len(targets)),
		Issues:        []string{"当前操作系统平台暂不支持自动探测防火墙规则，请手动确认相关 TCP 端口已放行。"},
		FixCommands:   make([]FirewallFixCommand, 0),
	}
	for _, t := range targets {
		rep.Ports = append(rep.Ports, FirewallPortStatus{
			Port:        t.Port,
			Protocol:    t.Protocol,
			ServiceName: t.ServiceName,
			Required:    t.Required,
			Status:      "unknown",
			Reason:      "当前平台暂不支持自动探测防火墙状态",
		})
	}
	return rep, nil
}

func applyPlatformFirewallAllow(ctx context.Context, targets []PortTarget, exePath string) FirewallAllowResult {
	current, _ := inspectPlatformFirewall(ctx, targets, exePath)
	return FirewallAllowResult{
		Applied:       false,
		NeedElevation: false,
		Message:       "当前平台不支持自动修改防火墙规则，请手动配置放行策略。",
		Firewall:      current,
	}
}
