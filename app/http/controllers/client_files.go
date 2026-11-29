package controllers

import (
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strconv"

	"github.com/goravel/framework/contracts/filesystem"
	"github.com/goravel/framework/contracts/http"

	"goravel/app/paths"
	"goravel/app/services"
)

func (c *ClientController) jailedFileManager(ctx http.Context) (*services.FileManagerService, string, http.Response) {
	username, fail := c.requireUsername(ctx)
	if fail != nil {
		return nil, "", fail
	}
	tenant, err := services.LookupTenant(username)
	if err != nil {
		return nil, "", ctx.Response().Status(403).Json(http.Json{
			"status":  "error",
			"message": "access denied: " + err.Error(),
		})
	}
	home := paths.UserHome(username)
	if info, err := os.Stat(home); err != nil || !info.IsDir() {
		return nil, "", ctx.Response().Status(403).Json(http.Json{
			"status":  "error",
			"message": "access denied: home directory is missing",
		})
	}
	return services.NewFileManagerService().WithJail(home).WithTenant(tenant), username, nil
}

func clientFileErr(ctx http.Context, err error) http.Response {
	return ctx.Response().Status(403).Json(http.Json{"status": "error", "message": err.Error()})
}

func (c *ClientController) Files(ctx http.Context) http.Response {
	svc, _, fail := c.jailedFileManager(ctx)
	if fail != nil {
		return fail
	}
	path := ctx.Request().Input("path", "")
	items, currentPath, err := svc.ListDirectory(path)
	if err != nil {
		return clientFileErr(ctx, err)
	}
	return ctx.Response().Success().Json(http.Json{
		"status":       "success",
		"current_path": currentPath,
		"data":         items,
		"files":        items,
	})
}

func (c *ClientController) FilesSubdirs(ctx http.Context) http.Response {
	svc, _, fail := c.jailedFileManager(ctx)
	if fail != nil {
		return fail
	}
	path := ctx.Request().Input("path", "")
	dirs, err := svc.ListSubdirectories(path)
	if err != nil {
		return clientFileErr(ctx, err)
	}
	return ctx.Response().Success().Json(http.Json{"status": "success", "data": dirs})
}

func (c *ClientController) ReadFile(ctx http.Context) http.Response {
	svc, _, fail := c.jailedFileManager(ctx)
	if fail != nil {
		return fail
	}
	path := ctx.Request().Input("path")
	if path == "" {
		return ctx.Response().Status(422).Json(http.Json{"status": "error", "message": "path is required"})
	}
	content, err := svc.ReadFile(path)
	if err != nil {
		return clientFileErr(ctx, err)
	}
	return ctx.Response().Success().Json(http.Json{"status": "success", "content": content, "path": path})
}

func (c *ClientController) SaveFile(ctx http.Context) http.Response {
	svc, _, fail := c.jailedFileManager(ctx)
	if fail != nil {
		return fail
	}
	path := ctx.Request().Input("path")
	content := ctx.Request().Input("content")
	if path == "" {
		return ctx.Response().Status(422).Json(http.Json{"status": "error", "message": "path is required"})
	}
	if err := svc.WriteFile(path, content); err != nil {
		return clientFileErr(ctx, err)
	}
	return ctx.Response().Success().Json(http.Json{"status": "success", "message": "File saved successfully"})
}

func (c *ClientController) CreateFile(ctx http.Context) http.Response {
	svc, _, fail := c.jailedFileManager(ctx)
	if fail != nil {
		return fail
	}
	path := ctx.Request().Input("path")
	name := ctx.Request().Input("name")
	isDir := ctx.Request().InputBool("is_dir", false)
	if name != "" {
		if path == "" {
			path = name
		} else {
			path = filepath.Join(path, name)
		}
	}
	if path == "" {
		return ctx.Response().Status(422).Json(http.Json{"status": "error", "message": "path is required"})
	}
	if err := svc.CreateItem(path, isDir); err != nil {
		return clientFileErr(ctx, err)
	}
	return ctx.Response().Success().Json(http.Json{"status": "success", "message": "Item created successfully"})
}

