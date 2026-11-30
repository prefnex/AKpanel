package controllers

import (
	"github.com/goravel/framework/contracts/http"

	"goravel/app/services"
)

// clientOK / clientFail are the client portal's response shapes.
func clientOK(ctx http.Context, message string, data any) http.Response {
	body := http.Json{"status": true, "message": message}
	if data != nil {
		body["data"] = data
	}
	return ctx.Response().Success().Json(body)
}

func clientFail(ctx http.Context, code int, err error) http.Response {
	return ctx.Response().Status(code).Json(http.Json{"status": false, "message": err.Error()})
}

// GET /api/client/domains — every domain of the account with SSL and redirect state.
func (c *ClientController) Domains(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	return clientOK(ctx, "", c.clientService.ListClientDomains(username))
}

// POST /api/client/domains — {kind: addon|subdomain|alias, domain, label, parent, target, document_root}
func (c *ClientController) StoreDomain(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		Kind         string `json:"kind"`
		Domain       string `json:"domain"`
		Label        string `json:"label"`
		Parent       string `json:"parent"`
		Target       string `json:"target"`
		DocumentRoot string `json:"document_root"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	var (
		msg string
		err error
	)
	switch req.Kind {
	case "subdomain":
		msg, err = c.clientService.AddSubdomain(username, req.Label, req.Parent, req.DocumentRoot)
	case "alias":
		msg, err = c.clientService.AddAliasDomain(username, req.Domain, req.Target)
	default:
		msg, err = c.clientService.AddAddonDomain(username, req.Domain, req.DocumentRoot)
	}
	if err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, msg, nil)
}

// POST /api/client/domains/delete — {domain, delete_files}
func (c *ClientController) DestroyDomain(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		Domain      string `json:"domain"`
		DeleteFiles bool   `json:"delete_files"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	// Read the row first: once removed, the folder it used can no longer be compared.
	keptShared := req.DeleteFiles && c.clientService.DomainFolderShared(username, req.Domain)
	if err := c.clientService.RemoveClientDomain(username, req.Domain, req.DeleteFiles); err != nil {
		return clientFail(ctx, 400, err)
	}
	if keptShared {
		return clientOK(ctx, req.Domain+" removed. Its folder was kept: another of your sites uses it.", nil)
	}
	return clientOK(ctx, req.Domain+" removed.", nil)
}

// GET /api/client/domains/redirects?domain=
func (c *ClientController) DomainRedirects(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	d := ctx.Request().Query("domain", "")
	for _, cd := range c.clientService.ListClientDomains(username) {
		if cd.Domain == d {
			return clientOK(ctx, "", services.GetSiteExtras(d))
		}
	}
	return ctx.Response().Status(404).Json(http.Json{"status": false, "message": "unknown domain"})
}

// POST /api/client/domains/redirects — {domain, force_https, redirects:[…]}
func (c *ClientController) SaveDomainRedirects(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		Domain     string                  `json:"domain"`
		ForceHTTPS bool                    `json:"force_https"`
		Redirects  []services.SiteRedirect `json:"redirects"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	if err := c.clientService.SetSiteRedirects(username, req.Domain, req.ForceHTTPS, req.Redirects); err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "Redirects saved for "+req.Domain+".", nil)
}

// POST /api/client/ssl/issue — {domain}
func (c *ClientController) IssueDomainSSL(ctx http.Context) http.Response {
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
	if err := c.clientService.IssueClientCertificate(username, req.Domain); err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "Certificate requested for "+req.Domain+". This usually takes under two minutes.", nil)
}

// POST /api/client/ssl/install — {domain, certificate, private_key, ca_bundle}
func (c *ClientController) InstallDomainSSL(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		Domain      string `json:"domain"`
		Certificate string `json:"certificate"`
		PrivateKey  string `json:"private_key"`
		CABundle    string `json:"ca_bundle"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	if err := c.clientService.InstallClientCertificate(username, req.Domain, req.Certificate, req.PrivateKey, req.CABundle); err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "Certificate installed for "+req.Domain+".", nil)
}

// GET /api/client/ssl/certificate?domain=
func (c *ClientController) DomainCertificate(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	pem, err := c.clientService.ClientCertificatePEM(username, ctx.Request().Query("domain", ""))
	if err != nil {
		return clientFail(ctx, 404, err)
	}
	return clientOK(ctx, "", http.Json{"certificate": pem})
}
