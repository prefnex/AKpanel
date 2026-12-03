package controllers

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"

	goravelhttp "github.com/goravel/framework/contracts/http"

	"goravel/app/services"
)

// Account actions on a cluster primary: an account that lives on another server is
// handled by that server's own panel; the request is forwarded over the cluster channel
// (services/cluster_accounts.go) and its answer passed back unchanged.

// requestBody reads the JSON body and puts it back for Bind.
func requestBody(ctx goravelhttp.Context) []byte {
	r := ctx.Request().Origin()
	if r.Body == nil {
		return nil
	}
	b, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	r.Body = io.NopCloser(bytes.NewReader(b))
	return b
}

// forwardToAccountServer forwards the request when its account lives on another server.
func forwardToAccountServer(ctx goravelhttp.Context) (goravelhttp.Response, bool) {
	if services.GetClusterConfig().Role != "primary" {
		return nil, false
	}
	raw := requestBody(ctx)
	var body struct {
		Username string `json:"username"`
	}
	_ = json.Unmarshal(raw, &body)
	username := body.Username
	if username == "" {
		username = ctx.Request().Query("username", "")
	}
	if services.ViaCluster(ctx.Request().Header(services.ClusterViaHeader, "")) {
		return nil, false // the primary's own call for this server's copy of the account
	}
	r := ctx.Request().Origin()
	path := r.URL.Path
	if r.URL.RawQuery != "" {
		path += "?" + r.URL.RawQuery
	}
	if g, home, ok := services.ClusterGroupAccount(username); ok {
		status, resp, err := services.ForwardGroupAccount(g, home, username, r.Method, path, raw)
		if err != nil {
			return ctx.Response().Status(502).Json(goravelhttp.Json{"status": "error", "message": err.Error()}), true
		}
		return ctx.Response().Status(status).Data("application/json", resp), true
	}
	node := services.ClusterAccountNode(username)
	if node == "" {
		return nil, false
	}
	// Package changes need the package to exist on that server.
	if strings.HasSuffix(r.URL.Path, "/change-package") || strings.HasSuffix(r.URL.Path, "/update") {
		if err := services.SyncPackagesToNode(node); err != nil {
			return ctx.Response().Status(502).Json(goravelhttp.Json{"status": "error", "message": "could not copy the packages to the account's server: " + err.Error()}), true
		}
	}
	status, resp, err := services.NodePanelCall(node, r.Method, path, raw)
	if err != nil {
		return ctx.Response().Status(502).Json(goravelhttp.Json{"status": "error", "message": "the account's server did not answer: " + err.Error()}), true
	}
	return ctx.Response().Status(status).Data("application/json", resp), true
}

// nodeRefusesLocalCreate: on a node, accounts are created from the primary only.
func nodeRefusesLocalCreate(ctx goravelhttp.Context) (goravelhttp.Response, bool) {
	if services.GetClusterConfig().Role != "node" || services.ViaCluster(ctx.Request().Header(services.ClusterViaHeader, "")) {
		return nil, false
	}
	return ctx.Response().Status(403).Json(goravelhttp.Json{"status": "error", "message": "This server is a node of a cluster: create accounts on the primary server, which places them."}), true
}
