package controllers

import (
	"fmt"

	"github.com/goravel/framework/contracts/http"

	"goravel/app/services"
)

// ClusterController: the Servers page (admin) — create a cluster, add, edit and remove
// servers, join or leave one. The work happens in services/cluster*.go.
type ClusterController struct{}

func NewClusterController() *ClusterController { return &ClusterController{} }

type clusterRequest struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Address   string `json:"address"`
	IP        string `json:"ip"`
	Region    string `json:"region"`
	Weight    int    `json:"weight"`
	Accepting bool   `json:"accepting"`
	Code      string `json:"code"`
	// self: whether the primary hosts accounts itself
	HostAccounts bool     `json:"host_accounts"`
	Roles        []string `json:"roles"`
	PackageID    string   `json:"package_id"`
}

// GET /api/cluster
func (c *ClusterController) Index(ctx http.Context) http.Response {
	return secOK(ctx, "", services.GetClusterOverview())
}

// GET /api/cluster/placement?package_id= — where a new account of that package would go.
func (c *ClusterController) Placement(ctx http.Context) http.Response {
	return secOK(ctx, "", services.PlacementCandidates(ctx.Request().Query("package_id", "")))
}

// POST /api/cluster/{op}: init | join-code | join | node | remove | leave | dissolve | self | poll
func (c *ClusterController) Op(ctx http.Context) http.Response {
	var req clusterRequest
	if r := bindOr400(ctx, &req); r != nil {
		return r
	}
	switch ctx.Request().Route("op") {
	case "init":
		if err := services.InitCluster(req.Name, req.Address, req.Region); err != nil {
			return secFail(ctx, err)
		}
		return secOK(ctx, "This server is now the primary of a new cluster.", nil)
	case "join-code":
		code, err := services.CreateJoinCode(req.Name, req.IP, req.Region)
		if err != nil {
			return secFail(ctx, err)
		}
		return secOK(ctx, "Join code created; it works once, within an hour.", code)
	case "join":
		if err := services.JoinCluster(req.Code, req.Address); err != nil {
			return secFail(ctx, err)
		}
		return secOK(ctx, "This server joined the cluster.", nil)
	case "node":
		if err := services.UpdateClusterNode(req.ID, req.Name, req.Region, req.Weight, req.Accepting, req.Roles); err != nil {
			return secFail(ctx, err)
		}
		return secOK(ctx, "Server updated.", nil)
	case "remove":
		if err := services.RemoveClusterNode(req.ID); err != nil {
			return secFail(ctx, err)
		}
		return secOK(ctx, "Server removed from the cluster.", nil)
	case "leave":
		if err := services.LeaveCluster(); err != nil {
			return secFail(ctx, err)
		}
		return secOK(ctx, "This server left the cluster.", nil)
	case "dissolve":
		if err := services.DissolveCluster(); err != nil {
			return secFail(ctx, err)
		}
		return secOK(ctx, "The cluster is gone; this server is standalone again.", nil)
	case "self":
		if err := services.UpdateClusterSelf(req.Name, req.Address, req.Region, req.HostAccounts, req.Weight, req.Roles); err != nil {
			return secFail(ctx, err)
		}
		return secOK(ctx, "Saved.", nil)
	case "dns-sync":
		services.SyncClusterDNS(true)
		st := services.GetClusterDNSStatus()
		if st.LastError != "" {
			return secFail(ctx, fmt.Errorf("%s", st.LastError))
		}
		return secOK(ctx, "Every server now serves every zone of the cluster.", nil)
	case "poll":
		services.PollClusterNodesNow()
		return secOK(ctx, "Checked every server.", nil)
	}
	return ctx.Response().Status(404).Json(http.Json{"status": false, "message": "unknown operation"})
}

// GET /api/cluster/groups — high-availability groups with their readiness.
func (c *ClusterController) Groups(ctx http.Context) http.Response {
	return secOK(ctx, "", services.ListHAGroups())
}

// POST /api/cluster/groups — create or change a draft group.
func (c *ClusterController) SaveGroup(ctx http.Context) http.Response {
	var req services.HAGroupRequest
	if r := bindOr400(ctx, &req); r != nil {
		return r
	}
	g, err := services.SaveHAGroup(req)
	if err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, "Group saved.", g)
}

// POST /api/cluster/groups/delete — {id}
func (c *ClusterController) DeleteGroup(ctx http.Context) http.Response {
	var req struct {
		ID string `json:"id"`
	}
	if r := bindOr400(ctx, &req); r != nil {
		return r
	}
	if err := services.DeleteHAGroup(req.ID); err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, "Group deleted.", nil)
}
