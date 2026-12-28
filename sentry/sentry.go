package sentry

import (
	"fmt"
	"net/http"
	"time"

	"github.com/getsentry/sentry-go"
	sentryhttp "github.com/getsentry/sentry-go/http"
)

type Service struct {
	Handler *sentryhttp.Handler
}

type Config struct {
	DSN string `long:"dsn" env:"DSN" description:"DSN string" secret:"true"`
}

func NewService(conf Config) (*Service, error) {
	err := sentry.Init(sentry.ClientOptions{
		Dsn:              conf.DSN,
		AttachStacktrace: true,
		BeforeSend: func(event *sentry.Event, hint *sentry.EventHint) *sentry.Event {
			if hint != nil && hint.RecoveredException == http.ErrAbortHandler { //nolint:errorlint,err113
				return nil // deliberate abort, not a failure
			}
			return event
		},
	})
	if err != nil {
		return nil, fmt.Errorf("sentry init: %w", err)
	}

	return &Service{
		Handler: sentryhttp.New(sentryhttp.Options{Repanic: true}), // recovered by httpserver,
	}, nil
}

func (srv *Service) GetHandler() *sentryhttp.Handler {
	return srv.Handler
}

func (srv *Service) Flush(timeout time.Duration) bool {
	return sentry.Flush(timeout)
}
