package controllers

import (
	"fmt"
	"os"

	"github.com/goravel/framework/contracts/http"

	"goravel/app/services"
)

// PanelSecurityController: the administrator's panel access settings, sessions, login
// history and root two-factor sign-in.
type PanelSecurityController struct {
	auth *services.AuthService
}

func NewPanelSecurityController() *PanelSecurityController {
	return &PanelSecurityController{auth: services.NewAuthService()}
}

func secOK(ctx http.Context, msg string, data any) http.Response {
	body := http.Json{"status": true, "message": msg}
	if data != nil {
		body["data"] = data
	}
	return ctx.Response().Success().Json(body)
}

func secFail(ctx http.Context, err error) http.Response {
	return ctx.Response().Status(400).Json(http.Json{"status": false, "message": err.Error()})
}

func (c *PanelSecurityController) currentJTI(ctx http.Context) string {
	tok, _ := bearerOrCookieToken(ctx, "ak_session")
	return c.auth.TokenJTI(tok)
}

// GET /api/security/panel
func (c *PanelSecurityController) Index(ctx http.Context) http.Response {
	return secOK(ctx, "", http.Json{
		"settings":      services.GetSecuritySettings(),
		"your_ip":       requestIP(ctx),
		"two_factor":    services.TOTPEnabled("root"),
		"recovery_left": services.TOTPRecoveryLeft("root"),
		"sessions":      services.ListSessions(services.TokenScopeAdmin, ""),
		"current":       c.currentJTI(ctx),
		"history":       services.LoginHistory("", "", 200),
	})
}

// POST /api/security/panel — SecuritySettings
func (c *PanelSecurityController) Save(ctx http.Context) http.Response {
	var s services.SecuritySettings
	if err := ctx.Request().Bind(&s); err != nil {
		return secFail(ctx, err)
	}
	s.Require2FAForRoot = false
	if err := services.SaveSecuritySettings(s, requestIP(ctx)); err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, "Panel access settings saved.", nil)
}

// POST /api/security/sessions/revoke — {id} or {others: true}
func (c *PanelSecurityController) Revoke(ctx http.Context) http.Response {
	var req struct {
		ID     string `json:"id"`
		Others bool   `json:"others"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return secFail(ctx, err)
	}
	keep := ""
	if req.Others {
		req.ID, keep = "", c.currentJTI(ctx)
	} else if req.ID == "" {
		return secFail(ctx, fmt.Errorf("choose a session"))
	}
	n := services.RevokeSessions(services.TokenScopeAdmin, "", req.ID, keep)
	return secOK(ctx, fmt.Sprintf("%d session(s) signed out.", n), nil)
}

// POST /api/security/2fa/begin → {secret, uri}
func (c *PanelSecurityController) Begin2FA(ctx http.Context) http.Response {
	secret, uri, err := services.BeginTOTP("root", "AKpanel "+serverLabel())
	if err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, "", http.Json{"secret": secret, "uri": uri})
}

// POST /api/security/2fa/confirm — {code} → {recovery_codes}
func (c *PanelSecurityController) Confirm2FA(ctx http.Context) http.Response {
	var req struct {
		Code string `json:"code"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return secFail(ctx, err)
	}
	codes, err := services.ConfirmTOTP("root", req.Code)
	if err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, "Two-factor sign-in is on.", http.Json{"recovery_codes": codes})
}

// POST /api/security/2fa/disable — {code}
func (c *PanelSecurityController) Disable2FA(ctx http.Context) http.Response {
	var req struct {
		Code string `json:"code"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return secFail(ctx, err)
	}
	if err := services.DisableTOTP("root", req.Code); err != nil {
		return secFail(ctx, err)
	}
	return secOK(ctx, "Two-factor sign-in is off.", nil)
}

func serverLabel() string {
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return "server"
}

// ── Client account security ──────────────────────────────────────────────────

// GET /api/client/security
func (c *ClientController) Security(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	tok, _ := bearerOrCookieToken(ctx, "ak_client_token")
	return clientOK(ctx, "", http.Json{
		"your_ip":       requestIP(ctx),
		"allowlist":     services.ClientAllowlist(username),
		"two_factor":    services.TOTPEnabled(username),
		"recovery_left": services.TOTPRecoveryLeft(username),
		"sessions":      services.ListSessions(services.TokenScopeClient, username),
		"current":       services.NewAuthService().TokenJTI(tok),
		"history":       services.LoginHistory(services.TokenScopeClient, username, 100),
	})
}

// POST /api/client/security/:op — allowlist | revoke | 2fa-begin | 2fa-confirm | 2fa-disable
func (c *ClientController) SecurityOp(ctx http.Context) http.Response {
	username, errResp := c.requireUsername(ctx)
	if errResp != nil {
		return errResp
	}
	var req struct {
		Allowlist []string `json:"allowlist"`
		ID        string   `json:"id"`
		Others    bool     `json:"others"`
		Code      string   `json:"code"`
	}
	if err := ctx.Request().Bind(&req); err != nil {
		return clientFail(ctx, 400, err)
	}
	switch ctx.Request().Route("op") {
	case "allowlist":
		if err := services.SetClientAllowlist(username, req.Allowlist, requestIP(ctx)); err != nil {
			return clientFail(ctx, 400, err)
		}
		return clientOK(ctx, "Allowed addresses saved.", nil)
	case "revoke":
		keep := ""
		if req.Others {
			tok, _ := bearerOrCookieToken(ctx, "ak_client_token")
			req.ID, keep = "", services.NewAuthService().TokenJTI(tok)
		} else if req.ID == "" {
			return clientFail(ctx, 400, fmt.Errorf("choose a session"))
		}
		n := services.RevokeSessions(services.TokenScopeClient, username, req.ID, keep)
		return clientOK(ctx, fmt.Sprintf("%d session(s) signed out.", n), nil)
	case "2fa-begin":
		secret, uri, err := services.BeginTOTP(username, "AKpanel "+serverLabel())
		if err != nil {
			return clientFail(ctx, 400, err)
		}
		return clientOK(ctx, "", http.Json{"secret": secret, "uri": uri})
	case "2fa-confirm":
		codes, err := services.ConfirmTOTP(username, req.Code)
		if err != nil {
			return clientFail(ctx, 400, err)
		}
		return clientOK(ctx, "Two-factor sign-in is on.", http.Json{"recovery_codes": codes})
	case "2fa-disable":
		if err := services.DisableTOTP(username, req.Code); err != nil {
			return clientFail(ctx, 400, err)
		}
		return clientOK(ctx, "Two-factor sign-in is off.", nil)
	}
	return clientFail(ctx, 404, fmt.Errorf("unknown operation"))
}

// bearerOrCookieToken reads the session token from the Authorization header or cookie.
func bearerOrCookieToken(ctx http.Context, cookie string) (string, bool) {
	if h := ctx.Request().Header("Authorization", ""); len(h) > 7 && h[:7] == "Bearer " {
		return h[7:], false
	}
	if v := ctx.Request().Cookie(cookie); v != "" {
		return v, true
	}
	return "", false
}
