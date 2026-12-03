package routes

import (
	"goravel/app/facades"
	"goravel/app/http/controllers"
)

// AKpanel self-update (admin only).
func registerPanelUpdateRoutes(c *controllers.PanelUpdateController) {
	facades.Route().Get("/api/panel-update", c.Status)
	facades.Route().Post("/api/panel-update/check", c.Check)
	facades.Route().Post("/api/panel-update/settings", c.SaveSettings)
	facades.Route().Post("/api/panel-update/install", c.Install)
	facades.Route().Post("/api/panel-update/cluster", c.Cluster)
}
