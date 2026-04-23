package httpClient

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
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
	client       *resty.Client
	ctx          context.Context
	logger       Logger
	timeout      time.Duration
	userAgent    string
	retry        int
	retryWait    time.Duration
	retryMaxWait time.Duration
	tlsConfig    *tls.Config
	logRequest   bool
	logResponse  bool
	checkCode    bool
}

func Client(ctx context.Context) *HTTPClient {
	c := &HTTPClient{
		client:      resty.NewWithClient(&http.Client{Transport: defaultTransport}),
		ctx:         ctx,
		logRequest:  true,
		logResponse: true,
	}
	if defaultConfig != nil {
		c.timeout = defaultConfig.Timeout
		c.userAgent = defaultConfig.UserAgent
		c.retry = defaultConfig.RetryCount
		c.retryWait = defaultConfig.RetryWaitTime
		c.retryMaxWait = defaultConfig.RetryMaxWaitTime
	}
	if defaultLogger != nil {
		c.logger = defaultLogger
		c.client.OnAfterResponse(c.onAfterResponse())
		c.client.OnError(c.onError())
		c.client.AddRetryHook(c.onRetry())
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

func (c *HTTPClient) RetryWaitTime(d time.Duration) *HTTPClient {
	c.retryWait = d
	return c
}

func (c *HTTPClient) RetryMaxWaitTime(d time.Duration) *HTTPClient {
	c.retryMaxWait = d
	return c
}

func (c *HTTPClient) TLSConfig(cfg *tls.Config) *HTTPClient {
	c.tlsConfig = cfg
	return c
}

func (c *HTTPClient) Transport(t http.RoundTripper) *HTTPClient {
	c.client.SetTransport(t)
	return c
}

func (c *HTTPClient) UserAgent(ua string) *HTTPClient {
	c.userAgent = ua
	return c
}

func (c *HTTPClient) Headers(headers map[string]string) *HTTPClient {
	c.client.SetHeaders(headers)
	return c
}

func (c *HTTPClient) LogRequest(enabled bool) *HTTPClient {
	c.logRequest = enabled
	return c
}

func (c *HTTPClient) LogResponse(enabled bool) *HTTPClient {
	c.logResponse = enabled
	return c
}

func (c *HTTPClient) CheckHttpCode(enabled bool) *HTTPClient {
	c.checkCode = enabled
	return c
}

func (c *HTTPClient) Request() *resty.Request {
	if c.userAgent != "" {
		c.client.SetHeader("User-Agent", c.userAgent)
	}

	traceID, _ := c.ctx.Value("trace").(string)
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

	return c.client.
		SetTimeout(c.timeout).
		SetRetryCount(retryCount).
		SetRetryWaitTime(c.retryWait).
		SetRetryMaxWaitTime(c.retryMaxWait).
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
			"request_attempt": r.Request.Attempt,
		}
		if c.logRequest {
			fields["request_query"] = r.Request.QueryParam.Encode()
			fields["request_body"] = r.Request.Body
		}
		if c.logResponse {
			fields["response"] = r.String()
		}
		c.logger.Info(r.Request.Context(), "http request", fields)

		if c.checkCode && !r.IsSuccess() {
			return errors.New(fmt.Sprintf("http %d: %s", r.StatusCode(), r.Status()))
		}
		return nil
	}
}

func (c *HTTPClient) onError() resty.ErrorHook {
	return func(r *resty.Request, err error) {
		fields := map[string]any{
			"request_method":  r.Method,
			"request_uri":     r.URL,
			"error":           err.Error(),
			"request_attempt": r.Attempt,
		}
		if r.RawRequest != nil {
			fields["host"] = r.RawRequest.Host
		}
		if c.logRequest {
			fields["request_query"] = r.QueryParam.Encode()
			fields["request_body"] = r.Body
		}
		c.logger.Error(r.Context(), "http request error", fields)
	}
}

func (c *HTTPClient) onRetry() resty.OnRetryFunc {
	return func(r *resty.Response, err error) {
		fields := map[string]any{
			"request_method":  r.Request.Method,
			"request_uri":     r.Request.URL,
			"request_attempt": r.Request.Attempt,
			"latency_ms":      r.Time().Seconds() * 1000,
		}
		if err != nil {
			fields["error"] = err.Error()
		}
		if r.RawResponse != nil {
			fields["status"] = r.StatusCode()
		}
		c.logger.Warn(r.Request.Context(), "http retry", fields)
	}
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
