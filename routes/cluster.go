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
	facades.Route().Get("/api/cluster/wg", c.WG)
	facades.Route().Post("/api/cluster/groups", c.SaveGroup)
	facades.Route().Post("/api/cluster/groups/delete", c.DeleteGroup)
	facades.Route().Post("/api/cluster/groups/build", c.BuildGroup)
	facades.Route().Post("/api/cluster/groups/teardown", c.TeardownGroup)
	facades.Route().Post("/api/cluster/dns/servers", c.DNSServers)
	facades.Route().Post("/api/cluster/groups/promote", c.PromoteReplica)
	facades.Route().Get("/api/cluster/ha/local", c.HALocal)
	facades.Route().Post("/api/cluster/ha/promote", c.HAPromoteHere)
	facades.Route().Post("/api/cluster/{op}", c.Op)
}
