package middleware

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
)

// isHashedAsset checks if a path points to a content-hashed static asset
// that can be safely cached with immutable headers (e.g. _next/static/chunks/abc123.js).
func isHashedAsset(p string) bool {
	return strings.Contains(p, "/_next/static/") ||
		strings.Contains(p, "/static/chunks/") ||
		strings.Contains(p, "/static/css/") ||
		strings.Contains(p, "/static/media/")
}

func StaticEmbed(urlPrefix string, embedFS fs.FS) gin.HandlerFunc {
	return static(urlPrefix, http.FS(embedFS), true)
}

func StaticLocal(urlPrefix string, localPath string) gin.HandlerFunc {
	return static(urlPrefix, http.Dir(localPath), false)
}

func weakETagMatches(headerValue, etag string) bool {
	if headerValue == "" || etag == "" {
		return false
	}
	target := strings.TrimPrefix(strings.TrimSpace(etag), "W/")
	for _, candidate := range strings.Split(headerValue, ",") {
		trimmed := strings.TrimSpace(candidate)
		if trimmed == "*" {
			return true
		}
		if strings.TrimPrefix(trimmed, "W/") == target {
			return true
		}
	}
	return false
}

func computeWeakETag(fileSystem http.FileSystem, filePath string) string {
	f, err := fileSystem.Open(filePath)
	if err != nil {
		return ""
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return ""
	}
	if info.IsDir() {
		indexPath := path.Join(filePath, "index.html")
		idx, err := fileSystem.Open(indexPath)
		if err != nil {
			return ""
		}
		defer idx.Close()
		h := sha256.New()
		if _, err := io.Copy(h, idx); err != nil {
			return ""
		}
		return `W/"` + hex.EncodeToString(h.Sum(nil)[:8]) + `"`
	}

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return `W/"` + hex.EncodeToString(h.Sum(nil)[:8]) + `"`
}

func static(urlPrefix string, fileSystem http.FileSystem, isEmbedded bool) gin.HandlerFunc {
	fileserver := http.FileServer(fileSystem)
	if urlPrefix != "" {
		fileserver = http.StripPrefix(urlPrefix, fileserver)
	}
	var etagCache sync.Map

	return func(c *gin.Context) {
		if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
			c.Next()
			return
		}
		reqPath := c.Request.URL.Path
		if reqPath == "/api" || strings.HasPrefix(reqPath, "/api/") || reqPath == "/v1" || strings.HasPrefix(reqPath, "/v1/") {
			c.Next()
			return
		}

		lookupPath := reqPath
		if urlPrefix != "" && urlPrefix != "/" {
			lookupPath = strings.TrimPrefix(reqPath, urlPrefix)
			if lookupPath == "" {
				lookupPath = "/"
			}
		}
		lookupPath = path.Clean("/" + lookupPath)

		f, err := fileSystem.Open(lookupPath)
		if err != nil {
			return
		}
		_ = f.Close()

		if isHashedAsset(reqPath) {
			c.Header("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			c.Header("Cache-Control", "no-cache")
			if isEmbedded && (c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead) {
				var etag string
				if cached, ok := etagCache.Load(lookupPath); ok {
					etag = cached.(string)
				} else {
					etag = computeWeakETag(fileSystem, lookupPath)
					if etag != "" {
						etagCache.Store(lookupPath, etag)
					}
				}
				if etag != "" {
					c.Header("ETag", etag)
					if weakETagMatches(c.GetHeader("If-None-Match"), etag) {
						c.Status(http.StatusNotModified)
						c.Abort()
						return
					}
				}
			}
		}

		fileserver.ServeHTTP(c.Writer, c.Request)
		c.Abort()
	}
}
