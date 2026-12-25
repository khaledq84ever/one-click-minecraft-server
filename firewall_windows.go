package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const firewallArg = "__firewall" // this program, started again as administrator

type firewallState struct {
	On      bool // in at least one active network profile
	Allowed bool
	Blocked bool // a rule blocks this Java; a block always wins
}

func (s firewallState) needsChange() bool { return s.Blocked || s.On && !s.Allowed }

// systemTool avoids starting a program of the same name from another folder.
func systemTool(parts ...string) string {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	return filepath.Join(append([]string{root, "System32"}, parts...)...)
}

// The values are numbers, so this works in every Windows language. Reading
// needs no administrator. The Java path and port arrive as environment values.
const firewallQuery = `$ErrorActionPreference='Stop'
$p=New-Object -ComObject HNetCfg.FwPolicy2
$cur=$p.CurrentProfileTypes; $on=$false; $need=0
foreach($t in 1,2,4){ if(($cur -band $t) -and $p.FirewallEnabled($t)){ $on=$true; $need=$need -bor $t } }
$allow=0; $block=$false
foreach($r in $p.Rules){
  if(-not $r.Enabled -or $r.Direction -ne 1 -or -not $r.ApplicationName){ continue }
  if([Environment]::ExpandEnvironmentVariables($r.ApplicationName) -ne $env:OCMS_JAVA){ continue }
  if($r.Protocol -ne 6 -and $r.Protocol -ne 256){ continue }
  if($r.Action -eq 0){ if($r.Profiles -band $cur){ $block=$true } }
  elseif($r.Protocol -eq 256 -or $r.LocalPorts -eq '*' -or ($r.LocalPorts -split ',') -contains $env:OCMS_PORT){ $allow=$allow -bor $r.Profiles }
}
@{On=$on;Allowed=(($allow -band $need) -eq $need);Blocked=$block}|ConvertTo-Json -Compress`

func readFirewall(ctx context.Context, java string, port int) (s firewallState, err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, systemTool("WindowsPowerShell", "v1.0", "powershell.exe"), "-NoProfile", "-NonInteractive", "-Command", firewallQuery)
	cmd.Env = append(os.Environ(), "OCMS_JAVA="+java, "OCMS_PORT="+strconv.Itoa(port))
	setProcAttrs(cmd)
	out, err := cmd.Output()
	if err != nil {
		return s, fmt.Errorf("cannot read Windows Firewall: %w", err)
	}
	return s, json.Unmarshal(out, &s)
}

func openFirewall(ctx context.Context, java string, port int) error {
	s, err := readFirewall(ctx, java, port)
	if err != nil {
		return err
	}
	if !s.needsChange() {
		return nil
	}
	fmt.Println("Allowing this tool's Java in Windows Firewall. If Windows asks for permission, choose Yes.")
	if err := asAdmin(ctx, "add", strconv.Itoa(port), java); err != nil {
		return err
	}
	if s, err = readFirewall(ctx, java, port); err == nil && s.needsChange() {
		err = errors.New("Windows did not keep the rule; the PC may be managed by an organization")
	}
	return err
}

// asAdmin runs the helper directly when possible, or after Windows' question.
func asAdmin(ctx context.Context, args ...string) error {
	if isAdmin() {
		return firewallHelper(args)
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	line := firewallArg
	for _, a := range args {
		line += " " + syscall.EscapeArg(a)
	}
	type info struct { // SHELLEXECUTEINFOW
		size, mask              uint32
		hwnd                    uintptr
		verb, file, params, dir *uint16
		show                    int32
		instance, idList        uintptr
		class                   *uint16
		keyClass                uintptr
		hotKey                  uint32
		icon                    uintptr
		process                 syscall.Handle
	}
	u := func(s string) *uint16 { p, _ := syscall.UTF16PtrFromString(s); return p }
	i := info{mask: 0x40, verb: u("runas"), file: u(self), params: u(line)} // SEE_MASK_NOCLOSEPROCESS
	i.size = uint32(unsafe.Sizeof(i))
	if r, _, err := syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteExW").Call(uintptr(unsafe.Pointer(&i))); r == 0 {
		if err == syscall.Errno(1223) {
			return errors.New("permission was not given")
		}
		return err
	}
	defer syscall.CloseHandle(i.process)
	for {
		if ev, err := syscall.WaitForSingleObject(i.process, 200); err != nil {
			return err
		} else if ev == syscall.WAIT_OBJECT_0 {
			break
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	var code uint32
	if err := syscall.GetExitCodeProcess(i.process, &code); err != nil {
		return err
	}
	if code != 0 {
		return errors.New("Windows refused the change")
	}
	return nil
}

func netsh(args ...string) error {
	cmd := exec.Command(systemTool("netsh.exe"), append([]string{"advfirewall", "firewall"}, args...)...)
	setProcAttrs(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// firewallHelper is the only code that runs as administrator for a normal user.
func firewallHelper(args []string) error {
	if len(args) == 1 && args[0] == "remove" {
		return netsh("delete", "rule", "name="+mappingName)
	}
	if len(args) != 3 || args[0] != "add" {
		return errors.New("wrong arguments")
	}
	port, err := strconv.Atoi(args[1])
	if err != nil || port < 1 || port > 65535 {
		return errors.New("wrong port")
	}
	java := filepath.Clean(args[2])
	if st, err := os.Stat(java); err != nil || !st.Mode().IsRegular() || !filepath.IsAbs(java) || !strings.EqualFold(filepath.Base(java), "java.exe") {
		return errors.New("wrong Java path")
	}
	// Both fail when there is nothing to delete. The second removes the block
	// that Windows adds after "Cancel" in its own question, for this Java only.
	netsh("delete", "rule", "name="+mappingName)
	netsh("delete", "rule", "name=all", "dir=in", "program="+java)
	return netsh("add", "rule", "name="+mappingName, "dir=in", "action=allow", "program="+java,
		"protocol=TCP", "localport="+strconv.Itoa(port), "profile=any")
}

func removeFirewallRule(ctx context.Context) error {
	if err := asAdmin(ctx, "remove"); err != nil {
		return fmt.Errorf("no rule was removed: %w", err)
	}
	fmt.Println("The rule is removed from Windows Firewall.")
	return nil
}

func firewallText(ctx context.Context, dataDir string, port int) string {
	java := ""
	if found, _ := filepath.Glob(filepath.Join(dataDir, "java", "java-*", "*", "bin", "java.exe")); len(found) > 0 {
		java = found[len(found)-1]
	}
	if java == "" {
		return "not checked; start the server once first"
	}
	s, err := readFirewall(ctx, java, port)
	switch {
	case err != nil:
		return clean(err.Error())
	case s.Blocked:
		return "Windows Firewall BLOCKS this tool's Java. Start with --open-port yes to fix it"
	case !s.On:
		return "Windows Firewall is off; another security program may be active"
	case s.Allowed:
		return "Windows Firewall allows this port"
	}
	return "Windows Firewall has no rule for this port. Start with --open-port yes to add it"
}
