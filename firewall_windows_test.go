package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Changes the real Windows Firewall for a file that is not Java, then undoes it.
func TestWindowsFirewall(t *testing.T) {
	if !isAdmin() || os.Getenv("CI") == "" {
		t.Skip("only on a test machine, as administrator")
	}
	java := filepath.Join(t.TempDir(), "with space", "java.exe")
	os.MkdirAll(filepath.Dir(java), 0o755)
	os.WriteFile(java, []byte("x"), 0o755)
	ctx := t.Context()
	see := func(what string, port int, allowed, blocked bool) {
		t.Helper()
		s, err := readFirewall(ctx, java, port)
		t.Logf("%s: %+v", what, s)
		if err != nil || s.Allowed != allowed || s.Blocked != blocked {
			t.Fatalf("%s: %+v %v", what, s, err)
		}
	}
	see("no rule", 25570, false, false)
	// What Windows adds when the user chooses Cancel in its question.
	rule := func(name, program string) {
		t.Helper()
		out, err := exec.Command("powershell", "-NoProfile", "-Command", "New-NetFirewallRule -DisplayName '"+name+"' -Direction Inbound -Action Block -Protocol TCP -Program '"+program+"' | Out-Null").CombinedOutput()
		if err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	otherJava := filepath.Join(filepath.Dir(longPath(java)), "other", "java.exe")
	rule("OpenJDK Platform binary", longPath(java))
	rule("OpenJDK Platform binary", otherJava) // same name, another program: must stay
	see("blocked", 25570, false, true)
	if err := firewallHelper([]string{"add", "25570", java}); err != nil {
		t.Fatal(err)
	}
	see("allowed", 25570, true, false)
	see("another port", 25571, false, false)
	if s, err := readFirewall(ctx, otherJava, 25570); err != nil || !s.Blocked {
		t.Fatalf("another program's rule was changed: %+v %v", s, err)
	}
	if err := removeFirewallRule(ctx); err != nil {
		t.Fatal(err)
	}
	see("removed", 25570, false, false)
	// The way for normal users: a second copy started with "run as administrator".
	if err := elevate(ctx, "add", "25570", java); err != nil {
		t.Fatal("elevated add: ", err)
	}
	see("allowed by the elevated copy", 25570, true, false)
	if err := elevate(ctx, "remove"); err != nil {
		t.Fatal("elevated remove: ", err)
	}
	see("removed by the elevated copy", 25570, false, false)
	if err := elevate(ctx, "remove"); err == nil {
		t.Fatal("a failure in the elevated copy must be reported")
	}
	for _, bad := range [][]string{{}, {"add"}, {"add", "0", java}, {"add", "25570 remoteip=any", java}, {"add", "25570", "java.exe"}, {"add", "25570", filepath.Join(filepath.Dir(java), "other.exe")}} {
		if firewallHelper(bad) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if gw := defaultGateway(); !gw.IsValid() {
		t.Error("no gateway")
	} else {
		t.Log("gateway is private:", gw.IsPrivate())
	}
}
