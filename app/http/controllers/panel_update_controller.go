package controllers

import (
	"github.com/goravel/framework/contracts/http"

	"goravel/app/services"
)

// PanelUpdateController: AKpanel self-update (admin only). The work happens in
// services/panel_update.go and services/cluster_update.go.
type PanelUpdateController struct{}

func NewPanelUpdateController() *PanelUpdateController { return &PanelUpdateController{} }

// GET /api/panel-update
func (c *PanelUpdateController) Status(ctx http.Context) http.Response {
	return secOK(ctx, "", services.GetUpdateStatus())
}

// POST /api/panel-update/check
func (c *PanelUpdateController) Check(ctx http.Context) http.Response {
	if _, err := services.CheckForPanelUpdate(); err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, "Checked.", services.GetUpdateStatus())
}

// POST /api/panel-update/settings
func (c *PanelUpdateController) SaveSettings(ctx http.Context) http.Response {
	var req services.UpdateSettings
	if r := bindOr400(ctx, &req); r != nil {
		return r
	}
	if err := services.SaveUpdateSettings(req); err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, "Update settings saved.", services.GetUpdateStatus())
}

// POST /api/panel-update/install {tag, nodes}
func (c *PanelUpdateController) Install(ctx http.Context) http.Response {
	var req struct {
		Tag   string `json:"tag"`
		Nodes bool   `json:"nodes"`
	}
	if r := bindOr400(ctx, &req); r != nil {
		return r
	}
	id, err := services.StartPanelUpdate(req.Tag, req.Nodes)
	return taskStarted(ctx, id, err)
}

// POST /api/panel-update/cluster — update every node to this server's version.
func (c *PanelUpdateController) Cluster(ctx http.Context) http.Response {
	id, err := services.StartClusterRollout("")
	return taskStarted(ctx, id, err)
}
