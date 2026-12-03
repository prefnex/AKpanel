package services

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const procNetDevHeader = `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
`

func procNetDev(lines ...string) string {
	return procNetDevHeader + strings.Join(lines, "\n") + "\n"
}

func devLine(name string, rx, tx uint64) string {
	return "  " + name + ": " + u(rx) + " 100 0 0 0 0 0 0 " + u(tx) + " 100 0 0 0 0 0 0"
}

func u(v uint64) string { return strconv.FormatUint(v, 10) }

// fakeSys builds a /sys/class/net tree; physical names get a device entry.
func fakeSys(t *testing.T, physical []string, virtual []string) string {
	t.Helper()
	root := t.TempDir()
	for _, n := range physical {
		if err := os.MkdirAll(filepath.Join(root, n, "device"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range virtual {
		if err := os.MkdirAll(filepath.Join(root, n), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

func TestParseProcNetDev(t *testing.T) {
	got := parseProcNetDev(strings.NewReader(procNetDev(
		devLine("lo", 5000, 5000),
		devLine("eth0", 123456789, 987654),
		"wlan0:1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16", // no space after colon
	)))
	if len(got) != 3 {
		t.Fatalf("want 3 interfaces, got %d: %+v", len(got), got)
	}
	if got[1].Name != "eth0" || got[1].RxBytes != 123456789 || got[1].TxBytes != 987654 {
		t.Fatalf("eth0 parsed wrong: %+v", got[1])
	}
	if got[2].Name != "wlan0" || got[2].RxBytes != 1 || got[2].TxBytes != 9 {
		t.Fatalf("wlan0 parsed wrong: %+v", got[2])
	}
}

// The reported case: a 1 GB wget at ~23 MB/s must read ~23 MB/s, not a few
// hundred KB/s, and loopback/docker/WireGuard traffic must not be counted.
func TestNetworkRateMatchesWgetThroughput(t *testing.T) {
	sys := fakeSys(t, []string{"eth0"}, []string{"lo", "docker0", "akp0", "veth1a2b"})
	const mib = 1024 * 1024
	prev := parseProcNetDev(strings.NewReader(procNetDev(
		devLine("lo", 9e9, 9e9),
		devLine("eth0", 5_000_000_000, 800_000_000),
		devLine("docker0", 1e9, 1e9),
		devLine("akp0", 1e9, 1e9),
		devLine("veth1a2b", 1e9, 1e9),
	)))
	// 3 s later: eth0 received 3*23 MiB and sent 3*400 KiB (TCP ACKs);
	// the virtual interfaces moved a lot too and must be ignored.
	cur := parseProcNetDev(strings.NewReader(procNetDev(
		devLine("lo", 9e9+500*mib, 9e9+500*mib),
		devLine("eth0", 5_000_000_000+3*23*mib, 800_000_000+3*400*1024),
		devLine("docker0", 1e9+300*mib, 1e9+300*mib),
		devLine("akp0", 1e9+300*mib, 1e9+300*mib),
		devLine("veth1a2b", 1e9+300*mib, 1e9+300*mib),
	)))

	ns := buildNetworkStats(prev, cur, 3*time.Second, sys)
	if ns.Interface != "eth0" {
		t.Fatalf("interface = %q, want eth0", ns.Interface)
	}
	if !near(ns.DownloadSpeedKBps, 23*1024, 0.5) {
		t.Fatalf("download = %v KB/s, want %v", ns.DownloadSpeedKBps, 23*1024)
	}
	if !near(ns.UploadSpeedKBps, 400, 0.5) {
		t.Fatalf("upload = %v KB/s, want 400", ns.UploadSpeedKBps)
	}
	if ns.DownloadSpeedStr != "23.0 MB/s" || ns.UploadSpeedStr != "400.0 KB/s" {
		t.Fatalf("strings = %q / %q", ns.DownloadSpeedStr, ns.UploadSpeedStr)
	}
	if len(ns.Interfaces) != 1 || ns.Interfaces[0].Name != "eth0" {
		t.Fatalf("per-interface = %+v", ns.Interfaces)
	}
}

func TestNetworkRateSumsRealNICs(t *testing.T) {
	sys := fakeSys(t, []string{"eth0", "eth1"}, []string{"bond0", "br0"})
	prev := []netIfCounters{{"eth0", 0, 0}, {"eth1", 0, 0}, {"bond0", 0, 0}, {"br0", 0, 0}}
	cur := []netIfCounters{
		{"eth0", 2 * 10 * 1024 * 1024, 2 * 1024 * 1024},
		{"eth1", 2 * 5 * 1024 * 1024, 0},
		{"bond0", 2 * 15 * 1024 * 1024, 2 * 1024 * 1024}, // would double count
		{"br0", 2 * 15 * 1024 * 1024, 0},
	}
	ns := buildNetworkStats(prev, cur, 2*time.Second, sys)
	if !near(ns.DownloadSpeedKBps, 15*1024, 0.5) || !near(ns.UploadSpeedKBps, 1024, 0.5) {
		t.Fatalf("got rx=%v tx=%v KB/s", ns.DownloadSpeedKBps, ns.UploadSpeedKBps)
	}
	if ns.Interface != "eth0 + eth1" || len(ns.Interfaces) != 2 {
		t.Fatalf("interfaces = %q %+v", ns.Interface, ns.Interfaces)
	}
}

// Inside a container eth0 is a veth with no device link: fall back to names.
func TestNetworkInterfaceFallbackWithoutDeviceLinks(t *testing.T) {
	sys := fakeSys(t, nil, []string{"lo", "eth0", "akp0"})
	got := selectNetInterfaces([]netIfCounters{{"lo", 1, 1}, {"eth0", 1, 1}, {"akp0", 1, 1}, {"docker0", 1, 1}}, sys)
	if len(got) != 1 || got[0].Name != "eth0" {
		t.Fatalf("fallback selection = %+v", got)
	}
	got = selectNetInterfaces([]netIfCounters{{"ens3", 1, 1}, {"wg0", 1, 1}}, "")
	if len(got) != 1 || got[0].Name != "ens3" {
		t.Fatalf("no-sysfs selection = %+v", got)
	}
}

func TestNetworkRateCounterReset(t *testing.T) {
	r := computeNetRates([]netIfCounters{{"eth0", 1000, 1000}}, []netIfCounters{{"eth0", 10, 2000}}, time.Second)
	if r["eth0"][0] != 0 || r["eth0"][1] != 1000 {
		t.Fatalf("reset handling = %v", r["eth0"])
	}
}

// The meter subtracts consecutive polls and divides by the real interval.
func TestNetRateMeterSample(t *testing.T) {
	clock := time.Unix(1_000_000, 0)
	var rx uint64
	m := &netRateMeter{
		now: func() time.Time { return clock },
		read: func() ([]netIfCounters, error) {
			return []netIfCounters{{"eth0", rx, 0}}, nil
		},
		sleep: func(d time.Duration) { clock = clock.Add(d); rx += uint64(d.Seconds() * 23 * 1024 * 1024) },
		sys:   "",
	}

	// First call bootstraps with an in-request window.
	ns, err := m.Sample()
	if err != nil || !near(ns.DownloadSpeedKBps, 23*1024, 1) {
		t.Fatalf("bootstrap rate = %v (%v)", ns.DownloadSpeedKBps, err)
	}

	// Next poll 3 s later at the same speed.
	clock = clock.Add(3 * time.Second)
	rx += 3 * 23 * 1024 * 1024
	ns, _ = m.Sample()
	if !near(ns.DownloadSpeedKBps, 23*1024, 0.5) || ns.SampleSeconds != 3 {
		t.Fatalf("poll rate = %v over %vs", ns.DownloadSpeedKBps, ns.SampleSeconds)
	}

	// A second tab polling 200 ms later gets the cached answer.
	clock = clock.Add(200 * time.Millisecond)
	rx += 1
	again, _ := m.Sample()
	if again.DownloadSpeedKBps != ns.DownloadSpeedKBps {
		t.Fatalf("burst poll changed rate: %v", again.DownloadSpeedKBps)
	}

	// Download finished: idle for 3 s reads zero.
	clock = clock.Add(3 * time.Second)
	ns, _ = m.Sample()
	if ns.DownloadSpeedKBps > 0.01 {
		t.Fatalf("idle rate = %v", ns.DownloadSpeedKBps)
	}
}
