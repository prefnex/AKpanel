package controllers

import (
	"fmt"

	"github.com/goravel/framework/contracts/http"

	"goravel/app/services"
)

// POST /api/client/tools/fix — AccountFixOptions → {task_id}
func (c *ClientController) FixAccount(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req services.AccountFixOptions
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	id, err := c.clientService.StartAccountFix(username, req)
	if err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "Repair started.", http.Json{"task_id": id})
}

// ── Git ──────────────────────────────────────────────────────────────────────

// GET /api/client/git — repositories, the deploy key and the webhook base URL.
func (c *ClientController) GitRepos(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	key, _ := c.clientService.EnsureDeployKey(username)
	return clientOK(ctx, "", http.Json{"repos": c.clientService.ListGitRepos(username), "deploy_key": key})
}

// POST /api/client/git — GitCreateRequest
func (c *ClientController) StoreGitRepo(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req services.GitCreateRequest
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	repo, taskID, err := c.clientService.CreateGitRepo(username, req)
	if err != nil {
		return clientFail(ctx, 400, err)
	}
	msg := "Repository created."
	if taskID != "" {
		msg = "Cloning started."
	}
	return clientOK(ctx, msg, http.Json{"repo": repo, "task_id": taskID})
}

// GET /api/client/git/info?id=
func (c *ClientController) GitRepoInfo(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	st, err := c.clientService.GitRepoInfo(username, ctx.Request().Query("id", ""))
	if err != nil {
		return clientFail(ctx, 404, err)
	}
	return clientOK(ctx, "", st)
}

// POST /api/client/git/action — {id, action: pull|fetch|checkout|deploy, branch}
func (c *ClientController) GitAction(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		ID     string `json:"id"`
		Action string `json:"action"`
		Branch string `json:"branch"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	out, err := c.clientService.GitAction(username, req.ID, req.Action, req.Branch)
	if err != nil {
		return ctx.Response().Status(400).Json(http.Json{"status": false, "message": err.Error(), "output": out})
	}
	return clientOK(ctx, fmt.Sprintf("%s finished.", req.Action), http.Json{"output": out})
}

// POST /api/client/git/update — {id, deploy_command, auto_deploy}
func (c *ClientController) UpdateGitRepo(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		ID         string `json:"id"`
		DeployCmd  string `json:"deploy_command"`
		AutoDeploy bool   `json:"auto_deploy"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	if err := c.clientService.UpdateGitRepo(username, req.ID, req.DeployCmd, req.AutoDeploy); err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "Deployment settings saved.", nil)
}

// POST /api/client/git/delete — {id, delete_files}
func (c *ClientController) DestroyGitRepo(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		ID          string `json:"id"`
		DeleteFiles bool   `json:"delete_files"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	if err := c.clientService.RemoveGitRepo(username, req.ID, req.DeleteFiles); err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "Repository removed.", nil)
}

// POST /api/hooks/git/{token} — public: pull and deploy on push.
func (c *ClientController) GitHook(ctx http.Context) http.Response {
	if err := services.GitWebhook(ctx.Request().Route("token")); err != nil {
		return ctx.Response().Status(404).Json(http.Json{"status": false, "message": err.Error()})
	}
	return ctx.Response().Success().Json(http.Json{"status": true, "message": "deploy started"})
}

// ── Cloudflare ───────────────────────────────────────────────────────────────

// GET /api/client/cloudflare
func (c *ClientController) Cloudflare(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	st, err := c.clientService.CloudflareStatus(username)
	if err != nil {
		return ctx.Response().Success().Json(http.Json{"status": true, "data": st, "warning": err.Error()})
	}
	return clientOK(ctx, "", st)
}

// POST /api/client/cloudflare/connect — {token}
func (c *ClientController) CloudflareConnect(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		Token string `json:"token"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	if err := c.clientService.ConnectCloudflare(username, req.Token); err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "Cloudflare connected.", nil)
}

// POST /api/client/cloudflare/disconnect
func (c *ClientController) CloudflareDisconnect(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	if err := c.clientService.DisconnectCloudflare(username); err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "Cloudflare disconnected.", nil)
}

// GET /api/client/cloudflare/zone?domain= — records and settings
func (c *ClientController) CloudflareZone(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	d := ctx.Request().Query("domain", "")
	recs, err := c.clientService.CloudflareRecords(username, d)
	if err != nil {
		return clientFail(ctx, 400, err)
	}
	settings, _ := c.clientService.CloudflareZoneSettings(username, d)
	return clientOK(ctx, "", http.Json{"records": recs, "settings": settings})
}

// POST /api/client/cloudflare/record — {domain, record}
func (c *ClientController) CloudflareSaveRecord(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		Domain string            `json:"domain"`
		Record services.CFRecord `json:"record"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	if err := c.clientService.SaveCloudflareRecord(username, req.Domain, req.Record); err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "Record saved on Cloudflare.", nil)
}

// POST /api/client/cloudflare/record/delete — {domain, id}
func (c *ClientController) CloudflareDeleteRecord(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		Domain string `json:"domain"`
		ID     string `json:"id"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	if err := c.clientService.DeleteCloudflareRecord(username, req.Domain, req.ID); err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "Record deleted on Cloudflare.", nil)
}

// POST /api/client/cloudflare/setting — {domain, setting, value}
func (c *ClientController) CloudflareSetting(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		Domain  string `json:"domain"`
		Setting string `json:"setting"`
		Value   string `json:"value"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	if err := c.clientService.SetCloudflareSetting(username, req.Domain, req.Setting, req.Value); err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "Cloudflare setting updated.", nil)
}

// POST /api/client/cloudflare/purge — {domain, urls}
func (c *ClientController) CloudflarePurge(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		Domain string   `json:"domain"`
		URLs   []string `json:"urls"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	if err := c.clientService.PurgeCloudflareCache(username, req.Domain, req.URLs); err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "Cache purged.", nil)
}

// POST /api/client/cloudflare/push — {domain}: copy the local zone to Cloudflare.
func (c *ClientController) CloudflarePush(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		Domain string `json:"domain"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	added, skipped, err := c.clientService.PushZoneToCloudflare(username, req.Domain)
	if err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, fmt.Sprintf("%d records copied to Cloudflare, %d already there.", added, skipped), nil)
}
