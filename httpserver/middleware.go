package httpserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/bhmj/goblocks/apiauth"
	"github.com/bhmj/goblocks/httpreply"
	"github.com/bhmj/goblocks/log"
	"github.com/getsentry/sentry-go"
	"github.com/google/uuid"
	"golang.org/x/time/rate"
)

// HandlerWithResult is an HTTP handler that returns status code and error
type HandlerWithResult func(w http.ResponseWriter, r *http.Request) (int, error)

type ContextKey string

const (
	ContextRequestID   ContextKey = "requestID"
	ContextSessionData ContextKey = "sessionData"
)

var (
	errInternal = errors.New("internal server error")
	errPanic    = errors.New("panic")
)

// before router middlewares

func connLimiterMiddleware(next http.Handler, cw *ConnectionWatcher, openConnLimit int) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		n := cw.Count()
		if n >= int64(openConnLimit) {
			http.Error(w, http.StatusText(http.StatusTooManyRequests), http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, req)
	}
}

func rateLimiterMiddleware(next http.Handler, limiter *rate.Limiter) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		if !limiter.Allow() {
			http.Error(w, http.StatusText(http.StatusTooManyRequests), http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, req)
	}
}

func authMiddleware(next http.Handler, auth apiauth.Auth) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if auth != nil {
			if err := auth.Authorized(r); err != nil {
				http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
				return
			}
		}
		next.ServeHTTP(w, r)
	}
}

// panicLoggerMiddleware assigns a request ID, logs panics, replies with an error and re-panics for Sentry.
func panicLoggerMiddleware(next http.Handler, logger log.MetaLogger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		reqID := uuid.New().String()
		if hub := sentry.GetHubFromContext(r.Context()); hub != nil {
			hub.Scope().SetTag("request_id", reqID)
		}
		r = r.WithContext(context.WithValue(r.Context(), ContextRequestID, reqID))

		defer func() {
			e := recover()
			if e == nil {
				return
			}
			if e != http.ErrAbortHandler { //nolint:errorlint,err113
				logger.Error("PANIC",
					log.String("rid", reqID),
					log.String("method", r.Method),
					log.String("uri", r.RequestURI),
					log.String("panic", fmt.Sprint(e)),
					log.Stack("stack"),
				)
				logger.Flush()
				if !responseStarted(w) {
					_, _ = httpreply.Error(w, errInternal, http.StatusInternalServerError)
				}
			}
			panic(e)
		}()
		next.ServeHTTP(w, r)
	}
}

// responseStarted tells if the handler has already sent a part of the response.
// It relies on the response writer provided by the Sentry handler.
func responseStarted(w http.ResponseWriter) bool {
	rw, ok := w.(interface {
		Status() int // 200 if not yet sent
		BytesWritten() int
	})
	return ok && (rw.BytesWritten() > 0 || rw.Status() != http.StatusOK)
}

// recoverMiddleware stops panics which have already been logged and reported.
func recoverMiddleware(next http.Handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if e := recover(); e == http.ErrAbortHandler { //nolint:errorlint,err113
				panic(e) // a request to net/http to drop the connection
			}
		}()
		next.ServeHTTP(w, r)
	}
}

func corsMiddleware(next http.Handler, domain string) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", domain)
		w.Header().Set("Access-Control-Allow-Methods", "POST, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.Header().Set("Access-Control-Allow-Credentials", "true")

		if req.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		next.ServeHTTP(w, req)
	}
}

// after router middlewares

func instrumentationMiddleware(
	handler HandlerWithResult,
	logger log.MetaLogger,
	metrics *serviceMetrics,
	service, endpoint string,
	sessionGetter SessionDataGetter,
	clientIP *clientIPResolver,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()

		r.RemoteAddr = clientIP.resolve(r)

		reqID, _ := r.Context().Value(ContextRequestID).(string)
		// logging
		fields := []log.Field{
			log.String("method", r.Method),
			log.String("uri", r.RequestURI),
			log.String("remote", r.RemoteAddr),
			log.String("rid", reqID),
		}
		contextLogger := logger.With(fields...)
		defer contextLogger.Flush()

		ctx := context.WithValue(r.Context(), log.ContextMetaLogger, contextLogger)

		// metrics: must be collected even if the handler panics
		startTime := time.Now()
		err := errPanic
		defer func() { metrics.ScoreMethod(service, endpoint, startTime, err) }()

		if sessionGetter != nil { //nolint:nestif
			// query session data
			cookie, err := r.Cookie("SID")
			if err == nil {
				sessionData, err := sessionGetter(cookie.Value)
				if err != nil {
					contextLogger.Error("failed to get session data", log.Error(err))
				} else {
					ctx = context.WithValue(ctx, ContextSessionData, sessionData)
				}
			} else if errors.Is(err, http.ErrNoCookie) {
				contextLogger.Error("missing SID cookie")
			}
		}

		contextLogger.Info("start")
		startTime = time.Now()
		var code int
		code, err = handler(w, r.WithContext(ctx))
		contextLogger.Info("finish", log.Duration("took", time.Since(startTime)))
		// errorer
		if err != nil {
			contextLogger.Error("runtime", log.String("rid", reqID), log.Error(err), log.MainMessage())
			_, _ = httpreply.Error(w, err, code)
		}
	}
}
