package bluebird

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"

	"github.com/seip25/bluebird-go/db"
	"github.com/seip25/bluebird-go/i18n"
	"github.com/seip25/bluebird-go/render"
	"github.com/seip25/bluebird-go/upload"
	"github.com/seip25/bluebird-go/validate"
)

// HTTPError is an error with an HTTP status. Return it from a handler.
type HTTPError struct {
	Code    int
	Message string
	Errors  any
	Err     error
}

func (e *HTTPError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%d %s: %v", e.Code, e.Message, e.Err)
	}
	return fmt.Sprintf("%d %s", e.Code, e.Message)
}

func (e *HTTPError) Unwrap() error { return e.Err }

// NewError creates an HTTPError.
func NewError(code int, message string) *HTTPError {
	if message == "" {
		message = http.StatusText(code)
	}
	return &HTTPError{Code: code, Message: message}
}

// Error helpers.
func NotFound(msg ...string) error     { return NewError(http.StatusNotFound, first(msg)) }
func BadRequest(msg ...string) error   { return NewError(http.StatusBadRequest, first(msg)) }
func Unauthorized(msg ...string) error { return NewError(http.StatusUnauthorized, first(msg)) }
func Forbidden(msg ...string) error        { return NewError(http.StatusForbidden, first(msg)) }
func MethodNotAllowed(msg ...string) error { return NewError(http.StatusMethodNotAllowed, first(msg)) }
func Conflict(msg ...string) error         { return NewError(http.StatusConflict, first(msg)) }

// Wrap attaches a status to an internal error (the message is shown, the error only logged).
func Wrap(code int, err error, msg ...string) error {
	e := NewError(code, first(msg))
	e.Err = err
	return e
}

func first(s []string) string {
	if len(s) > 0 {
		return s[0]
	}
	return ""
}

// ErrorHandler handles errors returned by handlers.
type ErrorHandler func(c *Ctx, err error)

func (a *App) defaultErrorHandler(c *Ctx, err error) {
	code := http.StatusInternalServerError
	message := ""
	var fields any
	var verr validate.Errors
	var herr *HTTPError
	var mbe *http.MaxBytesError
	switch {
	case errors.As(err, &verr):
		code, fields = http.StatusUnprocessableEntity, verr
		message = i18n.T(c.Lang(), "bluebird.validation")
	case errors.As(err, &herr):
		code, message, fields = herr.Code, herr.Message, herr.Errors
	case errors.Is(err, db.ErrNotFound), errors.Is(err, sql.ErrNoRows):
		code = http.StatusNotFound
	case db.IsUniqueViolation(err):
		code = http.StatusConflict
		a.Logger.Warn("unique violation", "error", err, "method", c.R.Method, "path", c.R.URL.Path)
	case db.IsForeignKeyViolation(err):
		code, message = http.StatusConflict, i18n.T(c.Lang(), "bluebird.related")
		a.Logger.Warn("foreign key violation", "error", err, "method", c.R.Method, "path", c.R.URL.Path)
	case db.IsInvalidValue(err):
		code = http.StatusBadRequest
		a.Logger.Warn("value refused by the database", "error", err, "method", c.R.Method, "path", c.R.URL.Path)
	case errors.As(err, &mbe), errors.Is(err, upload.ErrTooLarge):
		code = http.StatusRequestEntityTooLarge
		message = err.Error()
	case errors.Is(err, upload.ErrType), errors.Is(err, upload.ErrFolder), errors.Is(err, upload.ErrEmpty):
		code = http.StatusBadRequest
		message = err.Error()
	}
	if message == "" {
		message = i18n.T(c.Lang(), fmt.Sprintf("bluebird.http.%d", code))
		if message == fmt.Sprintf("bluebird.http.%d", code) {
			message = http.StatusText(code)
		}
	}
	if code >= 500 {
		a.Logger.Error("handler error", "error", err, "method", c.R.Method, "path", c.R.URL.Path)
	}
	if c.Written() {
		return
	}
	if c.WantsJSON() {
		body := map[string]any{"success": false, "message": message}
		if fields != nil {
			body["errors"] = fields
		}
		if a.Debug && code >= 500 {
			body["error"] = err.Error()
		}
		_ = c.Status(code).JSON(body)
		return
	}
	detail := ""
	if a.Debug && code >= 500 {
		detail = err.Error()
	}
	title := http.StatusText(code)
	if t, ok := i18n.Lookup(c.Lang(), fmt.Sprintf("bluebird.title.%d", code)); ok {
		title = t
	}
	if rerr := a.Views.RenderError(c.W, c.R, render.ErrorData{Status: code, Title: title, Message: message, Detail: detail}); rerr != nil {
		a.Logger.Error("error page failed", "error", rerr)
		http.Error(c.W, message, code)
	}
}

