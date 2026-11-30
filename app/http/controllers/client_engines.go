package controllers

import (
	"fmt"
	"strconv"

	"github.com/goravel/framework/contracts/http"

	"goravel/app/services"
)

type engineReq struct {
	Name     string `json:"name"`
	User     string `json:"user"`
	Password string `json:"password"`
	Database string `json:"database"`
	Access   string `json:"access"`
}

func bindEngine(ctx http.Context) (engineReq, error) {
	var r engineReq
	err := ctx.Request().Bind(&r)
	return r, err
}

// ── PostgreSQL ───────────────────────────────────────────────────────────────

// GET /api/client/postgres
func (c *ClientController) Postgres(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	ov, err := c.clientService.PostgresOverview(username)
	if err != nil {
		return clientFail(ctx, 500, err)
	}
	return clientOK(ctx, "", ov)
}

// POST /api/client/postgres/:op — databases | users | password | grant | revoke | databases/delete | users/delete | adminer
func (c *ClientController) PostgresOp(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	r, err := bindEngine(ctx)
	if err != nil {
		return clientFail(ctx, 400, err)
	}
	s := c.clientService
	var msg string
	var data any
	switch op := ctx.Request().Route("op"); op {
	case "databases":
		var db string
		db, err = s.CreatePostgresDatabase(username, r.Name, r.User, r.Password)
		msg = fmt.Sprintf("Database %s created.", db)
	case "users":
		var u string
		u, err = s.CreatePostgresUser(username, r.Name, r.Password)
		msg = fmt.Sprintf("User %s created.", u)
	case "password":
		err = s.SetPostgresPassword(username, r.User, r.Password)
		msg = "Password changed."
	case "grant":
		err = s.GrantPostgres(username, r.User, r.Database, r.Access)
		msg = fmt.Sprintf("%s can now use %s.", r.User, r.Database)
	case "revoke":
		err = s.RevokePostgres(username, r.User, r.Database)
		msg = "Access removed."
	case "databases-delete":
		err = s.DeletePostgresDatabase(username, r.Database)
		msg = fmt.Sprintf("Database %s deleted.", r.Database)
	case "users-delete":
		err = s.DeletePostgresUser(username, r.User)
		msg = fmt.Sprintf("User %s deleted.", r.User)
	case "adminer":
		var u string
		u, err = s.PostgresAdminerURL(username, r.Database)
		data = http.Json{"url": u}
	default:
		return clientFail(ctx, 404, fmt.Errorf("unknown operation"))
	}
	if err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, msg, data)
}

// ── MongoDB ──────────────────────────────────────────────────────────────────

// GET /api/client/mongo
func (c *ClientController) Mongo(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	ov, err := c.clientService.MongoOverview(username)
	if err != nil {
		return clientFail(ctx, 500, err)
	}
	return clientOK(ctx, "", ov)
}

// POST /api/client/mongo/:op
func (c *ClientController) MongoOp(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	r, err := bindEngine(ctx)
	if err != nil {
		return clientFail(ctx, 400, err)
	}
	s := c.clientService
	var msg string
	switch ctx.Request().Route("op") {
	case "databases":
		var db string
		db, err = s.CreateMongoDatabase(username, r.Name, r.User, r.Password)
		msg = fmt.Sprintf("Database %s created.", db)
	case "users":
		var u string
		u, err = s.CreateMongoUser(username, r.Name, r.Password)
		msg = fmt.Sprintf("User %s created.", u)
	case "password":
		err = s.SetMongoPassword(username, r.User, r.Password)
		msg = "Password changed."
	case "grant":
		err = s.GrantMongo(username, r.User, r.Database, r.Access)
		msg = fmt.Sprintf("%s can now use %s.", r.User, r.Database)
	case "revoke":
		err = s.RevokeMongo(username, r.User, r.Database)
		msg = "Access removed."
	case "databases-delete":
		err = s.DeleteMongoDatabase(username, r.Database)
		msg = fmt.Sprintf("Database %s deleted.", r.Database)
	case "users-delete":
		err = s.DeleteMongoUser(username, r.User)
		msg = fmt.Sprintf("User %s deleted.", r.User)
	default:
		return clientFail(ctx, 404, fmt.Errorf("unknown operation"))
	}
	if err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, msg, nil)
}

