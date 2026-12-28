package httpserver

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/bhmj/goblocks/gorillarouter"
	"github.com/bhmj/goblocks/log"
	"github.com/bhmj/goblocks/metrics"
	gbsentry "github.com/bhmj/goblocks/sentry"
	"github.com/getsentry/sentry-go"
	"github.com/stretchr/testify/assert"
)

// captureTransport stores Sentry events instead of sending them.
type captureTransport struct {
	sync.Mutex
	events []*sentry.Event
}

func (c *captureTransport) Configure(sentry.ClientOptions)        {}
func (c *captureTransport) Flush(time.Duration) bool              { return true }
func (c *captureTransport) FlushWithContext(context.Context) bool { return true }
func (c *captureTransport) Close()                                {}
func (c *captureTransport) SendEvent(e *sentry.Event) {
	c.Lock()
	defer c.Unlock()
	c.events = append(c.events, e)
}

func TestPanic(t *testing.T) {
	a := assert.New(t)

	sentryService, err := gbsentry.NewService(gbsentry.Config{})
	a.NoError(err)
	// same options as in the sentry service but with a capturing transport
	transport := &captureTransport{}
	options := sentry.CurrentHub().Client().Options()
	options.Dsn = "http://key@localhost/1"
	options.Transport = transport
	client, err := sentry.NewClient(options)
	a.NoError(err)
	sentry.CurrentHub().BindClient(client)

	registry, err := metrics.NewRegistry(metrics.Config{Namespace: "test"})
	a.NoError(err)
	logger := log.NewCapturingLogger()
	cfg := Config{RateLimit: 1000, OpenConnLimit: 100}
	srv, err := NewServer(cfg, metrics.Config{}, gorillarouter.New(), logger, registry, sentryService.GetHandler())
	a.NoError(err)
	impl, _ := srv.(*httpserver)
	defer impl.listener.Close()

	var rid string
	handle := func(name string, fn func(w http.ResponseWriter)) {
		srv.HandleFunc("svc", name, http.MethodGet, name, func(w http.ResponseWriter, r *http.Request) (int, error) {
			rid, _ = r.Context().Value(ContextRequestID).(string)
			fn(w)
			return http.StatusOK, nil
		}, nil)
	}
	handle("value", func(http.ResponseWriter) { panic("secret details") })
	handle("error", func(http.ResponseWriter) { panic(errors.New("boom")) })
	handle("started", func(w http.ResponseWriter) { _, _ = w.Write([]byte("partial")); panic("late") })
	handle("abort", func(http.ResponseWriter) { panic(http.ErrAbortHandler) })

	server := httptest.NewServer(impl.server.Handler)
	defer server.Close()
	get := func(path string) (int, string) {
		resp, err := http.Get(server.URL + "/" + path)
		a.NoError(err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		a.NoError(err)
		return resp.StatusCode, string(body)
	}

	for i, tt := range []struct{ path, panic string }{{"value", "secret details"}, {"error", "boom"}} {
		code, body := get(tt.path)
		a.Equal(http.StatusInternalServerError, code)
		a.JSONEq(`{"error":"internal server error"}`, body)

		entry := logger.LastEntry("error", "PANIC")
		a.NotEmpty(rid)
		a.True(entry.HasField("rid", rid))
		a.True(entry.HasField("panic", tt.panic))
		stack, _ := entry.Field("stack")
		a.Contains(stack.String, "panic_test.go", "stack must include the origin of the panic")

		a.Len(transport.events, i+1)
		a.Equal(rid, transport.events[i].Tags["request_id"])
	}

	code, body := get("started")
	a.Equal(http.StatusOK, code)
	a.Equal("partial", body, "nothing is appended to the started response")
	a.Len(transport.events, 3)

	_, err = http.Get(server.URL + "/abort")
	a.Error(err, "connection must be dropped")
	a.Len(transport.events, 3, "abort is not an error")

	recorder := httptest.NewRecorder()
	registry.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	a.Contains(recorder.Body.String(), `test_error_count{endpoint="value",service="svc"} 1`)
	a.Contains(recorder.Body.String(), `test_request_latency_count{endpoint="value",service="svc"} 1`)
}
