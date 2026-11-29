package routes

import (
	"goravel/app/facades"
	"goravel/app/http/controllers"
)

func registerClientRoutes(clientController *controllers.ClientController) {
	// =========================================================================
	// TENANT / CLIENT USER HOSTING CONTROL PANEL APIS (Port 2083)
	// =========================================================================
	facades.Route().Post("/api/client/auth/login", clientController.Login)
	facades.Route().Get("/api/client/auth/me", clientController.Me)
	facades.Route().Post("/api/client/auth/logout", clientController.Logout)
	facades.Route().Get("/api/client/stats", clientController.Stats)
	facades.Route().Post("/api/client/account/recheck", clientController.RecheckUsage)
	facades.Route().Get("/api/client/overview", clientController.Stats)
	facades.Route().Get("/api/client/websites", clientController.Websites)
	facades.Route().Post("/api/client/websites", clientController.StoreWebsite)
	facades.Route().Post("/api/client/websites/docroot", clientController.UpdateWebsiteDocroot)
	facades.Route().Post("/api/client/websites/php", clientController.UpdateWebsitePHP)
	facades.Route().Post("/api/client/websites/delete", clientController.DeleteWebsite)
	facades.Route().Get("/api/client/dns", clientController.DNSZones)
	facades.Route().Get("/api/client/dns/zones", clientController.DNSZones)
	facades.Route().Post("/api/client/dns/record", clientController.StoreDNSRecord)
	facades.Route().Post("/api/client/dns/record/delete", clientController.DeleteDNSRecord)
	facades.Route().Post("/api/client/dns/record/update", clientController.UpdateDNSRecord)
	facades.Route().Get("/api/client/databases", clientController.Databases)
	facades.Route().Post("/api/client/databases", clientController.StoreDatabase)
	facades.Route().Post("/api/client/databases/delete", clientController.DeleteDatabase)
	facades.Route().Post("/api/client/databases/users", clientController.StoreDatabaseUser)
	facades.Route().Post("/api/client/databases/users/password", clientController.DatabaseUserPassword)
	facades.Route().Post("/api/client/databases/users/delete", clientController.DeleteDatabaseUser)
	facades.Route().Post("/api/client/databases/grant", clientController.GrantDatabase)
	facades.Route().Post("/api/client/databases/revoke", clientController.RevokeDatabase)
	facades.Route().Get("/api/client/files", clientController.Files)
	facades.Route().Get("/api/client/files/subdirs", clientController.FilesSubdirs)
	facades.Route().Get("/api/client/files/read", clientController.ReadFile)
	facades.Route().Post("/api/client/files/save", clientController.SaveFile)
	facades.Route().Post("/api/client/files/create", clientController.CreateFile)
	facades.Route().Post("/api/client/files/mkdir", clientController.CreateFolder)
	facades.Route().Post("/api/client/files/delete", clientController.DeleteFile)
	facades.Route().Post("/api/client/files/rename", clientController.RenameFile)
	facades.Route().Post("/api/client/files/copy", clientController.FilesCopy)
	facades.Route().Post("/api/client/files/move", clientController.FilesMove)
	facades.Route().Post("/api/client/files/duplicate", clientController.FilesDuplicate)
	facades.Route().Post("/api/client/files/archive", clientController.CompressArchive)
	facades.Route().Post("/api/client/files/chmod", clientController.ChmodFile)
	facades.Route().Post("/api/client/files/extract", clientController.ExtractArchive)
	facades.Route().Post("/api/client/files/compress", clientController.CompressArchive)
	facades.Route().Post("/api/client/files/remote-download", clientController.FilesRemoteDownload)
	facades.Route().Post("/api/client/files/grep", clientController.FilesGrep)
	facades.Route().Get("/api/client/files/search", clientController.SearchFiles)
	facades.Route().Get("/api/client/files/checksum", clientController.FilesChecksum)
	facades.Route().Get("/api/client/files/dirsize", clientController.FilesDirSize)
	facades.Route().Post("/api/client/files/permissions", clientController.FilesFixPermissions)
	facades.Route().Get("/api/client/files/download", clientController.FilesDownload)
	facades.Route().Post("/api/client/files/upload", clientController.FilesUpload)
	facades.Route().Post("/api/client/files/git-clone", clientController.GitClone)

	// FTP Accounts APIs
	facades.Route().Get("/api/client/ftp", clientController.FTPUsers)
	facades.Route().Post("/api/client/ftp/create", clientController.StoreFTPUser)
	facades.Route().Post("/api/client/ftp/delete", clientController.DeleteFTPUser)

	// Cron Jobs APIs
	facades.Route().Get("/api/client/cron", clientController.CronJobs)
	facades.Route().Post("/api/client/cron/create", clientController.StoreCronJob)
	facades.Route().Post("/api/client/cron/delete", clientController.DeleteCronJob)
	facades.Route().Post("/api/client/cron/toggle", clientController.ToggleCronJob)

	// PHP Runtime & phpMyAdmin SSO APIs
	facades.Route().Get("/api/client/php/config", clientController.PHPConfig)
	facades.Route().Post("/api/client/php/config", clientController.SavePHPConfig)
	facades.Route().Get("/api/client/phpmyadmin/sso", clientController.PhpMyAdminSSO)

	// Email & Backups APIs
	facades.Route().Get("/api/client/emails", clientController.Emails)
	facades.Route().Post("/api/client/emails", clientController.StoreEmail)
	facades.Route().Delete("/api/client/emails", clientController.DestroyEmail)
	facades.Route().Post("/api/client/emails/delete", clientController.DestroyEmail)
	facades.Route().Post("/api/client/emails/password", clientController.ChangeEmailPassword)
	facades.Route().Get("/api/client/emails/webmail-sso", clientController.WebmailSSO)
	facades.Route().Get("/api/client/backups", clientController.Backups)
	facades.Route().Post("/api/client/backups/generate", clientController.GenerateBackup)
	facades.Route().Post("/api/client/backups/jobs", clientController.SaveBackupJob)
	facades.Route().Post("/api/client/backups/jobs/delete", clientController.DeleteBackupJob)
	facades.Route().Post("/api/client/backups/jobs/run", clientController.RunBackupJob)
	facades.Route().Get("/api/client/backups/run", clientController.BackupRun)
	facades.Route().Post("/api/client/backups/restore", clientController.RestoreBackup)
	facades.Route().Get("/api/client/backups/download", clientController.DownloadBackup)
	facades.Route().Post("/api/client/backups/archives/delete", clientController.DeleteBackupArchive)
}
