package routes

import (
	"goravel/app/facades"
	"goravel/app/http/controllers"
)

// Outgoing mail protection and mail authentication (admin only).
func registerMailGuardRoutes(c *controllers.MailGuardController) {
	facades.Route().Get("/api/mail-guard", c.Index)
	facades.Route().Post("/api/mail-guard/settings", c.SaveSettings)
	facades.Route().Post("/api/mail-guard/account", c.Account)
	facades.Route().Post("/api/mail-guard/blacklist", c.CheckBlacklist)
	facades.Route().Get("/api/mail-guard/queue", c.Queue)
	facades.Route().Post("/api/mail-guard/queue/delete", c.DeleteQueued)
	facades.Route().Get("/api/mail-guard/domains", c.Domains)
	facades.Route().Get("/api/mail-guard/domain", c.Domain)
	facades.Route().Post("/api/mail-guard/dmarc", c.DMARC)
	facades.Route().Post("/api/mail-guard/mta-sts", c.MTASTS)
}
