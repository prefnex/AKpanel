package controllers

import (
	"context"
	"time"

	"github.com/goravel/framework/contracts/http"

	"goravel/app/services/cwpimport"
)

// CWPImportController moves accounts from a CWP server or backup to this server (root only).
type CWPImportController struct{}

func NewCWPImportController() *CWPImportController { return &CWPImportController{} }

func (c *CWPImportController) Overview(ctx http.Context) http.Response {
	return backupOK(ctx, http.Json{"data": cwpimport.GetOverview()})
}

// Scan connects to the CWP server and lists its accounts.
func (c *CWPImportController) Scan(ctx http.Context) http.Response {
	var req cwpimport.Conn
	if err := bindJSON(ctx, &req); err != nil {
		return backupFail(ctx, 400, err)
	}
	t, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	res, err := cwpimport.ScanServer(t, req)
	if err != nil {
		return backupFail(ctx, 422, err)
	}
	return backupOK(ctx, http.Json{"data": res})
}

func (c *CWPImportController) Start(ctx http.Context) http.Response {
	var req struct {
		cwpimport.Conn
		Usernames []string `json:"usernames"`
		PackageID string   `json:"package_id"`
	}
	if err := bindJSON(ctx, &req); err != nil {
		return backupFail(ctx, 400, err)
	}
	if err := cwpimport.StartLive(req.Conn, req.Usernames, req.PackageID); err != nil {
		return backupFail(ctx, 422, err)
	}
	return backupOK(ctx, http.Json{"message": "Import started"})
}

// Inspect looks inside a backup that is on this server.
func (c *CWPImportController) Inspect(ctx http.Context) http.Response {
	var req struct {
		Path string `json:"path"`
	}
	if err := bindJSON(ctx, &req); err != nil {
		return backupFail(ctx, 400, err)
	}
	b, err := cwpimport.Inspect(context.Background(), req.Path, 20*time.Second)
	if err != nil {
		return backupFail(ctx, 422, err)
	}
	return backupOK(ctx, http.Json{"data": b})
}

func (c *CWPImportController) StartFile(ctx http.Context) http.Response {
	var req cwpimport.FileRequest
	if err := bindJSON(ctx, &req); err != nil {
		return backupFail(ctx, 400, err)
	}
	if err := cwpimport.StartFile(req); err != nil {
		return backupFail(ctx, 422, err)
	}
	return backupOK(ctx, http.Json{"message": "Import started"})
}

func (c *CWPImportController) Cancel(ctx http.Context) http.Response {
	cwpimport.Cancel()
	return backupOK(ctx, http.Json{"message": "Stopping the import"})
}
