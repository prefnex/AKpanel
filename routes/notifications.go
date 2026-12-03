package routes

import (
	"goravel/app/facades"
	"goravel/app/http/controllers"
)

// Administrator notifications: e-mail and Telegram (admin only).
func registerNotificationsRoutes(c *controllers.NotificationsController) {
	facades.Route().Get("/api/notifications", c.Index)
	facades.Route().Post("/api/notifications", c.Save)
	facades.Route().Post("/api/notifications/test", c.Test)
	facades.Route().Post("/api/notifications/telegram/detect", c.DetectTelegram)
}
