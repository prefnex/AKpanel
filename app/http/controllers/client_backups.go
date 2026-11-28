package controllers

import (
	"fmt"

	"github.com/goravel/framework/contracts/http"

	"goravel/app/services"
)

// Client backups: what the hosting package allows (see services.BackupPermissions).

func (c *ClientController) backupUser(ctx http.Context) (string, services.BackupPermissions, http.Response) {
	username, fail := c.requireUsername(ctx)
	if fail != nil {
		return "", services.BackupPermissions{}, fail
	}
	return username, services.BackupPermissionsFor(username), nil
}

func clientBackupDenied(ctx http.Context, what string) http.Response {
	return ctx.Response().Status(403).Json(http.Json{"status": false, "message": "Your hosting plan does not include " + what + "."})
}

// GET /api/client/backups
func (c *ClientController) Backups(ctx http.Context) http.Response {
	username, perm, fail := c.backupUser(ctx)
	if fail != nil {
		return fail
	}
	out := http.Json{"status": true, "permissions": perm}
	if !perm.Access {
		return ctx.Response().Success().Json(out)
	}
	// destinations: where the account may store its own backups. labels: names for every
	// destination its archives sit on (no addresses or credentials), for display only.
	var dests, labels []http.Json
	for _, d := range services.ListBackupDestinations() {
		labels = append(labels, http.Json{"id": d.ID, "name": d.Name, "type": d.Type})
		if d.Enabled && d.AllowUsers {
			dests = append(dests, http.Json{"id": d.ID, "name": d.Name, "type": d.Type})
		}
	}
	out["destination_labels"] = labels
	out["archives"] = services.ListBackupArchives(username)
	out["runs"] = services.ListBackupRuns("", username, 20)
	out["jobs"] = services.ListBackupJobs(username)
	out["destinations"] = dests
	out["databases"] = services.AccountDatabases(username)
	return ctx.Response().Success().Json(out)
}

// POST /api/client/backups/jobs
func (c *ClientController) SaveBackupJob(ctx http.Context) http.Response {
	username, perm, fail := c.backupUser(ctx)
	if fail != nil {
		return fail
	}
	if !perm.SelfJobs {
		return clientBackupDenied(ctx, "your own backup jobs")
	}
	var job services.BackupJob
	if err := bindJSON(ctx, &job); err != nil {
		return ctx.Response().Status(400).Json(http.Json{"status": false, "message": err.Error()})
	}
	saved, err := services.SaveBackupJob(job, username)
	if err != nil {
		return ctx.Response().Status(422).Json(http.Json{"status": false, "message": err.Error()})
	}
	return ctx.Response().Success().Json(http.Json{"status": true, "data": saved, "message": "Backup job saved."})
}

// POST /api/client/backups/jobs/delete
func (c *ClientController) DeleteBackupJob(ctx http.Context) http.Response {
	username, _, fail := c.backupUser(ctx)
	if fail != nil {
		return fail
	}
	if err := services.DeleteBackupJob(ctx.Request().Input("id"), username); err != nil {
		return ctx.Response().Status(422).Json(http.Json{"status": false, "message": err.Error()})
	}
	return ctx.Response().Success().Json(http.Json{"status": true, "message": "Backup job deleted."})
}

// POST /api/client/backups/jobs/run
func (c *ClientController) RunBackupJob(ctx http.Context) http.Response {
	username, _, fail := c.backupUser(ctx)
	if fail != nil {
		return fail
	}
	id, err := services.StartBackupJob(ctx.Request().Input("id"), "manual", username)
	if err != nil {
		return ctx.Response().Status(422).Json(http.Json{"status": false, "message": err.Error()})
	}
	return ctx.Response().Success().Json(http.Json{"status": true, "run_id": id, "message": "Backup started."})
}

