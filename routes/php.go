package routes

import (
	"goravel/app/facades"
	"goravel/app/http/controllers"
)

func registerPHPRoutes(phpController *controllers.PHPController) {
	// PHP Multi-Version & Extensions Management API
	facades.Route().Get("/api/php/versions", phpController.Index)
	facades.Route().Get("/api/php/info", phpController.PHPInfo)
	facades.Route().Get("/api/php/ini/raw", phpController.GetRawIni)
	facades.Route().Post("/api/php/ini/raw", phpController.SaveRawIni)
	facades.Route().Get("/api/php/fpm/pool", phpController.GetFpmPool)
	facades.Route().Post("/api/php/fpm/pool", phpController.SaveFpmPool)
	facades.Route().Post("/api/php/install", phpController.InstallVersion)
	facades.Route().Post("/api/php/install/live", phpController.StartLiveInstall)
	facades.Route().Get("/api/php/task/status", phpController.GetTaskStatus)
	facades.Route().Post("/api/php/extension", phpController.ToggleExtension)
	facades.Route().Get("/api/php/ini", phpController.GetIniSettings)
	facades.Route().Post("/api/php/ini", phpController.UpdateIni)
	facades.Route().Post("/api/php/fpm/restart", phpController.RestartFPM)
	facades.Route().Post("/api/php/fpm/service", phpController.FPMService)
	facades.Route().Post("/api/php/extension/state", phpController.SetExtensionState)
	facades.Route().Get("/api/php/packages", phpController.Packages)
	facades.Route().Get("/api/php/usage", phpController.Usage)
	facades.Route().Post("/api/php/uninstall", phpController.Uninstall)
	facades.Route().Post("/api/php/uninstall/fpm", phpController.RemoveFPM)
	facades.Route().Get("/api/php/branches", phpController.Branches)
	facades.Route().Get("/api/php/releases", phpController.Releases)
	facades.Route().Post("/api/php/hold", phpController.Hold)
	facades.Route().Post("/api/php/build", phpController.Build)
	facades.Route().Post("/api/php/build/activate", phpController.Activate)
	facades.Route().Post("/api/php/build/remove", phpController.RemoveBuild)
	facades.Route().Get("/api/php/repo", phpController.RepoStatus)
	facades.Route().Post("/api/php/repo/check", phpController.RepoCheck)
	facades.Route().Post("/api/php/cli/default", phpController.SetDefaultCLI)
	facades.Route().Post("/api/php/fpm/default", phpController.SetDefaultFPM)
}
