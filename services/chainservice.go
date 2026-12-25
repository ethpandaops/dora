package services

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	v1 "github.com/ethpandaops/go-eth2-client/api/v1"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/jmoiron/sqlx"

	"github.com/ethpandaops/dora/blockdb"
	"github.com/ethpandaops/dora/clients/consensus"
	"github.com/ethpandaops/dora/clients/execution"
	exerpc "github.com/ethpandaops/dora/clients/execution/rpc"
	"github.com/ethpandaops/dora/clients/sshtunnel"
	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/indexer/beacon"
	execindexer "github.com/ethpandaops/dora/indexer/execution"
	syscontracts "github.com/ethpandaops/dora/indexer/execution/system_contracts"
	"github.com/ethpandaops/dora/indexer/execution/txindexer"
	"github.com/ethpandaops/dora/indexer/mevrelay"
	"github.com/ethpandaops/dora/indexer/snooper"
	"github.com/ethpandaops/dora/types"
	"github.com/ethpandaops/dora/utils"
	"github.com/sirupsen/logrus"
)

type ChainService struct {
	ctx    context.Context
	logger logrus.FieldLogger

	attestingSetsMutex    sync.Mutex
	attestingSets         []*beacon.EpochStatsValues
	attestingSetsEpoch    phase0.Epoch
	attestingSetsStart    phase0.Epoch
	attestingSetsComplete bool
	consensusPool         *consensus.Pool
	executionPool         *execution.Pool
	beaconIndexer         *beacon.Indexer
	validatorNames        *ValidatorNames
	builderNames          *BuilderNames
	buildoorInventory     *BuildoorInventory
	upgradoorMaintenance  *UpgradoorMaintenance
	depositIndexer        *syscontracts.DepositIndexer
	consolidationIndexer  *syscontracts.ConsolidationIndexer
	withdrawalIndexer     *syscontracts.WithdrawalIndexer
	builderDepositIndexer *syscontracts.BuilderDepositIndexer
	builderExitIndexer    *syscontracts.BuilderExitIndexer
	validatorPQRegIndexer *syscontracts.PQRegistrationIndexer
	builderPQRegIndexer   *syscontracts.PQRegistrationIndexer
	mevRelayIndexer       *mevrelay.MevIndexer
	snooperManager        *snooper.SnooperManager
	txIndexer             *txindexer.TxIndexer
	ensResolver           *EnsResolver
	started               bool

	depositQueueIndexes depositQueueCache[resolvedDepositQueueIndexes]
	depositQueueAnchors depositQueueCache[dbtypes.Deposit]
}

var GlobalBeaconService *ChainService

// InitChainService is used to initialize the global beaconchain service
func InitChainService(ctx context.Context, logger logrus.FieldLogger) {
	if GlobalBeaconService != nil {
		return
	}

	// initialize client pools & indexers
	consensusPool := consensus.NewPool(ctx, logger.WithField("service", "cl-pool"))
	if utils.Config.Indexer.AttestationArrivals.Enabled {
		consensusPool.EnableAttestationStream()
	}

	executionPool := execution.NewPool(ctx, logger.WithField("service", "el-pool"))
	beaconIndexer := beacon.NewIndexer(ctx, logger.WithField("service", "cl-indexer"), consensusPool)
	chainState := consensusPool.GetChainState()
	validatorNames := NewValidatorNames(ctx, beaconIndexer, chainState)
	builderNames := NewBuilderNames(ctx, beaconIndexer, chainState)
	buildoorInventory := NewBuildoorInventory(ctx)
	upgradoorMaintenance := NewUpgradoorMaintenance(ctx)
	mevRelayIndexer := mevrelay.NewMevIndexer(ctx, logger.WithField("service", "mev-relay"), beaconIndexer, chainState)
	snooperManager := snooper.NewSnooperManager(ctx, logger.WithField("service", "snooper-manager"), beaconIndexer)
	ensResolver := NewEnsResolver(ctx, logger.WithField("service", "ens-resolver"), executionPool)

	// Set execution time provider
	beaconIndexer.SetExecutionTimeProvider(snooper.NewExecutionTimeProvider(snooperManager.GetCache()))

	GlobalBeaconService = &ChainService{
		ctx:                  ctx,
		logger:               logger,
		consensusPool:        consensusPool,
		executionPool:        executionPool,
		beaconIndexer:        beaconIndexer,
		validatorNames:       validatorNames,
		builderNames:         builderNames,
		buildoorInventory:    buildoorInventory,
		upgradoorMaintenance: upgradoorMaintenance,
		mevRelayIndexer:      mevRelayIndexer,
		snooperManager:       snooperManager,
		ensResolver:          ensResolver,
	}
}

