package types

import (
	"fmt"
	"strings"
	"time"
)

// Config is a struct to hold the configuration data
type Config struct {
	Logging struct {
		OutputLevel  string `yaml:"outputLevel" envconfig:"LOGGING_OUTPUT_LEVEL"`
		OutputStderr bool   `yaml:"outputStderr" envconfig:"LOGGING_OUTPUT_STDERR"`

		FilePath  string `yaml:"filePath" envconfig:"LOGGING_FILE_PATH"`
		FileLevel string `yaml:"fileLevel" envconfig:"LOGGING_FILE_LEVEL"`
	} `yaml:"logging"`

	Server struct {
		Port       string `yaml:"port" envconfig:"FRONTEND_SERVER_PORT"`
		Host       string `yaml:"host" envconfig:"FRONTEND_SERVER_HOST"`
		ProxyCount *uint  `yaml:"proxyCount" envconfig:"SERVER_PROXY_COUNT"`
	} `yaml:"server"`

	Chain struct {
		DisplayName string `yaml:"displayName" envconfig:"CHAIN_DISPLAY_NAME"`

		// optional features
		WhiskForkEpoch *uint64 `yaml:"whiskForkEpoch" envconfig:"WHISK_FORK_EPOCH"`
	} `yaml:"chain"`

	Frontend struct {
		Enabled bool `yaml:"enabled" envconfig:"FRONTEND_ENABLED"`
		Debug   bool `yaml:"debug" envconfig:"FRONTEND_DEBUG"`
		Pprof   bool `yaml:"pprof" envconfig:"FRONTEND_PPROF"`
		// PprofKey is the pre-shared key that protects the /debug/pprof pages.
		// A random key is generated and logged on startup if unset.
		PprofKey string `yaml:"pprofKey" envconfig:"FRONTEND_PPROF_KEY"`
		Minify   bool   `yaml:"minify" envconfig:"FRONTEND_MINIFY"`

		SiteDomain      string `yaml:"siteDomain" envconfig:"FRONTEND_SITE_DOMAIN"`
		SiteLogo        string `yaml:"siteLogo" envconfig:"FRONTEND_SITE_LOGO"`
		SiteName        string `yaml:"siteName" envconfig:"FRONTEND_SITE_NAME"`
		SiteSubtitle    string `yaml:"siteSubtitle" envconfig:"FRONTEND_SITE_SUBTITLE"`
		SiteDescription string `yaml:"siteDescription" envconfig:"FRONTEND_SITE_DESCRIPTION"`

		EthExplorerLink     string `yaml:"ethExplorerLink" envconfig:"FRONTEND_ETH_EXPLORER_LINK"`
		PublicRPCUrl        string `yaml:"publicRpcUrl" envconfig:"FRONTEND_PUBLIC_RPC_URL"`
		RainbowkitProjectId string `yaml:"rainbowkitProjectId" envconfig:"FRONTEND_RAINBOWKIT_PROJECT_ID"`

		ValidatorNamesYaml            string        `yaml:"validatorNamesYaml" envconfig:"FRONTEND_VALIDATOR_NAMES_YAML"`
		ValidatorNamesInventory       string        `yaml:"validatorNamesInventory" envconfig:"FRONTEND_VALIDATOR_NAMES_INVENTORY"`
		ValidatorNamesRefreshInterval time.Duration `yaml:"validatorNamesRefreshInterval" envconfig:"FRONTEND_VALIDATOR_REFRESH_INTERVAL"`
		ValidatorNamesResolveInterval time.Duration `yaml:"validatorNamesResolveInterval" envconfig:"FRONTEND_VALIDATOR_RESOLVE_INTERVAL"`

		BuilderNamesYaml            string        `yaml:"builderNamesYaml" envconfig:"FRONTEND_BUILDER_NAMES_YAML"`
		BuilderNamesRefreshInterval time.Duration `yaml:"builderNamesRefreshInterval" envconfig:"FRONTEND_BUILDER_NAMES_REFRESH_INTERVAL"`

		BuildoorOverviewUrl     string        `yaml:"buildoorOverviewUrl" envconfig:"FRONTEND_BUILDOOR_OVERVIEW_URL"`
		BuildoorUrls            []string      `yaml:"buildoorUrls" envconfig:"FRONTEND_BUILDOOR_URLS"`
		BuildoorRefreshInterval time.Duration `yaml:"buildoorRefreshInterval" envconfig:"FRONTEND_BUILDOOR_REFRESH_INTERVAL"`

		UpgradoorUrl             string        `yaml:"upgradoorUrl" envconfig:"FRONTEND_UPGRADOOR_URL"`
		UpgradoorRefreshInterval time.Duration `yaml:"upgradoorRefreshInterval" envconfig:"FRONTEND_UPGRADOOR_REFRESH_INTERVAL"`

		PageCallTimeout       time.Duration `yaml:"pageCallTimeout" envconfig:"FRONTEND_PAGE_CALL_TIMEOUT"`
		MaxConcurrentPages    *int          `yaml:"maxConcurrentPages" envconfig:"FRONTEND_MAX_CONCURRENT_PAGES"`
		MaxConcurrentPageType *int          `yaml:"maxConcurrentPageType" envconfig:"FRONTEND_MAX_CONCURRENT_PAGE_TYPE"`
		HttpReadTimeout       time.Duration `yaml:"httpReadTimeout" envconfig:"FRONTEND_HTTP_READ_TIMEOUT"`
		HttpWriteTimeout      time.Duration `yaml:"httpWriteTimeout" envconfig:"FRONTEND_HTTP_WRITE_TIMEOUT"`
		HttpIdleTimeout       time.Duration `yaml:"httpIdleTimeout" envconfig:"FRONTEND_HTTP_IDLE_TIMEOUT"`
		AllowDutyLoading      bool          `yaml:"allowDutyLoading" envconfig:"FRONTEND_ALLOW_DUTY_LOADING"`
		DisablePageCache      bool          `yaml:"disablePageCache" envconfig:"FRONTEND_DISABLE_PAGE_CACHE"`

		ShowSensitivePeerInfos bool `yaml:"showSensitivePeerInfos" envconfig:"FRONTEND_SHOW_SENSITIVE_PEER_INFOS"`
		ShowPeerDASInfos       bool `yaml:"showPeerDASInfos" envconfig:"FRONTEND_SHOW_PEER_DAS_INFOS"`
		ShowSubmitDeposit      bool `yaml:"showSubmitDeposit" envconfig:"FRONTEND_SHOW_SUBMIT_DEPOSIT"`
		ShowSubmitElRequests   bool `yaml:"showSubmitElRequests" envconfig:"FRONTEND_SHOW_SUBMIT_EL_REQUESTS"`
		ShowValidatorSummary   bool `yaml:"showValidatorSummary" envconfig:"FRONTEND_SHOW_VALIDATOR_SUMMARY"`

		// DAS Guardian configuration
		DisableDasGuardianCheck   bool `yaml:"disableDasGuardianCheck" envconfig:"FRONTEND_DISABLE_DAS_GUARDIAN_CHECK"`
		EnableDasGuardianMassScan bool `yaml:"enableDasGuardianMassScan" envconfig:"FRONTEND_ENABLE_DAS_GUARDIAN_MASS_SCAN"`

		// Tracoor configuration
		TracoorUrl     string `yaml:"tracoorUrl" envconfig:"FRONTEND_TRACOOR_URL"`
		TracoorNetwork string `yaml:"tracoorNetwork" envconfig:"FRONTEND_TRACOOR_NETWORK"`
	} `yaml:"frontend"`

	Api struct {
		Enabled     bool     `yaml:"enabled" envconfig:"API_ENABLED"`
		CorsOrigins []string `yaml:"corsOrigins" envconfig:"API_CORS_ORIGINS"`

		// Rate limiting and authentication
		AuthSecret              string   `yaml:"authSecret" envconfig:"API_AUTH_SECRET"`
		RequireAuth             bool     `yaml:"requireAuth" envconfig:"API_REQUIRE_AUTH"`
		DefaultRateLimit        uint     `yaml:"defaultRateLimit" envconfig:"API_DEFAULT_RATE_LIMIT"`
		DefaultRateLimitBurst   uint     `yaml:"defaultRateLimitBurst" envconfig:"API_DEFAULT_RATE_LIMIT_BURST"`
		DisableDefaultRateLimit bool     `yaml:"disableDefaultRateLimit" envconfig:"API_DISABLE_DEFAULT_RATE_LIMIT"`
		WhitelistedIPs          []string `yaml:"whitelistedIPs" envconfig:"API_WHITELISTED_IPS"`
	} `yaml:"api"`

	RateLimit struct {
		Enabled    bool `yaml:"enabled" envconfig:"RATELIMIT_ENABLED"`
		ProxyCount uint `yaml:"proxyCount" envconfig:"RATELIMIT_PROXY_COUNT"` // Deprecated: use server.proxyCount instead
		Rate       uint `yaml:"rate" envconfig:"RATELIMIT_RATE"`
		Burst      uint `yaml:"burst" envconfig:"RATELIMIT_BURST"`
	} `yaml:"rateLimit"`

	BeaconApi struct {
		Endpoint     string           `yaml:"endpoint" envconfig:"BEACONAPI_ENDPOINT"`
		Endpoints    []EndpointConfig `yaml:"endpoints"`
		EndpointsURL string           `yaml:"endpointsUrl" envconfig:"BEACONAPI_ENDPOINTS_URL"`
		ClientIndex  *int             `yaml:"clientIndex" envconfig:"BEACONAPI_CLIENT_INDEX"`

		LocalCacheSize       int    `yaml:"localCacheSize" envconfig:"BEACONAPI_LOCAL_CACHE_SIZE"`
		SkipFinalAssignments bool   `yaml:"skipFinalAssignments" envconfig:"BEACONAPI_SKIP_FINAL_ASSIGNMENTS"`
		AssignmentsCacheSize int    `yaml:"assignmentsCacheSize" envconfig:"BEACONAPI_ASSIGNMENTS_CACHE_SIZE"`
		RedisCacheAddr       string `yaml:"redisCacheAddr" envconfig:"BEACONAPI_REDIS_CACHE_ADDR"`
		RedisCachePrefix     string `yaml:"redisCachePrefix" envconfig:"BEACONAPI_REDIS_CACHE_PREFIX"`
	} `yaml:"beaconapi"`

	ExecutionApi struct {
		Endpoint     string           `yaml:"endpoint" envconfig:"EXECUTIONAPI_ENDPOINT"`
		Endpoints    []EndpointConfig `yaml:"endpoints"`
		EndpointsURL string           `yaml:"endpointsUrl" envconfig:"EXECUTIONAPI_ENDPOINTS_URL"`

		LogBatchSize       int    `yaml:"logBatchSize" envconfig:"EXECUTIONAPI_LOG_BATCH_SIZE"`
		DepositDeployBlock int    `yaml:"depositDeployBlock" envconfig:"EXECUTIONAPI_DEPOSIT_DEPLOY_BLOCK"` // el block number from where to crawl the deposit system contract (should be <=, but close to deposit contract deployment)
		ElectraDeployBlock int    `yaml:"electraDeployBlock" envconfig:"EXECUTIONAPI_ELECTRA_DEPLOY_BLOCK"` // el block number from where to crawl the electra system contracts (should be <=, but close to electra fork activation block)
		GloasDeployBlock   int    `yaml:"gloasDeployBlock" envconfig:"EXECUTIONAPI_GLOAS_DEPLOY_BLOCK"`     // el block number from where to crawl the gloas builder system contracts (should be <=, but close to gloas fork activation block)
		GenesisConfig      string `yaml:"genesisConfig" envconfig:"EXECUTIONAPI_GENESIS_CONFIG"`            // path or URL to genesis.json file in geth format
	} `yaml:"executionapi"`

	Indexer struct {
		ResyncFromEpoch   *uint64 `yaml:"resyncFromEpoch" envconfig:"INDEXER_RESYNC_FROM_EPOCH"`
		ResyncForceUpdate bool    `yaml:"resyncForceUpdate" envconfig:"INDEXER_RESYNC_FORCE_UPDATE"`

		InMemoryEpochs                  uint16 `yaml:"inMemoryEpochs" envconfig:"INDEXER_IN_MEMORY_EPOCHS"`
		ActivityHistoryLength           uint16 `yaml:"activityHistoryLength" envconfig:"INDEXER_ACTIVITY_HISTORY_LENGTH"`
		MetadataHistoryLength           uint16 `yaml:"metadataHistoryLength" envconfig:"INDEXER_METADATA_HISTORY_LENGTH"`
		DisableSynchronizer             bool   `yaml:"disableSynchronizer" envconfig:"INDEXER_DISABLE_SYNCHRONIZER"`
		SyncEpochCooldown               uint   `yaml:"syncEpochCooldown" envconfig:"INDEXER_SYNC_EPOCH_COOLDOWN"`
		MaxParallelValidatorSetRequests uint   `yaml:"maxParallelValidatorSetRequests" envconfig:"INDEXER_MAX_PARALLEL_VALIDATOR_SET_REQUESTS"`
		DisableBlockDB                  bool   `yaml:"disableBlockDB" envconfig:"INDEXER_DISABLE_BLOCK_DB"`
		DisableBlockDBDuties            bool   `yaml:"disableBlockDBDuties" envconfig:"INDEXER_DISABLE_BLOCK_DB_DUTIES"`
		PubkeyCachePath                 string `yaml:"pubkeyCachePath" envconfig:"INDEXER_PUBKEY_CACHE_PATH"`

		BadChainRoots []string `yaml:"badChainRoots" envconfig:"INDEXER_BAD_CHAIN_ROOTS"`

		StateCache struct {
			Enabled   *bool  `yaml:"enabled" envconfig:"INDEXER_STATE_CACHE_ENABLED"`
			Path      string `yaml:"path" envconfig:"INDEXER_STATE_CACHE_PATH"`
			MaxStates uint   `yaml:"maxStates" envconfig:"INDEXER_STATE_CACHE_MAX_STATES"`
		} `yaml:"stateCache"`

		// ExecutionProofs configures the collection of EIP-8025 execution proofs from the
		// beacon nodes' execution_proof event streams into the blockdb meta objects.
		ExecutionProofs struct {
			Disabled bool `yaml:"disabled" envconfig:"INDEXER_EXECUTION_PROOFS_DISABLED"`
			// VerificationDisabled turns off verifying the collected proofs with the
			// embedded zkVM verifiers.
			VerificationDisabled bool `yaml:"verificationDisabled" envconfig:"INDEXER_EXECUTION_PROOFS_VERIFICATION_DISABLED"`
			// VerifierCacheDir keeps the compiled verifier modules across restarts
			// (default: dora-verifiers in the temp dir, shared by the instances on a host).
			VerifierCacheDir string `yaml:"verifierCacheDir" envconfig:"INDEXER_EXECUTION_PROOFS_VERIFIER_CACHE_DIR"`
			// AllowMockProofs accepts zkboost mock proofs (devnets): a proof the zkVM
			// verifiers do not validate is checked as mock proof, which is valid when
			// it carries the block's public input.
			AllowMockProofs bool `yaml:"allowMockProofs" envconfig:"INDEXER_EXECUTION_PROOFS_ALLOW_MOCK_PROOFS"`
		} `yaml:"executionProofs"`
	} `yaml:"indexer"`

	TxSignature struct {
		DisableLookupLoop bool          `yaml:"disableLookupLoop" envconfig:"TXSIG_DISABLE_LOOKUP_LOOP"`
		LookupInterval    time.Duration `yaml:"lookupInterval" envconfig:"TXSIG_LOOKUP_INTERVAL"`
		LookupBatchSize   uint64        `yaml:"lookupBatchSize" envconfig:"TXSIG_LOOKUP_INTERVAL"`
		ConcurrencyLimit  uint64        `yaml:"concurrencyLimit" envconfig:"TXSIG_CONCURRENCY_LIMIT"`
		Disable4Bytes     bool          `yaml:"disable4Bytes" envconfig:"TXSIG_DISABLE_4BYTES"`
		DisableSourcify   bool          `yaml:"disableSourcify" envconfig:"TXSIG_DISABLE_SOURCIFY"`
		CbtBaseUrl        string        `yaml:"cbtBaseUrl" envconfig:"TXSIG_CBT_BASE_URL"`
		RecheckTimeout    time.Duration `yaml:"recheckTimeout" envconfig:"TXSIG_RECHECK_TIMEOUT"`
	} `yaml:"txsig"`

	MevIndexer struct {
		Relays          []MevRelayConfig `yaml:"relays"`
		RefreshInterval time.Duration    `yaml:"refreshInterval" envconfig:"MEVINDEXER_REFRESH_INTERVAL"`
	} `yaml:"mevIndexer"`

	Xatu XatuConfig `yaml:"xatu"`

	ExecutionIndexer struct {
		Enabled         bool          `yaml:"enabled" envconfig:"EXECUTIONINDEXER_ENABLED"`
		ParallelBlocks  int           `yaml:"parallelBlocks" envconfig:"EXECUTIONINDEXER_PARALLEL_BLOCKS"`
		Retention       time.Duration `yaml:"retention" envconfig:"EXECUTIONINDEXER_RETENTION"`
		CleanupInterval time.Duration `yaml:"cleanupInterval" envconfig:"EXECUTIONINDEXER_CLEANUP_INTERVAL"`

		// DetailsRetention is the (longer) retention for blockdb exec data and the
		// tx-hash index, decoupled from the relational Retention above. When 0 or
		// below Retention it falls back to Retention (single-tier behaviour).
		DetailsRetention time.Duration `yaml:"detailsRetention" envconfig:"EXECUTIONINDEXER_DETAILS_RETENTION"`

		// TxHashIndexStore selects where the tx-hash index lives: "pebble" (native
		// blockdb namespaces, requires a local pebble), "postgres" (el_txhash
		// table, durable), or "auto"/"" (pebble for the pebble backend, postgres
		// for s3/tiered).
		TxHashIndexStore string `yaml:"txHashIndexStore" envconfig:"EXECUTIONINDEXER_TXHASH_INDEX_STORE"`

		// Detail storage (Mode 3 features)
		DetailsEnabled bool   `yaml:"detailsEnabled" envconfig:"EXECUTIONINDEXER_DETAILS_ENABLED"`
		TracesEnabled  bool   `yaml:"tracesEnabled" envconfig:"EXECUTIONINDEXER_TRACES_ENABLED"`
		DetailsMaxSize string `yaml:"detailsMaxSize" envconfig:"EXECUTIONINDEXER_DETAILS_MAX_SIZE"`
	} `yaml:"executionIndexer"`

	Database DatabaseConfig `yaml:"database"`

	BlockDb struct {
		// Engine selects which of the configs below are used: "pebble" (Pebble
		// only), "s3" (S3 only), or "tiered" (Pebble as a cache in front of S3 —
		// reuses both the pebble and s3 configs below).
		Engine string              `yaml:"engine" envconfig:"BLOCKDB_ENGINE"`
		Pebble PebbleBlockDBConfig `yaml:"pebble"`
		S3     S3BlockDBConfig     `yaml:"s3"`

		// ParallelLoadDelay controls how a block that is not in the indexer cache is
		// fetched. The beacon nodes are asked first; once this delay has passed
		// without a result, the same block is requested from the block db in
		// parallel and whichever answer arrives first is used. 0s starts both loads
		// at once, a negative value or an explicit null keeps the sequential
		// node-then-block-db order. Defaults to 5s. (yaml needs a duration string
		// such as "0s"; a bare 0 does not parse into a time.Duration.)
		ParallelLoadDelay *time.Duration `yaml:"parallelLoadDelay" envconfig:"BLOCKDB_PARALLEL_LOAD_DELAY"`
	} `yaml:"blockDb"`

	Analytics AnalyticsConfig `yaml:"analytics"`

	KillSwitch struct {
		DisableSSZEncoding      bool `yaml:"disableSSZEncoding" envconfig:"KILLSWITCH_DISABLE_SSZ_ENCODING"`
		DisableSSZRequests      bool `yaml:"disableSSZRequests" envconfig:"KILLSWITCH_DISABLE_SSZ_REQUESTS"`
		DisableBlockCompression bool `yaml:"disableBlockCompression" envconfig:"KILLSWITCH_DISABLE_BLOCK_COMPRESSION"`
		DisableSSZPageCache     bool `yaml:"disableSSZPageCache" envconfig:"KILLSWITCH_DISABLE_SSZ_PAGE_CACHE"`
	} `yaml:"killSwitch"`

	AuthGroups map[string]*AuthGroupConfig `yaml:"authGroups"`

	RpcProxy struct {
		Enabled           bool          `yaml:"enabled" envconfig:"RPC_PROXY_ENABLED"`
		UpstreamURL       string        `yaml:"upstreamUrl" envconfig:"RPC_PROXY_UPSTREAM_URL"`
		RequestsPerMinute int           `yaml:"requestsPerMinute" envconfig:"RPC_PROXY_REQUESTS_PER_MINUTE"`
		BurstLimit        int           `yaml:"burstLimit" envconfig:"RPC_PROXY_BURST_LIMIT"`
		Timeout           time.Duration `yaml:"timeout" envconfig:"RPC_PROXY_TIMEOUT"`
		LogRequests       bool          `yaml:"logRequests" envconfig:"RPC_PROXY_LOG_REQUESTS"`
		AllowedMethods    []string      `yaml:"allowedMethods" envconfig:"RPC_PROXY_ALLOWED_METHODS"`
	} `yaml:"rpcProxy"`

	// EnsResolver optionally resolves execution addresses to their primary ENS name.
	// Names are resolved on the local network (the chain this explorer indexes, via
	// the main execution pool) and on every configured remote network (each with its
	// own RPC endpoints), so e.g. a devnet explorer can show mainnet ENS names.
	EnsResolver struct {
		Enabled           bool               `yaml:"enabled" envconfig:"ENSRESOLVER_ENABLED"`
		RegistryAddresses []string           `yaml:"registryAddresses" envconfig:"ENSRESOLVER_REGISTRY_ADDRESSES"` // local-network registries; tried in config order, first verified name wins
		MulticallAddress  string             `yaml:"multicallAddress" envconfig:"ENSRESOLVER_MULTICALL_ADDRESS"`   // local-network multicall; used to batch lookups when deployed
		RemoteNetworks    []EnsRemoteNetwork `yaml:"remoteNetworks"`                                               // additional networks to resolve names on
		RefreshPositive   time.Duration      `yaml:"refreshPositive" envconfig:"ENSRESOLVER_REFRESH_POSITIVE"`     // re-resolve interval for addresses with a name
		RefreshNegative   time.Duration      `yaml:"refreshNegative" envconfig:"ENSRESOLVER_REFRESH_NEGATIVE"`     // re-resolve interval for addresses without a name
		BatchSize         int                `yaml:"batchSize" envconfig:"ENSRESOLVER_BATCH_SIZE"`
		QueueSize         int                `yaml:"queueSize" envconfig:"ENSRESOLVER_QUEUE_SIZE"`
		CacheSize         int                `yaml:"cacheSize" envconfig:"ENSRESOLVER_CACHE_SIZE"`
	} `yaml:"ensResolver"`
}

