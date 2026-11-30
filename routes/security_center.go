package routes

import (
	"goravel/app/facades"
	"goravel/app/http/controllers"
)

// Security center and maintenance (admin only).
func registerSecurityCenterRoutes(c *controllers.SecurityCenterController) {
	facades.Route().Get("/api/security/advisor", c.Advisor)
	facades.Route().Post("/api/security/advisor/fix", c.Fix)
	facades.Route().Get("/api/security/fw", c.Firewall)
	facades.Route().Post("/api/security/fw/{op}", c.FirewallOp)
	facades.Route().Get("/api/security/ssh", c.SSH)
	facades.Route().Post("/api/security/ssh", c.SaveSSH)
	facades.Route().Post("/api/security/ssh/keys", c.SaveSSHKeys)
	facades.Route().Get("/api/security/malware", c.Malware)
	facades.Route().Post("/api/security/malware/{op}", c.MalwareOp)
	facades.Route().Get("/api/security/task", c.Task)
	facades.Route().Get("/api/maintenance", c.Maintenance)
	facades.Route().Post("/api/maintenance/{op}", c.MaintenanceOp)
}