// applyAuthGroupToEndpoint applies authGroup settings to an endpoint configuration
func applyAuthGroupToEndpoint(endpoint *types.EndpointConfig) (*types.EndpointConfig, error) {
	if endpoint.AuthGroup == "" {
		return endpoint, nil
	}

	authGroup, exists := utils.Config.AuthGroups[endpoint.AuthGroup]
	if !exists {
		return nil, fmt.Errorf("authGroup '%s' not found", endpoint.AuthGroup)
	}

	// Create a copy of the endpoint to avoid modifying the original
	endpointCopy := *endpoint

	// Apply credentials to URLs if provided
	if authGroup.Credentials != nil && (authGroup.Credentials.Username != "" || authGroup.Credentials.Password != "") {
		// Apply to main URL
		urlObj, err := url.Parse(endpointCopy.Url)
		if err != nil {
			return nil, fmt.Errorf("failed to parse URL: %v", err)
		}

		if authGroup.Credentials.Username != "" && authGroup.Credentials.Password != "" {
			urlObj.User = url.UserPassword(authGroup.Credentials.Username, authGroup.Credentials.Password)
		} else if authGroup.Credentials.Username != "" {
			urlObj.User = url.User(authGroup.Credentials.Username)
		} else if authGroup.Credentials.Password != "" {
			credParts := strings.SplitN(authGroup.Credentials.Password, ":", 2)
			if len(credParts) == 2 {
				urlObj.User = url.UserPassword(credParts[0], credParts[1])
			}
		}
		endpointCopy.Url = urlObj.String()

		// Apply to snooper URL if present
		if endpointCopy.EngineSnooperUrl != "" {
			snooperUrlObj, err := url.Parse(endpointCopy.EngineSnooperUrl)
			if err != nil {
				return nil, fmt.Errorf("failed to parse snooper URL: %v", err)
			}

			if authGroup.Credentials.Username != "" && authGroup.Credentials.Password != "" {
				snooperUrlObj.User = url.UserPassword(authGroup.Credentials.Username, authGroup.Credentials.Password)
			} else if authGroup.Credentials.Username != "" {
				snooperUrlObj.User = url.User(authGroup.Credentials.Username)
			} else if authGroup.Credentials.Password != "" {
				credParts := strings.SplitN(authGroup.Credentials.Password, ":", 2)
				if len(credParts) == 2 {
					snooperUrlObj.User = url.UserPassword(credParts[0], credParts[1])
				}
			}

			endpointCopy.EngineSnooperUrl = snooperUrlObj.String()
		}
	}

	// Merge headers (endpoint headers take precedence)
	if len(authGroup.Headers) > 0 {
		if endpointCopy.Headers == nil {
			endpointCopy.Headers = make(map[string]string)
		}
		for key, value := range authGroup.Headers {
			if _, exists := endpointCopy.Headers[key]; !exists {
				endpointCopy.Headers[key] = value
			}
		}
	}

	return &endpointCopy, nil
}

// StartService is used to start the beaconchain service
func (cs *ChainService) GetUpgradeWindows(ctx context.Context, minSlot uint64, maxSlot uint64, validator *uint64) *UpgradeWindows {
	return cs.upgradoorMaintenance.Windows(ctx, minSlot, maxSlot, validator)
}

