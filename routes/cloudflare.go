package routes

import (
	"goravel/app/facades"
	"goravel/app/http/controllers"
)

// Cloudflare for every domain on the server (admin only).
func registerCloudflareRoutes(c *controllers.CloudflareAdminController) {
	facades.Route().Get("/api/cloudflare", c.Index)
	facades.Route().Get("/api/cloudflare/zone", c.Zone)
	facades.Route().Post("/api/cloudflare/{op}", c.Op)
}
