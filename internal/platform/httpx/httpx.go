// Package httpx holds request binding, validation and pagination helpers shared by all handlers.
package httpx

import (
	"errors"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"
	"github.com/google/uuid"

	"github.com/zhafran/trevora-backend/internal/platform/apperr"
)

func init() {
	if v, ok := binding.Validator.Engine().(*validator.Validate); ok {
		// Report JSON field names instead of Go struct field names.
		v.RegisterTagNameFunc(func(f reflect.StructField) string {
			for _, tag := range []string{"json", "form"} {
				name := strings.SplitN(f.Tag.Get(tag), ",", 2)[0]
				if name == "-" {
					return ""
				}
				if name != "" {
					return name
				}
			}
			return f.Name
		})
		_ = v.RegisterValidation("date", func(fl validator.FieldLevel) bool {
			_, err := time.Parse(time.DateOnly, fl.Field().String())
			return err == nil
		})
		_ = v.RegisterValidation("hhmm", func(fl validator.FieldLevel) bool {
			_, err := time.Parse("15:04", fl.Field().String())
			return err == nil
		})
		_ = v.RegisterValidation("currency", func(fl validator.FieldLevel) bool {
			s := fl.Field().String()
			return len(s) == 3 && strings.ToUpper(s) == s
		})
	}
}

type FieldError struct {
	Field string `json:"field"`
	Rule  string `json:"rule"`
	Param string `json:"param,omitempty"`
}

func validationError(err error) error {
	var ve validator.ValidationErrors
	if errors.As(err, &ve) {
		out := make([]FieldError, 0, len(ve))
		for _, fe := range ve {
			ns := fe.Namespace()
			if i := strings.Index(ns, "."); i >= 0 {
				ns = ns[i+1:]
			}
			out = append(out, FieldError{Field: ns, Rule: fe.Tag(), Param: fe.Param()})
		}
		return apperr.ErrValidation.WithDetails(out)
	}
	if errors.Is(err, io.EOF) {
		return apperr.BadRequest("INVALID_BODY", "Request body kosong.")
	}
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		return apperr.New(http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE", "Request body terlalu besar.")
	}
	return apperr.BadRequest("INVALID_BODY", "Format request tidak valid.")
}

func BindJSON(c *gin.Context, dst any) error {
	if err := c.ShouldBindJSON(dst); err != nil {
		return validationError(err)
	}
	return nil
}

func BindQuery(c *gin.Context, dst any) error {
	if err := c.ShouldBindQuery(dst); err != nil {
		return validationError(err)
	}
	return nil
}

// UUIDParam returns a path parameter after checking it is a UUID, so malformed ids never reach the DB.
func UUIDParam(c *gin.Context, name string) (string, error) {
	v := c.Param(name)
	if _, err := uuid.Parse(v); err != nil {
		return "", apperr.ErrNotFound
	}
	return v, nil
}

type Page struct {
	Page    int
	PerPage int
}

func (p Page) Offset() int { return (p.Page - 1) * p.PerPage }

func Pagination(c *gin.Context) Page {
	page, _ := strconv.Atoi(c.Query("page"))
	per, _ := strconv.Atoi(c.Query("per_page"))
	if page < 1 {
		page = 1
	}
	if per < 1 {
		per = 20
	}
	if per > 100 {
		per = 100
	}
	return Page{Page: page, PerPage: per}
}