func (c *ClientController) CreateFolder(ctx http.Context) http.Response {
	svc, _, fail := c.jailedFileManager(ctx)
	if fail != nil {
		return fail
	}
	path := ctx.Request().Input("path")
	name := ctx.Request().Input("name")
	if name != "" {
		path = filepath.Join(path, name)
	}
	if path == "" {
		return ctx.Response().Status(422).Json(http.Json{"status": "error", "message": "path is required"})
	}
	if err := svc.CreateItem(path, true); err != nil {
		return clientFileErr(ctx, err)
	}
	return ctx.Response().Success().Json(http.Json{"status": "success", "message": "Folder created successfully"})
}

func (c *ClientController) DeleteFile(ctx http.Context) http.Response {
	svc, _, fail := c.jailedFileManager(ctx)
	if fail != nil {
		return fail
	}
	path := ctx.Request().Input("path")
	if path == "" {
		return ctx.Response().Status(422).Json(http.Json{"status": "error", "message": "path is required"})
	}
	if err := svc.DeleteItem(path); err != nil {
		return clientFileErr(ctx, err)
	}
	return ctx.Response().Success().Json(http.Json{"status": "success", "message": "Item deleted successfully"})
}

func (c *ClientController) RenameFile(ctx http.Context) http.Response {
	svc, _, fail := c.jailedFileManager(ctx)
	if fail != nil {
		return fail
	}
	oldPath := ctx.Request().Input("old_path")
	newPath := ctx.Request().Input("new_path")
	newName := ctx.Request().Input("new_name")
	if oldPath == "" {
		return ctx.Response().Status(422).Json(http.Json{"status": "error", "message": "old_path is required"})
	}
	if newPath == "" && newName != "" {
		newPath = filepath.Join(filepath.Dir(oldPath), newName)
	}
	if newPath == "" {
		return ctx.Response().Status(422).Json(http.Json{"status": "error", "message": "new_path is required"})
	}
	if err := svc.RenameItem(oldPath, newPath); err != nil {
		return clientFileErr(ctx, err)
	}
	return ctx.Response().Success().Json(http.Json{"status": "success", "message": "Item renamed successfully"})
}

func (c *ClientController) ChmodFile(ctx http.Context) http.Response {
	svc, _, fail := c.jailedFileManager(ctx)
	if fail != nil {
		return fail
	}
	path := ctx.Request().Input("path")
	mode := ctx.Request().Input("mode")
	owner := ctx.Request().Input("owner")
	group := ctx.Request().Input("group")
	recursive := ctx.Request().InputBool("recursive", false)
	if path == "" {
		return ctx.Response().Status(422).Json(http.Json{"status": "error", "message": "path is required"})
	}
	if err := svc.ChangePermissions(path, mode, owner, group, recursive); err != nil {
		return clientFileErr(ctx, err)
	}
	return ctx.Response().Success().Json(http.Json{"status": "success", "message": "Permissions and ownership updated"})
}

func (c *ClientController) ExtractArchive(ctx http.Context) http.Response {
	svc, _, fail := c.jailedFileManager(ctx)
	if fail != nil {
		return fail
	}
	archive := ctx.Request().Input("archive_path")
	dest := ctx.Request().Input("dest_dir")
	if dest == "" {
		dest = ctx.Request().Input("dest_path")
	}
	if archive == "" || dest == "" {
		return ctx.Response().Status(422).Json(http.Json{"status": "error", "message": "archive_path and dest_dir are required"})
	}
	if err := svc.ExtractArchive(archive, dest); err != nil {
		return clientFileErr(ctx, err)
	}
	return ctx.Response().Success().Json(http.Json{"status": "success", "message": "Archive extracted successfully"})
}

func (c *ClientController) CompressArchive(ctx http.Context) http.Response {
	svc, _, fail := c.jailedFileManager(ctx)
	if fail != nil {
		return fail
	}
	dest := ctx.Request().Input("dest_archive")
	format := ctx.Request().Input("format", "zip")
	items := ctx.Request().InputArray("items")
	if dest == "" {
		targetDir := ctx.Request().Input("target_dir")
		archiveName := ctx.Request().Input("archive_name")
		if targetDir != "" && archiveName != "" {
			dest = filepath.Join(targetDir, archiveName)
		}
	}
	if len(items) == 0 {
		items = ctx.Request().InputArray("files")
	}
	if dest == "" || len(items) == 0 {
		return ctx.Response().Status(422).Json(http.Json{"status": "error", "message": "dest_archive and items are required"})
	}
	if err := svc.ArchiveItems(dest, format, items); err != nil {
		return clientFileErr(ctx, err)
	}
	return ctx.Response().Success().Json(http.Json{"status": "success", "message": fmt.Sprintf("Archive '%s' created", filepath.Base(dest))})
}

