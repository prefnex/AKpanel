package services

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Network throughput meter.
//
// /proc/net/dev only exposes cumulative byte counters, so a rate needs two
// samples: rate = (bytes_now - bytes_prev) / (t_now - t_prev). The meter keeps
// the previous sample in package state (the dashboard polls every few
// seconds), and when there is no usable previous sample it takes a short
// in-request pair so the very first answer is real too.

// netIfCounters is one interface's cumulative counters from /proc/net/dev.
type netIfCounters struct {
	Name    string
	RxBytes uint64
	TxBytes uint64
}

// NetInterfaceRate is the live rate of one counted interface.
type NetInterfaceRate struct {
	Name              string  `json:"name"`
	DownloadSpeedKBps float64 `json:"download_speed_kbps"`
	UploadSpeedKBps   float64 `json:"upload_speed_kbps"`
	DownloadSpeedStr  string  `json:"download_speed_str"`
	UploadSpeedStr    string  `json:"upload_speed_str"`
	TotalRxBytes      uint64  `json:"total_rx_bytes"`
	TotalTxBytes      uint64  `json:"total_tx_bytes"`
}

// parseProcNetDev parses the /proc/net/dev format (two header lines, then
// "iface: rx_bytes rx_packets ... tx_bytes ..." with tx_bytes at field 8).
func parseProcNetDev(r io.Reader) []netIfCounters {
	var out []netIfCounters
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := sc.Text()
		idx := strings.Index(line, ":")
		if idx < 0 {
			continue
		}
		name := strings.TrimSpace(line[:idx])
		fields := strings.Fields(line[idx+1:])
		if name == "" || len(fields) < 9 {
			continue
		}
		rx, err1 := strconv.ParseUint(fields[0], 10, 64)
		tx, err2 := strconv.ParseUint(fields[8], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		out = append(out, netIfCounters{Name: name, RxBytes: rx, TxBytes: tx})
	}
	return out
}

// virtualIfPrefixes are interface names that never carry the server's own
// uplink traffic (or would double count it): containers, bridges, tunnels,
// and the cluster's WireGuard interface (akp0).
var virtualIfPrefixes = []string{
	"lo", "docker", "veth", "br-", "virbr", "vnet", "lxc", "lxd", "cni", "flannel",
	"cali", "weave", "vxlan", "kube", "tun", "tap", "wg", "akp", "dummy", "ifb",
	"tailscale", "zt", "ip6tnl", "sit", "gre", "erspan", "nlmon",
}

