package middleware

import (
	"strings"
	"time"

	"github.com/bestruirui/octopus/internal/utils/log"
	"github.com/gin-gonic/gin"
)

type LoggerConfig struct {
	Enabled       bool
	SlowThreshold time.Duration
}

func isSlowLogExempt(path string, contentType string) bool {
	if strings.HasPrefix(path, "/v1/") || path == "/api/v1/log/stream" {
		return true
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "text/event-stream")
}

func Logger(cfg LoggerConfig) gin.HandlerFunc {
	if cfg.SlowThreshold <= 0 {
		cfg.SlowThreshold = 3 * time.Second
	}
	return func(c *gin.Context) {
		start := time.Now()
		path := c.Request.URL.Path
		query := c.Request.URL.RawQuery
		c.Next()

		latency := time.Since(start)
		status := c.Writer.Status()
		isSlow := latency >= cfg.SlowThreshold && !isSlowLogExempt(path, c.Writer.Header().Get("Content-Type"))
		hasError := status >= 500 || len(c.Errors) > 0
		shouldLog := cfg.Enabled || hasError || isSlow
		if !shouldLog {
			return
		}

		fields := []interface{}{
			"method", c.Request.Method,
			"path", path,
			"status", status,
			"latency", latency.String(),
			"latency_ms", latency.Milliseconds(),
			"ip", c.ClientIP(),
		}
		if query != "" && log.IsDebugEnabled() {
			fields = append(fields, "query", query)
		}
		if len(c.Errors) > 0 {
			fields = append(fields, "error", c.Errors.String())
		}

		switch {
		case hasError:
			log.Warnw("http.request", fields...)
		case isSlow:
			log.Warnw("http.slow", fields...)
		default:
			if cfg.Enabled {
				log.Infow("http.request", fields...)
			} else {
				log.Debugw("http.request", fields...)
			}
		}
	}
}