func (c *ClientController) FilesCopy(ctx http.Context) http.Response {
	svc, _, fail := c.jailedFileManager(ctx)
	if fail != nil {
		return fail
	}
	destDir := ctx.Request().Input("dest_dir")
	sources := ctx.Request().InputArray("sources")
	if destDir == "" || len(sources) == 0 {
		return ctx.Response().Status(422).Json(http.Json{"status": "error", "message": "dest_dir and sources required"})
	}
	if err := svc.CopyItems(sources, destDir); err != nil {
		return clientFileErr(ctx, err)
	}
	return ctx.Response().Success().Json(http.Json{"status": "success", "message": fmt.Sprintf("%d items copied", len(sources))})
}

func (c *ClientController) FilesMove(ctx http.Context) http.Response {
	svc, _, fail := c.jailedFileManager(ctx)
	if fail != nil {
		return fail
	}
	destDir := ctx.Request().Input("dest_dir")
	sources := ctx.Request().InputArray("sources")
	if destDir == "" || len(sources) == 0 {
		return ctx.Response().Status(422).Json(http.Json{"status": "error", "message": "dest_dir and sources required"})
	}
	if err := svc.MoveItems(sources, destDir); err != nil {
		return clientFileErr(ctx, err)
	}
	return ctx.Response().Success().Json(http.Json{"status": "success", "message": fmt.Sprintf("%d items moved", len(sources))})
}

func (c *ClientController) FilesDuplicate(ctx http.Context) http.Response {
	svc, _, fail := c.jailedFileManager(ctx)
	if fail != nil {
		return fail
	}
	path := ctx.Request().Input("path")
	newPath, err := svc.DuplicateItem(path)
	if err != nil {
		return clientFileErr(ctx, err)
	}
	return ctx.Response().Success().Json(http.Json{"status": "success", "message": "Item duplicated", "new_path": newPath})
}

func (c *ClientController) FilesRemoteDownload(ctx http.Context) http.Response {
	svc, _, fail := c.jailedFileManager(ctx)
	if fail != nil {
		return fail
	}
	url := ctx.Request().Input("url")
	destDir := ctx.Request().Input("dest_dir")
	customName := ctx.Request().Input("filename", "")
	if url == "" || destDir == "" {
		return ctx.Response().Status(422).Json(http.Json{"status": "error", "message": "url and dest_dir are required"})
	}
	if err := svc.RemoteDownload(url, destDir, customName); err != nil {
		return clientFileErr(ctx, err)
	}
	return ctx.Response().Success().Json(http.Json{"status": "success", "message": "File downloaded"})
}

func (c *ClientController) FilesGrep(ctx http.Context) http.Response {
	svc, _, fail := c.jailedFileManager(ctx)
	if fail != nil {
		return fail
	}
	dir := ctx.Request().Input("dir_path")
	query := ctx.Request().Input("query")
	if dir == "" || query == "" {
		return ctx.Response().Status(422).Json(http.Json{"status": "error", "message": "dir_path and query are required"})
	}
	results, err := svc.GrepSearch(dir, query)
	if err != nil {
		return clientFileErr(ctx, err)
	}
	return ctx.Response().Success().Json(http.Json{"status": "success", "data": results})
}

func (c *ClientController) SearchFiles(ctx http.Context) http.Response {
	return c.FilesGrep(ctx)
}

func (c *ClientController) FilesChecksum(ctx http.Context) http.Response {
	svc, _, fail := c.jailedFileManager(ctx)
	if fail != nil {
		return fail
	}
	path := ctx.Request().Input("path")
	sums, err := svc.GetChecksum(path)
	if err != nil {
		return clientFileErr(ctx, err)
	}
	return ctx.Response().Success().Json(http.Json{"status": "success", "data": sums})
}

