package controllers

import (
	"strings"

	goravelhttp "github.com/goravel/framework/contracts/http"

	"goravel/app/services"
)

type AuthController struct {
	authService *services.AuthService
}

func NewAuthController() *AuthController {
	return &AuthController{
		authService: services.NewAuthService(),
	}
}

type LoginRequest struct {
	Username string `json:"username" form:"username"`
	Password string `json:"password" form:"password"`
	OTP      string `json:"otp" form:"otp"`
}

type ChangePasswordRequest struct {
	OldPassword string `json:"old_password" form:"old_password"`
	NewPassword string `json:"new_password" form:"new_password"`
}

// Login handles root authentication
func (c *AuthController) Login(ctx goravelhttp.Context) goravelhttp.Response {
	var req LoginRequest
	if err := ctx.Request().Bind(&req); err != nil {
		return ctx.Response().Status(400).Json(goravelhttp.Json{
			"status":  false,
			"message": "Invalid request payload",
		})
	}

	limiter := services.GetLoginLimiter()
	ip := requestIP(ctx)
	if ok, wait := limiter.Allowed("admin", ip, req.Username); !ok {
		services.NotifyLoginBlocked("admin", ip, req.Username, wait)
		return tooManyAttempts(ctx, wait)
	}

	ua := ctx.Request().Header("User-Agent", "")
	if !c.authService.CheckRootPassword(req.Username, req.Password) {
		limiter.Fail("admin", ip, req.Username)
		services.RecordLogin(services.LoginEvent{Scope: "admin", User: req.Username, IP: ip, UserAgent: ua, Reason: "wrong password"})
		return ctx.Response().Status(401).Json(goravelhttp.Json{
			"status":  false,
			"message": "Invalid root credentials",
		})
	}
	if services.TOTPEnabled("root") {
		if strings.TrimSpace(req.OTP) == "" {
			return ctx.Response().Status(401).Json(goravelhttp.Json{"status": false, "two_factor_required": true, "message": "Enter the code from your authenticator app"})
		}
		if !services.VerifySecondFactor("root", req.OTP) {
			limiter.Fail("admin", ip, req.Username)
			services.RecordLogin(services.LoginEvent{Scope: "admin", User: "root", IP: ip, UserAgent: ua, Reason: "wrong two-factor code"})
			return ctx.Response().Status(401).Json(goravelhttp.Json{"status": false, "two_factor_required": true, "message": "The code is not valid"})
		}
	}
	limiter.Success("admin", ip, req.Username)
	token, ttl, err := c.authService.IssueSession("root", "root_admin", services.TokenScopeAdmin, ip, ua)
	if err != nil {
		return ctx.Response().Status(500).Json(goravelhttp.Json{"status": false, "message": "Failed to create a session"})
	}
	services.RecordLogin(services.LoginEvent{Scope: "admin", User: "root", IP: ip, UserAgent: ua, OK: true})
	services.NotifyRootLogin(ip, ua, services.TOTPEnabled("root"))

	setSessionCookie(ctx, "ak_session", token, ttl)

	return ctx.Response().Status(200).Json(goravelhttp.Json{
		"status": true,
		"token":  token,
		"user": map[string]any{
			"username": "root",
			"role":     "root_admin",
		},
		"message": "Root login successful",
	})
}

// Logout revokes the current token and clears the session cookie
func (c *AuthController) Logout(ctx goravelhttp.Context) goravelhttp.Response {
	if token := c.extractToken(ctx); token != "" {
		c.authService.Revoke(token)
	}
	setSessionCookie(ctx, "ak_session", "", 0)

	return ctx.Response().Status(200).Json(goravelhttp.Json{
		"status":  true,
		"message": "Logged out successfully",
	})
}

// Me returns current authenticated root details
func (c *AuthController) Me(ctx goravelhttp.Context) goravelhttp.Response {
	token := c.extractToken(ctx)
	claims, valid := c.authService.ValidateToken(token)
	if !valid {
		return ctx.Response().Status(401).Json(goravelhttp.Json{
			"status":  false,
			"message": "Unauthorized. Invalid or expired token.",
		})
	}

	return ctx.Response().Status(200).Json(goravelhttp.Json{
		"status": true,
		"user": map[string]any{
			"username": claims["username"],
			"role":     claims["role"],
		},
	})
}

// ChangePassword allows updating root password
func (c *AuthController) ChangePassword(ctx goravelhttp.Context) goravelhttp.Response {
	token := c.extractToken(ctx)
	if _, valid := c.authService.ValidateToken(token); !valid {
		return ctx.Response().Status(401).Json(goravelhttp.Json{
			"status":  false,
			"message": "Unauthorized",
		})
	}

	var req ChangePasswordRequest
	if err := ctx.Request().Bind(&req); err != nil {
		return ctx.Response().Status(400).Json(goravelhttp.Json{
			"status":  false,
			"message": "Invalid request payload",
		})
	}

	if err := c.authService.ChangePassword(req.OldPassword, req.NewPassword); err != nil {
		return ctx.Response().Status(400).Json(goravelhttp.Json{
			"status":  false,
			"message": err.Error(),
		})
	}

	// All existing sessions were invalidated; hand this browser a fresh one.
	if token, ttl, err := c.authService.IssueSession("root", "root_admin", services.TokenScopeAdmin, requestIP(ctx), ctx.Request().Header("User-Agent", "")); err == nil {
		setSessionCookie(ctx, "ak_session", token, ttl)
		return ctx.Response().Status(200).Json(goravelhttp.Json{
			"status":  true,
			"token":   token,
			"message": "Root password changed successfully",
		})
	}

	return ctx.Response().Status(200).Json(goravelhttp.Json{
		"status":  true,
		"message": "Root password changed successfully",
	})
}

func (c *AuthController) extractToken(ctx goravelhttp.Context) string {
	authHeader := ctx.Request().Header("Authorization", "")
	if strings.HasPrefix(authHeader, "Bearer ") {
		return strings.TrimPrefix(authHeader, "Bearer ")
	}
	return ctx.Request().Cookie("ak_session")
}
