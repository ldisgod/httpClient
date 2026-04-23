package httpClient

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"fmt"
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
		c.client.OnAfterResponse(c.onAfterResponse())
		c.client.OnError(c.onError())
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

func (c *HTTPClient) Request() *resty.Request {
	if c.userAgent != "" {
		c.client.SetHeader("User-Agent", c.userAgent)
	}

	traceID, _ := c.ctx.Value("trace_id").(string)
	if traceID == "" {
		traceID = randomHex(8)
	}
	requestID, _ := c.ctx.Value("request_id").(string)
	if requestID == "" {
		requestID = randomHex(4)
	}

	c.client.SetHeader("Trace-Id", traceID)
	c.client.SetHeader("Request-Id", requestID)
	c.client.SetHeader("Uber-Trace-Id", fmt.Sprintf("%s:%s::1", traceID, requestID))

	if c.tlsConfig != nil {
		c.client.SetTLSClientConfig(c.tlsConfig)
	}

	retryCount := c.retry
	if retryCount < 0 {
		retryCount = 0
	}

	retryWait := 100 * time.Millisecond
	retryMaxWait := 2 * time.Second
	if defaultConfig != nil {
		retryWait = defaultConfig.RetryWaitTime
		retryMaxWait = defaultConfig.RetryMaxWaitTime
	}

	return c.client.
		SetTimeout(c.timeout).
		SetRetryCount(retryCount).
		SetRetryWaitTime(retryWait).
		SetRetryMaxWaitTime(retryMaxWait).
		R().
		SetContext(c.ctx)
}

func (c *HTTPClient) onAfterResponse() resty.ResponseMiddleware {
	return func(_ *resty.Client, r *resty.Response) error {
		fields := map[string]any{
			"request_method":  r.Request.Method,
			"request_uri":     r.Request.URL,
			"host":            r.RawResponse.Request.Host,
			"status":          r.StatusCode(),
			"latency_ms":      r.Time().Seconds() * 1000,
			"request_query":   r.Request.QueryParam.Encode(),
			"request_body":    r.Request.Body,
			"response":        r.String(),
			"request_attempt": r.Request.Attempt,
			"x_request_id":    r.Header().Get("Request-Id"),
		}
		c.logger.Info(r.Request.Context(), "http request", fields)
		return nil
	}
}

func (c *HTTPClient) onError() resty.ErrorHook {
	return func(r *resty.Request, err error) {
		fields := map[string]any{
			"request_method":  r.Method,
			"request_uri":     r.URL,
			"error":           err.Error(),
			"request_query":   r.QueryParam.Encode(),
			"request_body":    r.Body,
			"request_attempt": r.Attempt,
		}
		if r.RawRequest != nil {
			fields["host"] = r.RawRequest.Host
		}
		c.logger.Error(r.Context(), "http request error", fields)
	}
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
