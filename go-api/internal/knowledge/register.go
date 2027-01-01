package knowledge

import (
	"cmp"
	"context"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	app "github.com/langgenius/dify/go-api/internal/app/domain"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/keyword"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/knowledge/transport"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/clickzetta"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/platform/document"
)

type Dependencies struct {
	ExternalPreview func(context.Context, crypto.ExternalPreview) bool
	RankClient      adapter.RankClient
	Vectors         map[string]domain.VectorStore
	SourcePlugins   usecase.SourcePlugins
	Generator       usecase.Generator
	Notion          usecase.NotionReader
	Online          usecase.OnlineDocuments
	Web             domain.WebGateway
	Vault           provider.Vault
	Embedding       usecase.EmbeddingClient
	TokenCounter    usecase.TokenCounter
	External        domain.ExternalGateway
	Models          usecase.ModelCatalog
	Tags            app.Tags
	Objects         blob.Store
	Extractor       document.Extractor
}

func setting(key string, def int) int {
	n, err := strconv.Atoi(os.Getenv(key))
	if err != nil || n < 0 {
		return def
	}
	return n
}

func transferLimits() usecase.TransferLimits {
	value := func(name string, fallback int) int32 {
		n := setting(name, fallback)
		if n <= 0 || n > 1<<31-1 {
			return int32(fallback)
		}
		return int32(n)
	}
	return usecase.TransferLimits{TTL: value("FILE_TRANSFER_TTL_SECONDS", 1800), PerOwner: value("FILE_TRANSFER_MAX_PER_OWNER", 20),
		Active: value("FILE_TRANSFER_MAX_ACTIVE", 2), Bytes: int64(value("FILE_TRANSFER_MAX_BYTES", 32<<20))}
}

func uploadLimits() domain.UploadLimits {
	size := setting("UPLOAD_FILE_SIZE_LIMIT", 15)
	l := domain.UploadLimits{
		File: size, Knowledge: size, PaidKnowledge: setting("KNOWLEDGE_UPLOAD_FILE_SIZE_LIMIT_FOR_PAID_PLAN", 15), BatchCount: setting("UPLOAD_FILE_BATCH_LIMIT", 5), Batch: setting("BATCH_UPLOAD_LIMIT", 20),
		Image: setting("UPLOAD_IMAGE_FILE_SIZE_LIMIT", 10), Audio: setting("UPLOAD_AUDIO_FILE_SIZE_LIMIT", 50), Video: setting("UPLOAD_VIDEO_FILE_SIZE_LIMIT", 100),
		Skill: setting("UPLOAD_SKILL_FILE_SIZE_LIMIT", 50), Workflow: setting("WORKFLOW_FILE_UPLOAD_LIMIT", 10), ImageBatch: setting("IMAGE_FILE_BATCH_LIMIT", 10),
		Attachments: setting("SINGLE_CHUNK_ATTACHMENT_LIMIT", 10), AttachmentImage: setting("ATTACHMENT_IMAGE_FILE_SIZE_LIMIT", 2),
		Documents: strings.Fields("txt markdown md mdx pdf html htm xlsx xls docx csv vtt properties odt"),
	}
	if os.Getenv("ETL_TYPE") == "Unstructured" {
		l.Documents = append(l.Documents, "doc", "eml", "msg", "pptx", "xml", "epub")
		if os.Getenv("UNSTRUCTURED_API_URL") != "" {
			l.Documents = append(l.Documents, "ppt")
		}
	}
	for _, v := range strings.Split(os.Getenv("UPLOAD_FILE_EXTENSION_BLACKLIST"), ",") {
		if ext := strings.Trim(strings.ToLower(strings.TrimSpace(v)), "."); ext != "" {
			l.Blocked = append(l.Blocked, ext)
		}
	}
	return l
}