// EnsRemoteNetwork configures ENS resolution on an additional network reachable via
// dedicated RPC endpoints (e.g. Ethereum mainnet on a devnet explorer). Registry and
// multicall addresses fall back to the top-level EnsResolver settings when empty.
type EnsRemoteNetwork struct {
	Name              string           `yaml:"name"`
	Endpoints         []EndpointConfig `yaml:"endpoints"`
	RegistryAddresses []string         `yaml:"registryAddresses"`
	MulticallAddress  string           `yaml:"multicallAddress"`
}

type EndpointConfig struct {
	Ssh              *EndpointSshConfig `yaml:"ssh"`
	Url              string             `yaml:"url"`
	Name             string             `yaml:"name"`
	Archive          bool               `yaml:"archive"`
	SkipValidators   bool               `yaml:"skipValidators"`
	Priority         int                `yaml:"priority"`
	Headers          map[string]string  `yaml:"headers"`
	EngineSnooperUrl string             `yaml:"engineSnooperUrl"`
	AuthGroup        string             `yaml:"authGroup"`
}

type EndpointSshConfig struct {
	Host     string `yaml:"host"`
	Port     string `yaml:"port"`
	User     string `yaml:"user"`
	Password string `yaml:"password"`
	Keyfile  string `yaml:"keyfile"`
}