func (cs *ChainService) StartService() error {
	if cs.started {
		return fmt.Errorf("service already started")
	}
	cs.started = true

	executionIndexerCtx := execindexer.NewIndexerCtx(cs.ctx, cs.logger.WithField("service", "el-indexer"), cs.executionPool, cs.consensusPool, cs.beaconIndexer)

	// load genesis config if configured
	if utils.Config.ExecutionApi.GenesisConfig != "" {
		genesis, err := utils.LoadGenesisFromPathOrURL(utils.Config.ExecutionApi.GenesisConfig)
		if err != nil {
			cs.logger.WithError(err).Errorf("failed to load execution layer genesis config from %s", utils.Config.ExecutionApi.GenesisConfig)
		} else if genesis != nil {
			cs.executionPool.GetChainState().SetGenesisConfig(genesis)
			cs.logger.Infof("loaded execution layer genesis config from %s", utils.Config.ExecutionApi.GenesisConfig)
		}
	}

	// add consensus clients
	for index, endpoint := range utils.Config.BeaconApi.Endpoints {
		// Apply authGroup settings if configured
		processedEndpoint, err := applyAuthGroupToEndpoint(&endpoint)
		if err != nil {
			cs.logger.Errorf("could not apply authGroup to beacon client '%v': %v", endpoint.Name, err)
			continue
		}

		endpointConfig := &consensus.ClientConfig{
			URL:        processedEndpoint.Url,
			Name:       processedEndpoint.Name,
			Headers:    processedEndpoint.Headers,
			DisableSSZ: utils.Config.KillSwitch.DisableSSZRequests,
		}

		if processedEndpoint.Ssh != nil {
			endpointConfig.SshConfig = &sshtunnel.SshConfig{
				Host:     processedEndpoint.Ssh.Host,
				Port:     processedEndpoint.Ssh.Port,
				User:     processedEndpoint.Ssh.User,
				Password: processedEndpoint.Ssh.Password,
				Keyfile:  processedEndpoint.Ssh.Keyfile,
			}
		}

		client, err := cs.consensusPool.AddEndpoint(endpointConfig)
		if err != nil {
			cs.logger.Errorf("could not add beacon client '%v' to pool: %v", processedEndpoint.Name, err)
			continue
		}

		cs.beaconIndexer.AddClient(uint16(index), client, processedEndpoint.Priority, processedEndpoint.Archive, processedEndpoint.SkipValidators)
	}

	if len(cs.consensusPool.GetAllEndpoints()) == 0 {
		return fmt.Errorf("no beacon clients configured")
	}

	// add execution clients
	for _, endpoint := range utils.Config.ExecutionApi.Endpoints {
		// Apply authGroup settings if configured
		processedEndpoint, err := applyAuthGroupToEndpoint(&endpoint)
		if err != nil {
			cs.logger.Errorf("could not apply authGroup to execution client '%v': %v", endpoint.Name, err)
			continue
		}

		endpointConfig := &execution.ClientConfig{
			URL:     processedEndpoint.Url,
			Name:    processedEndpoint.Name,
			Headers: processedEndpoint.Headers,
		}

		if processedEndpoint.Ssh != nil {
			endpointConfig.SshConfig = &sshtunnel.SshConfig{
				Host:     processedEndpoint.Ssh.Host,
				Port:     processedEndpoint.Ssh.Port,
				User:     processedEndpoint.Ssh.User,
				Password: processedEndpoint.Ssh.Password,
				Keyfile:  processedEndpoint.Ssh.Keyfile,
			}
		}

		client, err := cs.executionPool.AddEndpoint(endpointConfig)
		if err != nil {
			cs.logger.Errorf("could not add execution client '%v' to pool: %v", processedEndpoint.Name, err)
			continue
		}

		executionIndexerCtx.AddClientInfo(client, processedEndpoint.Priority, processedEndpoint.Archive)

		// Add snooper client if configured
		if processedEndpoint.EngineSnooperUrl != "" {
			if err := cs.snooperManager.AddClient(client, processedEndpoint.EngineSnooperUrl); err != nil {
				cs.logger.WithError(err).Errorf("could not add snooper client for '%v'", processedEndpoint.Name)
			}
		}
	}

	// initialize blockdb if configured
	switch utils.Config.BlockDb.Engine {
	case "pebble":
		err := blockdb.InitWithPebble(utils.Config.BlockDb.Pebble, cs.logger)
		if err != nil {
			return fmt.Errorf("failed initializing pebble blockdb: %v", err)
		}
		cs.logger.Infof("Pebble blockdb initialized at %v", utils.Config.BlockDb.Pebble.Path)
	case "s3":
		err := blockdb.InitWithS3(utils.Config.BlockDb.S3)
		if err != nil {
			return fmt.Errorf("failed initializing s3 blockdb: %v", err)
		}
		cs.logger.Infof("S3 blockdb initialized at %v", utils.Config.BlockDb.S3.Bucket)
	case "tiered":
		err := blockdb.InitWithTiered(utils.Config.BlockDb.Pebble, utils.Config.BlockDb.S3, cs.logger)
		if err != nil {
			return fmt.Errorf("failed initializing tiered blockdb: %v", err)
		}
		cs.logger.Infof("Tiered blockdb initialized (Pebble cache: %v, S3: %v)",
			utils.Config.BlockDb.Pebble.Path, utils.Config.BlockDb.S3.Bucket)
	default:
		cs.logger.Infof("Blockdb disabled")
	}

	// Provide the blockdb cache with a time->slot resolver so it can derive
	// cutoff slots for age-based eviction of slot-keyed namespaces (exec/duties).
	if blockdb.GlobalBlockDb != nil {
		chainState := cs.consensusPool.GetChainState()
		blockdb.GlobalBlockDb.SetTimeToSlotFn(func(t time.Time) uint64 {
			return uint64(chainState.TimeToSlot(t))
		})
	}

	// Select where the long-lived tx-hash index lives. "pebble" uses the
	// engine-native index (pebble backend, or pinned in the tiered cache);
	// "postgres" forces the relational el_txhash table; "auto"/"" uses native
	// only for the pebble backend (authoritative store) and postgres otherwise
	// (s3/tiered, where the local pebble is absent or a disposable cache).
	// Note: reconstruction of a pruned tx needs its block root from the beacon
	// `slots` table, which must be retained at least as long as DetailsRetention.
	if blockdb.GlobalBlockDb != nil && blockdb.GlobalBlockDb.SupportsExecData() {
		store := strings.ToLower(strings.TrimSpace(utils.Config.ExecutionIndexer.TxHashIndexStore))
		useDB := false
		switch store {
		case "postgres", "pg", "db":
			useDB = true
		case "pebble":
			if !blockdb.GlobalBlockDb.TxHashIndexNative() {
				cs.logger.Warnf("txHashIndexStore=pebble but the %q backend has no native index; using postgres", utils.Config.BlockDb.Engine)
				useDB = true
			}
		default: // auto
			useDB = utils.Config.BlockDb.Engine != "pebble"
		}
		if useDB {
			blockdb.GlobalBlockDb.SetTxHashIndex(db.NewDBTxHashIndex())
		}
		cs.logger.Infof("tx-hash index store: native=%v", blockdb.GlobalBlockDb.TxHashIndexNative())
	}

	// reset sync state if configured
	if utils.Config.Indexer.ResyncFromEpoch != nil {
		err := db.RunDBTransaction(func(tx *sqlx.Tx) error {
			syncState := &dbtypes.IndexerSyncState{
				Epoch: *utils.Config.Indexer.ResyncFromEpoch,
			}
			return db.SetExplorerState(cs.ctx, tx, "indexer.syncstate", syncState)
		})
		if err != nil {
			return fmt.Errorf("failed resetting sync state: %v", err)
		}
		cs.logger.Warnf("Reset explorer synchronization status to epoch %v as configured! Please remove this setting again.", *utils.Config.Indexer.ResyncFromEpoch)
	}

	// await beacon pool readiness. The indexer seeds its finalization position from the
	// pool's finality checkpoint, so besides the chain specs a finality report from at
	// least one client is required - without it the indexer would start at epoch 0.
	lastLog := time.Now()
	chainState := cs.consensusPool.GetChainState()
	for {
		specs := chainState.GetSpecs()
		if specs != nil && chainState.HasFinalityCheckpoint() {
			break
		}

		if time.Since(lastLog) > 10*time.Second {
			if specs == nil {
				cs.logger.Warnf("still waiting for chain specs... need at least 1 consensus client to load chain specs from.")
			} else {
				cs.logger.Warnf("still waiting for finality checkpoint... need at least 1 synced consensus client to load the finality checkpoint from.")
			}
			lastLog = time.Now()
		}

		time.Sleep(1 * time.Second)
	}

	specs := chainState.GetSpecs()
	genesis := chainState.GetGenesis()
	cs.logger.WithFields(logrus.Fields{
		"name":         specs.ConfigName,
		"genesis_time": genesis.GenesisTime,
		"genesis_fork": fmt.Sprintf("%x", genesis.GenesisForkVersion),
	}).Infof("beacon client pool ready")

	// start validator names updater
	validatorNamesLoading := cs.validatorNames.LoadValidatorNames()
	<-validatorNamesLoading

	go func() {
		cs.validatorNames.UpdateDb(cs.ctx)
		cs.validatorNames.StartUpdater()
	}()

	cs.builderNames.StartUpdater()
	cs.buildoorInventory.StartUpdater()
	cs.upgradoorMaintenance.StartUpdater()

	// start chain indexer
	cs.beaconIndexer.StartIndexer()

	// add execution indexers
	cs.depositIndexer = syscontracts.NewDepositIndexer(executionIndexerCtx)
	cs.consolidationIndexer = syscontracts.NewConsolidationIndexer(executionIndexerCtx)
	cs.withdrawalIndexer = syscontracts.NewWithdrawalIndexer(executionIndexerCtx)
	cs.builderDepositIndexer = syscontracts.NewBuilderDepositIndexer(executionIndexerCtx)
	cs.builderExitIndexer = syscontracts.NewBuilderExitIndexer(executionIndexerCtx)
	cs.validatorPQRegIndexer = syscontracts.NewValidatorPQRegistrationIndexer(executionIndexerCtx)
	cs.builderPQRegIndexer = syscontracts.NewBuilderPQRegistrationIndexer(executionIndexerCtx)

	// start EL transaction indexer if enabled
	if utils.Config.ExecutionIndexer.Enabled {
		cs.txIndexer = txindexer.NewTxIndexer(cs.logger.WithField("service", "tx-indexer"), executionIndexerCtx)
		if err := cs.txIndexer.Start(); err != nil {
			cs.logger.WithError(err).Error("failed to start tx indexer")
		}
	}

	// start MEV relay indexer
	cs.mevRelayIndexer.StartUpdater()

	// start optional ENS resolver
	if utils.Config.EnsResolver.Enabled {
		cs.ensResolver.StartUpdater()
	}

	return nil
}

