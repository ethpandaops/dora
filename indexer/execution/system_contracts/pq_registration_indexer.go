package system_contracts

import (
	"encoding/binary"
	"fmt"
	"math"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethpandaops/go-eth2-client/spec/heze"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/ethpandaops/spamoor/txtypes"
	"github.com/jmoiron/sqlx"
	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/dora/clients/consensus"
	"github.com/ethpandaops/dora/clients/execution/rpc"
	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/indexer/beacon"
	"github.com/ethpandaops/dora/indexer/execution"
	dtypes "github.com/ethpandaops/dora/types"
	"github.com/ethpandaops/dora/utils"
)

// PQRegistrationIndexer indexes an EIP-8483 PQ registration system contract
// (validator or builder registrations).
type PQRegistrationIndexer struct {
	indexerCtx         *execution.IndexerCtx
	logger             logrus.FieldLogger
	builder            bool
	contractName       string
	pqDataSize         int
	indexer            *contractIndexer[dbtypes.PQRegistrationTx]
	matcher            *transactionMatcher[pqRegistrationMatch]
	activationResolver *forkActivationResolver
}

type pqRegistrationMatch struct {
	slotRoot  []byte
	slotIndex uint64
	txHash    []byte
}

// NewValidatorPQRegistrationIndexer creates the indexer for the validator PQ registration contract.
func NewValidatorPQRegistrationIndexer(indexer *execution.IndexerCtx) *PQRegistrationIndexer {
	return newPQRegistrationIndexer(indexer, false)
}

// NewBuilderPQRegistrationIndexer creates the indexer for the builder PQ registration contract.
func NewBuilderPQRegistrationIndexer(indexer *execution.IndexerCtx) *PQRegistrationIndexer {
	return newPQRegistrationIndexer(indexer, true)
}

func newPQRegistrationIndexer(indexer *execution.IndexerCtx, builder bool) *PQRegistrationIndexer {
	batchSize := utils.Config.ExecutionApi.LogBatchSize
	if batchSize == 0 {
		batchSize = 1000
	}

	name := "validator_pq_registrations"
	stateName := "validatorpqregistration"
	contractName := rpc.ValidatorPQRegistrationRequestContract
	pqDataSize := len(heze.ValidatorPQRegistrationRequest{}.PQData)
	if builder {
		name = "builder_pq_registrations"
		stateName = "builderpqregistration"
		contractName = rpc.BuilderPQRegistrationRequestContract
		pqDataSize = len(heze.BuilderPQRegistrationRequest{}.PQData)
	}

	pi := &PQRegistrationIndexer{
		indexerCtx:   indexer,
		logger:       indexer.Logger.WithField("indexer", name),
		builder:      builder,
		contractName: contractName,
		pqDataSize:   pqDataSize,
		activationResolver: newForkActivationResolver(indexer, func(specs *consensus.ChainSpec) *uint64 {
			return specs.HezeForkEpoch
		}),
	}

	specs := indexer.ChainState.GetSpecs()
	dequeueRate := specs.MaxValidatorPQRegistrationRequestsPerPayload
	if builder {
		dequeueRate = specs.MaxBuilderPQRegistrationRequestsPerPayload
	}

	pi.indexer = newContractIndexer(
		indexer,
		indexer.Logger.WithField("contract-indexer", name),
		&contractIndexerOptions[dbtypes.PQRegistrationTx]{
			stateKey:  "indexer." + stateName + "indexer",
			batchSize: batchSize,
			contractAddress: func() common.Address {
				return pi.indexerCtx.GetSystemContractAddress(pi.contractName)
			},
			deployBlock: uint64(utils.Config.ExecutionApi.HezeDeployBlock),
			dequeueRate: dequeueRate,

			queueActivationBlock: pi.activationResolver.resolveActivationBlock,
			loadRebaseRows:       pi.loadRebaseRows,
			persistRebaseRows:    pi.persistRebaseRows,

			processFinalTx:  pi.processFinalTx,
			processRecentTx: pi.processRecentTx,
			persistTxs:      pi.persistRegistrationTxs,
		},
	)

	pi.matcher = newTransactionMatcher(
		indexer,
		indexer.Logger.WithField("contract-matcher", name),
		&transactionMatcherOptions[pqRegistrationMatch]{
			stateKey:    "indexer." + stateName + "matcher",
			deployBlock: uint64(utils.Config.ExecutionApi.HezeDeployBlock),
			timeLimit:   2 * time.Second,

			matchBlockRange: pi.matchBlockRange,
			persistMatches:  pi.persistMatches,
		},
	)

	go pi.runIndexerLoop()

	return pi
}

