// Package telemetry exports request and application spans over OTLP. It
// owns its providers and shutdown cycle without changing global OTel state.
package telemetry

import (
	"cmp"
	"errors"
	"math"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/db"
)

type Config struct {
	RetryQueue                 db.DeliveryQueue
	MaxAttempts                int
	Service, Version           string
	Enabled, Disabled          bool
	Endpoint, Protocol, APIKey string
	Sample                     float64
	Capacity, Batch            int
	Delay, Timeout             time.Duration
}

var errConfig = errors.New("invalid OTLP trace configuration")
var errExport = errors.New("OTLP trace export failed")

func FromEnv(service string) Config {
	env := os.Getenv
	number := func(name string, fallback int) int {
		n, err := strconv.Atoi(env(name))
		if err != nil || n <= 0 {
			return fallback
		}
		return n
	}
	c := Config{MaxAttempts: number("OPS_TRACE_EXPORT_MAX_ATTEMPTS", 6), Service: cmp.Or(env("OTEL_SERVICE_NAME"), service), Version: "1.21.1",
		Protocol: strings.ToLower(cmp.Or(env("OTEL_EXPORTER_OTLP_TRACES_PROTOCOL"), env("OTEL_EXPORTER_OTLP_PROTOCOL"), "http")),
		APIKey:   env("OTLP_API_KEY"), Sample: 0.1,
		Capacity: number("OTEL_MAX_QUEUE_SIZE", 2048), Batch: number("OTEL_MAX_EXPORT_BATCH_SIZE", 512),
		Delay:   time.Duration(number("OTEL_BATCH_EXPORT_SCHEDULE_DELAY", 5000)) * time.Millisecond,
		Timeout: time.Duration(number("OTEL_BATCH_EXPORT_TIMEOUT", 10000)) * time.Millisecond}
	if sample, err := strconv.ParseFloat(env("OTEL_SAMPLING_RATE"), 64); err == nil && !math.IsNaN(sample) && sample >= 0 && sample <= 1 {
		c.Sample = sample
	}
	c.Batch = min(c.Capacity, c.Batch)
	standard := env("OTEL_EXPORTER_OTLP_ENDPOINT")
	explicit := env("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT")
	c.Enabled = standard != "" || explicit != ""
	if v, ok := os.LookupEnv("ENABLE_OTEL"); ok {
		c.Enabled, _ = strconv.ParseBool(v)
	}
	if disabled, _ := strconv.ParseBool(env("OTEL_SDK_DISABLED")); disabled {
		c.Enabled, c.Disabled = false, true
	}
	if c.Protocol == "grpc" {
		c.Endpoint = cmp.Or(explicit, standard, env("OTLP_BASE_ENDPOINT"), "http://localhost:4317")
		if !strings.Contains(c.Endpoint, "://") {
			c.Endpoint = "http://" + c.Endpoint
		}
	} else {
		base := cmp.Or(standard, env("OTLP_BASE_ENDPOINT"), "http://localhost:4318")
		c.Endpoint = cmp.Or(explicit, env("OTLP_TRACE_ENDPOINT"), strings.TrimRight(base, "/")+"/v1/traces")
	}
	return c
}

func endpoint(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "https" && u.Scheme != "http" {
		return nil, errConfig
	}
	return u, nil
}