// GetEnsResolver returns the ENS resolver service (always non-nil; a no-op when the
// feature is disabled).
func (bs *ChainService) GetEnsResolver() *EnsResolver {
	if bs == nil {
		return nil
	}
	return bs.ensResolver
}

func (bs *ChainService) StopService() {
	if !bs.started {
		return
	}

	if bs.txIndexer != nil {
		bs.txIndexer.Stop()
		bs.txIndexer = nil
	}

	if bs.beaconIndexer != nil {
		bs.beaconIndexer.StopIndexer()
		bs.beaconIndexer = nil
	}

	if bs.snooperManager != nil {
		bs.snooperManager.Close()
		bs.snooperManager = nil
	}

	if blockdb.GlobalBlockDb != nil {
		blockdb.GlobalBlockDb.Close()
	}
}

func (bs *ChainService) GetBeaconIndexer() *beacon.Indexer {
	return bs.beaconIndexer
}

func (bs *ChainService) GetTxIndexer() *txindexer.TxIndexer {
	return bs.txIndexer
}

func (bs *ChainService) GetConsolidationIndexer() *syscontracts.ConsolidationIndexer {
	return bs.consolidationIndexer
}

func (bs *ChainService) GetWithdrawalIndexer() *syscontracts.WithdrawalIndexer {
	return bs.withdrawalIndexer
}

