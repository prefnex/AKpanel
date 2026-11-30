package routes

import (
	"goravel/app/facades"
	"goravel/app/http/controllers"
)

// Optional components for accounts: PostgreSQL, MongoDB, Adminer, Node.js (admin only).
func registerRuntimesRoutes(c *controllers.RuntimesController) {
	facades.Route().Get("/api/runtimes", c.Index)
	facades.Route().Post("/api/runtimes/task", c.Start)
	facades.Route().Get("/api/runtimes/task", c.Task)
	facades.Route().Post("/api/runtimes/node/remove", c.RemoveNode)
}
