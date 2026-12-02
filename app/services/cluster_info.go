package services

import (
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// NodeInfo is a server's health and capacity, as the primary sees it.
type NodeInfo struct {
	Hostname    string          `json:"hostname"`
	Version     string          `json:"version"`
	IPv4        string          `json:"ipv4"`
	OS          string          `json:"os"`
	CPUs        int             `json:"cpus"`
	Load1       float64         `json:"load1"`
	Load5       float64         `json:"load5"`
	MemTotalMB  int64           `json:"mem_total_mb"`
	MemAvailMB  int64           `json:"mem_avail_mb"`
	DiskTotalMB int64           `json:"disk_total_mb"`
	DiskFreeMB  int64           `json:"disk_free_mb"`
	Accounts    int             `json:"accounts"`
	UptimeSec   int64           `json:"uptime_sec"`
	Services    map[string]bool `json:"services"`
	Profile     string          `json:"web_profile"`
	PHP         []string        `json:"php"`
	MaxUID      int             `json:"max_uid"`  // highest account UID in use (cluster-wide allocation)
	HasFUSE     bool            `json:"has_fuse"` // /dev/fuse (shared filesystems)
	Time        int64           `json:"time"`
}

// maxAccountUID is the highest UID of a regular user (1000–59999) on this server.
func maxAccountUID() int {
	b, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return 0
	}
	max := 0
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Split(l, ":")
		if len(f) < 3 {
			continue
		}
		if uid, err := strconv.Atoi(f[2]); err == nil && uid >= 1000 && uid < 60000 && uid > max {
			max = uid
		}
	}
	return max
}

var (
	infoMu     sync.Mutex
	infoCache  *NodeInfo
	infoCached time.Time
)

func readKV(path string) map[string]int64 {
	out := map[string]int64{}
	b, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	for _, l := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		f := strings.Fields(v)
		if len(f) > 0 {
			n, _ := strconv.ParseInt(f[0], 10, 64)
			out[strings.TrimSpace(k)] = n
		}
	}
	return out
}

func osPrettyName() string {
	b, _ := os.ReadFile("/etc/os-release")
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "PRETTY_NAME=") {
			return strings.Trim(strings.TrimPrefix(l, "PRETTY_NAME="), `"`)
		}
	}
	return runtime.GOOS
}

// CollectNodeInfo measures this server (cached for 15 seconds).
func CollectNodeInfo() *NodeInfo {
	infoMu.Lock()
	defer infoMu.Unlock()
	if infoCache != nil && time.Since(infoCached) < 15*time.Second {
		c := *infoCache
		c.Accounts = len(NewUserAccountService().ListUsersNoRefresh())
		c.MaxUID = maxAccountUID()
		return &c
	}
	n := &NodeInfo{Version: PanelVersion, CPUs: runtime.NumCPU(), OS: osPrettyName(), Services: map[string]bool{}, Time: time.Now().Unix()}
	n.Hostname, _ = os.Hostname()
	n.IPv4 = NewDNSService().GetSystemIPv4()
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		if f := strings.Fields(string(b)); len(f) >= 2 {
			n.Load1, _ = strconv.ParseFloat(f[0], 64)
			n.Load5, _ = strconv.ParseFloat(f[1], 64)
		}
	}
	mem := readKV("/proc/meminfo")
	n.MemTotalMB, n.MemAvailMB = mem["MemTotal"]/1024, mem["MemAvailable"]/1024
	var st syscall.Statfs_t
	for _, p := range []string{"/home", "/"} {
		if syscall.Statfs(p, &st) == nil {
			n.DiskTotalMB = int64(st.Blocks) * int64(st.Bsize) / (1 << 20)
			n.DiskFreeMB = int64(st.Bavail) * int64(st.Bsize) / (1 << 20)
			break
		}
	}
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			v, _ := strconv.ParseFloat(f[0], 64)
			n.UptimeSec = int64(v)
		}
	}
	n.Accounts = len(NewUserAccountService().ListUsersNoRefresh())
	for name, units := range map[string][]string{
		"web": {"nginx", "apache2"}, "mysql": {"mariadb", "mysql"}, "mail": {"postfix"},
		"imap": {"dovecot"}, "dns": {"named", "bind9"}, "ftp": {"pure-ftpd"},
	} {
		for _, u := range units {
			if exec.Command("systemctl", "is-active", "--quiet", u).Run() == nil {
				n.Services[name] = true
				break
			}
		}
		if !n.Services[name] {
			n.Services[name] = false
		}
	}
	if b, err := os.ReadFile("/etc/akpanel/server_profile.conf"); err == nil {
		n.Profile = strings.TrimSpace(string(b))
	}
	n.PHP = InstalledPHPVersionsList()
	n.MaxUID = maxAccountUID()
	_, ferr := os.Stat("/dev/fuse")
	n.HasFUSE = ferr == nil
	infoCache, infoCached = n, time.Now()
	c := *n
	return &c
}