func (bs *ChainService) GetBuilderDepositIndexer() *syscontracts.BuilderDepositIndexer {
	return bs.builderDepositIndexer
}

func (bs *ChainService) GetBuilderExitIndexer() *syscontracts.BuilderExitIndexer {
	return bs.builderExitIndexer
}

func (bs *ChainService) GetPQRegistrationIndexer(builder bool) *syscontracts.PQRegistrationIndexer {
	if builder {
		return bs.builderPQRegIndexer
	}
	return bs.validatorPQRegIndexer
}

func (bs *ChainService) GetSnooperManager() *snooper.SnooperManager {
	return bs.snooperManager
}

func (bs *ChainService) GetConsensusClients() []*consensus.Client {
	if bs == nil || bs.consensusPool == nil {
		return nil
	}

	return bs.consensusPool.GetAllEndpoints()
}

func (bs *ChainService) GetExecutionClients() []*execution.Client {
	return bs.executionPool.GetAllEndpoints()
}

func (bs *ChainService) GetChainState() *consensus.ChainState {
	if bs == nil || bs.consensusPool == nil {
		return nil
	}

	return bs.consensusPool.GetChainState()
}

func (bs *ChainService) GetExecutionChainState() *execution.ChainState {
	if bs == nil || bs.executionPool == nil {
		return nil
	}

	return bs.executionPool.GetChainState()
}

