package httpapi

import (
	"log/slog"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// headerRequestID carries a correlation id between services.
const headerRequestID = "X-Request-ID"

// contextKeyRequestID is where the request id lives on the gin context.
const contextKeyRequestID = "request_id"

// requestIDMiddleware reuses an inbound request id or mints one, and echoes it on
// the response so a caller can correlate its own logs with ours.
func requestIDMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader(headerRequestID)
		if id == "" {
			id = uuid.NewString()
		}
		c.Set(contextKeyRequestID, id)
		c.Header(headerRequestID, id)
		c.Next()
	}
}

// loggingMiddleware emits one structured line per request. Query strings are
// logged but request bodies are not: a withdrawal body is audited in the database
// instead, so the log never becomes a second copy of it.
func loggingMiddleware(logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		elapsed := time.Since(start)

		attrs := []any{
			slog.String("method", c.Request.Method),
			slog.String("path", c.FullPath()),
			slog.String("query", c.Request.URL.RawQuery),
			slog.Int("status", c.Writer.Status()),
			slog.Duration("elapsed", elapsed),
			slog.String("request_id", c.GetString(contextKeyRequestID)),
		}

		// Errors attached by respondError carry the detail the response hides.
		if len(c.Errors) > 0 {
			attrs = append(attrs, slog.String("error", c.Errors.String()))
		}

		switch {
		case c.Writer.Status() >= 500:
			logger.Error("request failed", attrs...)
		case c.Writer.Status() >= 400:
			logger.Warn("request rejected", attrs...)
		default:
			logger.Info("request completed", attrs...)
		}
	}
}

// recoveryMiddleware turns a panic into a 500 with the standard error envelope,
// so a bug in one handler cannot take the process down mid-withdrawal.
func recoveryMiddleware(logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if recovered := recover(); recovered != nil {
				logger.Error("handler panicked",
					slog.Any("panic", recovered),
					slog.String("path", c.FullPath()),
					slog.String("request_id", c.GetString(contextKeyRequestID)),
				)
				respondError(c, errPanic)
			}
		}()
		c.Next()
	}
}