// GetMatcherHeight returns the last processed el block number from the transaction matcher.
func (pi *PQRegistrationIndexer) GetMatcherHeight() uint64 {
	return pi.matcher.GetMatcherHeight()
}

func (pi *PQRegistrationIndexer) runIndexerLoop() {
	defer utils.HandleSubroutinePanic("PQRegistrationIndexer.runIndexerLoop", pi.runIndexerLoop)

	for {
		time.Sleep(30 * time.Second)

		specs := pi.indexerCtx.ChainState.GetSpecs()
		if specs == nil || specs.HezeForkEpoch == nil || *specs.HezeForkEpoch == math.MaxUint64 {
			continue
		}

		pi.logger.Debugf("run pq registration indexer logic")

		err := pi.indexer.runContractIndexer()
		if err != nil {
			pi.logger.Errorf("indexer error: %v", err)
		}

		err = pi.matcher.runTransactionMatcher(pi.indexer.state.FinalBlock)
		if err != nil {
			pi.logger.Errorf("matcher error: %v", err)
		}
	}
}

func (pi *PQRegistrationIndexer) buildRequestTx(log *types.Log, tx *txtypes.Transaction, header *types.Header, txFrom common.Address, dequeueBlock uint64) (*dbtypes.PQRegistrationTx, error) {
	requestTx := pi.parseRequestLog(log)
	if requestTx == nil {
		return nil, fmt.Errorf("invalid pq registration log")
	}

	beaconIndexer := pi.indexerCtx.BeaconIndexer
	if pi.builder {
		if index, found := beaconIndexer.GetBuilderIndexByPubkey(dtypes.PubKey(requestTx.PublicKey)); found {
			ownerIndex := uint64(index)
			requestTx.OwnerIndex = &ownerIndex
		}
	} else {
		if index, found := beaconIndexer.GetValidatorIndexByPubkey(dtypes.PubKey(requestTx.PublicKey)); found {
			ownerIndex := uint64(index)
			requestTx.OwnerIndex = &ownerIndex
		}
		// a consolidation registration names its target by public key
		if [32]byte(requestTx.PQData[:32]) == [32]byte{} {
			if index, found := beaconIndexer.GetValidatorIndexByPubkey(dtypes.PubKey(requestTx.PQData[32:])); found {
				targetIndex := uint64(index)
				requestTx.TargetIndex = &targetIndex
			}
		}
	}

	txTo := txRecipient(tx, log)

	requestTx.BlockTime = header.Time
	requestTx.TxSender = txFrom[:]
	requestTx.TxTarget = txTo[:]
	requestTx.DequeueBlock = dequeueBlock

	if txTo == log.Address {
		if value := tx.Value(); value != nil && value.IsUint64() && value.Uint64() <= math.MaxInt64 {
			fee := value.Uint64()
			requestTx.Fee = &fee
		}
	}

	return requestTx, nil
}

func (pi *PQRegistrationIndexer) processFinalTx(log *types.Log, tx *txtypes.Transaction, header *types.Header, txFrom common.Address, dequeueBlock uint64, _ []*dbtypes.PQRegistrationTx) (*dbtypes.PQRegistrationTx, error) {
	return pi.buildRequestTx(log, tx, header, txFrom, dequeueBlock)
}

func (pi *PQRegistrationIndexer) processRecentTx(log *types.Log, tx *txtypes.Transaction, header *types.Header, txFrom common.Address, dequeueBlock uint64, fork *execution.ForkWithClients, _ []*dbtypes.PQRegistrationTx) (*dbtypes.PQRegistrationTx, error) {
	requestTx, err := pi.buildRequestTx(log, tx, header, txFrom, dequeueBlock)
	if err != nil {
		return nil, err
	}

	clBlock := pi.indexerCtx.BeaconIndexer.GetBlocksByExecutionBlockHash(phase0.Hash32(log.BlockHash))
	if len(clBlock) > 0 {
		requestTx.ForkId = uint64(clBlock[0].GetForkId())
	} else {
		requestTx.ForkId = uint64(fork.ForkId)
	}

	return requestTx, nil
}

func (pi *PQRegistrationIndexer) parseRequestLog(log *types.Log) *dbtypes.PQRegistrationTx {
	recordSize := 20 + 48 + pi.pqDataSize
	logSize := recordSize
	if !pi.builder {
		// validator records end with a little-endian uint16 sweep threshold
		logSize += 2
	}
	if len(log.Data) < logSize {
		pi.logger.Warnf("invalid pq registration log data length: %v", len(log.Data))
		return nil
	}

	pubkey := log.Data[20:68]

	requestTx := &dbtypes.PQRegistrationTx{
		BlockNumber:   log.BlockNumber,
		BlockIndex:    uint64(log.Index),
		BlockRoot:     log.BlockHash[:],
		Builder:       pi.builder,
		SourceAddress: log.Data[0:20],
		PublicKey:     pubkey,
		PQData:        log.Data[68:recordSize],
		TxHash:        log.TxHash[:],
	}
	if !pi.builder {
		requestTx.SweepThreshold = binary.LittleEndian.Uint16(log.Data[recordSize:logSize])
	}

	return requestTx
}

