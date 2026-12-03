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
	case "cert-sync":
		services.SyncHACerts(true)
		return secOK(ctx, "Group accounts' certificates copied to every member that needed them.", nil)
	case "dns-sync":
		services.SyncClusterDNS(true)
		st := services.GetClusterDNSStatus()
		if st.LastError != "" {
			return secFail(ctx, fmt.Errorf("%s", st.LastError))
		}
		return secOK(ctx, "Every server now serves every zone of the cluster.", nil)
	case "wg-on":
		if err := services.SyncClusterWG(); err != nil {
			return secFail(ctx, err)
		}
		return secOK(ctx, "Private network on: the servers talk over an encrypted WireGuard mesh.", nil)
	case "wg-off":
		if err := services.DisableClusterWG(); err != nil {
			return secFail(ctx, err)
		}
		return secOK(ctx, "Private network off.", nil)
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

// POST /api/cluster/dns/servers — {servers: [ids]}: the servers that answer DNS
// (empty = every server of the cluster).
func (c *ClusterController) DNSServers(ctx http.Context) http.Response {
	var req struct {
		Servers []string `json:"servers"`
	}
	if r := bindOr400(ctx, &req); r != nil {
		return r
	}
	if err := services.SetClusterDNSServers(req.Servers); err != nil {
		return secFail(ctx, err)
	}
	if len(req.Servers) == 0 {
		return secOK(ctx, "Every server answers DNS again.", nil)
	}
	return secOK(ctx, "DNS servers saved; the cluster's DNS is being updated.", nil)
}

// POST /api/cluster/groups/promote — {id, server}: make a replica the group's data server
// by hand (the data server must be down).
func (c *ClusterController) PromoteReplica(ctx http.Context) http.Response {
	var req struct {
		ID     string `json:"id"`
		Server string `json:"server"`
	}
	if r := bindOr400(ctx, &req); r != nil {
		return r
	}
	if err := services.PromoteHAReplica(req.ID, req.Server); err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, "The replica is the data server now; the other servers follow it.", nil)
}

// GET /api/cluster/ha/local — the failover state of the groups this server is part of.
func (c *ClusterController) HALocal(ctx http.Context) http.Response {
	return secOK(ctx, "", services.GetHALocalStatus())
}

// POST /api/cluster/ha/promote — {group}: promote this server's replica (when the primary
// panel cannot be reached).
func (c *ClusterController) HAPromoteHere(ctx http.Context) http.Response {
	var req struct {
		Group string `json:"group"`
	}
	if r := bindOr400(ctx, &req); r != nil {
		return r
	}
	if err := services.PromoteHAHere(req.Group); err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, "This server is the group's data server now.", nil)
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

// POST /api/cluster/groups/build — {id}: build the group's shared storage (a task).
func (c *ClusterController) BuildGroup(ctx http.Context) http.Response {
	var req struct {
		ID string `json:"id"`
	}
	if r := bindOr400(ctx, &req); r != nil {
		return r
	}
	id, err := services.BuildHAGroupStorage(req.ID)
	return taskStarted(ctx, id, err)
}

// POST /api/cluster/groups/teardown — {id}: stop the shared storage (data is kept).
func (c *ClusterController) TeardownGroup(ctx http.Context) http.Response {
	var req struct {
		ID string `json:"id"`
	}
	if r := bindOr400(ctx, &req); r != nil {
		return r
	}
	if err := services.TeardownHAGroupStorage(req.ID); err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, "Shared storage stopped; the files are kept.", nil)
}

// GET /api/cluster/wg — the private network.
func (c *ClusterController) WG(ctx http.Context) http.Response {
	return secOK(ctx, "", services.GetWGStatus())
}
