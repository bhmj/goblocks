package httpserver

import (
	"fmt"
	"os"
	"time"

	"github.com/bhmj/goblocks/metrics"
	"golang.org/x/time/rate"
)

type UnknownCNBehavior string

const (
	UCNAllow UnknownCNBehavior = "allow"
	UCNWarn  UnknownCNBehavior = "warn"
	UCNBlock UnknownCNBehavior = "block"
)

// Config defines server parameters
type Config struct {
	Port             int            `yaml:"port" description:"Port number API listens on" default:"8080"`
	StatsPort        int            `yaml:"statsPort" description:"Port number stats server listens on" default:"8081"`
	UseTLS           bool           `yaml:"useTLS" description:"Use TLS for API calls"` //nolint:tagliatelle
	TLSCert          string         `yaml:"tlsCert" description:"API TLS cert location"`
	TLSKey           string         `yaml:"tlsKey" description:"API TLS key location" secret:"false"`
	TLSCA            string         `yaml:"tlsCA" description:"Optional CA certificate"` //nolint:tagliatelle
	TLSUseClientCert bool           `yaml:"tlsUseClientCert" description:"Require and verify client certificate"`
	TLSClientCA      string         `yaml:"tlsClientCA" description:"Certificate Authority file for checking the authenticity of client"` //nolint:tagliatelle
	CORS             bool           `yaml:"cors" description:"Allow CORS"`
	Domain           string         `yaml:"domain" description:"Domain for CORS Access-Control-Allow-Origin header"`
	Token            string         `yaml:"token" description:"Secret auth token" secret:"true"`
	TrustedProxies   []string       `yaml:"trustedProxies" description:"IP addresses or CIDR ranges of reverse proxies allowed to set X-Forwarded-For and X-Real-IP"`
	RateLimit        rate.Limit     `yaml:"rateLimit" description:"Rate limit (RPS)" default:"10000"`
	OpenConnLimit    int            `yaml:"openConnLimit" description:"Open incoming connection limit" default:"1000"`
	ReadTimeout      time.Duration  `yaml:"readTimeout" description:"Server read timeout (closes idle keep-alive connection)" default:"5m"`
	ShutdownTimeout  time.Duration  `yaml:"shutdownTimeout" description:"Server shutdown timeout" default:"2s"`
	Metrics          metrics.Config `yaml:"metrics" description:"Server metrics configuration"`
}

// Validate checks the configuration for consistency.
func (t *Config) Validate() error {
	if t.CORS && t.Domain == "" {
		return fmt.Errorf("domain must be set when CORS is enabled")
	}
	return nil
}

// CertFile returns filename of TLS certificate containing
// the server certificate alone or (for CA-based key) both
// CA certificate and server certificate.
func (t *Config) CertFile() (string, error) {
	ca, err := os.ReadFile(t.TLSCA)
	if os.IsNotExist(err) {
		return t.TLSCert, nil
	}
	if err != nil {
		return "", fmt.Errorf("read CA certificate: %w", err)
	}
	cert, err := os.ReadFile(t.TLSCert)
	if err != nil {
		return "", fmt.Errorf("read server certificate: %w", err)
	}
	f, err := os.CreateTemp("", "")
	if err != nil {
		return "", fmt.Errorf("create temporary file for CA and server certificate: %w", err)
	}
	defer f.Close()
	_, err = f.Write(cert)
	if err != nil {
		return "", fmt.Errorf("append server certificate: %w", err)
	}
	_, err = f.WriteString("\n")
	if err != nil {
		return "", fmt.Errorf("append certificate separator: %w", err)
	}
	_, err = f.Write(ca)
	if err != nil {
		return "", fmt.Errorf("append CA certificate: %w", err)
	}
	return f.Name(), f.Close()
}
