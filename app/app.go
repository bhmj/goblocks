package app

import (
	"context"
	"errors"
	"fmt"
	syslog "log"
	"os"
	"os/signal"
	"os/user"
	"reflect"
	"regexp"
	"sync"
	"syscall"
	"time"

	"github.com/bhmj/goblocks/appstatus"
	"github.com/bhmj/goblocks/gorillarouter"
	"github.com/bhmj/goblocks/httpserver"
	"github.com/bhmj/goblocks/lifecycle"
	"github.com/bhmj/goblocks/log"
	"github.com/bhmj/goblocks/metrics"
	"github.com/bhmj/goblocks/sentry"
	"github.com/bhmj/goblocks/statserver"
	"go.uber.org/automaxprocs/maxprocs"
)

var (
	errInvalidServiceName = errors.New("service name must match the unquoted yaml key format (e.g. [a-zA-Z_]+)")
	errEmptyConfig        = errors.New("config is empty or invalid YAML document")
)

const sentryFlushTimeout = 2 * time.Second

type application struct {
	services    map[string]Service
	serviceDefs map[string]registeredService
	logger      log.MetaLogger
	cfg         *Config
	cfgPath     string
	httpServer  httpserver.Server
	statServer  statserver.Server
}

type registeredService struct {
	Name    string
	Config  any
	Factory ServiceFactory
}

// New creates a new Application instance
func New(appName, appVersion string) Application {
	currentUser, err := user.Current()
	if err != nil {
		syslog.Fatal(err.Error())
	}
	syslog.Printf("Starting %s, version %s\n", appName, appVersion)
	syslog.Printf("username: %s, uid: %s, gid: %s", currentUser.Username, currentUser.Uid, currentUser.Gid)

	return &application{cfg: &Config{}}
}

// RegisterService registers a service with the application
func (a *application) RegisterService(name string, cfg any, factory ServiceFactory) error {
	reName := regexp.MustCompile("[a-zA-Z][a-zA-Z_]*")
	if !reName.MatchString(name) {
		return errInvalidServiceName
	}
	if a.serviceDefs == nil {
		a.serviceDefs = make(map[string]registeredService)
	}

	vcfg := cfg
	rv := reflect.ValueOf(cfg)
	if rv.Kind() != reflect.Pointer {
		v := reflect.New(rv.Type())
		v.Elem().Set(rv)
		vcfg = v.Interface()
	}

	a.serviceDefs[name] = registeredService{
		Name:    name,
		Config:  vcfg,
		Factory: factory,
	}
	return nil
}

// Run starts the application. config is optional explicit config. If nil, config is read from file.
func (a *application) Run(config any) {
	// set GOMAXPROCS
	if _, err := maxprocs.Set(maxprocs.Logger(syslog.Printf)); err != nil {
		syslog.Fatal("failed to set GOMAXPROCS", "error", err)
	}

	// config
	if config != nil {
		a.readConfigStruct(config)
	} else {
		a.readConfigFile()
	}

	// app status
	appStatus := appstatus.New()
	appReporter, _ := appStatus.GetServiceReporter("app")

	// metrics registry
	metricsRegistry, err := metrics.NewRegistry(a.cfg.HTTP.Metrics)
	if err != nil {
		syslog.Fatal("metrics: %w", err)
	}

	// logger
	logger, err := log.New(a.cfg.LogLevel, false)
	if err != nil {
		syslog.Fatal(err.Error())
	}

	// sentry
	sentryService, err := sentry.NewService(a.cfg.Sentry)
	if err != nil {
		logger.Fatal("create sentry service", log.Error(err))
	}

	// router
	router := gorillarouter.New()

	// app + metrics http servers
	a.httpServer, err = httpserver.NewServer(a.cfg.HTTP, a.cfg.HTTP.Metrics, router, logger, metricsRegistry, sentryService.GetHandler())
	if err != nil {
		logger.Fatal("create app http server", log.Error(err))
	}
	a.statServer = statserver.New(a.cfg.HTTP.StatsPort, logger, appStatus, metricsRegistry.Handler())
	if err != nil {
		logger.Fatal("create stats http server", log.Error(err))
	}

	a.logger = logger

	// create services
	a.services = make(map[string]Service)
	for name, reg := range a.serviceDefs {
		serviceReporter, err := appStatus.GetServiceReporter(name)
		if err != nil {
			logger.Fatal("create service reporter", log.String("service", name), log.Error(err))
		}
		options := Options{
			Logger:          a.logger,
			MetricsRegistry: metricsRegistry,
			ServiceReporter: serviceReporter,
			Production:      a.cfg.Production,
			ConfigPath:      a.cfgPath,
		}
		service, err := reg.Factory(reg.Config, options)
		if err != nil {
			logger.Fatal("create service", log.String("service", name), log.Error(err))
		}
		a.services[name] = service
	}

	a.runEverything(appReporter)

	sentryService.Flush(sentryFlushTimeout) // deliver pending events
	a.logger.Sync()                         //nolint:errcheck
}

