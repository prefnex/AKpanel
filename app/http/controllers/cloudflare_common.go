package controllers

import (
	"fmt"
	"strings"

	"github.com/goravel/framework/contracts/http"

	"goravel/app/services"
)

// Cloudflare actions shared by the root administrator (/api/cloudflare, every domain on
// the server) and hosting accounts (/api/client/cloudflare, their own domains).

type cfRequest struct {
	Token   string            `json:"token"`
	Domain  string            `json:"domain"`
	Proxy   bool              `json:"proxy"`
	On      bool              `json:"on"`
	Record  services.CFRecord `json:"record"`
	ID      string            `json:"id"`
	Setting string            `json:"setting"`
	Value   string            `json:"value"`
	URLs    []string          `json:"urls"`
}

func cfDo(owner, op string, req cfRequest) (string, any, error) {
	cs := services.GetClientService()
	switch op {
	case "connect":
		return "Cloudflare connected.", nil, cs.ConnectCloudflare(owner, req.Token)
	case "disconnect":
		return "Cloudflare disconnected.", nil, cs.DisconnectCloudflare(owner)
	case "add":
		r, err := services.AddDomainToCloudflare(owner, req.Domain, req.Proxy)
		if err != nil {
			return "", r, err
		}
		return fmt.Sprintf("%s is on Cloudflare (%d records copied, SSL %s). Set its nameservers at the registrar to the two shown.", req.Domain, r.Copied, r.SSLMode), r, nil
	case "proxy":
		state := "off: visitors reach the server directly"
		if req.On {
			state = "on: the server's address is hidden behind Cloudflare"
		}
		return "Proxy " + state + ".", nil, services.SetCloudflareProxy(owner, req.Domain, req.On)
	case "record":
		return "Record saved.", nil, cs.SaveCloudflareRecord(owner, req.Domain, req.Record)
	case "record-delete":
		return "Record deleted.", nil, cs.DeleteCloudflareRecord(owner, req.Domain, req.ID)
	case "setting":
		return "Setting changed.", nil, cs.SetCloudflareSetting(owner, req.Domain, req.Setting, req.Value)
	case "purge":
		return "Cache purged.", nil, cs.PurgeCloudflareCache(owner, req.Domain, req.URLs)
	case "push":
		added, skipped, err := cs.PushZoneToCloudflare(owner, req.Domain)
		return fmt.Sprintf("%d record(s) copied, %d already there.", added, skipped), nil, err
	}
	return "", nil, fmt.Errorf("unknown operation")
}

func cfZoneData(owner, d string) (any, error) {
	cs := services.GetClientService()
	recs, err := cs.CloudflareRecords(owner, d)
	if err != nil {
		return nil, err
	}
	settings, _ := cs.CloudflareZoneSettings(owner, d)
	return http.Json{"records": recs, "settings": settings}, nil
}

// ── Client ───────────────────────────────────────────────────────────────────

// POST /api/client/cloudflare/{op} — add | proxy (the other ops keep their own routes)
func (c *ClientController) CloudflareOp(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req cfRequest
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	path := ctx.Request().Origin().URL.Path
	msg, data, err := cfDo(username, path[strings.LastIndex(path, "/")+1:], req)
	if err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, msg, data)
}

// ── Root ─────────────────────────────────────────────────────────────────────

// CloudflareAdminController: Cloudflare for every domain on the server (root).
type CloudflareAdminController struct{}

func NewCloudflareAdminController() *CloudflareAdminController { return &CloudflareAdminController{} }

// GET /api/cloudflare
func (c *CloudflareAdminController) Index(ctx http.Context) http.Response {
	return secOK(ctx, "", services.GetCFOverview(services.CloudflareRootOwner))
}

// GET /api/cloudflare/zone?domain=
func (c *CloudflareAdminController) Zone(ctx http.Context) http.Response {
	data, err := cfZoneData(services.CloudflareRootOwner, ctx.Request().Query("domain", ""))
	if err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, "", data)
}

// POST /api/cloudflare/{op} — connect | disconnect | add | proxy | record | record-delete | setting | purge | push | realip
func (c *CloudflareAdminController) Op(ctx http.Context) http.Response {
	var req cfRequest
	if r := bindOr400(ctx, &req); r != nil {
		return r
	}
	op := ctx.Request().Route("op")
	if op == "realip" {
		if err := services.EnsureCloudflareRealIP(req.On); err != nil {
			return secFail(ctx, err)
		}
		return secOK(ctx, "Real visitor addresses behind Cloudflare: "+map[bool]string{true: "on.", false: "off."}[req.On], nil)
	}
	msg, data, err := cfDo(services.CloudflareRootOwner, op, req)
	if err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, msg, data)
}