func Register(mux *http.ServeMux, storage *db.Connections, auth *accounts.Console, required func(http.HandlerFunc) http.HandlerFunc, deps Dependencies) *usecase.Service {
	notion := adapter.NewNotionClient()
	if deps.Notion == nil {
		deps.Notion = notion
	}
	crawl := adapter.NewCrawlClient()
	if deps.Web == nil {
		deps.Web = crawl
	}
	if deps.External == nil {
		deps.External = adapter.NewExternalClient()
	}
	if deps.Objects == nil {
		deps.Objects = blob.Local{Root: auth.Config.StoragePath}
	}
	store := &repo.Store{Objects: deps.Objects, KeywordStorage: cmp.Or(os.Getenv("KEYWORD_DATA_SOURCE_TYPE"), "database"), Cache: storage.Redis, Prefix: auth.Config.RedisPrefix, Pool: storage.PG, VectorPrefix: os.Getenv("VECTOR_INDEX_NAME_PREFIX"), VectorStore: cmp.Or(os.Getenv("VECTOR_STORE"), "weaviate"), VectorWhitelist: strings.EqualFold(os.Getenv("VECTOR_STORE_WHITELIST_ENABLE"), "true")}
	store.Lindorm = domain.LindormLayout{Shared: !strings.EqualFold(os.Getenv("LINDORM_USING_UGC"), "false"), Method: strings.ToLower(cmp.Or(os.Getenv("LINDORM_INDEX_TYPE"), "hnsw")), Distance: strings.ToLower(cmp.Or(os.Getenv("LINDORM_DISTANCE_TYPE"), "l2"))}
	// Both entry points use the same factory. 1.21.1 persists "oceanbase"
	// even when the operator specified VECTOR_STORE=seekdb.
	if store.VectorStore == "seekdb" {
		store.VectorStore = "oceanbase"
	}
	base, public, private := os.Getenv("TIDB_API_URL"), os.Getenv("TIDB_PUBLIC_KEY"), os.Getenv("TIDB_PRIVATE_KEY")
	var cloud domain.TiDBProvisioner
	if monthly, e := strconv.Atoi(cmp.Or(os.Getenv("TIDB_SPEND_LIMIT"), "100")); e == nil {
		cloud = adapter.NewTiDBCloud(base, public, private, os.Getenv("TIDB_PROJECT_ID"), cmp.Or(os.Getenv("TIDB_REGION"), "regions/aws-us-east-1"), monthly)
	}
	if deps.Vectors == nil {
		store.Clusters = cloud
		deps.Vectors = vectorStores(store)
	}
	files := usecase.Files{ExternalPreview: deps.ExternalPreview, Store: store, Objects: deps.Objects, Limits: uploadLimits(), Extractor: deps.Extractor,
		BaseURL:     cmp.Or(os.Getenv("FILES_URL"), auth.Config.ConsoleAPIURL),
		InternalURL: os.Getenv("INTERNAL_FILES_URL"),
		Preview:     crypto.Preview{Secret: auth.Config.SecretKey, Timeout: time.Duration(setting("FILES_ACCESS_TIMEOUT", 300)) * time.Second}}
	s := &usecase.Service{
		Rank:      adapter.Reranker{Resolver: deps.Models, Client: deps.RankClient}.RankDataset,
		Vectors:   deps.Vectors,
		TiDBCloud: cloud, TiDBStatus: adapter.NewTiDBStatus(base, public, private),
		TiDBSQL:          adapter.NewTiDBSQL(base, public, private),
		VectorThresholds: os.Getenv("TIDB_ON_QDRANT_ESTIMATED_STORAGE_LIMITS_MB"),
		NotionOAuth: usecase.NotionConfig{
			Gateway: notion, ClientID: os.Getenv("NOTION_CLIENT_ID"), ClientSecret: os.Getenv("NOTION_CLIENT_SECRET"),
			Internal: os.Getenv("NOTION_INTEGRATION_TYPE") == "internal", InternalSecret: os.Getenv("NOTION_INTERNAL_SECRET"),
		},
		SourcePlugins: deps.SourcePlugins, Generator: deps.Generator, ChildPreviewLimit: setting("CHILD_CHUNKS_PREVIEW_NUMBER", 50),
		Notion: deps.Notion, Online: deps.Online, NotionToken: os.Getenv("NOTION_INTEGRATION_TOKEN"), Web: deps.Web,
		ValidateSourceKey: crawl.ValidateSourceKey, Vault: deps.Vault, TokenCounter: deps.TokenCounter, Embedding: deps.Embedding,
		SegmentBatchLimit: setting("DATASET_MAX_SEGMENTS_PER_REQUEST", 0), SegmentLimit: setting("INDEXING_MAX_SEGMENTATION_TOKENS_LENGTH", 4000),
		External: deps.External, Auth: auth, Store: store, Models: deps.Models, Tags: deps.Tags, Files: files,
	}
	if !auth.Config.DisableOpenMCP {
		s.Transfers = usecase.NewTransfers(store, deps.Objects, transferLimits())
	}
	s.SpaceBackend = store.VectorStore
	switch q := s.Vectors[store.VectorStore].(type) {
	case adapter.Elasticsearch:
		if store.VectorStore == "elasticsearch" {
			s.OpenIndex = q.Open()
		}
	case adapter.Weaviate:
		s.OpenIndex = func(context.Context, domain.SpaceIndex, bool) (domain.SpaceIndexClient, error) {
			return q.SpaceClient()
		}
	case adapter.Qdrant:
		s.OpenIndex = func(ctx context.Context, scope domain.SpaceIndex, write bool) (domain.SpaceIndexClient, error) {
			if scope.Text() && store.VectorStore == "tidb_on_qdrant" {
				if s.TiDBSQL == nil {
					return nil, domain.ErrVectorRoute
				}
				b, err := store.TiDBBinding(ctx, scope.Tenant, write)
				if err != nil {
					return nil, err
				}
				host, port, err := s.TiDBSQL(ctx, b.ClusterID)
				if err != nil {
					return nil, err
				}
				return adapter.NewSpaceTiDB(ctx, b, host, port)
			}
			return q.SpaceClient(ctx, scope, write, store.Cache, store.Prefix)
		}
	}
	if mux != nil {
		transport.API{Service: s, Catalog: deps.Models, Required: required, Remote: adapter.NewRemoteFiles()}.Register(mux)
	}
	return s
}