func (c *ClientController) FilesDirSize(ctx http.Context) http.Response {
	svc, _, fail := c.jailedFileManager(ctx)
	if fail != nil {
		return fail
	}
	path := ctx.Request().Input("path")
	size, err := svc.CalculateDirSize(path)
	if err != nil {
		return clientFileErr(ctx, err)
	}
	return ctx.Response().Success().Json(http.Json{"status": "success", "size": size})
}

func (c *ClientController) FilesFixPermissions(ctx http.Context) http.Response {
	svc, _, fail := c.jailedFileManager(ctx)
	if fail != nil {
		return fail
	}
	targets := ctx.Request().InputArray("paths")
	if len(targets) == 0 {
		if p := ctx.Request().Input("path"); p != "" {
			targets = []string{p}
		}
	}
	if err := svc.FixPermissionsTargets(targets); err != nil {
		return clientFileErr(ctx, err)
	}
	return ctx.Response().Success().Json(http.Json{
		"status":  "success",
		"message": "Permissions repaired (user:user, folders 755, files 644)",
	})
}

func (c *ClientController) FilesDownload(ctx http.Context) http.Response {
	svc, _, fail := c.jailedFileManager(ctx)
	if fail != nil {
		return fail
	}
	path := ctx.Request().Input("path")
	file, cleanPath, err := svc.OpenForDownload(path)
	if err != nil {
		return clientFileErr(ctx, err)
	}
	return streamDownload(ctx, file, filepath.Base(cleanPath))
}

func (c *ClientController) FilesUpload(ctx http.Context) http.Response {
	svc, _, fail := c.jailedFileManager(ctx)
	if fail != nil {
		return fail
	}
	destDir := ctx.Request().Input("dest_dir", "")
	fileHeader, err := ctx.Request().File("file")
	if err != nil {
		return ctx.Response().Status(422).Json(http.Json{"status": "error", "message": "No file uploaded"})
	}
	fileName := filepath.Base(fileHeader.GetClientOriginalName())
	if size, err := fileHeader.Size(); err == nil {
		if free, limited := services.AccountFreeMB(c.getUsername(ctx)); limited && size > int64(free)*1024*1024 {
			return ctx.Response().Status(413).Json(http.Json{"status": "error",
				"message": fmt.Sprintf("Not enough space for %s: %d MB left on your plan", fileName, free)})
		}
	}
	if err := saveUploadedFile(svc, fileHeader, destDir, fileName); err != nil {
		return clientFileErr(ctx, err)
	}
	return ctx.Response().Success().Json(http.Json{"status": "success", "message": fmt.Sprintf("File '%s' uploaded", fileName)})
}

func (c *ClientController) GitClone(ctx http.Context) http.Response {
	_, username, fail := c.jailedFileManager(ctx)
	if fail != nil {
		return fail
	}
	destPath := ctx.Request().Input("dest_path")
	repoURL := ctx.Request().Input("repo_url")
	if repoURL == "" {
		return ctx.Response().Status(400).Json(http.Json{"status": "error", "message": "Git repository URL is required."})
	}
	if err := c.clientService.GitCloneClientRepo(username, destPath, repoURL); err != nil {
		return ctx.Response().Status(500).Json(http.Json{"status": "error", "message": err.Error()})
	}
	return ctx.Response().Success().Json(http.Json{"status": "success", "message": "Repository cloned successfully!"})
}

// saveUploadedFile streams a multipart upload through the file manager, which writes it with
// the caller's identity (the tenant's, for the client portal).
func saveUploadedFile(svc *services.FileManagerService, fileHeader filesystem.File, destDir, fileName string) error {
	src, err := os.Open(fileHeader.File())
	if err != nil {
		return err
	}
	defer src.Close()
	_, err = svc.SaveUpload(destDir, fileName, src)
	return err
}

// streamDownload sends an already-opened file as an attachment and closes it.
func streamDownload(ctx http.Context, file *os.File, name string) http.Response {
	info, _ := file.Stat()
	ctx.Response().Header("Content-Type", "application/octet-stream")
	ctx.Response().Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	ctx.Response().Header("X-Content-Type-Options", "nosniff")
	if info != nil {
		ctx.Response().Header("Content-Length", strconv.FormatInt(info.Size(), 10))
	}
	return ctx.Response().Stream(200, func(w http.StreamWriter) error {
		defer file.Close()
		_, err := io.Copy(w, file)
		return err
	})
}
