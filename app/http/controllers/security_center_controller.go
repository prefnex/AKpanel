package controllers

import (
	"fmt"

	"github.com/goravel/framework/contracts/http"

	"goravel/app/services"
	"goravel/app/services/tasks"
)

// SecurityCenterController: security advisor, firewall and fail2ban, SSH, malware scanning
// and server maintenance (admin only). The work happens in the services.
type SecurityCenterController struct{}

func NewSecurityCenterController() *SecurityCenterController { return &SecurityCenterController{} }

func bindOr400[T any](ctx http.Context, v *T) http.Response {
	if err := ctx.Request().Bind(v); err != nil {
		return secFail(ctx, err)
	}
	return nil
}

func taskStarted(ctx http.Context, id string, err error) http.Response {
	if err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, "Started.", http.Json{"task_id": id})
}

// GET /api/security/advisor
func (c *SecurityCenterController) Advisor(ctx http.Context) http.Response {
	return secOK(ctx, "", services.RunSecurityAdvisor())
}

// POST /api/security/advisor/fix — {id}
func (c *SecurityCenterController) Fix(ctx http.Context) http.Response {
	var req struct {
		ID string `json:"id"`
	}
	if r := bindOr400(ctx, &req); r != nil {
		return r
	}
	if err := services.ApplyAdvisorFix(req.ID); err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, "Fixed.", nil)
}

// GET /api/security/fw
func (c *SecurityCenterController) Firewall(ctx http.Context) http.Response {
	return secOK(ctx, "", services.GetFirewallState())
}

// POST /api/security/fw/:op — enable | disable | rule | delete | block | unblock | fail2ban | fail2ban-install
func (c *SecurityCenterController) FirewallOp(ctx http.Context) http.Response {
	var req struct {
		services.FWRuleRequest
		Nums     []int                `json:"nums"`
		Address  string               `json:"address"`
		Fail2ban services.F2BSettings `json:"fail2ban"`
	}
	if r := bindOr400(ctx, &req); r != nil {
		return r
	}
	var err error
	msg := "Saved."
	switch ctx.Request().Route("op") {
	case "enable":
		err, msg = services.EnableFirewall(), "Firewall on. SSH, web and panel ports are open."
	case "disable":
		err, msg = services.DisableFirewall(), "Firewall off."
	case "rule":
		err, msg = services.AddFirewallRule(req.FWRuleRequest), "Rule added."
	case "delete":
		err, msg = services.DeleteFirewallRules(req.Nums), "Rule removed."
	case "block":
		if services.AddressCovers(req.Address, requestIP(ctx)) {
			err = fmt.Errorf("%s includes your own address (%s): you would lock yourself out", req.Address, requestIP(ctx))
			break
		}
		err, msg = services.BlockAddress(req.Address, req.Comment), req.Address+" blocked."
	case "unblock":
		err, msg = services.UnblockAddress(req.Address), req.Address+" unblocked."
	case "fail2ban":
		err, msg = services.ApplyFail2ban(req.Fail2ban), "Brute-force protection updated."
	case "fail2ban-install":
		err, msg = services.InstallFail2ban(), "fail2ban installed and running."
	default:
		err = fmt.Errorf("unknown operation")
	}
	if err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, msg, nil)
}

// GET /api/security/ssh
func (c *SecurityCenterController) SSH(ctx http.Context) http.Response {
	return secOK(ctx, "", http.Json{"settings": services.GetSSHSettings(), "keys": services.RootAuthorizedKeys()})
}

// POST /api/security/ssh — SSHSettings
func (c *SecurityCenterController) SaveSSH(ctx http.Context) http.Response {
	var s services.SSHSettings
	if r := bindOr400(ctx, &s); r != nil {
		return r
	}
	if err := services.ApplySSHSettings(s); err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, fmt.Sprintf("SSH settings applied; SSH listens on port %d.", s.Port), nil)
}

// POST /api/security/ssh/keys — {keys:[…]}
func (c *SecurityCenterController) SaveSSHKeys(ctx http.Context) http.Response {
	var req struct {
		Keys []string `json:"keys"`
	}
	if r := bindOr400(ctx, &req); r != nil {
		return r
	}
	if err := services.SetRootAuthorizedKeys(req.Keys); err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, "Root SSH keys saved.", nil)
}

// GET /api/security/malware
func (c *SecurityCenterController) Malware(ctx http.Context) http.Response {
	return secOK(ctx, "", http.Json{"report": services.ReadMalwareReport("all"), "config": services.GetMalwareConfig(), "clamav": services.ClamAVInstalled()})
}