func (bs *ChainService) GetSystemContractAddress(systemContract string) common.Address {
	return bs.executionPool.GetChainState().GetSystemContractAddress(systemContract)
}

// GetSystemContractAddresses returns a map of all known system contract
// addresses to their human-readable labels (with EIP tags). Includes
// deposit, withdrawal request, consolidation request, builder request,
// PQ registration request (EIP-8483, when Heze is scheduled or explicitly
// provided by eth_config), beacon roots, and block hash history contracts.
func (bs *ChainService) GetSystemContractAddresses() map[common.Address]string {
	var specs *consensus.ChainSpec
	if chainState := bs.GetChainState(); chainState != nil {
		specs = chainState.GetSpecs()
	}
	return resolveSystemContractAddresses(specs, bs.GetExecutionChainState())
}

func resolveSystemContractAddresses(specs *consensus.ChainSpec, execChainState *execution.ChainState) map[common.Address]string {
	labels := map[string]string{
		exerpc.WithdrawalRequestContract:     "Withdrawal Request (EIP-7002)",
		exerpc.ConsolidationRequestContract:  "Consolidation Request (EIP-7251)",
		exerpc.BeaconRootsContract:           "Beacon Roots (EIP-4788)",
		exerpc.HistoryStorageContract:        "Block Hash History (EIP-2935)",
		exerpc.BuilderDepositRequestContract: "Builder Deposit (EIP-8282)",
		exerpc.BuilderExitRequestContract:    "Builder Exit (EIP-8282)",
	}
	hezeLabels := map[string]string{
		exerpc.ValidatorPQRegistrationRequestContract: "Validator PQ Registration (EIP-8483)",
		exerpc.BuilderPQRegistrationRequestContract:   "Builder PQ Registration (EIP-8483)",
	}
	result := make(map[common.Address]string, len(labels)+len(hezeLabels)+2)

	hezeScheduled := specs != nil && specs.HezeForkEpoch != nil && *specs.HezeForkEpoch < math.MaxUint64

	if execChainState != nil {
		for name, label := range labels {
			if addr := execChainState.GetSystemContractAddress(name); addr != (common.Address{}) {
				result[addr] = label
			}
		}
		for name, label := range hezeLabels {
			if addr := execChainState.GetConfiguredSystemContractAddress(name); addr != (common.Address{}) {
				result[addr] = label
			} else if hezeScheduled {
				if addr := execution.DefaultSystemContractAddresses[name]; addr != (common.Address{}) {
					result[addr] = label
				}
			}
		}
	} else {
		for name, addr := range execution.DefaultSystemContractAddresses {
			if label, ok := labels[name]; ok {
				result[addr] = label
			} else if hezeScheduled {
				if label, ok := hezeLabels[name]; ok {
					result[addr] = label
				}
			}
		}
	}

	// Add deposit contract (from consensus chain spec)
	if specs != nil && len(specs.DepositContractAddress) == 20 {
		var depositAddr common.Address
		copy(depositAddr[:], specs.DepositContractAddress)
		result[depositAddr] = "Deposit Contract"
	}

	// Well-known static addresses (no on-chain config source)
	result[common.HexToAddress("0x4e59b44847b379578588920ca78fbf26c0b4956c")] = "Arachnid CREATE2 Factory (EIP-7997)"

	return result
}

