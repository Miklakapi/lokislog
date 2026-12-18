package lokislog

import (
	"cmp"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const defaultTimeout = 3 * time.Second

// Config can be a part of the application's own YAML configuration.
type Config struct {
	URL                string            `yaml:"url"`
	Timeout            time.Duration     `yaml:"timeout"` // Default 3s.
	BasicAuth          *BasicAuth        `yaml:"basic_auth"`
	CAFile             string            `yaml:"ca_file"` // For a certificate from a local CA.
	InsecureSkipVerify bool              `yaml:"insecure_skip_verify"`
	Labels             map[string]string `yaml:"labels"` // Added to job and host.
}

type BasicAuth struct {
	Username string `yaml:"username"`
	Password string `yaml:"password"`
}

// Validate starts every error with the name of the wrong option.
func (c Config) Validate() error {
	if u, err := url.Parse(strings.TrimSpace(c.URL)); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("url must be an http or https URL (got: %q)", c.URL)
	}
	if c.Timeout < 0 {
		return errors.New("timeout must be positive (e.g. 3s)")
	}
	if c.BasicAuth != nil && c.BasicAuth.Username == "" {
		return errors.New("basic_auth.username is required")
	}

	return nil
}

func (c Config) client() (*http.Client, error) {
	tlsConfig := &tls.Config{InsecureSkipVerify: c.InsecureSkipVerify}

	if c.CAFile != "" {
		certificate, err := os.ReadFile(c.CAFile)
		if err != nil {
			return nil, err
		}

		tlsConfig.RootCAs = x509.NewCertPool()
		if !tlsConfig.RootCAs.AppendCertsFromPEM(certificate) {
			return nil, fmt.Errorf("no certificate in %s", c.CAFile)
		}
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = tlsConfig

	return &http.Client{
		Timeout:   cmp.Or(c.Timeout, defaultTimeout),
		Transport: transport,
		// A followed redirect can turn the POST into a GET, whose success would look like a delivery.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}
