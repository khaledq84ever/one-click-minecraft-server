//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const firewallArg = "__firewall"

func firewallHelper([]string) error { return errors.New("only for Windows") }

// openFirewall does not use sudo by itself. It says what to type when it finds
// an active firewall.
func openFirewall(ctx context.Context, _ string, port int) error {
	if fix := firewallFix(ctx, port); fix != "" {
		fmt.Println(fix)
	}
	return nil
}

func firewallFix(ctx context.Context, port int) string {
	if runtime.GOOS == "darwin" {
		return "If macOS asks whether Java may accept incoming connections, choose Allow."
	}
	if b, err := os.ReadFile("/etc/ufw/ufw.conf"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if strings.EqualFold(strings.TrimSpace(line), "ENABLED=yes") {
				return fmt.Sprintf("The ufw firewall is on. If friends cannot join, run: sudo ufw allow %d/tcp", port)
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "firewall-cmd", "--state").Output(); err == nil && strings.TrimSpace(string(out)) == "running" {
		return fmt.Sprintf("The firewalld firewall is on. If friends cannot join, run: sudo firewall-cmd --add-port=%d/tcp --permanent && sudo firewall-cmd --reload", port)
	}
	return ""
}

func firewallText(ctx context.Context, _ string, port int) string {
	if fix := firewallFix(ctx, port); fix != "" {
		return fix
	}
	return "ufw and firewalld are not active; other firewalls are not checked"
}

func removeFirewallRule(context.Context) error {
	fmt.Println("This tool does not change the firewall on this system. If you added a rule with ufw, remove it with: sudo ufw delete allow PORT/tcp")
	return nil
}
