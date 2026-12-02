// @title Dora Explorer API
// @version 1.0
// @description API for Dora Ethereum Explorer - provides access to execution and consensus client information
// @host localhost:8080
// @BasePath /api
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"io/fs"
	"net"
	"net/http"
	_ "net/http/pprof"
	"time"

	"github.com/gorilla/mux"
	"github.com/sirupsen/logrus"
	"github.com/urfave/negroni"

	"github.com/ethpandaops/dora/analytics"
	"github.com/ethpandaops/dora/clients/xatu"
	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/handlers"
	"github.com/ethpandaops/dora/handlers/api"
	"github.com/ethpandaops/dora/handlers/middleware"
	"github.com/ethpandaops/dora/services"
	"github.com/ethpandaops/dora/static"
	"github.com/ethpandaops/dora/types"
	uipackage "github.com/ethpandaops/dora/ui-package"
	"github.com/ethpandaops/dora/utils"

	// Swagger
	"github.com/ethpandaops/dora/docs"
	httpSwagger "github.com/swaggo/http-swagger"
)

func main() {
	configPath := flag.String("config", "", "Path to the config file, if empty string defaults will be used")
	flag.Parse()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := &types.Config{}
	err := utils.ReadConfig(cfg, *configPath)
	if err != nil {
		logrus.Fatalf("error reading config file: %v", err)
	}
	utils.Config = cfg
	logWriter, logger := utils.InitLogger()
	defer logWriter.Dispose()

	logger.WithFields(logrus.Fields{
		"config":  *configPath,
		"version": utils.BuildVersion,
		"release": utils.BuildRelease,
	}).Printf("starting")

	if cfg.Frontend.Enabled && cfg.Frontend.Pprof && cfg.Frontend.PprofKey == "" {
		keyBytes := make([]byte, 32)
		if _, err := rand.Read(keyBytes); err != nil {
			logger.Fatalf("error generating pprof key: %v", err)
		}
		cfg.Frontend.PprofKey = hex.EncodeToString(keyBytes)
		logger.Warnf("pprof enabled without pprofKey, generated debug key for /debug/pprof: %v", cfg.Frontend.PprofKey)
	}

	db.MustInitDB(&cfg.Database)
	err = db.ApplyEmbeddedDbSchema(-2)
	if err != nil {
		logger.Fatalf("error initializing db schema: %v", err)
	}

	services.InitChainService(ctx, logger)

	// Initialize analytics Parquet store BEFORE StartService so txindexer goroutines
	// observe a live store from block 0 without a startup race.
	if cfg.Analytics.Enabled {
		chainState := services.GlobalBeaconService.GetChainState()
		beaconIndexer := services.GlobalBeaconService.GetBeaconIndexer()
		finalizedSlotFn := func() uint64 {
			finalizedEpoch, _ := beaconIndexer.GetBlockCacheState()
			if finalizedEpoch == 0 {
				return 0
			}
			// lastFinalizedEpoch is set to epoch+1 after epoch is committed to SQL,
			// so EpochToSlot(finalizedEpoch)-1 is the highest SQL-finalized slot.
			firstUnfinalized := uint64(chainState.EpochToSlot(finalizedEpoch))
			if firstUnfinalized == 0 {
				return 0
			}
			return firstUnfinalized - 1
		}
		if err := analytics.InitGlobalStore(
			ctx,
			cfg.Analytics,
			cfg.BlockDb.S3,
			finalizedSlotFn,
			db.GetSlotFinalityByRange,
			logger.WithField("module", "analytics"),
		); err != nil {
			logger.Fatalf("error starting analytics parquet store: %v", err)
		}
	}

	var webserver *http.Server
	if cfg.Frontend.Enabled || cfg.Api.Enabled {
		websrv, err := startWebserver(logger)
		if err != nil {
			logger.Fatalf("error starting webserver: %v", err)
		}
		webserver = websrv
	}

	if cfg.Frontend.Enabled {
		err = services.StartFrontendCache(logger.WithField("module", "frontendcache"))
		if err != nil {
			logger.Fatalf("error starting frontend cache service: %v", err)
		}
	}

	err = services.GlobalBeaconService.StartService()
	if err != nil {
		logger.Fatalf("error starting beacon service: %v", err)
	}

	err = services.StartTxSignaturesService()
	if err != nil {
		logger.Fatalf("error starting tx signature service: %v", err)
	}

	if cfg.Xatu.Enabled {
		specs := services.GlobalBeaconService.GetChainState().GetSpecs()

		// Only invalid configuration fails here; reachability is checked in the
		// background so a ClickHouse outage cannot block startup.
		xatuClient, err := xatu.NewClient(&cfg.Xatu, specs.ConfigName, logger)
		if err != nil {
			logger.Fatalf("invalid xatu configuration: %v", err)
		}

		xatu.GlobalClient = xatuClient
		logger.WithField("module", "xatu").Infof("xatu clickhouse configured (network: %v)", xatuClient.Network())

		if cfg.Xatu.Cbt.ClickhouseDsn != "" {
			cbtClient, err := xatu.NewCbtClient(&cfg.Xatu, specs.ConfigName, logger)
			if err != nil {
				logger.Fatalf("invalid xatu cbt configuration: %v", err)
			}

			xatu.GlobalCbtClient = cbtClient
			logger.WithField("module", "xatu-cbt").Infof("xatu cbt clickhouse configured (network: %v)", cbtClient.Network())
		}
	}

	if cfg.RateLimit.Enabled {
		err = services.StartCallRateLimiter(cfg.GetProxyCount(), cfg.RateLimit.Rate, cfg.RateLimit.Burst)
		if err != nil {
			logger.Fatalf("error starting call rate limiter: %v", err)
		}
	}

	// Initialize RPC proxy if enabled
	if cfg.RpcProxy.Enabled {
		handlers.InitRPCProxy()
	}

	if webserver != nil {
		router := mux.NewRouter()

		if cfg.Api.Enabled {
			apiRouter := router.PathPrefix("/api").Subrouter()
			startApi(apiRouter)
		}

		// Add RPC proxy endpoint (separate from API namespace)
		if cfg.RpcProxy.Enabled {
			router.HandleFunc("/_rpc", handlers.RPCProxyHandler).Methods("POST")
		}

		if cfg.Frontend.Enabled {
			startFrontend(router)
		}

		n := negroni.New()
		n.Use(negroni.NewRecovery())
		//n.Use(gzip.Gzip(gzip.DefaultCompression))
		n.UseHandler(router)

		webserver.Handler = n
	}

	utils.WaitForCtrlC()
	logger.Println("exiting...")
	services.GlobalBeaconService.StopService()
	analytics.StopGlobalStore()
	db.MustCloseDB()
}