type AuthGroupConfig struct {
	Credentials *AuthGroupCredentials `yaml:"credentials"`
	Headers     map[string]string     `yaml:"headers"`
}

type AuthGroupCredentials struct {
	Username string `yaml:"username"`
	Password string `yaml:"password"`
}

type MevRelayConfig struct {
	Index      uint8  `yaml:"index"`
	Name       string `yaml:"name"`
	Url        string `yaml:"url"`
	BlockLimit int    `yaml:"blockLimit"`
}

// XatuConfig configures the optional Xatu ClickHouse data source.
type XatuConfig struct {
	Enabled bool `yaml:"enabled" envconfig:"XATU_ENABLED"`
	// NetworkName filters rows by meta_network_name; defaults to the chain name.
	NetworkName string `yaml:"networkName" envconfig:"XATU_NETWORK_NAME"`
	// SettleDelay is how long after slot start the ingest pipeline is assumed to
	// still be receiving events. Responses for younger slots are cached for one
	// slot only, rather than not at all, so repeat views cannot each re-query.
	SettleDelay      time.Duration `yaml:"settleDelay" envconfig:"XATU_SETTLE_DELAY"`
	ConcurrencyLimit int           `yaml:"concurrencyLimit" envconfig:"XATU_CONCURRENCY_LIMIT"`
	// Raw holds the connection to xatu's raw event tables. xatu-cbt's
	// transformed models live on a different cluster, so a cbt source slots in
	// alongside this one rather than sharing its connection.
	Raw XatuSourceConfig `yaml:"raw"`
	// Cbt holds the connection to the xatu-cbt transformed models. Optional;
	// features backed by cbt tables stay hidden when no DSN is set.
	Cbt XatuCbtSourceConfig `yaml:"cbt"`
}

