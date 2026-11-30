package controllers

import (
	"fmt"

	"github.com/goravel/framework/contracts/http"

	"goravel/app/services"
)

// GET /api/client/mail/forwarders
func (c *ClientController) Forwarders(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	return clientOK(ctx, "", c.clientService.ListForwarders(username))
}

// POST /api/client/mail/forwarders — {source, destinations:[…]}
func (c *ClientController) StoreForwarder(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		Source       string   `json:"source"`
		Destinations []string `json:"destinations"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	if err := c.clientService.AddForwarder(username, req.Source, req.Destinations); err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "Forwarder saved for "+req.Source+".", nil)
}

// POST /api/client/mail/forwarders/delete — {source, destination}
func (c *ClientController) DestroyForwarder(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		Source      string `json:"source"`
		Destination string `json:"destination"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	if err := c.clientService.DeleteForwarder(username, req.Source, req.Destination); err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "Forwarder removed.", nil)
}

// GET /api/client/mail/autoresponders
func (c *ClientController) Autoresponders(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	return clientOK(ctx, "", c.clientService.ListAutoresponders(username))
}

// POST /api/client/mail/autoresponders — Autoresponder
func (c *ClientController) SaveAutoresponder(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req services.Autoresponder
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	if err := c.clientService.SaveAutoresponder(username, req); err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "Auto-reply saved for "+req.Email+".", nil)
}

// POST /api/client/mail/autoresponders/delete — {email}
func (c *ClientController) DestroyAutoresponder(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		Email string `json:"email"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	if err := c.clientService.DeleteAutoresponder(username, req.Email); err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "Auto-reply removed.", nil)
}

// GET /api/client/mail/rules?email=
func (c *ClientController) MailRules(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	rules, err := c.clientService.GetMailboxRules(username, ctx.Request().Query("email", ""))
	if err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "", http.Json{"rules": rules, "spam_filtering": services.SpamFilteringActive()})
}

// POST /api/client/mail/rules — {email, rules}
func (c *ClientController) SaveMailRules(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		Email string                `json:"email"`
		Rules services.MailboxRules `json:"rules"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	if err := c.clientService.SaveMailboxRules(username, req.Email, req.Rules); err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "Rules saved for "+req.Email+".", nil)
}

// GET /api/client/mail/routing
func (c *ClientController) MailRouting(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	return clientOK(ctx, "", c.clientService.ListMailRoutes(username))
}

// POST /api/client/mail/routing — {domain, mode, destination}
func (c *ClientController) SaveMailRouting(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req services.ClientMailRoute
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	if err := c.clientService.SaveMailRoute(username, req); err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, fmt.Sprintf("Mail for %s is now delivered %s.", req.Domain, map[string]string{"local": "here", "remote": "to " + req.Destination, "backup": "here and relayed to " + req.Destination}[req.Mode]), nil)
}

// POST /api/client/mail/import — MailImportRequest → {task_id}
func (c *ClientController) StartMailImport(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req services.MailImportRequest
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	id, err := c.clientService.StartMailImport(username, req)
	if err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "Import started.", http.Json{"task_id": id})
}

// GET /api/client/tasks?id= — a background task of the account.
func (c *ClientController) Task(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	t, err := c.clientService.ClientTask(username, ctx.Request().Query("id", ""))
	if err != nil {
		return clientFail(ctx, 404, err)
	}
	return clientOK(ctx, "", t)
}