// GET /api/client/mongo/collections?db=
func (c *ClientController) MongoCollections(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	list, err := c.clientService.MongoCollections(username, ctx.Request().Query("db", ""))
	if err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "", list)
}

// GET /api/client/mongo/find?db=&coll=&filter=&sort=&skip=&limit=
func (c *ClientController) MongoFind(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	q := ctx.Request()
	skip, _ := strconv.Atoi(q.Query("skip", "0"))
	limit, _ := strconv.Atoi(q.Query("limit", "50"))
	res, err := c.clientService.MongoFind(username, q.Query("db", ""), q.Query("coll", ""), q.Query("filter", ""), q.Query("sort", ""), skip, limit)
	if err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "", res)
}

// POST /api/client/mongo/write — {db, coll, op, id, doc}
func (c *ClientController) MongoWrite(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		DB   string `json:"db"`
		Coll string `json:"coll"`
		Op   string `json:"op"`
		ID   string `json:"id"`
		Doc  string `json:"doc"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	if err := c.clientService.MongoWrite(username, req.DB, req.Coll, req.Op, req.ID, req.Doc); err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "Saved.", nil)
}

// ── Node.js ──────────────────────────────────────────────────────────────────

// GET /api/client/node — apps and the installed Node.js versions.
func (c *ClientController) NodeApps(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	return clientOK(ctx, "", http.Json{"apps": c.clientService.ListNodeApps(username), "versions": services.ListNodeVersions(false)})
}

// POST /api/client/node — NodeAppRequest (create or update)
func (c *ClientController) SaveNodeApp(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req services.NodeAppRequest
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	app, err := c.clientService.SaveNodeApp(username, req)
	if err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, app.Name+" saved and started.", app)
}

// POST /api/client/node/action — {id, action: start|stop|restart|delete|install|ci|run, script}
func (c *ClientController) NodeAppAction(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		ID     string `json:"id"`
		Action string `json:"action"`
		Script string `json:"script"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	switch req.Action {
	case "delete":
		if err := c.clientService.DeleteNodeApp(username, req.ID); err != nil {
			return clientFail(ctx, 400, err)
		}
		return clientOK(ctx, "Application removed; its files are kept.", nil)
	case "install", "ci", "run":
		id, err := c.clientService.StartNodeCommand(username, req.ID, req.Action, req.Script)
		if err != nil {
			return clientFail(ctx, 400, err)
		}
		return clientOK(ctx, "Started.", http.Json{"task_id": id})
	}
	if err := c.clientService.NodeAppAction(username, req.ID, req.Action); err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "Done.", nil)
}

// GET /api/client/node/logs?id=
func (c *ClientController) NodeAppLogs(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	id := ctx.Request().Query("id", "")
	logs, err := c.clientService.NodeAppLogs(username, id)
	if err != nil {
		return clientFail(ctx, 404, err)
	}
	scripts, _ := c.clientService.NodePackageScripts(username, id)
	return clientOK(ctx, "", http.Json{"logs": logs, "scripts": scripts})
}

// ── Redis (one instance per account) ─────────────────────────────────────────

// GET /api/client/redis
func (c *ClientController) Redis(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	st, err := c.clientService.AccountRedis(username)
	if err != nil {
		return clientFail(ctx, 500, err)
	}
	return clientOK(ctx, "", st)
}

// POST /api/client/redis — {action: enable|disable|flush}
func (c *ClientController) RedisAction(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		Action string `json:"action"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	var err error
	msg := ""
	switch req.Action {
	case "enable":
		err, msg = c.clientService.EnableAccountRedis(username), "Redis is running."
	case "disable":
		err, msg = c.clientService.DisableAccountRedis(username), "Redis stopped; its data is kept."
	case "flush":
		err, msg = c.clientService.FlushAccountRedis(username), "Redis emptied."
	default:
		return clientFail(ctx, 400, fmt.Errorf("unknown action"))
	}
	if err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, msg, nil)
}