// XatuSourceConfig is the connection to one ClickHouse instance holding xatu
// data.
type XatuSourceConfig struct {
	// ClickhouseDsn is the ClickHouse endpoint, e.g. "https://user:pass@clickhouse.example.com"
	// (HTTP protocol) or "clickhouse://user:pass@host:9000" (native protocol).
	ClickhouseDsn string `yaml:"clickhouseDsn" envconfig:"XATU_RAW_CLICKHOUSE_DSN"`
	// ClickhouseCachedDsn optionally points at a response-caching proxy (e.g. chproxy).
	// Queries for settled slots are routed here so identical queries across
	// instances and page loads share one cached response.
	ClickhouseCachedDsn string `yaml:"clickhouseCachedDsn" envconfig:"XATU_RAW_CLICKHOUSE_CACHED_DSN"`
	Database            string `yaml:"database" envconfig:"XATU_RAW_DATABASE"`
}

// XatuCbtSourceConfig is the connection to a ClickHouse instance holding
// xatu-cbt transformed models. It mirrors XatuSourceConfig; the envconfig tags
// carry the source name, so each source needs its own struct.
type XatuCbtSourceConfig struct {
	ClickhouseDsn       string `yaml:"clickhouseDsn" envconfig:"XATU_CBT_CLICKHOUSE_DSN"`
	ClickhouseCachedDsn string `yaml:"clickhouseCachedDsn" envconfig:"XATU_CBT_CLICKHOUSE_CACHED_DSN"`
	// Database names the per-network database holding the cbt models; defaults
	// to the network name.
	Database string `yaml:"database" envconfig:"XATU_CBT_DATABASE"`
}

