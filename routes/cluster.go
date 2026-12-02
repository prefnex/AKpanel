package routes

import (
	"goravel/app/facades"
	"goravel/app/http/controllers"
)

// Multi-server cluster (admin only).
func registerClusterRoutes(c *controllers.ClusterController) {
	facades.Route().Get("/api/cluster", c.Index)
	facades.Route().Get("/api/cluster/placement", c.Placement)
	facades.Route().Get("/api/cluster/groups", c.Groups)
	facades.Route().Post("/api/cluster/groups", c.SaveGroup)
	facades.Route().Post("/api/cluster/groups/delete", c.DeleteGroup)
	facades.Route().Post("/api/cluster/{op}", c.Op)
}