// POST /api/client/backups/generate — one-off full backup to the first destination open
// to accounts (kept as a "Quick backup" job so it shows up with retention like any other).
func (c *ClientController) GenerateBackup(ctx http.Context) http.Response {
	username, perm, fail := c.backupUser(ctx)
	if fail != nil {
		return fail
	}
	if !perm.SelfJobs {
		return clientBackupDenied(ctx, "your own backups")
	}
	var jobID string
	for _, j := range services.ListBackupJobs(username) {
		if j.Name == "Quick backup" {
			jobID = j.ID
		}
	}
	if jobID == "" {
		var dest string
		for _, d := range services.ListBackupDestinations() {
			if d.Enabled && d.AllowUsers {
				dest = d.ID
				break
			}
		}
		if dest == "" {
			return ctx.Response().Status(422).Json(http.Json{"status": false, "message": "No backup storage is open to accounts yet. Ask your host."})
		}
		job, err := services.SaveBackupJob(services.BackupJob{
			Name: "Quick backup", Enabled: true, Destinations: []string{dest}, Retention: 3, Compression: "fast",
			Schedule: services.BackupSchedule{Frequency: "manual"},
			Contents: services.BackupContents{Files: true, Databases: true, Email: true, Config: true, SkipCaches: true},
		}, username)
		if err != nil {
			return ctx.Response().Status(422).Json(http.Json{"status": false, "message": err.Error()})
		}
		jobID = job.ID
	}
	id, err := services.StartBackupJob(jobID, "manual", username)
	if err != nil {
		return ctx.Response().Status(422).Json(http.Json{"status": false, "message": err.Error()})
	}
	return ctx.Response().Success().Json(http.Json{"status": true, "run_id": id, "message": "Backup started."})
}

// GET /api/client/backups/run?id=
func (c *ClientController) BackupRun(ctx http.Context) http.Response {
	username, perm, fail := c.backupUser(ctx)
	if fail != nil {
		return fail
	}
	r := services.GetBackupRun(ctx.Request().Query("id", ""))
	if r == nil || !perm.Access || !(r.Owner == username || containsString(r.Accounts, username)) {
		return ctx.Response().Status(404).Json(http.Json{"status": false, "message": "Run not found."})
	}
	return ctx.Response().Success().Json(http.Json{"status": true, "data": r})
}

// POST /api/client/backups/restore
func (c *ClientController) RestoreBackup(ctx http.Context) http.Response {
	username, perm, fail := c.backupUser(ctx)
	if fail != nil {
		return fail
	}
	if !perm.Access {
		return clientBackupDenied(ctx, "backup restores")
	}
	var req services.BackupRestoreRequest
	if err := bindJSON(ctx, &req); err != nil {
		return ctx.Response().Status(400).Json(http.Json{"status": false, "message": err.Error()})
	}
	id, err := services.StartBackupRestore(req, username)
	if err != nil {
		return ctx.Response().Status(422).Json(http.Json{"status": false, "message": err.Error()})
	}
	return ctx.Response().Success().Json(http.Json{"status": true, "run_id": id, "message": "Restore started."})
}

// GET /api/client/backups/download?id=
func (c *ClientController) DownloadBackup(ctx http.Context) http.Response {
	username, perm, fail := c.backupUser(ctx)
	if fail != nil {
		return fail
	}
	if !perm.Access {
		return clientBackupDenied(ctx, "backup downloads")
	}
	return downloadArchive(ctx, ctx.Request().Query("id", ""), username)
}

// POST /api/client/backups/archives/delete
func (c *ClientController) DeleteBackupArchive(ctx http.Context) http.Response {
	username, _, fail := c.backupUser(ctx)
	if fail != nil {
		return fail
	}
	if err := services.DeleteBackupArchive(ctx.Request().Input("id"), username); err != nil {
		return ctx.Response().Status(422).Json(http.Json{"status": false, "message": err.Error()})
	}
	return ctx.Response().Success().Json(http.Json{"status": true, "message": fmt.Sprintf("Archive deleted.")})
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