// runEverything starts the servers and services, waits for a signal or a failure and shuts everything down:
// not ready -> shutdown delay -> drain HTTP -> stop services -> release resources (DB) -> stop stats server.
func (a *application) runEverything(appReporter appstatus.ServiceStatusReporter) {
	// each group has its own context to be stopped separately
	statCtx, stopStat := context.WithCancel(context.Background())
	defer stopStat()
	httpCtx, stopHTTP := context.WithCancel(context.Background())
	defer stopHTTP()
	serviceCtx, stopServices := context.WithCancel(context.Background())
	defer stopServices()
	serviceCtx, closers := lifecycle.WithClosers(serviceCtx)

	// any failure initiates shutdown
	failedCtx, fail := context.WithCancelCause(context.Background())
	defer fail(nil)
	run := func(wg *sync.WaitGroup, fn func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := fn(); err != nil {
				fail(err)
			}
		}()
	}

	// handlers must be registered before the server starts
	for name, service := range a.services {
		a.addHandlers(name, service.GetHandlers(), service.GetSessionData)
	}

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT)
	defer signal.Stop(signals)

	var statGroup, httpGroup, serviceGroup sync.WaitGroup
	run(&statGroup, func() error {
		if err := a.statServer.Run(statCtx); err != nil {
			return fmt.Errorf("prometheus server: %w", err)
		}
		return nil
	})
	run(&httpGroup, func() error {
		if err := a.httpServer.Run(httpCtx); err != nil {
			return fmt.Errorf("api server: %w", err)
		}
		return nil
	})
	for _, service := range a.services {
		run(&serviceGroup, func() error { return service.Run(serviceCtx) })
	}

	appReporter.Ready()

	select {
	case <-failedCtx.Done():
		a.logger.Error("shutting down on failure", log.Error(context.Cause(failedCtx)))
	case sig := <-signals:
		a.logger.Info("signal received", log.String("signal", sig.String()))
	}
	signal.Stop(signals) // the second signal terminates the app immediately

	appReporter.NotReady()
	a.logger.Info("shutting down", log.Duration("shutdown delay", a.cfg.ShutdownDelay), log.MainMessage())
	a.logger.Flush()
	time.Sleep(a.cfg.ShutdownDelay) // wait until k8s get to know it: see readinessProbe/periodSeconds in k8s config

	stopHTTP()
	httpGroup.Wait() // limited by HTTP shutdown timeout

	stopServices()
	stopped := waitFor(serviceGroup.Wait, a.cfg.HTTP.ShutdownTimeout)
	if !waitFor(closers.Close, a.cfg.HTTP.ShutdownTimeout) {
		a.logger.Warn("resources were not released in time")
	}
	// closing the DB interrupts running queries, so the services stuck on them can finish now
	if !stopped && !waitFor(serviceGroup.Wait, a.cfg.HTTP.ShutdownTimeout) {
		a.logger.Warn("services did not stop in time")
	}

	stopStat()
	statGroup.Wait()

	if err := context.Cause(failedCtx); err != nil {
		a.logger.Error("terminated with error", log.Error(err))
		return
	}

	a.logger.Info("terminated successfully")
}

// waitFor calls fn and waits for it to return. It returns false on timeout.
func waitFor(fn func(), timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

func (a *application) addHandlers(service string, handlers []HandlerDefinition, sessionGetter httpserver.SessionDataGetter) {
	for _, h := range handlers {
		var getter httpserver.SessionDataGetter // nil: do not query user storage
		if h.Options.SIDRequired {
			if sessionGetter == nil {
				a.logger.Fatal("SID required but no session getter provided", log.String("service", service), log.String("endpoint", h.Endpoint))
			}
			getter = sessionGetter
		}
		a.httpServer.HandleFunc(service, h.Endpoint, h.Method, h.Path, h.Func, getter)
	}
}