func (pi *PQRegistrationIndexer) loadRebaseRows(maxBlockNumber uint64) []*dequeueRebaseRow {
	registrationTxs := db.GetPQRegistrationTxsUpToBlock(pi.indexerCtx.Ctx, pi.builder, maxBlockNumber)

	rows := make([]*dequeueRebaseRow, len(registrationTxs))
	for idx, registrationTx := range registrationTxs {
		rows[idx] = &dequeueRebaseRow{
			blockRoot:    registrationTx.BlockRoot,
			blockNumber:  registrationTx.BlockNumber,
			blockIndex:   registrationTx.BlockIndex,
			forkId:       registrationTx.ForkId,
			dequeueBlock: registrationTx.DequeueBlock,
		}
	}

	return rows
}

func (pi *PQRegistrationIndexer) persistRebaseRows(tx *sqlx.Tx, rows []*dequeueRebaseRow) error {
	for _, row := range rows {
		err := db.UpdatePQRegistrationTxDequeueBlock(pi.indexerCtx.Ctx, tx, row.blockRoot, row.blockIndex, row.dequeueBlock)
		if err != nil {
			return fmt.Errorf("error while updating pq registration tx dequeue block: %w", err)
		}
	}

	return nil
}

func (pi *PQRegistrationIndexer) persistRegistrationTxs(tx *sqlx.Tx, requests []*dbtypes.PQRegistrationTx) error {
	err := db.InsertPQRegistrationTxs(pi.indexerCtx.Ctx, tx, requests)
	if err != nil {
		return fmt.Errorf("error while inserting pq registration txs: %v", err)
	}

	return nil
}

func (pi *PQRegistrationIndexer) matchBlockRange(fromBlock uint64, toBlock uint64) ([]*pqRegistrationMatch, error) {
	requestMatches := []*pqRegistrationMatch{}

	dequeueTxs := db.GetPQRegistrationTxsByDequeueRange(pi.indexerCtx.Ctx, pi.builder, fromBlock, toBlock)
	if len(dequeueTxs) == 0 {
		return requestMatches, nil
	}

	firstBlock := dequeueTxs[0].DequeueBlock
	lastBlock := dequeueTxs[len(dequeueTxs)-1].DequeueBlock

	for _, registration := range db.GetPQRegistrationsByElBlockRange(pi.indexerCtx.Ctx, pi.builder, firstBlock, lastBlock) {
		if len(registration.TxHash) > 0 {
			continue
		}

		parentForkIds := pi.indexerCtx.BeaconIndexer.GetParentForkIds(beacon.ForkKey(registration.ForkId))
		isParentFork := func(forkId uint64) bool {
			if forkId == registration.ForkId {
				return true
			}
			for _, parentForkId := range parentForkIds {
				if uint64(parentForkId) == forkId {
					return true
				}
			}
			return false
		}

		matchingTxs := []*dbtypes.PQRegistrationTx{}
		for _, tx := range dequeueTxs {
			if tx.DequeueBlock == registration.BlockNumber && isParentFork(tx.ForkId) {
				matchingTxs = append(matchingTxs, tx)
			}
		}

		if len(matchingTxs) == 0 {
			for _, tx := range dequeueTxs {
				if tx.DequeueBlock == registration.BlockNumber {
					matchingTxs = append(matchingTxs, tx)
				}
			}
		}

		if len(matchingTxs) < int(registration.SlotIndex)+1 {
			continue
		}

		txHash := matchingTxs[registration.SlotIndex].TxHash
		pi.logger.Debugf("Matched pq registration %d:%v with tx 0x%x", registration.SlotNumber, registration.SlotIndex, txHash)

		requestMatches = append(requestMatches, &pqRegistrationMatch{
			slotRoot:  registration.SlotRoot,
			slotIndex: registration.SlotIndex,
			txHash:    txHash,
		})
	}

	return requestMatches, nil
}

func (pi *PQRegistrationIndexer) persistMatches(tx *sqlx.Tx, matches []*pqRegistrationMatch) error {
	for _, match := range matches {
		err := db.UpdatePQRegistrationTxHash(pi.indexerCtx.Ctx, tx, match.slotRoot, pi.builder, match.slotIndex, match.txHash)
		if err != nil {
			return err
		}
	}

	return nil
}
