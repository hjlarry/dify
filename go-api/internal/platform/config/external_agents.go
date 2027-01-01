package config

import (
	"os"
	"strconv"
)

// ExternalAgents gates new executions independently from access to saved assets.
type ExternalAgents struct {
	Enabled, Drain                                  bool
	Limits                                          ExternalLimits
	BackgroundInitial, BackgroundMax, IOConcurrency int
}

type ExternalFileLimits struct {
	Count    int `json:"max_files"`
	Document int `json:"max_document_bytes"`
	Image    int `json:"max_image_bytes"`
	Total    int `json:"max_total_bytes"`
}

type ExternalLimits struct {
	NodeWait             int                `json:"node_wait_default_seconds"`
	MaxNodeWait          int                `json:"node_wait_max_seconds"`
	Budget               int                `json:"logical_budget_seconds"`
	Connect              int                `json:"connect_timeout_seconds"`
	Timeout              int                `json:"request_timeout_seconds"`
	SSEWindow            int                `json:"sse_window_seconds"`
	Poll                 int                `json:"poll_interval_seconds"`
	CancelWindow         int                `json:"cancellation_window_seconds"`
	Retries              int                `json:"default_retries"`
	MaxRetries           int                `json:"max_retries"`
	RetryInterval        int                `json:"retry_interval_seconds"`
	MaxFiles             int                `json:"max_files"`
	Document             int                `json:"document_bytes"`
	Image                int                `json:"image_bytes"`
	Total                int                `json:"total_file_bytes"`
	Verification         int                `json:"verification_seconds"`
	Tracking             int                `json:"tracking_seconds"`
	MaxQueries           int                `json:"max_background_queries"`
	WorkspaceConcurrency int                `json:"workspace_query_concurrency"`
	EndpointConcurrency  int                `json:"endpoint_query_concurrency"`
	QueryDefer           int                `json:"query_defer_seconds"`
	Unsubmitted          int                `json:"unsubmitted_file_seconds"`
	TestRetention        int                `json:"test_data_seconds"`
	Files                ExternalFileLimits `json:"files"`
}

func loadExternalAgents() ExternalAgents {
	const prefix = "EXTERNAL_AGENTS_"
	bounded := func(name string, fallback, ceiling int) int { return min(envIntOr(prefix+name, fallback), ceiling) }
	// Zero explicitly disables the file class. An absent setting uses the protocol maximum.
	fileBytes := func(name string, limit int) int {
		n, err := strconv.Atoi(os.Getenv(prefix + name))
		if err != nil {
			return limit
		}
		return max(0, min(limit, n))
	}
	const mb = 1 << 20
	limits := ExternalLimits{
		NodeWait: 600, MaxNodeWait: 3600, Budget: min(envIntOr(prefix+"LOGICAL_BUDGET_SECONDS", 3600), envIntOr("WORKFLOW_MAX_EXECUTION_TIME", 3600)),
		Connect: bounded("HTTP_CONNECT_SECONDS", 5, 30), Timeout: bounded("HTTP_TIMEOUT_SECONDS", 30, 30),
		SSEWindow: bounded("SSE_WINDOW_SECONDS", 30, 30), Poll: bounded("POLL_SECONDS", 5, 60),
		CancelWindow: bounded("CANCEL_WINDOW_SECONDS", 30, 60), Retries: 1, MaxRetries: 2, RetryInterval: 5,
		MaxFiles: 5, Document: 15 * mb, Image: 10 * mb, Total: 30 * mb, Verification: 600,
		Tracking: bounded("TRACKING_SECONDS", 86400, 86400), MaxQueries: bounded("BACKGROUND_MAX_QUERIES", 300, 300),
		WorkspaceConcurrency: envIntOr(prefix+"WORKSPACE_QUERY_CONCURRENCY", 20), EndpointConcurrency: envIntOr(prefix+"ENDPOINT_QUERY_CONCURRENCY", 5),
		QueryDefer: bounded("QUERY_DEFER_SECONDS", 2, 30), Unsubmitted: 3600, TestRetention: 86400,
	}
	limits.Files = ExternalFileLimits{
		Count:    min(bounded("MAX_FILES", 5, limits.MaxFiles), envIntOr("UPLOAD_FILE_BATCH_LIMIT", 5)),
		Image:    min(fileBytes("IMAGE_BYTES", limits.Image), envIntOr("UPLOAD_IMAGE_FILE_SIZE_LIMIT", 10)*mb),
		Document: min(fileBytes("DOCUMENT_BYTES", limits.Document), envIntOr("UPLOAD_FILE_SIZE_LIMIT", 15)*mb),
		Total:    fileBytes("TOTAL_FILE_BYTES", limits.Total),
	}
	return ExternalAgents{Enabled: envBool(prefix+"ENABLED", false), Drain: envBool(prefix+"DRAIN_WHILE_DISABLED", false), Limits: limits, BackgroundInitial: bounded("BACKGROUND_INITIAL_SECONDS", 60, 300), BackgroundMax: bounded("BACKGROUND_MAX_SECONDS", 300, 300), IOConcurrency: envIntOr(prefix+"IO_CONCURRENCY", 32)}
}