type DatabaseConfig struct {
	Engine      string                     `yaml:"engine" envconfig:"DATABASE_ENGINE"`
	Sqlite      *SqliteDatabaseConfig      `yaml:"sqlite"`
	Pgsql       *PgsqlDatabaseConfig       `yaml:"pgsql"`
	PgsqlWriter *PgsqlWriterDatabaseConfig `yaml:"pgsqlWriter"`
}

type SqliteDatabaseConfig struct {
	File         string `yaml:"file" envconfig:"DATABASE_SQLITE_FILE"`
	MaxOpenConns int    `yaml:"maxOpenConns" envconfig:"DATABASE_SQLITE_MAX_OPEN_CONNS"`
	MaxIdleConns int    `yaml:"maxIdleConns" envconfig:"DATABASE_SQLITE_MAX_IDLE_CONNS"`
}

type PgsqlDatabaseConfig struct {
	Username     string `yaml:"user" envconfig:"DATABASE_PGSQL_USERNAME"`
	Password     string `yaml:"password" envconfig:"DATABASE_PGSQL_PASSWORD"`
	Name         string `yaml:"name" envconfig:"DATABASE_PGSQL_NAME"`
	Host         string `yaml:"host" envconfig:"DATABASE_PGSQL_HOST"`
	Port         string `yaml:"port" envconfig:"DATABASE_PGSQL_PORT"`
	MaxOpenConns int    `yaml:"maxOpenConns" envconfig:"DATABASE_PGSQL_MAX_OPEN_CONNS"`
	MaxIdleConns int    `yaml:"maxIdleConns" envconfig:"DATABASE_PGSQL_MAX_IDLE_CONNS"`
}

