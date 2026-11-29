package middleware

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"sync"

	goravelhttp "github.com/goravel/framework/contracts/http"
)

// StaticAssetMiddleware serves the Vite build (/public/build/) compressed and cacheable.
//
//   - chunks/ and assets/ carry a content hash in their names, so browsers keep them for a
//     year without asking again;
//   - app.js / app.css keep fixed names (dashboard.tmpl links them), so they are revalidated
//     with an ETag and come back as a 304 when unchanged;
//   - text assets are gzip-compressed once per file version and kept in memory, cutting the
//     ~2 MB of JavaScript a first visit downloads to about a third.
type StaticAssetMiddleware struct{}

func NewStaticAssetMiddleware() *StaticAssetMiddleware {
	return &StaticAssetMiddleware{}
}

func (m *StaticAssetMiddleware) Signature() string {
	return "static_assets"
}

type gzEntry struct {
	key  string // modtime+size of the source
	data []byte
}

var (
	gzCache   = map[string]gzEntry{}
	gzCacheMu sync.Mutex
)

var compressible = map[string]bool{".js": true, ".css": true, ".svg": true, ".json": true, ".map": true, ".html": true, ".txt": true}

func (m *StaticAssetMiddleware) Handle(ctx goravelhttp.Context) {
	path := "/" + strings.TrimPrefix(ctx.Request().Path(), "/")
	if !strings.HasPrefix(path, "/public/build/") {
		ctx.Request().Next()
		return
	}
	rel := strings.TrimPrefix(path, "/public/build/")
	hashed := strings.HasPrefix(rel, "chunks/") || strings.HasPrefix(rel, "assets/")
	if hashed {
		ctx.Response().Header("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		ctx.Response().Header("Cache-Control", "no-cache")
	}

	ext := strings.ToLower(filepath.Ext(rel))
	method := ctx.Request().Method()
	if !compressible[ext] || (method != "GET" && method != "HEAD") ||
		!strings.Contains(ctx.Request().Header("Accept-Encoding"), "gzip") || strings.Contains(rel, "..") {
		ctx.Request().Next()
		return
	}
	file := filepath.Join("public", "build", filepath.FromSlash(rel))
	info, err := os.Stat(file)
	if err != nil || info.IsDir() {
		ctx.Request().Next()
		return
	}
	key := fmt.Sprintf("%x-%x", info.ModTime().UnixNano(), info.Size())
	etag := `"` + key + `-gz"`
	ctx.Response().Header("Vary", "Accept-Encoding")
	ctx.Response().Header("ETag", etag)
	if match := ctx.Request().Header("If-None-Match"); match != "" && strings.Contains(match, etag) {
		_ = ctx.Response().NoContent(304).Abort()
		return
	}

	gzCacheMu.Lock()
	entry, ok := gzCache[file]
	gzCacheMu.Unlock()
	if !ok || entry.key != key {
		src, err := os.ReadFile(file)
		if err != nil {
			ctx.Request().Next()
			return
		}
		var buf bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		_, _ = zw.Write(src)
		_ = zw.Close()
		entry = gzEntry{key: key, data: buf.Bytes()}
		gzCacheMu.Lock()
		gzCache[file] = entry
		gzCacheMu.Unlock()
	}
	ctype := mime.TypeByExtension(ext)
	if ext == ".js" {
		ctype = "text/javascript; charset=utf-8"
	}
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	ctx.Response().Header("Content-Encoding", "gzip")
	_ = ctx.Response().Data(200, ctype, entry.data).Abort()
}