func QdrantStore() adapter.Qdrant {
	return adapter.Qdrant{Endpoint: domain.VectorEndpoint{URL: os.Getenv("QDRANT_URL"), Key: os.Getenv("QDRANT_API_KEY")}, Replication: setting("QDRANT_REPLICATION_FACTOR", 1), Timeout: time.Duration(setting("QDRANT_CLIENT_TIMEOUT", 20)) * time.Second}
}

func baiduStore() adapter.Baidu {
	ratio, err := strconv.ParseFloat(os.Getenv("BAIDU_VECTOR_DB_AUTO_BUILD_ROW_COUNT_INCREMENT_RATIO"), 64)
	if err != nil {
		ratio = 0.05
	}
	return adapter.Baidu{
		Endpoint: os.Getenv("BAIDU_VECTOR_DB_ENDPOINT"), Account: os.Getenv("BAIDU_VECTOR_DB_ACCOUNT"), APIKey: os.Getenv("BAIDU_VECTOR_DB_API_KEY"), Database: os.Getenv("BAIDU_VECTOR_DB_DATABASE"),
		Timeout:       time.Duration(setting("BAIDU_VECTOR_DB_CONNECTION_TIMEOUT_MS", 30000)) * time.Millisecond,
		CreateTimeout: time.Duration(setting("BAIDU_VECTOR_DB_REBUILD_INDEX_TIMEOUT_IN_SECONDS", 300)) * time.Second,
		Shards:        setting("BAIDU_VECTOR_DB_SHARD", 1), Replicas: setting("BAIDU_VECTOR_DB_REPLICAS", 3),
		Analyzer: os.Getenv("BAIDU_VECTOR_DB_INVERTED_INDEX_ANALYZER"), ParseMode: os.Getenv("BAIDU_VECTOR_DB_INVERTED_INDEX_PARSER_MODE"),
		Increment: setting("BAIDU_VECTOR_DB_AUTO_BUILD_ROW_COUNT_INCREMENT", 500), Ratio: ratio,
	}
}

func tencentStore() adapter.Tencent {
	store := adapter.Tencent{
		Endpoint: os.Getenv("TENCENT_VECTOR_DB_URL"), Username: os.Getenv("TENCENT_VECTOR_DB_USERNAME"), Key: os.Getenv("TENCENT_VECTOR_DB_API_KEY"), Database: os.Getenv("TENCENT_VECTOR_DB_DATABASE"),
		Timeout: time.Duration(setting("TENCENT_VECTOR_DB_TIMEOUT", 30)) * time.Second,
		Shards:  setting("TENCENT_VECTOR_DB_SHARD", 1), Replicas: setting("TENCENT_VECTOR_DB_REPLICAS", 2),
	}
	if strings.EqualFold(os.Getenv("TENCENT_VECTOR_DB_ENABLE_HYBRID_SEARCH"), "true") {
		dir := cmp.Or(os.Getenv("TENCENT_VECTOR_DB_MODEL_DIR"), "deploy/tencent-text")
		store.Sparse = sync.OnceValues(func() (*keyword.TencentBM25, error) { return keyword.LoadTencentBM25(dir) })
	}
	return store
}