type PgsqlWriterDatabaseConfig struct {
	Username     string `yaml:"user" envconfig:"DATABASE_PGSQL_WRITER_USERNAME"`
	Password     string `yaml:"password" envconfig:"DATABASE_PGSQL_WRITER_PASSWORD"`
	Name         string `yaml:"name" envconfig:"DATABASE_PGSQL_WRITER_NAME"`
	Host         string `yaml:"host" envconfig:"DATABASE_PGSQL_WRITER_HOST"`
	Port         string `yaml:"port" envconfig:"DATABASE_PGSQL_WRITER_PORT"`
	MaxOpenConns int    `yaml:"maxOpenConns" envconfig:"DATABASE_PGSQL_WRITER_MAX_OPEN_CONNS"`
	MaxIdleConns int    `yaml:"maxIdleConns" envconfig:"DATABASE_PGSQL_WRITER_MAX_IDLE_CONNS"`
}

// BlockDbRetentionConfig configures per-object-type retention behavior.
type BlockDbRetentionConfig struct {
	Enabled       bool          `yaml:"enabled"`
	RetentionTime time.Duration `yaml:"retentionTime"` // For age-based cleanup
	MaxSize       int64         `yaml:"maxSize"`       // Size limit in MB (0 = unlimited)
	CleanupMode   string        `yaml:"cleanupMode"`   // "age" or "lru"
}

