package services

import (
	"os"
	"strings"
	"testing"
)

func TestFirewallGuardMatchesInstaller(t *testing.T) {
	b, err := os.ReadFile("../../install.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), firewallGuard) {
		t.Fatal("install.sh and app/services/firewall_guard.sh carry different akpanel-firewall blocks")
	}
}

func TestFirewallProblems(t *testing.T) {
	got := firewallProblems("2083,2087|iptables blocks before ufw: -A INPUT -j REJECT|iptables -D INPUT -j REJECT\n")
	want := "port 2083,2087 is closed: iptables blocks before ufw: -A INPUT -j REJECT (fix: iptables -D INPUT -j REJECT)"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if firewallProblems("") != "" {
		t.Fatal("no problems must give an empty message")
	}
}