func startWebserver(logger logrus.FieldLogger) (*http.Server, error) {
	// build a early router that serves the cl clients page only
	// the frontend relies on a properly initialized chain service and will be served by the main router later
	router := mux.NewRouter()

	router.HandleFunc("/", handlers.ClientsCL).Methods("GET")

	fileSys := http.FS(static.Files)
	router.PathPrefix("/").Handler(handlers.CustomFileServer(http.FileServer(fileSys), fileSys, handlers.NotFound))

	n := negroni.New()
	n.Use(negroni.NewRecovery())
	n.UseHandler(router)

	if utils.Config.Frontend.HttpWriteTimeout == 0 {
		// Leave headroom above the page render timeout, otherwise a slow page runs into the
		// write timeout first and the connection is cut instead of the timeout error page
		// being delivered.
		utils.Config.Frontend.HttpWriteTimeout = services.PageCallTimeout() + 5*time.Second
	}
	if utils.Config.Frontend.HttpReadTimeout == 0 {
		utils.Config.Frontend.HttpReadTimeout = time.Second * 15
	}
	if utils.Config.Frontend.HttpIdleTimeout == 0 {
		utils.Config.Frontend.HttpIdleTimeout = time.Second * 60
	}
	srv := &http.Server{
		Addr:         utils.Config.Server.Host + ":" + utils.Config.Server.Port,
		WriteTimeout: utils.Config.Frontend.HttpWriteTimeout,
		ReadTimeout:  utils.Config.Frontend.HttpReadTimeout,
		IdleTimeout:  utils.Config.Frontend.HttpIdleTimeout,
		Handler:      n,
	}

	listener, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		return nil, err
	}

	logger.Printf("http server listening on %v", srv.Addr)
	go func() {
		if err := srv.Serve(listener); err != nil {
			logger.WithError(err).Fatal("Error serving frontend")
		}
	}()

	return srv, nil
}

