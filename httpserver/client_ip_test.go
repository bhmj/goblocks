package httpserver

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bhmj/goblocks/log"
	"github.com/stretchr/testify/assert"
)

func TestClientIP(t *testing.T) {
	proxies := []string{"10.0.0.0/8", "192.168.1.1", "fd00::/8"}
	tests := []struct {
		name    string
		peer    string
		xff     []string
		realIP  string
		trusted []string
		want    string
	}{
		{"direct IPv4", "203.0.113.7:1234", nil, "", proxies, "203.0.113.7"},
		{"direct IPv6 is not cut", "[2a02:1234::1]:1234", nil, "", proxies, "2a02:1234::1"},
		{"IPv4-mapped peer", "[::ffff:203.0.113.7]:1234", nil, "", proxies, "203.0.113.7"},
		{"nobody is trusted by default", "10.0.0.1:1", []string{"1.1.1.1"}, "2.2.2.2", nil, "10.0.0.1"},
		{"headers from untrusted peer", "203.0.113.7:1", []string{"1.1.1.1"}, "2.2.2.2", proxies, "203.0.113.7"},
		{"trusted proxy", "10.0.0.1:1", []string{"1.1.1.1"}, "", proxies, "1.1.1.1"},
		{"single trusted address", "192.168.1.1:1", []string{"1.1.1.1"}, "", proxies, "1.1.1.1"},
		{"IPv6 through IPv6 proxy", "[fd00::1]:1", []string{"2a02:1234::1"}, "", proxies, "2a02:1234::1"},
		{"spoofed prefix", "10.0.0.1:1", []string{"6.6.6.6, 1.1.1.1"}, "", proxies, "1.1.1.1"},
		{"spoofed prefix in repeated header", "10.0.0.1:1", []string{"6.6.6.6", "1.1.1.1, 10.0.0.2"}, "", proxies, "1.1.1.1"},
		{"all hops are trusted", "10.0.0.1:1", []string{"10.0.0.3, 10.0.0.2"}, "", proxies, "10.0.0.3"},
		{"garbage", "10.0.0.1:1", []string{"6.6.6.6, unknown"}, "", proxies, "10.0.0.1"},
		{"hops with ports", "10.0.0.1:1", []string{"[2a02::1]:443, 10.0.0.2:80"}, "", proxies, "2a02::1"},
		{"X-Real-IP", "10.0.0.1:1", nil, "1.1.1.1", proxies, "1.1.1.1"},
		{"invalid X-Real-IP", "10.0.0.1:1", nil, "boo", proxies, "10.0.0.1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resolver, err := newClientIPResolver(tt.trusted, log.NewNop())
			assert.NoError(t, err)
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = tt.peer
			for _, x := range tt.xff {
				r.Header.Add("X-Forwarded-For", x)
			}
			if tt.realIP != "" {
				r.Header.Set("X-Real-IP", tt.realIP)
			}
			assert.Equal(t, tt.want, resolver.resolve(r))
		})
	}
}

func TestInvalidTrustedProxies(t *testing.T) {
	for _, item := range []string{"", "boo", "10.0.0.0/33", "::ffff:10.0.0.0/104"} {
		_, err := parseTrustedProxies([]string{item})
		assert.Error(t, err, item)
	}
}
