package controllers

import (
	"encoding/json"
	"io"
	"mime"
	"strings"

	"github.com/goravel/framework/contracts/http"

	"goravel/app/services"
)

// BackupsController is root's backup management (destinations, jobs, runs, archives).
type BackupsController struct{}

func NewBackupsController() *BackupsController { return &BackupsController{} }

func backupOK(ctx http.Context, payload http.Json) http.Response {
	payload["status"] = "success"
	return ctx.Response().Success().Json(payload)
}

func backupFail(ctx http.Context, code int, err error) http.Response {
	return ctx.Response().Status(code).Json(http.Json{"status": "error", "message": err.Error()})
}

// bindJSON decodes the raw body (nested objects survive, unlike form-style Input()).
func bindJSON(ctx http.Context, v any) error {
	body, err := io.ReadAll(io.LimitReader(ctx.Request().Origin().Body, 1<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(body, v)
}

func (b *BackupsController) Overview(ctx http.Context) http.Response {
	return backupOK(ctx, http.Json{
		"data": services.GetBackupOverview(),
		"runs": services.ListBackupRuns("", "", 15),
	})
}

func (b *BackupsController) Destinations(ctx http.Context) http.Response {
	return backupOK(ctx, http.Json{"data": services.ListBackupDestinations()})
}

func (b *BackupsController) SaveDestination(ctx http.Context) http.Response {
	var req struct {
		services.BackupDestination
		Secret string `json:"secret"`
	}
	if err := bindJSON(ctx, &req); err != nil {
		return backupFail(ctx, 400, err)
	}
	d, err := services.SaveBackupDestination(req.BackupDestination, req.Secret)
	if err != nil {
		return backupFail(ctx, 422, err)
	}
	return backupOK(ctx, http.Json{"data": d, "message": "Destination saved"})
}

func (b *BackupsController) DeleteDestination(ctx http.Context) http.Response {
	if err := services.DeleteBackupDestination(ctx.Request().Input("id")); err != nil {
		return backupFail(ctx, 422, err)
	}
	return backupOK(ctx, http.Json{"message": "Destination removed"})
}

func (b *BackupsController) TestDestination(ctx http.Context) http.Response {
	if err := services.TestBackupDestination(ctx.Request().Input("id")); err != nil {
		return backupFail(ctx, 422, err)
	}
	return backupOK(ctx, http.Json{"message": "Connection works: a test file was written and removed"})
}

func (b *BackupsController) Jobs(ctx http.Context) http.Response {
	return backupOK(ctx, http.Json{"data": services.ListBackupJobs("")})
}

func (b *BackupsController) SaveJob(ctx http.Context) http.Response {
	var job services.BackupJob
	if err := bindJSON(ctx, &job); err != nil {
		return backupFail(ctx, 400, err)
	}
	saved, err := services.SaveBackupJob(job, "root")
	if err != nil {
		return backupFail(ctx, 422, err)
	}
	return backupOK(ctx, http.Json{"data": saved, "message": "Backup job saved"})
}

func (b *BackupsController) DeleteJob(ctx http.Context) http.Response {
	if err := services.DeleteBackupJob(ctx.Request().Input("id"), "root"); err != nil {
		return backupFail(ctx, 422, err)
	}
	return backupOK(ctx, http.Json{"message": "Backup job deleted (its archives are kept)"})
}

func (b *BackupsController) RunJob(ctx http.Context) http.Response {
	id, err := services.StartBackupJob(ctx.Request().Input("id"), "manual", "")
	if err != nil {
		return backupFail(ctx, 422, err)
	}
	return backupOK(ctx, http.Json{"run_id": id, "message": "Backup queued"})
}

func (b *BackupsController) Runs(ctx http.Context) http.Response {
	return backupOK(ctx, http.Json{"data": services.ListBackupRuns("", ctx.Request().Query("account", ""), 100)})
}

func (b *BackupsController) Run(ctx http.Context) http.Response {
	r := services.GetBackupRun(ctx.Request().Query("id", ""))
	if r == nil {
		return backupFail(ctx, 404, errNotFound("run"))
	}
	return backupOK(ctx, http.Json{"data": r})
}

func (b *BackupsController) Archives(ctx http.Context) http.Response {
	return backupOK(ctx, http.Json{"data": services.ListBackupArchives(ctx.Request().Query("account", ""))})
}

func (b *BackupsController) DeleteArchive(ctx http.Context) http.Response {
	if err := services.DeleteBackupArchive(ctx.Request().Input("id"), ""); err != nil {
		return backupFail(ctx, 422, err)
	}
	return backupOK(ctx, http.Json{"message": "Archive deleted"})
}

func (b *BackupsController) Restore(ctx http.Context) http.Response {
	var req services.BackupRestoreRequest
	if err := bindJSON(ctx, &req); err != nil {
		return backupFail(ctx, 400, err)
	}
	id, err := services.StartBackupRestore(req, "")
	if err != nil {
		return backupFail(ctx, 422, err)
	}
	return backupOK(ctx, http.Json{"run_id": id, "message": "Restore queued"})
}

func (b *BackupsController) Download(ctx http.Context) http.Response {
	return downloadArchive(ctx, ctx.Request().Query("id", ""), "")
}

// downloadArchive streams an archive; by "" = root, else the account must own it.
func downloadArchive(ctx http.Context, id, by string) http.Response {
	a := services.GetBackupArchive(id)
	if a == nil || (by != "" && a.Account != by) {
		return backupFail(ctx, 404, errNotFound("archive"))
	}
	rc, err := services.OpenBackupArchive(a)
	if err != nil {
		return backupFail(ctx, 502, err)
	}
	ctx.Response().Header("Content-Type", "application/zstd")
	ctx.Response().Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": a.Name}))
	ctx.Response().Header("X-Content-Type-Options", "nosniff")
	return ctx.Response().Stream(200, func(w http.StreamWriter) error {
		defer rc.Close()
		_, err := io.Copy(w, rc)
		return err
	})
}

type notFoundErr string

func (e notFoundErr) Error() string { return strings.TrimSpace(string(e)) + " not found" }
func errNotFound(what string) error  { return notFoundErr(what) }