func (bs *ChainService) GetHeadForks(readyOnly bool) []*beacon.ForkHead {
	return bs.beaconIndexer.GetForkHeads()
}

func (bs *ChainService) GetCanonicalForkKeys() []beacon.ForkKey {
	canonicalHead := bs.beaconIndexer.GetCanonicalHead(nil)
	if canonicalHead == nil {
		return []beacon.ForkKey{0}
	}

	return bs.beaconIndexer.GetParentForkIds(canonicalHead.GetForkId())
}

func (bs *ChainService) GetCanonicalForkIds() []uint64 {
	parentForkKeys := bs.GetCanonicalForkKeys()
	forkIds := make([]uint64, len(parentForkKeys))
	for idx, forkId := range parentForkKeys {
		forkIds[idx] = uint64(forkId)
	}
	return forkIds
}

func (bs *ChainService) isCanonicalForkId(forkId uint64, canonicalForkIds []uint64) bool {
	for _, canonicalForkId := range canonicalForkIds {
		if canonicalForkId == forkId {
			return true
		}
	}
	return false
}

func (bs *ChainService) GetValidatorName(index uint64) string {
	if index&BuilderIndexFlag != 0 {
		return bs.GetBuilderName(index)
	}
	return bs.validatorNames.GetValidatorName(index)
}

// GetValidatorNameAt returns the validator name assignment valid at the given slot.
// Identical to GetValidatorName on networks without name history.
func (bs *ChainService) GetValidatorNameAt(index uint64, slot phase0.Slot) string {
	if index&BuilderIndexFlag != 0 {
		return bs.GetBuilderName(index)
	}
	return bs.validatorNames.GetValidatorNameAt(index, slot)
}

// GetValidatorNameAtTime returns the validator name assignment valid at the given unix
// time. Used for rows that only carry an execution layer block time instead of a slot.
func (bs *ChainService) GetValidatorNameAtTime(index uint64, ts int64) string {
	if index&BuilderIndexFlag != 0 {
		return bs.GetBuilderName(index)
	}
	return bs.validatorNames.GetValidatorNameAtTime(index, ts)
}

// GetBuilderName returns the name of the builder currently occupying the given index. The
// configured builder names take precedence over the names reported by buildoor instances.
func (bs *ChainService) GetBuilderName(builderIndex uint64) string {
	if name := bs.builderNames.GetBuilderName(builderIndex); name != "" {
		return name
	}
	return bs.buildoorInventory.GetBuilderName(builderIndex)
}

// GetBuilderNameByPubkey returns the configured name of the builder with the given pubkey,
// including builders whose index has been reused since.
func (bs *ChainService) GetBuilderNameByPubkey(pubkey types.PubKey) string {
	return bs.builderNames.GetBuilderNameByPubkey(pubkey)
}

func (bs *ChainService) GetBuilderURL(builderIndex uint64) string {
	return bs.buildoorInventory.GetBuilderURL(builderIndex)
}

func (bs *ChainService) GetValidatorNamesCount() uint64 {
	return bs.validatorNames.GetValidatorNamesCount()
}