type panicError struct {
	value any
	stack []byte
}

func (p *panicError) Error() string { return fmt.Sprintf("panic: %v\n\n%s", p.value, p.stack) }

func newPanicError(v any) error {
	if err, ok := v.(error); ok && errors.Is(err, http.ErrAbortHandler) {
		panic(v)
	}
	return &panicError{value: v, stack: debug.Stack()}
}

var frameworkMessages = map[string]map[string]string{
	"es": {
		"bluebird.home": "Volver al inicio", "bluebird.back": "Volver", "bluebird.retry": "Reintentar",
		"bluebird.validation": "Revisá los datos ingresados",
		"bluebird.related":    "Otros registros usan estos datos, o el registro relacionado no existe.",
		"bluebird.http.400":   "La solicitud no es válida.",
		"bluebird.http.401":   "Necesitás iniciar sesión.",
		"bluebird.http.403":   "No tenés permiso para ver esta página.",
		"bluebird.http.404":   "La página que buscás no existe o fue movida.",
		"bluebird.http.405":   "Método no permitido.",
		"bluebird.http.409":   "Ya existe un registro con esos datos.",
		"bluebird.http.413":   "El archivo o la solicitud es demasiado grande.",
		"bluebird.http.419":   "La sesión expiró, recargá la página.",
		"bluebird.http.422":   "Revisá los datos ingresados.",
		"bluebird.http.429":   "Demasiadas solicitudes, esperá un momento.",
		"bluebird.http.500":   "Ocurrió un error inesperado. Ya lo estamos revisando.",
		"bluebird.http.503":   "El servicio no está disponible en este momento.",
		"bluebird.title.404":  "Página no encontrada",
		"bluebird.title.403":  "Acceso denegado",
		"bluebird.title.405":  "Método no permitido",
		"bluebird.title.409":  "Conflicto con otros datos",
		"bluebird.title.500":  "Error del servidor",
		"bluebird.title.401":  "No autorizado",
	},
	"en": {
		"bluebird.home": "Back to home", "bluebird.back": "Go back", "bluebird.retry": "Retry",
		"bluebird.validation": "Please check the highlighted fields",
		"bluebird.related":    "Other records use this data, or the related record does not exist.",
		"bluebird.http.400":   "The request is not valid.",
		"bluebird.http.401":   "You need to sign in.",
		"bluebird.http.403":   "You are not allowed to see this page.",
		"bluebird.http.404":   "The page you are looking for does not exist.",
		"bluebird.http.405":   "Method not allowed.",
		"bluebird.http.409":   "A record with that data already exists.",
		"bluebird.http.413":   "The file or request is too large.",
		"bluebird.http.422":   "Please check the highlighted fields.",
		"bluebird.http.429":   "Too many requests, please wait a moment.",
		"bluebird.http.500":   "Something went wrong. We are looking into it.",
		"bluebird.http.503":   "The service is temporarily unavailable.",
		"bluebird.title.404":  "Page not found",
		"bluebird.title.403":  "Forbidden",
		"bluebird.title.405":  "Method not allowed",
		"bluebird.title.500":  "Server error",
		"bluebird.title.401":  "Unauthorized",
	},
}

func asGetter(err error, target *interface{ Get(string) string }) bool {
	var verr validate.Errors
	if errors.As(err, &verr) {
		*target = verr
		return true
	}
	return false
}
