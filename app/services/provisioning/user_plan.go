package provisioning

import (
	"goravel/app/services"
)

// UserProvisionPlan holds parameters for the full user provisioning pipeline.
type UserProvisionPlan struct {
	Username       string `json:"username"`
	Password       string `json:"password"`
	Email          string `json:"email"`
	MainDomain     string `json:"main_domain"`
	PackageID      string `json:"package_id"`
	ServerIP       string `json:"server_ip"`
	ServerIPv6     string `json:"server_ipv6"`
	WantIPv6       bool   `json:"want_ipv6"`
	Language       string `json:"language"`
	ShellAccess    bool   `json:"shell_access"`
	IsReseller     bool   `json:"is_reseller"`
	AutoSSL        bool   `json:"autossl"`
	BackupEnabled  bool   `json:"backup_enabled"`
	CreateMySQL    bool   `json:"create_mysql"`
	ProcessLimit   int    `json:"process_limit"`
	OpenFilesLimit int    `json:"open_files_limit"`
	InodeLimit     int    `json:"inode_limit"`
	MaxPHPChildren int    `json:"max_php_children"`
	RAMLimitMB     int    `json:"ram_limit_mb"`
	// Overrides are the account's own limits (0 = package, -1 = unlimited); the legacy
	// process/inode/open-file fields above are resolved from the package and ignored on input.
	Overrides *services.LimitOverrides `json:"overrides,omitempty"`
	// UID is the account's numeric user and group id when the cluster primary chose it
	// (the same on every server); 0 lets useradd pick.
	UID int `json:"uid,omitempty"`
	// HASecondary: an extra web server of a high-availability group. The account's files,
	// databases, mail, DNS and certificate exist once (on the group's first server and
	// shared storage); here it gets its Linux user, PHP pool and vhosts only.
	HASecondary bool `json:"ha_secondary,omitempty"`

	// Resolved at runtime
	HomeDir    string `json:"home_dir"`
	RootPath   string `json:"root_path"`
	PHPVersion string `json:"php_version"`
	WebEngine  string `json:"web_engine"`
	TaskID     string `json:"task_id"`

	// Package snapshot
	PackageName string `json:"package_name"`

	// Result
	ResultUser *services.UserAccount `json:"result_user,omitempty"`
}
