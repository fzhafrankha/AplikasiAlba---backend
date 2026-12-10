// Package response renders the standard success/error envelope defined in docs/03-api/00-index.md.
package response

import (
	"net/http"

	sentrygin "github.com/getsentry/sentry-go/gin"
	"github.com/gin-gonic/gin"

	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/logger"
)

type Meta struct {
	Page    int   `json:"page"`
	PerPage int   `json:"per_page"`
	Total   int64 `json:"total"`
}

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details"`
}

func OK(c *gin.Context, data any) { JSON(c, http.StatusOK, data) }

func Created(c *gin.Context, data any) { JSON(c, http.StatusCreated, data) }

func JSON(c *gin.Context, status int, data any) {
	c.JSON(status, gin.H{"success": true, "data": data})
}

func List(c *gin.Context, data any, meta Meta) {
	c.JSON(http.StatusOK, gin.H{"success": true, "data": data, "meta": meta})
}

func NoContent(c *gin.Context) { c.Status(http.StatusNoContent) }

// Error renders err. Unknown errors become a generic 500 and are logged with their cause.
func Error(c *gin.Context, err error) {
	e, ok := apperr.As(err)
	if !ok {
		e = apperr.Internal(err)
	}
	if e.Status >= 500 {
		logger.From(c.Request.Context()).Error("request failed", "error_code", e.Code, "err", e.Error())
		_ = c.Error(err)
		// No-op unless Sentry was initialized (SENTRY_DSN set).
		if hub := sentrygin.GetHubFromContext(c); hub != nil {
			hub.CaptureException(err)
		}
	}
	c.AbortWithStatusJSON(e.Status, gin.H{"success": false, "error": errorBody{Code: e.Code, Message: e.Message, Details: e.Details}})
}

// Result renders data with 200 or the error. It keeps handlers to a single line after binding.
func Result(c *gin.Context, data any, err error) {
	if err != nil {
		Error(c, err)
		return
	}
	OK(c, data)
}

func CreatedResult(c *gin.Context, data any, err error) {
	if err != nil {
		Error(c, err)
		return
	}
	Created(c, data)
}