func vectorStores(store *repo.Store) map[string]domain.VectorStore {
	lindormTimeout, err := time.ParseDuration(os.Getenv("LINDORM_QUERY_TIMEOUT") + "s")
	if err != nil || lindormTimeout <= 0 {
		lindormTimeout = 2 * time.Second
	}
	tidb := os.Getenv("TIDB_ON_QDRANT_URL")
	store.TiDBFallback = tidb
	qdrant := QdrantStore()
	elastic := adapter.Elasticsearch{
		Host: cmp.Or(os.Getenv("ELASTICSEARCH_HOST"), "127.0.0.1"), Port: setting("ELASTICSEARCH_PORT", 9200),
		User: cmp.Or(os.Getenv("ELASTICSEARCH_USERNAME"), "elastic"), Password: cmp.Or(os.Getenv("ELASTICSEARCH_PASSWORD"), "elastic"),
		Cloud: strings.EqualFold(os.Getenv("ELASTICSEARCH_USE_CLOUD"), "true"), CloudURL: os.Getenv("ELASTICSEARCH_CLOUD_URL"), APIKey: os.Getenv("ELASTICSEARCH_API_KEY"),
		CA: os.Getenv("ELASTICSEARCH_CA_CERTS"), TimeoutMS: setting("ELASTICSEARCH_REQUEST_TIMEOUT", 100000),
		Retries: setting("ELASTICSEARCH_MAX_RETRIES", 2), RetryTimeout: !strings.EqualFold(os.Getenv("ELASTICSEARCH_RETRY_ON_TIMEOUT"), "false"),
	}
	ocean := &adapter.MySQLVector{
		Backend: "oceanbase", Host: os.Getenv("OCEANBASE_VECTOR_HOST"), Port: setting("OCEANBASE_VECTOR_PORT", 2881),
		User: os.Getenv("OCEANBASE_VECTOR_USER"), Password: os.Getenv("OCEANBASE_VECTOR_PASSWORD"), Database: os.Getenv("OCEANBASE_VECTOR_DATABASE"),
		FullText: strings.EqualFold(os.Getenv("OCEANBASE_ENABLE_HYBRID_SEARCH"), "true"),
		Metric:   os.Getenv("OCEANBASE_VECTOR_METRIC_TYPE"), HNSWM: setting("OCEANBASE_HNSW_M", 16),
		OceanBase: adapter.OceanBaseOptions{
			Parser: os.Getenv("OCEANBASE_FULLTEXT_PARSER"), BatchSize: setting("OCEANBASE_VECTOR_BATCH_SIZE", 100),
			PoolSize: setting("OCEANBASE_VECTOR_POOL_SIZE", 5), MaxOverflow: setting("OCEANBASE_VECTOR_MAX_OVERFLOW", 10),
			EFConstruction: setting("OCEANBASE_HNSW_EF_CONSTRUCTION", 256), EFSearch: setting("OCEANBASE_HNSW_EF_SEARCH", -1),
			RefreshThreshold: setting("OCEANBASE_HNSW_REFRESH_THRESHOLD", 1000),
		},
	}
	if os.Getenv("OCEANBASE_VECTOR_MAX_OVERFLOW") == "-1" {
		ocean.OceanBase.MaxOverflow = -1
	}
	return map[string]domain.VectorStore{
		"alibabacloud_mysql": &adapter.MySQLVector{
			Backend: "alibabacloud_mysql", Host: cmp.Or(os.Getenv("ALIBABACLOUD_MYSQL_HOST"), "localhost"), Port: setting("ALIBABACLOUD_MYSQL_PORT", 3306),
			User: cmp.Or(os.Getenv("ALIBABACLOUD_MYSQL_USER"), "root"), Password: os.Getenv("ALIBABACLOUD_MYSQL_PASSWORD"), Database: cmp.Or(os.Getenv("ALIBABACLOUD_MYSQL_DATABASE"), "dify"),
			MaxConnections: setting("ALIBABACLOUD_MYSQL_MAX_CONNECTION", 5), Charset: cmp.Or(os.Getenv("ALIBABACLOUD_MYSQL_CHARSET"), "utf8mb4"),
			Metric: cmp.Or(os.Getenv("ALIBABACLOUD_MYSQL_DISTANCE_FUNCTION"), "cosine"), HNSWM: setting("ALIBABACLOUD_MYSQL_HNSW_M", 6), CAFile: os.Getenv("ALIBABACLOUD_MYSQL_CA_FILE"),
		},
		"oceanbase": ocean, "seekdb": ocean,
		"iris": &adapter.IRIS{
			Host: cmp.Or(os.Getenv("IRIS_HOST"), "localhost"), Port: setting("IRIS_SUPER_SERVER_PORT", 1972),
			User: cmp.Or(os.Getenv("IRIS_USER"), "_SYSTEM"), Password: cmp.Or(os.Getenv("IRIS_PASSWORD"), "Dify@1234"),
			Namespace: cmp.Or(os.Getenv("IRIS_DATABASE"), "USER"), Schema: cmp.Or(os.Getenv("IRIS_SCHEMA"), "dify"),
			MinConnections: setting("IRIS_MIN_CONNECTION", 1), MaxConnections: setting("IRIS_MAX_CONNECTION", 3),
			TextIndex: !strings.EqualFold(os.Getenv("IRIS_TEXT_INDEX"), "false"), Language: cmp.Or(os.Getenv("IRIS_TEXT_INDEX_LANGUAGE"), "en"),
		},
		"oracle": &adapter.Oracle{
			User: cmp.Or(os.Getenv("ORACLE_USER"), "system"), Password: cmp.Or(os.Getenv("ORACLE_PASSWORD"), "oracle"),
			DSN: cmp.Or(os.Getenv("ORACLE_DSN"), "oracle:1521/freepdb1"), ConfigDir: os.Getenv("ORACLE_CONFIG_DIR"),
			WalletLocation: os.Getenv("ORACLE_WALLET_LOCATION"), WalletPassword: os.Getenv("ORACLE_WALLET_PASSWORD"),
			Autonomous: strings.EqualFold(os.Getenv("ORACLE_IS_AUTONOMOUS"), "true"),
		},
		"elasticsearch": elastic, "elasticsearch-ja": elastic,
		"lindorm":      adapter.Elasticsearch{Host: os.Getenv("LINDORM_URL"), Port: 30070, User: os.Getenv("LINDORM_USERNAME"), Password: os.Getenv("LINDORM_PASSWORD"), TimeoutMS: 30000, LindormTimeout: lindormTimeout},
		"huawei_cloud": adapter.Elasticsearch{HuaweiHosts: cmp.Or(os.Getenv("HUAWEI_CLOUD_HOSTS"), "http://localhost:9200"), User: os.Getenv("HUAWEI_CLOUD_USER"), Password: os.Getenv("HUAWEI_CLOUD_PASSWORD"), CA: os.Getenv("HUAWEI_CLOUD_CA_CERTS")},
		"pgvecto-rs":   &adapter.PGVectoRS{VectorDatabase: adapter.VectorDatabase{Host: cmp.Or(os.Getenv("PGVECTO_RS_HOST"), "localhost"), Port: setting("PGVECTO_RS_PORT", 5431), User: cmp.Or(os.Getenv("PGVECTO_RS_USER"), "postgres"), Password: os.Getenv("PGVECTO_RS_PASSWORD"), Database: cmp.Or(os.Getenv("PGVECTO_RS_DATABASE"), "postgres"), Min: 1, Max: 5}},
		"relyt":        &adapter.PGVectoRS{Relyt: true, VectorDatabase: adapter.VectorDatabase{Host: cmp.Or(os.Getenv("RELYT_HOST"), "localhost"), Port: setting("RELYT_PORT", 9200), User: os.Getenv("RELYT_USER"), Password: os.Getenv("RELYT_PASSWORD"), Database: cmp.Or(os.Getenv("RELYT_DATABASE"), "default"), Min: 1, Max: 5}},
		"tidb_vector":  &adapter.MySQLVector{Backend: "tidb_vector", Host: os.Getenv("TIDB_VECTOR_HOST"), Port: setting("TIDB_VECTOR_PORT", 4000), User: os.Getenv("TIDB_VECTOR_USER"), Password: os.Getenv("TIDB_VECTOR_PASSWORD"), Database: os.Getenv("TIDB_VECTOR_DATABASE"), CAFile: os.Getenv("TIDB_VECTOR_CA_FILE"), FullText: strings.EqualFold(os.Getenv("TIDB_VECTOR_ENABLE_FULLTEXT_SEARCH"), "true")},
		"matrixone":    &adapter.MySQLVector{Backend: "matrixone", Host: cmp.Or(os.Getenv("MATRIXONE_HOST"), "localhost"), Port: setting("MATRIXONE_PORT", 6001), User: cmp.Or(os.Getenv("MATRIXONE_USER"), "dump"), Password: cmp.Or(os.Getenv("MATRIXONE_PASSWORD"), "111"), Database: cmp.Or(os.Getenv("MATRIXONE_DATABASE"), "dify")},
		"tencent":      tencentStore(),
		"vikingdb": adapter.VikingDB{
			AccessKey: os.Getenv("VIKINGDB_ACCESS_KEY"), Secret: os.Getenv("VIKINGDB_SECRET_KEY"),
			Host: cmp.Or(os.Getenv("VIKINGDB_HOST"), "api-vikingdb.mlp.cn-shanghai.volces.com"), Region: cmp.Or(os.Getenv("VIKINGDB_REGION"), "cn-shanghai"), Scheme: cmp.Or(os.Getenv("VIKINGDB_SCHEME"), "http"),
			ConnectTimeout: time.Duration(setting("VIKINGDB_CONNECTION_TIMEOUT", 30)) * time.Second, SocketTimeout: time.Duration(setting("VIKINGDB_SOCKET_TIMEOUT", 30)) * time.Second},
		"baidu":      baiduStore(),
		"tablestore": adapter.TableStore{Endpoint: os.Getenv("TABLESTORE_ENDPOINT"), Instance: os.Getenv("TABLESTORE_INSTANCE_NAME"), KeyID: os.Getenv("TABLESTORE_ACCESS_KEY_ID"), Secret: os.Getenv("TABLESTORE_ACCESS_KEY_SECRET"), Normalize: strings.EqualFold(os.Getenv("TABLESTORE_NORMALIZE_FULLTEXT_BM25_SCORE"), "true")},
		"upstash":    adapter.Upstash{Endpoint: domain.VectorEndpoint{URL: os.Getenv("UPSTASH_VECTOR_URL"), Key: os.Getenv("UPSTASH_VECTOR_TOKEN")}},
		"chroma":     adapter.Chroma{Host: os.Getenv("CHROMA_HOST"), Port: setting("CHROMA_PORT", 8000), Tenant: os.Getenv("CHROMA_TENANT"), Database: os.Getenv("CHROMA_DATABASE"), AuthProvider: os.Getenv("CHROMA_AUTH_PROVIDER"), Credentials: os.Getenv("CHROMA_AUTH_CREDENTIALS")},
		"opensearch": adapter.OpenSearch{
			Host: cmp.Or(os.Getenv("OPENSEARCH_HOST"), "localhost"), Port: setting("OPENSEARCH_PORT", 9200),
			Secure: strings.EqualFold(os.Getenv("OPENSEARCH_SECURE"), "true"), SkipVerify: strings.EqualFold(os.Getenv("OPENSEARCH_VERIFY_CERTS"), "false"),
			AuthMethod: os.Getenv("OPENSEARCH_AUTH_METHOD"), User: os.Getenv("OPENSEARCH_USER"), Password: os.Getenv("OPENSEARCH_PASSWORD"),
			AWSRegion: os.Getenv("OPENSEARCH_AWS_REGION"), AWSService: os.Getenv("OPENSEARCH_AWS_SERVICE"),
		},
		"milvus": adapter.Milvus{
			URI: cmp.Or(os.Getenv("MILVUS_URI"), "http://127.0.0.1:19530"), Database: os.Getenv("MILVUS_DATABASE"),
			User: os.Getenv("MILVUS_USER"), Password: os.Getenv("MILVUS_PASSWORD"), Token: os.Getenv("MILVUS_TOKEN"),
			Hybrid: !strings.EqualFold(os.Getenv("MILVUS_ENABLE_HYBRID_SEARCH"), "false"), Analyzer: os.Getenv("MILVUS_ANALYZER_PARAMS"),
			Secure: strings.EqualFold(os.Getenv("MILVUS_SECURE"), "true"), ServerPEM: os.Getenv("MILVUS_SERVER_PEM_PATH"), ServerName: os.Getenv("MILVUS_SERVER_NAME"),
		},
		"couchbase": &adapter.Couchbase{ConnectionString: os.Getenv("COUCHBASE_CONNECTION_STRING"), User: os.Getenv("COUCHBASE_USER"), Password: os.Getenv("COUCHBASE_PASSWORD"), Bucket: cmp.Or(os.Getenv("COUCHBASE_BUCKET_NAME"), "Embeddings"), Scope: cmp.Or(os.Getenv("COUCHBASE_SCOPE_NAME"), "_default")},
		"clickzetta": &adapter.ClickZetta{
			Config: clickzetta.Config{UserName: os.Getenv("CLICKZETTA_USERNAME"), Password: os.Getenv("CLICKZETTA_PASSWORD"), Instance: os.Getenv("CLICKZETTA_INSTANCE"),
				Service: cmp.Or(os.Getenv("CLICKZETTA_SERVICE"), "api.clickzetta.com"), Workspace: cmp.Or(os.Getenv("CLICKZETTA_WORKSPACE"), "default"), VirtualCluster: cmp.Or(os.Getenv("CLICKZETTA_VCLUSTER"), "default_ap"), Schema: cmp.Or(os.Getenv("CLICKZETTA_SCHEMA"), "public")},
			BatchSize: setting("CLICKZETTA_BATCH_SIZE", 100), Inverted: !strings.EqualFold(os.Getenv("CLICKZETTA_ENABLE_INVERTED_INDEX"), "false"), Analyzer: cmp.Or(os.Getenv("CLICKZETTA_ANALYZER_TYPE"), "chinese"), Mode: cmp.Or(os.Getenv("CLICKZETTA_ANALYZER_MODE"), "smart"), Metric: cmp.Or(os.Getenv("CLICKZETTA_VECTOR_DISTANCE_FUNCTION"), "cosine_distance"),
		},
		"myscale":    adapter.MyScale{Host: cmp.Or(os.Getenv("MYSCALE_HOST"), "localhost"), Port: setting("MYSCALE_PORT", 8123), User: cmp.Or(os.Getenv("MYSCALE_USER"), "default"), Password: os.Getenv("MYSCALE_PASSWORD"), Database: cmp.Or(os.Getenv("MYSCALE_DATABASE"), "default"), FTSParams: os.Getenv("MYSCALE_FTS_PARAMS")},
		"analyticdb": analyticStore(),
		"hologres": &adapter.Hologres{
			VectorDatabase: adapter.VectorDatabase{Host: os.Getenv("HOLOGRES_HOST"), Port: setting("HOLOGRES_PORT", 80),
				User: os.Getenv("HOLOGRES_ACCESS_KEY_ID"), Password: os.Getenv("HOLOGRES_ACCESS_KEY_SECRET"), Database: os.Getenv("HOLOGRES_DATABASE"),
				Schema: cmp.Or(os.Getenv("HOLOGRES_SCHEMA"), "public"), Min: 1, Max: 5},
			Tokenizer: cmp.Or(os.Getenv("HOLOGRES_TOKENIZER"), "jieba"), Distance: cmp.Or(os.Getenv("HOLOGRES_DISTANCE_METHOD"), "Cosine"),
			Quantization: cmp.Or(os.Getenv("HOLOGRES_BASE_QUANTIZATION_TYPE"), "rabitq"), MaxDegree: setting("HOLOGRES_MAX_DEGREE", 64),
			EFConstruction: setting("HOLOGRES_EF_CONSTRUCTION", 400),
		},
		"opengauss": &adapter.PGVector{Backend: "opengauss", EnablePQ: strings.EqualFold(os.Getenv("OPENGAUSS_ENABLE_PQ"), "true"),
			VectorDatabase: adapter.VectorDatabase{Host: cmp.Or(os.Getenv("OPENGAUSS_HOST"), "localhost"), Port: setting("OPENGAUSS_PORT", 6600),
				User: cmp.Or(os.Getenv("OPENGAUSS_USER"), "postgres"), Password: os.Getenv("OPENGAUSS_PASSWORD"), Database: cmp.Or(os.Getenv("OPENGAUSS_DATABASE"), "dify"),
				Min: setting("OPENGAUSS_MIN_CONNECTION", 1), Max: setting("OPENGAUSS_MAX_CONNECTION", 5)}},
		"vastbase": &adapter.PGVector{Backend: "vastbase",
			VectorDatabase: adapter.VectorDatabase{Host: cmp.Or(os.Getenv("VASTBASE_HOST"), "localhost"), Port: setting("VASTBASE_PORT", 5432),
				User: cmp.Or(os.Getenv("VASTBASE_USER"), "dify"), Password: os.Getenv("VASTBASE_PASSWORD"), Database: cmp.Or(os.Getenv("VASTBASE_DATABASE"), "dify"),
				Min: setting("VASTBASE_MIN_CONNECTION", 1), Max: setting("VASTBASE_MAX_CONNECTION", 5)}},
		"pgvector":       &adapter.PGVector{VectorDatabase: adapter.VectorDatabase{Host: os.Getenv("PGVECTOR_HOST"), Port: setting("PGVECTOR_PORT", 5433), User: os.Getenv("PGVECTOR_USER"), Password: os.Getenv("PGVECTOR_PASSWORD"), Database: os.Getenv("PGVECTOR_DATABASE"), Min: setting("PGVECTOR_MIN_CONNECTION", 1), Max: setting("PGVECTOR_MAX_CONNECTION", 5)}, Bigm: strings.EqualFold(os.Getenv("PGVECTOR_PG_BIGM"), "true")},
		"weaviate":       adapter.Weaviate{Endpoint: domain.VectorEndpoint{URL: os.Getenv("WEAVIATE_ENDPOINT"), Key: os.Getenv("WEAVIATE_API_KEY")}, BatchSize: setting("WEAVIATE_BATCH_SIZE", 100), Tokenization: os.Getenv("WEAVIATE_TOKENIZATION")},
		"qdrant":         qdrant,
		"tidb_on_qdrant": adapter.Qdrant{Endpoint: domain.VectorEndpoint{URL: tidb}, TenantBinding: store.TiDBEndpoint, Replication: qdrant.Replication, Timeout: time.Duration(setting("TIDB_ON_QDRANT_CLIENT_TIMEOUT", 20)) * time.Second},
	}
}

