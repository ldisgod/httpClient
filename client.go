package httpClient

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/go-resty/resty/v2"
)

var defaultTransport = &http.Transport{
	Proxy: http.ProxyFromEnvironment,
	DialContext: (&net.Dialer{
		KeepAlive: 15 * time.Second,
	}).DialContext,
	MaxIdleConnsPerHost: 500,
	MaxIdleConns:        2000,
	IdleConnTimeout:     5 * time.Minute,
}

var (
	defaultConfig *Config
	defaultLogger Logger
	defaultOnce   sync.Once
)

func Init(cfg Config, logger Logger) {
	defaultOnce.Do(func() {
		if cfg.UserAgent == "" {
			cfg.UserAgent = "Go-HTTPClient"
		}
		if cfg.Timeout == 0 {
			cfg.Timeout = 500 * time.Millisecond
		}
		if cfg.RetryCount == 0 {
			cfg.RetryCount = 2
		}
		if cfg.RetryWaitTime == 0 {
			cfg.RetryWaitTime = 100 * time.Millisecond
		}
		if cfg.RetryMaxWaitTime == 0 {
			cfg.RetryMaxWaitTime = 2 * time.Second
		}
		defaultConfig = &cfg
		defaultLogger = logger
	})
}

type HTTPClient struct {
	client    *resty.Client
	ctx       context.Context
	logger    Logger
	timeout   time.Duration
	userAgent string
	retry     int
	tlsConfig *tls.Config
}

func Client(ctx context.Context) *HTTPClient {
	c := &HTTPClient{
		client: resty.NewWithClient(&http.Client{Transport: defaultTransport}),
		ctx:    ctx,
	}
	if defaultConfig != nil {
		c.timeout = defaultConfig.Timeout
		c.userAgent = defaultConfig.UserAgent
		c.retry = defaultConfig.RetryCount
	}
	if defaultLogger != nil {
		c.logger = defaultLogger
	}
	return c
}

func (c *HTTPClient) Timeout(t time.Duration) *HTTPClient {
	c.timeout = t
	return c
}

func (c *HTTPClient) RetryCount(n int) *HTTPClient {
	c.retry = n
	return c
}

func (c *HTTPClient) TLSConfig(cfg *tls.Config) *HTTPClient {
	c.tlsConfig = cfg
	return c
}

func (c *HTTPClient) Logger(l Logger) *HTTPClient {
	c.logger = l
	return c
}

func (c *HTTPClient) Request() *resty.Request {
	if c.userAgent != "" {
		c.client.SetHeader("User-Agent", c.userAgent)
	}

	// inject trace headers from context
	if traceID, ok := c.ctx.Value("trace_id").(string); ok && traceID != "" {
		c.client.SetHeader("Trace-Id", traceID)
	}
	if requestID, ok := c.ctx.Value("request_id").(string); ok && requestID != "" {
		c.client.SetHeader("Request-Id", requestID)
	}

	// logging hooks
	if c.logger != nil {
		c.client.OnAfterResponse(c.onAfterResponse())
		c.client.OnError(c.onError())
	}

	if c.tlsConfig != nil {
		c.client.SetTLSClientConfig(c.tlsConfig)
	}

	retryCount := c.retry
	if retryCount < 0 {
		retryCount = 0
	}

	return c.client.
		SetTimeout(c.timeout).
		SetRetryCount(retryCount).
		R().
		SetContext(c.ctx)
}

func (c *HTTPClient) onAfterResponse() resty.ResponseMiddleware {
	return func(_ *resty.Client, r *resty.Response) error {
		fields := map[string]any{
			"request_method": r.Request.Method,
			"request_uri":    r.Request.URL,
			"status":         r.StatusCode(),
			"latency_ms":     r.Time().Seconds() * 1000,
		}
		c.logger.Info(r.Request.Context(), "http request", fields)
		return nil
	}
}

func (c *HTTPClient) onError() resty.ErrorHook {
	return func(r *resty.Request, err error) {
		fields := map[string]any{
			"request_method": r.Method,
			"request_uri":    r.URL,
			"error":          err.Error(),
		}
		c.logger.Error(r.Context(), "http request error", fields)
	}
}
