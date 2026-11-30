package controllers

import (
	"github.com/goravel/framework/contracts/http"

	"goravel/app/services"
)

// GET /api/client/apps — catalog and installed applications.
func (c *ClientController) Apps(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	return clientOK(ctx, "", http.Json{"catalog": services.AppCatalog, "installed": c.clientService.ListAppInstalls(username)})
}

// POST /api/client/apps/install — AppInstallRequest → {task_id}
func (c *ClientController) InstallApp(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req services.AppInstallRequest
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	id, err := c.clientService.StartAppInstall(username, req)
	if err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "Installation started.", http.Json{"task_id": id})
}

// GET /api/client/apps/details?id=
func (c *ClientController) AppDetails(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	d, err := c.clientService.AppDetails(username, ctx.Request().Query("id", ""))
	if err != nil {
		return clientFail(ctx, 404, err)
	}
	return clientOK(ctx, "", d)
}

// POST /api/client/apps/action — {id, action, target, value}
func (c *ClientController) AppAction(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		ID     string `json:"id"`
		Action string `json:"action"`
		Target string `json:"target"`
		Value  string `json:"value"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	out, err := c.clientService.AppAction(username, req.ID, req.Action, req.Target, req.Value)
	if err != nil {
		return ctx.Response().Status(400).Json(http.Json{"status": false, "message": err.Error(), "output": out})
	}
	return clientOK(ctx, "Done.", http.Json{"output": out})
}

// GET /api/client/apps/login?id= — a login link for the application's admin.
func (c *ClientController) AppLogin(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	u, err := c.clientService.AppLoginURL(username, ctx.Request().Query("id", ""))
	if err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "", http.Json{"url": u})
}

// GET|POST /api/client/apps/env — read or write a framework's .env file.
func (c *ClientController) AppEnv(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	if ctx.Request().Method() == "GET" {
		s, err := c.clientService.ReadAppEnv(username, ctx.Request().Query("id", ""))
		if err != nil {
			return clientFail(ctx, 400, err)
		}
		return clientOK(ctx, "", http.Json{"content": s})
	}
	var req struct {
		ID      string `json:"id"`
		Content string `json:"content"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	if err := c.clientService.WriteAppEnv(username, req.ID, req.Content); err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, ".env saved.", nil)
}

// POST /api/client/apps/remove — {id, keep_files, keep_database}
func (c *ClientController) RemoveApp(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		ID        string `json:"id"`
		KeepFiles bool   `json:"keep_files"`
		KeepDB    bool   `json:"keep_database"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	if err := c.clientService.RemoveApp(username, req.ID, req.KeepFiles, req.KeepDB); err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "Application removed.", nil)
}
