package controllers

import (
	"github.com/goravel/framework/contracts/http"

	"goravel/app/services"
	"goravel/app/services/tasks"
)

// RuntimesController lets the administrator install PostgreSQL, MongoDB, Adminer and
// Node.js versions for the accounts to use.
type RuntimesController struct{}

func NewRuntimesController() *RuntimesController { return &RuntimesController{} }

// GET /api/runtimes — component state and Node.js versions (with the installable ones).
func (r *RuntimesController) Index(ctx http.Context) http.Response {
	st := services.GetRuntimeStatus()
	st.NodeVersions = services.ListNodeVersions(true)
	return ctx.Response().Success().Json(http.Json{"status": true, "data": st})
}

// POST /api/runtimes/task — {action, target} → {task_id}
func (r *RuntimesController) Start(ctx http.Context) http.Response {
	var req struct {
		Action string `json:"action"`
		Target string `json:"target"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return ctx.Response().Status(400).Json(http.Json{"status": false, "message": err.Error()})
	}
	id, err := services.StartRuntimeTask(req.Action, req.Target)
	if err != nil {
		return ctx.Response().Status(400).Json(http.Json{"status": false, "message": err.Error()})
	}
	return ctx.Response().Success().Json(http.Json{"status": true, "message": "Started.", "data": http.Json{"task_id": id}})
}

// POST /api/runtimes/node/remove — {major}
func (r *RuntimesController) RemoveNode(ctx http.Context) http.Response {
	var req struct {
		Major string `json:"major"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return ctx.Response().Status(400).Json(http.Json{"status": false, "message": err.Error()})
	}
	if err := services.RemoveNode(req.Major); err != nil {
		return ctx.Response().Status(400).Json(http.Json{"status": false, "message": err.Error()})
	}
	return ctx.Response().Success().Json(http.Json{"status": true, "message": "Node.js " + req.Major + " removed."})
}

// GET /api/runtimes/task?id=
func (r *RuntimesController) Task(ctx http.Context) http.Response {
	t, err := tasks.GetRegistry().Get(ctx.Request().Query("id", ""))
	if err != nil {
		return ctx.Response().Status(404).Json(http.Json{"status": false, "message": err.Error()})
	}
	return ctx.Response().Success().Json(http.Json{"status": true, "data": t})
}