func (bs *ChainService) GetFinalizedEpoch() (phase0.Epoch, phase0.Root) {
	chainState := bs.consensusPool.GetChainState()
	return chainState.GetFinalizedCheckpoint()
}

func (bs *ChainService) GetGenesis() (*v1.Genesis, error) {
	chainState := bs.consensusPool.GetChainState()
	return chainState.GetGenesis(), nil
}

func (bs *ChainService) GetParentForkIds(forkId beacon.ForkKey) []beacon.ForkKey {
	return bs.beaconIndexer.GetParentForkIds(forkId)
}

func (bs *ChainService) GetRecentEpochStats(overrideForkId *beacon.ForkKey) (*beacon.EpochStatsValues, phase0.Epoch) {
	chainState := bs.consensusPool.GetChainState()
	currentEpoch := chainState.CurrentEpoch()

	var recentEpochStatsValues *beacon.EpochStatsValues

	epochStatsEpoch := currentEpoch
	for epochStatsEpoch+3 > currentEpoch {
		recentEpochStats := bs.beaconIndexer.GetEpochStats(epochStatsEpoch, overrideForkId)
		if recentEpochStats != nil {
			recentEpochStatsValues = recentEpochStats.GetValues(false)
			if recentEpochStatsValues != nil {
				break
			}
		}
		if epochStatsEpoch == 0 {
			break
		}
		epochStatsEpoch--
	}

	return recentEpochStatsValues, epochStatsEpoch
}

type ConsensusClientFork struct {
	Slot phase0.Slot
	Root phase0.Root

	ReadyClients []*beacon.Client
	AllClients   []*beacon.Client
}

func (bs *ChainService) GetConsensusClientForks() []*ConsensusClientFork {
	headForks := []*ConsensusClientFork{}
	chainState := bs.consensusPool.GetChainState()
	for _, client := range bs.beaconIndexer.GetAllClients() {
		cHeadSlot, cHeadRoot := client.GetClient().GetLastHead()
		var matchingFork *ConsensusClientFork
		for _, fork := range headForks {

			if cHeadSlot < chainState.GetFinalizedSlot() && bytes.Equal(fork.Root[:], cHeadRoot[:]) {
				// TODO: find a more elegant way to group forks for finalized blocks
				matchingFork = fork
				break
			}

			isInChain, _ := bs.beaconIndexer.GetBlockDistance(cHeadRoot, fork.Root)
			if isInChain {
				matchingFork = fork
				break
			}

			isInChain, _ = bs.beaconIndexer.GetBlockDistance(fork.Root, cHeadRoot)
			if isInChain {
				fork.Root = cHeadRoot
				fork.Slot = cHeadSlot
				matchingFork = fork
				break
			}
		}
		if matchingFork == nil {
			matchingFork = &ConsensusClientFork{
				Root:       cHeadRoot,
				Slot:       cHeadSlot,
				AllClients: []*beacon.Client{client},
			}
			headForks = append(headForks, matchingFork)
		} else {
			matchingFork.AllClients = append(matchingFork.AllClients, client)
		}
	}
	for _, fork := range headForks {
		fork.ReadyClients = make([]*beacon.Client, 0)
		sort.Slice(fork.AllClients, func(a, b int) bool {
			prioA := fork.AllClients[a].GetPriority()
			prioB := fork.AllClients[b].GetPriority()
			return prioA > prioB
		})
		for _, client := range fork.AllClients {
			var headDistance uint64 = 0
			_, cHeadRoot := client.GetClient().GetLastHead()
			if !bytes.Equal(fork.Root[:], cHeadRoot[:]) {
				_, headDistance = bs.beaconIndexer.GetBlockDistance(cHeadRoot, fork.Root)
			}
			if headDistance < 2 {
				fork.ReadyClients = append(fork.ReadyClients, client)
			}
		}
	}

	// sort by relevance (client count)
	sort.Slice(headForks, func(a, b int) bool {
		countA := len(headForks[a].ReadyClients)
		countB := len(headForks[b].ReadyClients)
		return countA > countB
	})

	return headForks
}
