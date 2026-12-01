package controllers

import (
	"fmt"

	"github.com/goravel/framework/contracts/http"

	"goravel/app/services"
)

// MailGuardController: outgoing mail protection, blacklists, the queue and per-domain mail
// authentication (admin). The client side is at the bottom.
type MailGuardController struct{}

func NewMailGuardController() *MailGuardController { return &MailGuardController{} }

// GET /api/mail-guard
func (c *MailGuardController) Index(ctx http.Context) http.Response {
	return secOK(ctx, "", services.GetMailGuardOverview())
}

// POST /api/mail-guard/settings — MailGuardSettings
func (c *MailGuardController) SaveSettings(ctx http.Context) http.Response {
	var s services.MailGuardSettings
	if r := bindOr400(ctx, &s); r != nil {
		return r
	}
	if err := services.SaveMailGuardSettings(s); err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, "Outgoing mail rules saved and applied.", nil)
}

// POST /api/mail-guard/account — {account, suspend, reason}
func (c *MailGuardController) Account(ctx http.Context) http.Response {
	var req struct {
		Account string `json:"account"`
		Suspend bool   `json:"suspend"`
		Reason  string `json:"reason"`
	}
	if r := bindOr400(ctx, &req); r != nil {
		return r
	}
	if err := services.SetAccountMailSuspended(req.Account, req.Suspend, req.Reason); err != nil {
		return secFail(ctx, err)
	}
	if req.Suspend {
		return secOK(ctx, "Outgoing mail of "+req.Account+" suspended.", nil)
	}
	return secOK(ctx, "Outgoing mail of "+req.Account+" resumed.", nil)
}

// POST /api/mail-guard/blacklist — check now
func (c *MailGuardController) CheckBlacklist(ctx http.Context) http.Response {
	r := services.CheckBlacklists()
	msg := "Not listed anywhere."
	if r.Listed > 0 {
		msg = fmt.Sprintf("Listed on %d blacklist(s).", r.Listed)
	}
	return secOK(ctx, msg, r)
}

// GET /api/mail-guard/queue
func (c *MailGuardController) Queue(ctx http.Context) http.Response {
	return secOK(ctx, "", services.GetMailQueueSummary(""))
}

// POST /api/mail-guard/queue/delete — {sender}
func (c *MailGuardController) DeleteQueued(ctx http.Context) http.Response {
	var req struct {
		Sender string `json:"sender"`
	}
	if r := bindOr400(ctx, &req); r != nil {
		return r
	}
	n, err := services.DeleteQueuedFrom(req.Sender)
	if err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, fmt.Sprintf("%d queued message(s) deleted.", n), nil)
}

// GET /api/mail-guard/domains
func (c *MailGuardController) Domains(ctx http.Context) http.Response {
	return secOK(ctx, "", services.MailAuthDomains(""))
}

// GET /api/mail-guard/domain?domain=
func (c *MailGuardController) Domain(ctx http.Context) http.Response {
	return secOK(ctx, "", services.GetMailDomainAuth(ctx.Request().Query("domain", "")))
}

type domainAuthRequest struct {
	Domain   string `json:"domain"`
	Policy   string `json:"policy"`
	Mode     string `json:"mode"`
	ReportTo string `json:"report_to"`
}

// POST /api/mail-guard/dmarc — {domain, policy, report_to}
func (c *MailGuardController) DMARC(ctx http.Context) http.Response {
	var req domainAuthRequest
	if r := bindOr400(ctx, &req); r != nil {
		return r
	}
	if err := services.SetDMARCPolicy(req.Domain, req.Policy, req.ReportTo); err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, "DMARC policy of "+req.Domain+" is now "+req.Policy+".", nil)
}

// POST /api/mail-guard/mta-sts — {domain, mode, report_to}
func (c *MailGuardController) MTASTS(ctx http.Context) http.Response {
	var req domainAuthRequest
	if r := bindOr400(ctx, &req); r != nil {
		return r
	}
	if err := services.SetMTASTS(req.Domain, req.Mode, req.ReportTo); err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, "MTA-STS of "+req.Domain+" set to "+req.Mode+". The certificate for mta-sts."+req.Domain+" is being requested.", nil)
}

// ── Client ───────────────────────────────────────────────────────────────────

// GET /api/client/mail/sending
func (c *ClientController) MailSending(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	st, err := services.GetClientMailSending(username)
	if err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "", http.Json{"sending": st, "domains": services.MailAuthDomains(username), "queue": services.GetMailQueueSummary(username)})
}

func (c *ClientController) ownMailDomain(ctx http.Context, d string) (string, http.Response) {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return "", errResp
	}
	for _, x := range services.MailAuthDomains(username) {
		if x == d {
			return username, nil
		}
	}
	return "", clientFail(ctx, 403, fmt.Errorf("%s is not a mail domain of this account", d))
}

// GET /api/client/mail/auth?domain=
func (c *ClientController) MailDomainAuth(ctx http.Context) http.Response {
	d := ctx.Request().Query("domain", "")
	if _, errResp := c.ownMailDomain(ctx, d); errResp != nil {
		return errResp
	}
	return clientOK(ctx, "", services.GetMailDomainAuth(d))
}

// POST /api/client/mail/dmarc — {domain, policy, report_to}
func (c *ClientController) MailDMARC(ctx http.Context) http.Response {
	var req domainAuthRequest
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	if _, errResp := c.ownMailDomain(ctx, req.Domain); errResp != nil {
		return errResp
	}
	if err := services.SetDMARCPolicy(req.Domain, req.Policy, req.ReportTo); err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "DMARC policy of "+req.Domain+" is now "+req.Policy+".", nil)
}

// POST /api/client/mail/mta-sts — {domain, mode, report_to}
func (c *ClientController) MailMTASTS(ctx http.Context) http.Response {
	var req domainAuthRequest
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	if _, errResp := c.ownMailDomain(ctx, req.Domain); errResp != nil {
		return errResp
	}
	if err := services.SetMTASTS(req.Domain, req.Mode, req.ReportTo); err != nil {
		return clientFail(ctx, 400, err)
	}
	return clientOK(ctx, "MTA-STS of "+req.Domain+" set to "+req.Mode+".", nil)
}
