package routes

import (
	"goravel/app/facades"
	"goravel/app/http/controllers"
)

func registerBackupsRoutes(b *controllers.BackupsController) {
	facades.Route().Get("/api/backups/overview", b.Overview)
	facades.Route().Get("/api/backups/destinations", b.Destinations)
	facades.Route().Post("/api/backups/destinations", b.SaveDestination)
	facades.Route().Post("/api/backups/destinations/delete", b.DeleteDestination)
	facades.Route().Post("/api/backups/destinations/test", b.TestDestination)
	facades.Route().Get("/api/backups/jobs", b.Jobs)
	facades.Route().Post("/api/backups/jobs", b.SaveJob)
	facades.Route().Post("/api/backups/jobs/delete", b.DeleteJob)
	facades.Route().Post("/api/backups/jobs/run", b.RunJob)
	facades.Route().Get("/api/backups/runs", b.Runs)
	facades.Route().Get("/api/backups/run", b.Run)
	facades.Route().Get("/api/backups/archives", b.Archives)
	facades.Route().Post("/api/backups/archives/delete", b.DeleteArchive)
	facades.Route().Get("/api/backups/download", b.Download)
	facades.Route().Post("/api/backups/restore", b.Restore)
}