// PebbleBlockDBConfig configures the Pebble (local) storage engine.
type PebbleBlockDBConfig struct {
	Path      string `yaml:"path" envconfig:"BLOCKDB_PEBBLE_PATH"`
	CacheSize int    `yaml:"cacheSize" envconfig:"BLOCKDB_PEBBLE_CACHE_SIZE"` // Pebble internal cache in MB

	// Per-namespace retention. In tiered mode these evict cached copies from the
	// Pebble cache (the authoritative copy stays in S3); in pebble mode Pebble is
	// authoritative, so they delete the data. BlockRetention covers all block
	// components (header/body/payload/bal) as a unit. ExecDataRetention only
	// applies in tiered mode — in pebble mode exec-data retention is owned by
	// executionIndexer.detailsRetention and this setting is ignored (with a
	// warning). The tx-hash index is never governed here.
	BlockRetention    BlockDbRetentionConfig `yaml:"blockRetention"`
	ExecDataRetention BlockDbRetentionConfig `yaml:"execDataRetention"`
	DutiesRetention   BlockDbRetentionConfig `yaml:"dutiesRetention"`
	// BidsRetention governs per-slot meta objects (bids and inclusion lists
	// with their gossip observations).
	// Only applies in pebble mode - in tiered mode meta objects live in S3 only.
	BidsRetention BlockDbRetentionConfig `yaml:"bidsRetention"`

	// Interval between retention cleanup runs (default 12h, negative = disabled).
	CleanupInterval time.Duration `yaml:"cleanupInterval" envconfig:"BLOCKDB_PEBBLE_CLEANUP_INTERVAL"`
}

// S3BlockDBConfig configures the S3 (remote) storage engine.
type S3BlockDBConfig struct {
	Endpoint            string   `yaml:"endpoint" envconfig:"BLOCKDB_S3_ENDPOINT"`
	Secure              YamlBool `yaml:"secure" envconfig:"BLOCKDB_S3_SECURE"`
	Bucket              string   `yaml:"bucket" envconfig:"BLOCKDB_S3_BUCKET"`
	Region              string   `yaml:"region" envconfig:"BLOCKDB_S3_REGION"`
	AccessKey           string   `yaml:"accessKey" envconfig:"BLOCKDB_S3_ACCESS_KEY"`
	SecretKey           string   `yaml:"secretKey" envconfig:"BLOCKDB_S3_SECRET_KEY"`
	Path                string   `yaml:"path" envconfig:"BLOCKDB_S3_PATH"`
	EnableRangeRequests bool     `yaml:"enableRangeRequests" envconfig:"BLOCKDB_S3_ENABLE_RANGE_REQUESTS"` // Use HTTP Range requests for selective loading
}

