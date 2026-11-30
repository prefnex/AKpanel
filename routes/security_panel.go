package routes

import (
	"goravel/app/facades"
	"goravel/app/http/controllers"
)

// Panel access security (admin only).
func registerPanelSecurityRoutes(c *controllers.PanelSecurityController) {
	facades.Route().Get("/api/security/panel", c.Index)
	facades.Route().Post("/api/security/panel", c.Save)
	facades.Route().Post("/api/security/sessions/revoke", c.Revoke)
	facades.Route().Post("/api/security/2fa/begin", c.Begin2FA)
	facades.Route().Post("/api/security/2fa/confirm", c.Confirm2FA)
	facades.Route().Post("/api/security/2fa/disable", c.Disable2FA)
}
