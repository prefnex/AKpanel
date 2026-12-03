package controllers

import (
	"github.com/goravel/framework/contracts/http"

	"goravel/app/services"
)

// NotificationsController: where the panel sends alerts (admin only). The work happens in
// services/notify.go.
type NotificationsController struct{}

func NewNotificationsController() *NotificationsController { return &NotificationsController{} }

func notifyView() http.Json {
	return http.Json{"settings": services.GetNotifySettings(), "events": services.NotifyEvents, "log": services.ReadNotifyLog()}
}

// GET /api/notifications
func (c *NotificationsController) Index(ctx http.Context) http.Response {
	return secOK(ctx, "", notifyView())
}

// POST /api/notifications
func (c *NotificationsController) Save(ctx http.Context) http.Response {
	var req services.NotifySettings
	if r := bindOr400(ctx, &req); r != nil {
		return r
	}
	if err := services.SaveNotifySettings(req); err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, "Notification settings saved.", notifyView())
}

// POST /api/notifications/test
func (c *NotificationsController) Test(ctx http.Context) http.Response {
	res, err := services.SendTestNotification()
	if err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, "Test sent.", http.Json{"results": res})
}

// POST /api/notifications/telegram/detect {token}
func (c *NotificationsController) DetectTelegram(ctx http.Context) http.Response {
	var req struct {
		Token string `json:"token"`
	}
	if r := bindOr400(ctx, &req); r != nil {
		return r
	}
	chats, bot, err := services.DetectTelegramChats(req.Token)
	if err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, "", http.Json{"chats": chats, "bot": bot})
}