func startFrontend(router *mux.Router) {
	router.HandleFunc("/", handlers.Index).Methods("GET")
	router.HandleFunc("/index", handlers.Index).Methods("GET")
	router.HandleFunc("/index/data", handlers.IndexData).Methods("GET")
	router.HandleFunc("/clients/consensus", handlers.ClientsCL).Methods("GET")
	router.HandleFunc("/clients/consensus/refresh", handlers.ClientsCLRefresh).Methods("POST")
	router.HandleFunc("/clients/consensus/refresh/status", handlers.ClientsCLRefreshStatus).Methods("GET")
	router.HandleFunc("/clients/consensus/nodes", handlers.ClientsCLNodes).Methods("GET")
	router.HandleFunc("/clients/consensus/nodes/{peerId}/peers", handlers.ClientsCLNodePeers).Methods("GET")
	router.HandleFunc("/clients/consensus/peermap", handlers.ClientsCLPeerMap).Methods("GET")
	router.HandleFunc("/clients/execution", handlers.ClientsEl).Methods("GET")
	router.HandleFunc("/clients/execution/refresh", handlers.ClientsELRefresh).Methods("POST")
	router.HandleFunc("/clients/execution/refresh/status", handlers.ClientsELRefreshStatus).Methods("GET")
	router.HandleFunc("/clients/execution/status/{clientName}", handlers.ClientsElStatus).Methods("GET")
	router.HandleFunc("/forks", handlers.Forks).Methods("GET")
	router.HandleFunc("/chain-forks", handlers.ChainForks).Methods("GET")
	router.HandleFunc("/epochs", handlers.Epochs).Methods("GET")
	router.HandleFunc("/epoch/{epoch}", handlers.Epoch).Methods("GET")
	router.HandleFunc("/slots", handlers.Slots).Methods("GET")
	router.HandleFunc("/slots/filtered", handlers.SlotsFiltered).Methods("GET")
	router.HandleFunc("/slot/{slotOrHash}", handlers.Slot).Methods("GET")
	router.HandleFunc("/slot/{slotOrHash}/tracoor", handlers.SlotTracoor).Methods("GET")
	router.HandleFunc("/slot/{slotOrHash}/duties", handlers.SlotDuties).Methods("GET")
	router.HandleFunc("/slot/{slotOrHash}/bidseen", handlers.SlotBidSeen).Methods("GET")
	router.HandleFunc("/slot/{slotOrHash}/inclusionlists", handlers.SlotInclusionLists).Methods("GET")
	router.HandleFunc("/slot/{slotOrHash}/proofs", handlers.SlotExecutionProofs).Methods("GET")
	router.HandleFunc("/slot/{slotOrHash}/proofs/{type}/{prover}", handlers.SlotExecutionProofDownload).Methods("GET")
	router.HandleFunc("/slot/{slotOrHash}/arrival", handlers.SlotArrival).Methods("GET")
	router.HandleFunc("/slot/{slotOrHash}/waves", handlers.SlotWaves).Methods("GET")
	router.HandleFunc("/slot/{slotOrHash}/attesters", handlers.SlotAttesters).Methods("GET")
	router.HandleFunc("/slot/{root}/blob/{index}", handlers.SlotBlob).Methods("GET")
	router.HandleFunc("/slot/{slotOrHash}/bal", handlers.SlotBlockAccessList).Methods("GET")
	router.HandleFunc("/blocks", handlers.Blocks).Methods("GET")
	router.HandleFunc("/blocks/filtered", handlers.BlocksFiltered).Methods("GET")
	router.HandleFunc("/block/{numberOrHash}", handlers.Block).Methods("GET")
	router.HandleFunc("/blobs", handlers.Blobs).Methods("GET")
	router.HandleFunc("/address/{address}", handlers.Address).Methods("GET")
	router.HandleFunc("/address/{address}/balances", handlers.AddressBalances).Methods("GET")
	router.HandleFunc("/tx/{hash}", handlers.Transaction).Methods("GET")
	router.HandleFunc("/transactions", handlers.Transactions).Methods("GET")
	router.HandleFunc("/transfers", handlers.Transfers).Methods("GET")
	router.HandleFunc("/tokens", handlers.Tokens).Methods("GET")
	router.HandleFunc("/token/{address}", handlers.Token).Methods("GET")
	router.HandleFunc("/mev/blocks", handlers.MevBlocks).Methods("GET")
	router.HandleFunc("/analytics", handlers.Analytics).Methods("GET")

	router.HandleFunc("/search", handlers.Search).Methods("GET")
	router.HandleFunc("/search/{type}", handlers.SearchAhead).Methods("GET")
	router.HandleFunc("/validators", handlers.Validators).Methods("GET")
	if utils.Config.Frontend.ShowValidatorSummary {
		router.HandleFunc("/validators/summary", handlers.ValidatorsSummary).Methods("GET")
	}
	router.HandleFunc("/validators/activity", handlers.ValidatorsActivity).Methods("GET")
	router.HandleFunc("/validators/withdrawal-dashboard", handlers.ValidatorsWithdrawalDashboard).Methods("GET")
	router.HandleFunc("/validators/offline", handlers.ValidatorsOffline).Methods("GET")
	router.HandleFunc("/validators/deposits", handlers.Deposits).Methods("GET")
	router.HandleFunc("/validators/deposits/submit", handlers.SubmitDeposit).Methods("GET", "POST")
	router.HandleFunc("/validators/initiated_deposits", handlers.InitiatedDeposits).Methods("GET")
	router.HandleFunc("/validators/included_deposits", handlers.IncludedDeposits).Methods("GET")
	router.HandleFunc("/validators/queued_deposits", handlers.QueuedDeposits).Methods("GET")
	router.HandleFunc("/validators/voluntary_exits", handlers.VoluntaryExits).Methods("GET")
	router.HandleFunc("/validators/exits", handlers.Exits).Methods("GET")
	router.HandleFunc("/validators/slashings", handlers.Slashings).Methods("GET")
	router.HandleFunc("/validators/el_withdrawals", handlers.ElWithdrawals).Methods("GET")
	router.HandleFunc("/validators/withdrawals", handlers.Withdrawals).Methods("GET")
	router.HandleFunc("/validators/withdrawals/filtered", handlers.WithdrawalsList).Methods("GET")
	router.HandleFunc("/validators/queued_withdrawals", handlers.QueuedWithdrawals).Methods("GET")
	router.HandleFunc("/validators/consolidations", handlers.Consolidations).Methods("GET")
	router.HandleFunc("/validators/queued_consolidations", handlers.QueuedConsolidations).Methods("GET")
	router.HandleFunc("/validators/el_consolidations", handlers.ElConsolidations).Methods("GET")
	router.HandleFunc("/validators/submit_consolidations", handlers.SubmitConsolidation).Methods("GET")
	router.HandleFunc("/validators/submit_withdrawals", handlers.SubmitWithdrawal).Methods("GET")
	router.HandleFunc("/validator/{idxOrPubKey}", handlers.Validator).Methods("GET")
	router.HandleFunc("/validator/{index}/slots", handlers.ValidatorSlots).Methods("GET")
	router.HandleFunc("/builders", handlers.Builders).Methods("GET")
	router.HandleFunc("/builders/deposits", handlers.BuilderDeposits).Methods("GET")
	router.HandleFunc("/builders/exits", handlers.BuilderExits).Methods("GET")
	router.HandleFunc("/builders/submit_deposit", handlers.SubmitBuilderDeposit).Methods("GET")
	router.HandleFunc("/builders/submit_exit", handlers.SubmitBuilderExit).Methods("GET")
	router.HandleFunc("/builder/{idxOrPubKey}", handlers.BuilderDetail).Methods("GET")

	if utils.Config.Frontend.Pprof {
		// pprof exposes process internals (a heap dump contains RPC credentials
		// and keys), so it needs the pre-shared pprof key.
		// no trailing slash: net/http redirects /debug/pprof to the /debug/pprof/ index
		router.PathPrefix("/debug/pprof").Handler(handlers.DebugAuth(http.DefaultServeMux))
		router.HandleFunc("/debug/cache", handlers.DebugPage).Methods("GET")
	}

	if utils.Config.Frontend.Debug {
		// serve files from local directory when debugging, instead of from go embed file
		templatesHandler := http.FileServer(http.Dir("templates"))
		router.PathPrefix("/templates").Handler(http.StripPrefix("/templates/", templatesHandler))

		cssHandler := http.FileServer(http.Dir("static/css"))
		router.PathPrefix("/css").Handler(http.StripPrefix("/css/", cssHandler))

		doraUiHandler := http.FileServer(http.Dir("ui-package/dist"))
		router.PathPrefix("/ui-package").Handler(http.StripPrefix("/ui-package/", doraUiHandler))

		jsHandler := http.FileServer(http.Dir("static/js"))
		router.PathPrefix("/js").Handler(http.StripPrefix("/js/", jsHandler))
	} else {
		// serve dora ui package from go embed
		uiEmbedFS, _ := fs.Sub(uipackage.Files, "dist")
		uiFileSys := http.FS(uiEmbedFS)
		uiHandler := handlers.CustomFileServer(http.FileServer(uiFileSys), uiFileSys, handlers.NotFound)
		router.PathPrefix("/ui-package").Handler(http.StripPrefix("/ui-package/", uiHandler))
	}

	// serve static files from go embed
	fileSys := http.FS(static.Files)
	router.PathPrefix("/").Handler(handlers.CustomFileServer(http.FileServer(fileSys), fileSys, handlers.NotFound))
}

func createSwaggerHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Import the docs package to access SwaggerInfo
		swaggerInfo := docs.SwaggerInfo

		// Set the host dynamically based on the request
		swaggerInfo.Host = r.Host

		// Determine scheme based on request
		scheme := "http"
		if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
			scheme = "https"
		}
		swaggerInfo.Schemes = []string{scheme}

		// Serve the swagger UI with dynamic host configuration
		httpSwagger.Handler(
			httpSwagger.URL("/api/swagger/doc.json"),
			httpSwagger.DeepLinking(true),
		).ServeHTTP(w, r)
	})
}

type apiEndpoint struct {
	path     string
	handler  http.HandlerFunc
	methods  []string
	callCost int
}

func startApi(router *mux.Router) {
	// Define all API endpoints with their handlers and call costs in one place
	apiEndpoints := []apiEndpoint{
		// Validator APIs
		{"/v1/validator/{indexOrPubkey}", api.ApiValidatorGetV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/validator", api.ApiValidatorPostV1, []string{"POST", "OPTIONS"}, 1},
		{"/v1/validator/eth1/{eth1address}", api.ApiValidatorByEth1AddressV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/validator/withdrawalCredentials/{withdrawalCredentialsOrEth1address}", api.ApiWithdrawalCredentialsValidatorsV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/validator/{indexOrPubkey}/deposits", api.ApiValidatorDepositsV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/validators", api.APIValidatorsV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/validators/activity", api.APIValidatorsActivityV1, []string{"GET", "OPTIONS"}, 2},
		{"/v1/validators/status", api.APIValidatorsStatusV1, []string{"GET", "POST", "OPTIONS"}, 2},
		{"/v1/validator_names", api.APIValidatorNamesV1, []string{"GET", "POST", "OPTIONS"}, 1},

		// Epoch and slot APIs
		{"/v1/epochs", api.APIEpochsV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/epoch/{epoch}", api.ApiEpochV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/epoch/{epoch}/health", api.ApiEpochHealthV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/epoch/{epoch}/duties", api.APIEpochDutiesV1, []string{"GET", "OPTIONS"}, 2},
		{"/v1/slot/{slot}/committees", api.APISlotCommitteesV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/slot/{slotOrHash}", api.APISlotV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/slot/{slotOrHash}/arrival", api.APISlotArrivalV1, []string{"GET", "OPTIONS"}, 2},
		{"/v1/slot/{slotOrHash}/bids", api.APISlotBidsV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/slot/{slotOrHash}/block_access_list", api.APISlotBlockAccessListV1, []string{"GET", "OPTIONS"}, 2},
		{"/v1/slot/{slotOrHash}/ptc_votes", api.APISlotPtcVotesV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/slot/{slotOrHash}/inclusion_lists", api.APISlotInclusionListsV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/slot/{slotOrHash}/payload_header", api.APISlotPayloadHeaderV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/slots", api.APISlotsV1, []string{"GET", "OPTIONS"}, 1},

		// Deposit APIs
		{"/v1/deposits/included", api.APIDepositsIncludedV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/deposits/transactions", api.APIDepositsTransactionsV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/deposits/queue", api.APIDepositsQueueV1, []string{"GET", "OPTIONS"}, 1},

		// Validator action APIs
		{"/v1/slashings", api.APISlashingsV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/voluntary_exits", api.APIVoluntaryExitsV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/withdrawal_requests", api.APIWithdrawalRequestsV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/consolidation_requests", api.APIConsolidationRequestsV1, []string{"GET", "OPTIONS"}, 1},

		// MEV APIs
		{"/v1/mev_blocks", api.APIMevBlocksV1, []string{"GET", "OPTIONS"}, 1},

		// Network APIs
		{"/v1/network/overview", api.APINetworkOverviewV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/network/forks", api.APINetworkForksV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/network/splits", api.APINetworkSplitsV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/network/client_head_forks", api.APINetworkClientHeadForksV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/network/fast_confirmation", api.APINetworkFastConfirmationV1, []string{"GET", "OPTIONS"}, 1},

		// Analytics APIs (columnar Parquet store)
		{"/v1/analytics/blocks", api.APIAnalyticsBlocksV1, []string{"GET", "OPTIONS"}, 2},
		{"/v1/analytics/manifest", api.APIAnalyticsManifestV1, []string{"GET", "OPTIONS"}, 1},
		{"/v1/analytics/files/{fileID}.parquet", api.APIAnalyticsFileV1, []string{"GET", "HEAD", "OPTIONS"}, 1},

		// Client APIs
		{"/v1/clients/execution", api.APIExecutionClients, []string{"GET", "OPTIONS"}, 1},
		{"/v1/clients/consensus", api.APIConsensusClients, []string{"GET", "OPTIONS"}, 1},

		// DAS Guardian APIs (higher call cost due to computation intensity)
		{"/v1/das-guardian/scan", api.APIDasGuardianScan, []string{"POST", "OPTIONS"}, 10},
		{"/v1/das-guardian/mass-scan", api.APIDasGuardianMassScan, []string{"POST", "OPTIONS"}, 25},
	}

	// Set endpoint call costs from the map
	for _, endpoint := range apiEndpoints {
		middleware.SetEndpointCost("/api"+endpoint.path, endpoint.callCost)
	}

	// Add token authentication middleware first
	tokenAuthMiddleware := middleware.NewTokenAuthMiddleware()
	router.Use(tokenAuthMiddleware.Middleware)

	// Add call cost middleware (must run before rate limiter to set context)
	router.Use(middleware.CallCostMiddleware)

	// Add rate limiting middleware (depends on token info from auth middleware and call cost from context)
	rateLimitMiddleware := middleware.NewRateLimitMiddleware()
	router.Use(rateLimitMiddleware.Middleware)

	// Add CORS middleware last (can access token info from auth middleware)
	router.Use(middleware.CorsMiddleware)

	// Register all endpoints from the map
	for _, endpoint := range apiEndpoints {
		router.HandleFunc(endpoint.path, endpoint.handler).Methods(endpoint.methods...)
	}

	// Swagger UI with dynamic host
	router.PathPrefix("/swagger/").Handler(createSwaggerHandler())
}