func hasVirtualPrefix(name string) bool {
	for _, p := range virtualIfPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// selectNetInterfaces picks the interfaces whose traffic is the server's real
// traffic. With sysfs available, an interface is a real NIC when
// /sys/class/net/<if>/device exists (virtio, e1000, ena, ... all have one;
// bridges, bonds, veth, WireGuard and tunnels do not). Bond slaves and NICs
// in a bridge are counted on the NIC itself, so nothing is counted twice.
// When no NIC has a device link (a container's veth eth0, or no sysfs at
// all) it falls back to every interface without a virtual name prefix.
func selectNetInterfaces(all []netIfCounters, sysClassNet string) []netIfCounters {
	var physical, byName []netIfCounters
	for _, c := range all {
		if c.Name == "lo" {
			continue
		}
		if sysClassNet != "" {
			if _, err := os.Stat(filepath.Join(sysClassNet, c.Name, "device")); err == nil {
				physical = append(physical, c)
				continue
			}
		}
		if !hasVirtualPrefix(c.Name) {
			byName = append(byName, c)
		}
	}
	if len(physical) > 0 {
		return physical
	}
	return byName
}

// counterDelta is cur-prev, or 0 when the counter went backwards (interface
// reset or re-created).
func counterDelta(cur, prev uint64) uint64 {
	if cur < prev {
		return 0
	}
	return cur - prev
}

// computeNetRates returns per-interface rates in bytes/second between two
// samples taken `elapsed` apart. Interfaces missing from prev get rate 0.
func computeNetRates(prev, cur []netIfCounters, elapsed time.Duration) map[string][2]float64 {
	out := make(map[string][2]float64, len(cur))
	secs := elapsed.Seconds()
	prevBy := make(map[string]netIfCounters, len(prev))
	for _, p := range prev {
		prevBy[p.Name] = p
	}
	for _, c := range cur {
		p, ok := prevBy[c.Name]
		if !ok || secs <= 0 {
			out[c.Name] = [2]float64{0, 0}
			continue
		}
		out[c.Name] = [2]float64{
			float64(counterDelta(c.RxBytes, p.RxBytes)) / secs,
			float64(counterDelta(c.TxBytes, p.TxBytes)) / secs,
		}
	}
	return out
}

// formatRate renders bytes/second with 1024-based units, matching wget/curl.
func formatRate(bps float64) string {
	switch {
	case bps >= 1024*1024*1024:
		return fmt.Sprintf("%.2f GB/s", bps/(1024*1024*1024))
	case bps >= 1024*1024:
		return fmt.Sprintf("%.1f MB/s", bps/(1024*1024))
	case bps >= 1024:
		return fmt.Sprintf("%.1f KB/s", bps/1024)
	default:
		return fmt.Sprintf("%.0f B/s", bps)
	}
}

func formatTotalBytes(b uint64) string {
	if b > 1024*1024*1024 {
		return fmt.Sprintf("%.2f GB", float64(b)/(1024*1024*1024))
	}
	return fmt.Sprintf("%.1f MB", float64(b)/(1024*1024))
}

// buildNetworkStats turns two samples into the dashboard's NetworkStats: the
// sum over the selected real interfaces plus a per-interface breakdown.
func buildNetworkStats(prev, cur []netIfCounters, elapsed time.Duration, sysClassNet string) NetworkStats {
	selected := selectNetInterfaces(cur, sysClassNet)
	rates := computeNetRates(prev, selected, elapsed)

	sort.Slice(selected, func(i, j int) bool {
		return selected[i].RxBytes+selected[i].TxBytes > selected[j].RxBytes+selected[j].TxBytes
	})

	var rxRate, txRate float64
	var rxTotal, txTotal uint64
	names := make([]string, 0, len(selected))
	perIf := make([]NetInterfaceRate, 0, len(selected))
	for _, c := range selected {
		r := rates[c.Name]
		rxRate += r[0]
		txRate += r[1]
		rxTotal += c.RxBytes
		txTotal += c.TxBytes
		names = append(names, c.Name)
		perIf = append(perIf, NetInterfaceRate{
			Name:              c.Name,
			DownloadSpeedKBps: mathRound(r[0]/1024, 1),
			UploadSpeedKBps:   mathRound(r[1]/1024, 1),
			DownloadSpeedStr:  formatRate(r[0]),
			UploadSpeedStr:    formatRate(r[1]),
			TotalRxBytes:      c.RxBytes,
			TotalTxBytes:      c.TxBytes,
		})
	}

	label := strings.Join(names, " + ")
	if label == "" {
		label = "—"
	}
	return NetworkStats{
		Interface:         label,
		Interfaces:        perIf,
		DownloadSpeedKBps: mathRound(rxRate/1024, 1),
		UploadSpeedKBps:   mathRound(txRate/1024, 1),
		DownloadSpeedStr:  formatRate(rxRate),
		UploadSpeedStr:    formatRate(txRate),
		TotalRxBytes:      rxTotal,
		TotalTxBytes:      txTotal,
		TotalRxStr:        formatTotalBytes(rxTotal),
		TotalTxStr:        formatTotalBytes(txTotal),
		SampleSeconds:     mathRound(elapsed.Seconds(), 2),
	}
}

// netRateMeter holds the previous sample between dashboard polls.
type netRateMeter struct {
	mu       sync.Mutex
	prev     []netIfCounters
	prevAt   time.Time
	last     NetworkStats
	haveLast bool

	read  func() ([]netIfCounters, error)
	now   func() time.Time
	sleep func(time.Duration)
	sys   string
}

const (
	// Polls closer together than this (several open tabs) reuse the last
	// answer instead of measuring over a tiny, noisy window.
	netMinWindow = 1 * time.Second
	// A previous sample older than this is too stale to describe "now".
	netMaxWindow = 30 * time.Second
	// In-request window used when there is no usable previous sample.
	netBootstrapWindow = 500 * time.Millisecond
)

func readProcNetDev() ([]netIfCounters, error) {
	f, err := os.Open("/proc/net/dev")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return parseProcNetDev(f), nil
}

var defaultNetMeter = &netRateMeter{
	read:  readProcNetDev,
	now:   time.Now,
	sleep: time.Sleep,
	sys:   "/sys/class/net",
}

// Sample returns the current throughput, measured since the previous call
// (or over a short in-request window when that is missing or stale).
func (m *netRateMeter) Sample() (NetworkStats, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	if m.haveLast && now.Sub(m.prevAt) < netMinWindow {
		return m.last, nil
	}

	if m.prev == nil || now.Sub(m.prevAt) > netMaxWindow {
		first, err := m.read()
		if err != nil {
			return NetworkStats{}, err
		}
		m.prev, m.prevAt = first, now
		m.sleep(netBootstrapWindow)
		now = m.now()
	}

	cur, err := m.read()
	if err != nil {
		return NetworkStats{}, err
	}
	stats := buildNetworkStats(m.prev, cur, now.Sub(m.prevAt), m.sys)
	m.prev, m.prevAt = cur, now
	m.last, m.haveLast = stats, true
	return stats, nil
}