// AnalyticsConfig configures optional columnar Apache Parquet storage on S3 (or local FS)
// for block-level EL/PQ telemetry. Zero overhead when disabled.
type AnalyticsConfig struct {
	Enabled bool `yaml:"enabled" envconfig:"ANALYTICS_ENABLED"`
	// Engine selects the storage backend: "s3" (default) or "local".
	Engine    string            `yaml:"engine" envconfig:"ANALYTICS_ENGINE"`
	LocalPath string            `yaml:"localPath" envconfig:"ANALYTICS_LOCAL_PATH"`
	S3        AnalyticsS3Config `yaml:"s3"`
	// NetworkName overrides meta_network_name stored in Parquet rows (defaults to xatu.networkName or chain specs ConfigName).
	NetworkName string `yaml:"networkName" envconfig:"ANALYTICS_NETWORK_NAME"`
	// DuckDBAssetURL overrides the ESM module URL used by the opt-in browser DuckDB-WASM SQL workbench on /analytics.
	DuckDBAssetURL string `yaml:"duckdbAssetUrl" envconfig:"ANALYTICS_DUCKDB_ASSET_URL"`
	// ChunkSize is the number of slots per flushed L0 Parquet file (default 256).
	ChunkSize uint64 `yaml:"chunkSize" envconfig:"ANALYTICS_CHUNK_SIZE"`
	// CompactTargetSlots is the slot window size for compacted L1 Parquet files (default 65536 = ~9 days on mainnet).
	CompactTargetSlots uint64 `yaml:"compactTargetSlots" envconfig:"ANALYTICS_COMPACT_TARGET_SLOTS"`
	// RowGroupSize is the number of rows per Parquet row group for HTTP Range pruning (default 1024).
	RowGroupSize int `yaml:"rowGroupSize" envconfig:"ANALYTICS_ROW_GROUP_SIZE"`
	// FlushInterval controls how often finalized L0 files, compaction, and GC run (default 1m).
	FlushInterval time.Duration `yaml:"flushInterval" envconfig:"ANALYTICS_FLUSH_INTERVAL"`
	// GCGracePeriod is how long superseded L0 files remain on S3 after compaction before deletion (default 10m).
	GCGracePeriod time.Duration `yaml:"gcGracePeriod" envconfig:"ANALYTICS_GC_GRACE_PERIOD"`
	// MaxHotBlocks bounds the in-memory hot buffer for unfinalized/unflushed blocks (default 8192).
	MaxHotBlocks int `yaml:"maxHotBlocks" envconfig:"ANALYTICS_MAX_HOT_BLOCKS"`
	// FooterCacheSize is the number of parsed Parquet footers cached in memory (default 512).
	FooterCacheSize int `yaml:"footerCacheSize" envconfig:"ANALYTICS_FOOTER_CACHE_SIZE"`
	// ChunkCacheSize is the number of decoded Parquet row groups kept in the read LRU cache (default 256).
	ChunkCacheSize int `yaml:"chunkCacheSize" envconfig:"ANALYTICS_CHUNK_CACHE_SIZE"`
}

// AnalyticsS3Config holds S3 settings for the analytics Parquet store. Empty fields
// inherit from BlockDb.S3 (except Path, which defaults to "<blockDb.s3.path>/analytics").
type AnalyticsS3Config struct {
	Endpoint  string    `yaml:"endpoint" envconfig:"ANALYTICS_S3_ENDPOINT"`
	Secure    *YamlBool `yaml:"secure" envconfig:"ANALYTICS_S3_SECURE"`
	Bucket    string    `yaml:"bucket" envconfig:"ANALYTICS_S3_BUCKET"`
	Region    string    `yaml:"region" envconfig:"ANALYTICS_S3_REGION"`
	AccessKey string    `yaml:"accessKey" envconfig:"ANALYTICS_S3_ACCESS_KEY"`
	SecretKey string    `yaml:"secretKey" envconfig:"ANALYTICS_S3_SECRET_KEY"`
	Path      string    `yaml:"path" envconfig:"ANALYTICS_S3_PATH"`
}

// YamlBool is a bool type that can be unmarshalled from both
// YAML booleans (true/false) and strings ("true"/"false").
type YamlBool bool

func (b *YamlBool) UnmarshalYAML(unmarshal func(any) error) error {
	var boolVal bool
	if err := unmarshal(&boolVal); err == nil {
		*b = YamlBool(boolVal)
		return nil
	}

	var strVal string
	if err := unmarshal(&strVal); err != nil {
		return fmt.Errorf("cannot unmarshal into bool: %w", err)
	}

	switch strings.ToLower(strVal) {
	case "true", "yes", "1":
		*b = true
	case "false", "no", "0":
		*b = false
	default:
		return fmt.Errorf("cannot parse %q as bool", strVal)
	}

	return nil
}

// GetProxyCount returns the resolved proxy count.
// It prioritizes server.proxyCount (new setting) and falls back to rateLimit.proxyCount (deprecated setting).
func (c *Config) GetProxyCount() uint {
	if c.Server.ProxyCount != nil {
		return *c.Server.ProxyCount
	}
	return c.RateLimit.ProxyCount
}
