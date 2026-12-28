package routes

import (
	"goravel/app/facades"
	"goravel/app/http/controllers"
)

func registerCWPImportRoutes(c *controllers.CWPImportController) {
	facades.Route().Get("/api/cwp-import", c.Overview)
	facades.Route().Post("/api/cwp-import/scan", c.Scan)
	facades.Route().Post("/api/cwp-import/start", c.Start)
	facades.Route().Post("/api/cwp-import/inspect", c.Inspect)
	facades.Route().Post("/api/cwp-import/start-file", c.StartFile)
	facades.Route().Post("/api/cwp-import/cancel", c.Cancel)
}