// RegisterAppFiles shares the Console storage service with the two end-user
// entry points. Each authenticates independently, before parsing multipart data.
func RegisterAppFiles(mux *http.ServeMux, files usecase.Files, tokens transport.AppAuth, web func(http.HandlerFunc) http.HandlerFunc, grants transport.FormUploads) {
	a := transport.AppFiles{Files: files, Tokens: tokens, Remote: adapter.NewRemoteFiles()}
	mux.HandleFunc("POST /api/files/upload", web(a.WebUpload))
	mux.HandleFunc("GET /api/remote-files/{uri...}", web(a.WebRemote))
	mux.HandleFunc("POST /api/remote-files/upload", web(a.WebRemote))
	mux.HandleFunc("POST /api/human-input-forms/files", a.FormUpload(grants))
	mux.HandleFunc("POST /v1/files/upload", a.ServiceUpload)
	mux.HandleFunc("GET /v1/files/{file}/preview", tokens.Handler(false, func(r *http.Request) (string, error) { return r.URL.Query().Get("user"), nil }, a.MessagePreview))
}

func analyticStore() domain.VectorStore {
	account, password := os.Getenv("ANALYTICDB_ACCOUNT"), os.Getenv("ANALYTICDB_PASSWORD")
	namespace := cmp.Or(os.Getenv("ANALYTICDB_NAMESPACE"), "dify")
	if host := os.Getenv("ANALYTICDB_HOST"); host != "" {
		return &adapter.AnalyticSQL{VectorDatabase: adapter.VectorDatabase{Host: host, Port: setting("ANALYTICDB_PORT", 5432), User: account, Password: password, Database: "knowledgebase", Min: setting("ANALYTICDB_MIN_CONNECTION", 1), Max: setting("ANALYTICDB_MAX_CONNECTION", 5)}, Namespace: namespace}
	}
	return adapter.AnalyticCloud{
		Region: os.Getenv("ANALYTICDB_REGION_ID"), Instance: os.Getenv("ANALYTICDB_INSTANCE_ID"), KeyID: os.Getenv("ANALYTICDB_KEY_ID"), KeySecret: os.Getenv("ANALYTICDB_KEY_SECRET"),
		Account: account, Password: password, Namespace: namespace, NamespacePassword: os.Getenv("ANALYTICDB_NAMESPACE_PASSWORD"),
	}
}
