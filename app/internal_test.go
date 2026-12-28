package app

import (
	"bytes"
	"context"
	"io"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/bhmj/goblocks/appstatus"
	"github.com/bhmj/goblocks/httpserver"
	"github.com/bhmj/goblocks/lifecycle"
	"github.com/bhmj/goblocks/log"
	"github.com/stretchr/testify/assert"
	"gopkg.in/yaml.v3"
)

func TestWriteConfigRedactsSecrets(t *testing.T) {
	a := assert.New(t)

	type nested struct {
		Password string            `yaml:"password"`
		Empty    string            `yaml:"emptySecret"`
		Host     string            `yaml:"host"`
		Tokens   []string          `yaml:"tokens"`
		Env      map[string]string `yaml:"env"`
	}
	type inlined struct {
		TOTPKey string `yaml:"totpKey"`
	}
	type config struct {
		Inlined    inlined `yaml:",inline"`
		Nested     *nested `yaml:"nested"`
		ConnString string  `yaml:"connString"`
		Mode       string  `yaml:"mode" description:"Cookie secret, or off"`
		Tagged     int     `yaml:"tagged" secret:"true"`
		KeyPath    string  `yaml:"pathToKey" secret:"false"`
		Insecure   bool    `yaml:"noPassword"`
		URL        string  `yaml:"url"`
		PlainURL   string  `yaml:"plainURL"`
	}
	testApp := &application{cfg: &Config{}, serviceDefs: map[string]registeredService{"svc": {Name: "svc", Config: &config{
		Inlined: inlined{TOTPKey: "s3cr3t-1"},
		Nested: &nested{
			Password: "s3cr3t-2", Host: "example.com", Tokens: []string{"s3cr3t-3"},
			Env: map[string]string{"API_KEY": "s3cr3t-4", "REGION": "eu"},
		},
		ConnString: "s3cr3t-5",
		Mode:       "s3cr3t-6",
		Tagged:     987654,
		KeyPath:    "/etc/key.pem",
		Insecure:   true,
		URL:        "amqp://user:s3cr3t-7@host/",
		PlainURL:   "https://example.com/",
	}}}}
	testApp.cfg.HTTP.Token = "s3cr3t-8"
	testApp.cfg.HTTP.TLSKey = "/etc/tls.key"
	testApp.cfg.Sentry.DSN = "https://s3cr3t-9@sentry.io/1"

	var buf bytes.Buffer
	a.NoError(testApp.writeConfig(&buf))
	a.NotContains(buf.String(), "s3cr3t")
	a.NotContains(buf.String(), "987654")

	var out map[string]map[string]any
	a.NoError(yaml.Unmarshal(buf.Bytes(), &out))
	svc := out["svc"]
	a.Equal(redacted, svc["totpKey"])
	a.Equal("/etc/key.pem", svc["pathToKey"])
	a.Equal(true, svc["noPassword"])
	a.Equal("https://example.com/", svc["plainURL"])
	n, _ := svc["nested"].(map[string]any)
	a.Equal("example.com", n["host"])
	a.Equal("", n["emptySecret"], "unset secrets are visible")
	a.Equal(map[string]any{"API_KEY": redacted, "REGION": "eu"}, n["env"])
	a.Equal("/etc/tls.key", out["app"]["http"].(map[string]any)["tlsKey"])
}

// recorder logs the sequence of events.
type recorder struct {
	sync.Mutex
	events []string
}

func (r *recorder) add(event string) {
	r.Lock()
	defer r.Unlock()
	r.events = append(r.events, event)
}

type fakeHTTPServer struct {
	rec     *recorder
	getters []httpserver.SessionDataGetter
}

func (f *fakeHTTPServer) Run(ctx context.Context) error {
	<-ctx.Done()
	f.rec.add("http drain")
	time.Sleep(20 * time.Millisecond)
	f.rec.add("http stopped")
	return nil
}

func (f *fakeHTTPServer) HandleFunc(_, _, _, _ string, _ httpserver.HandlerWithResult, getter httpserver.SessionDataGetter) {
	f.getters = append(f.getters, getter)
}

type fakeStatServer struct{ rec *recorder }

func (f *fakeStatServer) Run(ctx context.Context) error {
	<-ctx.Done()
	f.rec.add("stat stopped")
	return nil
}
func (f *fakeStatServer) Shutdown(context.Context) error { return nil }

type fakeService struct {
	rec     *recorder
	started chan struct{}
	err     error
}

func (f *fakeService) GetSessionData(string) (any, error) { return nil, nil }
func (f *fakeService) GetHandlers() []HandlerDefinition   { return nil }
func (f *fakeService) Run(ctx context.Context) error {
	lifecycle.OnShutdown(ctx, func() { f.rec.add("db closed") })
	close(f.started)
	if f.err != nil {
		return f.err
	}
	<-ctx.Done()
	time.Sleep(20 * time.Millisecond)
	f.rec.add("service stopped")
	return nil
}

type fakeReporter struct {
	appstatus.ServiceStatusReporter
	rec *recorder
}

func (f *fakeReporter) Ready()    {}
func (f *fakeReporter) NotReady() { f.rec.add("not ready") }

func newFakeApp(rec *recorder, svc *fakeService) *application {
	cfg := &Config{ShutdownDelay: 50 * time.Millisecond}
	cfg.HTTP.ShutdownTimeout = time.Second
	return &application{
		cfg:        cfg,
		logger:     log.NewNop(),
		httpServer: &fakeHTTPServer{rec: rec},
		statServer: &fakeStatServer{rec: rec},
		services:   map[string]Service{"svc": svc},
	}
}

func TestShutdownOrder(t *testing.T) {
	rec := &recorder{}
	svc := &fakeService{rec: rec, started: make(chan struct{})}
	go func() {
		<-svc.started
		_ = syscall.Kill(syscall.Getpid(), syscall.SIGTERM)
	}()
	started := time.Now()
	newFakeApp(rec, svc).runEverything(&fakeReporter{rec: rec})
	assert.GreaterOrEqual(t, time.Since(started), 90*time.Millisecond)
	assert.Equal(t, []string{"not ready", "http drain", "http stopped", "service stopped", "db closed", "stat stopped"}, rec.events)
}

func TestShutdownOnServiceFailure(t *testing.T) {
	rec := &recorder{}
	svc := &fakeService{rec: rec, started: make(chan struct{}), err: io.ErrUnexpectedEOF}
	newFakeApp(rec, svc).runEverything(&fakeReporter{rec: rec})
	assert.Equal(t, []string{"not ready", "http drain", "http stopped", "db closed", "stat stopped"}, rec.events)
}

func TestSessionGetterIsPerHandler(t *testing.T) {
	server := &fakeHTTPServer{}
	a := &application{httpServer: server, logger: log.NewNop()}
	sid := HandlerDefinition{Options: HandlerOptions{SIDRequired: true}}
	a.addHandlers("svc", []HandlerDefinition{sid, {}, sid}, func(string) (any, error) { return "data", nil })
	assert.Len(t, server.getters, 3)
	assert.NotNil(t, server.getters[0])
	assert.Nil(t, server.getters[1])
	assert.NotNil(t, server.getters[2])
}