// POST /api/security/malware/:op — scan | action | config | clamav
func (c *SecurityCenterController) MalwareOp(ctx http.Context) http.Response {
	var req struct {
		Scope  string                 `json:"scope"`
		ID     string                 `json:"id"`
		Action string                 `json:"action"`
		Config services.MalwareConfig `json:"config"`
	}
	if r := bindOr400(ctx, &req); r != nil {
		return r
	}
	switch ctx.Request().Route("op") {
	case "scan":
		if req.Scope == "" {
			req.Scope = "all"
		}
		id, err := services.StartMalwareScan(req.Scope, "root:malware")
		return taskStarted(ctx, id, err)
	case "action":
		if err := services.MalwareAction("all", req.ID, req.Action); err != nil {
			return secFail(ctx, err)
		}
		return secOK(ctx, "Done.", nil)
	case "config":
		if err := services.SaveMalwareConfig(req.Config); err != nil {
			return secFail(ctx, err)
		}
		return secOK(ctx, "Scan settings saved.", nil)
	case "clamav":
		id, err := services.StartClamAVInstall()
		return taskStarted(ctx, id, err)
	}
	return secFail(ctx, fmt.Errorf("unknown operation"))
}

// GET /api/maintenance?fresh=1
func (c *SecurityCenterController) Maintenance(ctx http.Context) http.Response {
	return secOK(ctx, "", http.Json{
		"updates":  services.GetUpdateSummary(ctx.Request().Query("fresh", "") == "1"),
		"services": services.ListServices(),
		"disks":    services.GetDiskUsage(),
	})
}

// POST /api/maintenance/:op — updates | auto-updates | service | cleanup | reboot
func (c *SecurityCenterController) MaintenanceOp(ctx http.Context) http.Response {
	var req struct {
		Mode     string   `json:"mode"`
		Packages []string `json:"packages"`
		On       bool     `json:"on"`
		Unit     string   `json:"unit"`
		Action   string   `json:"action"`
		Confirm  string   `json:"confirm"`
	}
	if r := bindOr400(ctx, &req); r != nil {
		return r
	}
	switch ctx.Request().Route("op") {
	case "updates":
		id, err := services.StartUpdateTask(req.Mode, req.Packages)
		return taskStarted(ctx, id, err)
	case "auto-updates":
		if err := services.SetAutoSecurityUpdates(req.On); err != nil {
			return secFail(ctx, err)
		}
		return secOK(ctx, "Automatic security updates "+map[bool]string{true: "on.", false: "off."}[req.On], nil)
	case "service":
		if err := services.ServiceAction(req.Unit, req.Action); err != nil {
			return secFail(ctx, err)
		}
		return secOK(ctx, fmt.Sprintf("%s: %s done.", req.Unit, req.Action), nil)
	case "cleanup":
		id, err := services.StartCleanupTask()
		return taskStarted(ctx, id, err)
	case "reboot":
		if req.Confirm != "reboot" {
			return secFail(ctx, fmt.Errorf("confirm the restart"))
		}
		services.RebootServer()
		return secOK(ctx, "The server is restarting.", nil)
	}
	return secFail(ctx, fmt.Errorf("unknown operation"))
}

// GET /api/security/task?id= — any admin background task.
func (c *SecurityCenterController) Task(ctx http.Context) http.Response {
	t, err := tasks.GetRegistry().Get(ctx.Request().Query("id", ""))
	if err != nil {
		return ctx.Response().Status(404).Json(http.Json{"status": false, "message": err.Error()})
	}
	return secOK(ctx, "", t)
}

// ── Client: malware scan of the account's own files ─────────────────────────

// GET /api/client/malware
func (c *ClientController) Malware(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	return clientOK(ctx, "", services.ReadMalwareReport(username))
}

// POST /api/client/malware/:op — scan | action
func (c *ClientController) MalwareOp(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		ID     string `json:"id"`
		Action string `json:"action"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	switch ctx.Request().Route("op") {
	case "scan":
		id, err := services.StartMalwareScan(username, username+":malware")
		if err != nil {
			return clientFail(ctx, 400, err)
		}
		return clientOK(ctx, "Scan started.", http.Json{"task_id": id})
	case "action":
		if err := services.MalwareAction(username, req.ID, req.Action); err != nil {
			return clientFail(ctx, 400, err)
		}
		return clientOK(ctx, "Done.", nil)
	}
	return clientFail(ctx, 404, fmt.Errorf("unknown operation"))
}
