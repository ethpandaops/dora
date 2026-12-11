package statetransition

import (
	"testing"

	"github.com/ethpandaops/dora/clients/consensus"
	"github.com/ethpandaops/dora/indexer/beacon/depositsig"
	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/altair"
	"github.com/ethpandaops/go-eth2-client/spec/bellatrix"
	"github.com/ethpandaops/go-eth2-client/spec/capella"
	"github.com/ethpandaops/go-eth2-client/spec/electra"
	"github.com/ethpandaops/go-eth2-client/spec/gloas"
	"github.com/ethpandaops/go-eth2-client/spec/heze"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	dynssz "github.com/pk910/dynamic-ssz"
	blsu "github.com/protolambda/bls12-381-util"
	zrnt_common "github.com/protolambda/zrnt/eth2/beacon/common"
	"github.com/protolambda/ztyp/tree"
)

func testHezeSpecs(hezeForkEpoch uint64) *consensus.ChainSpec {
	specs := &consensus.ChainSpec{}
	specs.SlotsPerEpoch = 8
	specs.SlotsPerHistoricalRoot = 64
	specs.EpochsPerHistoricalVector = 64
	specs.EpochsPerSlashingVector = 64
	specs.EpochsPerEth1VotingPeriod = 4
	specs.EpochsPerSyncCommitteePeriod = 8
	specs.SyncCommitteeSize = 32
	specs.HysteresisQuotient = 4
	specs.HysteresisDownwardMultiplier = 1
	specs.HysteresisUpwardMultiplier = 5
	specs.BaseRewardFactor = 64
	specs.InactivityScoreBias = 4
	specs.InactivityScoreRecoveryRate = 16
	specs.InactivityPenaltyQuotientBellatrix = 16777216
	specs.MinEpochsToInactivityPenalty = 4
	specs.MinSlashingPenaltyQuotientElectra = 4096
	specs.ProportionalSlashingMultiplierBellatrix = 3
	specs.TargetCommitteeSize = 4
	specs.MaxCommitteesPerSlot = 4
	specs.ShuffleRoundCount = 10
	specs.MaxPendingDepositsPerEpoch = 16
	specs.MaxPendingPartialsPerWithdrawalsSweep = 6
	specs.MinSeedLookahead = 1
	specs.MaxSeedLookahead = 4
	specs.MinValidatorWithdrawbilityDelay = 256
	specs.MinBuilderWithdrawabilityDelay = 64
	specs.ShardCommitteePeriod = 0
	specs.EffectiveBalanceIncrement = 1_000_000_000
	specs.MinActivationBalance = 32_000_000_000
	specs.MaxEffectiveBalance = 32_000_000_000
	specs.MaxEffectiveBalanceElectra = 2_048_000_000_000
	specs.ChurnLimitQuotient = 65536
	specs.ChurnLimitQuotientGloas = 32
	specs.ConsolidationChurnLimitQuotient = 1
	specs.MinPerEpochChurnLimitElectra = 128_000_000_000
	specs.MaxPerEpochActivationExitChurnLimit = 256_000_000_000
	specs.MaxPerEpochActivationChurnLimitGloas = 256_000_000_000
	specs.PendingConsolidationsLimit = 64
	specs.MaxWithdrawalsPerPayload = 16
	specs.MaxValidatorsPerWithdrawalsSweep = 16
	specs.MaxBuildersPerWithdrawalsSweep = 16
	specs.PtcSize = 4
	specs.GloasForkVersion = phase0.Version{0x07, 0x00, 0x00, 0x00}
	specs.HezeForkVersion = phase0.Version{0x08, 0x00, 0x00, 0x00}
	specs.HezeForkEpoch = &hezeForkEpoch
	specs.MaxValidatorPQRegistrationRequestsPerPayload = 1024
	specs.MaxBuilderPQRegistrationRequestsPerPayload = 1024
	return specs
}

func testHezeState(version spec.DataVersion, slot phase0.Slot, specs *consensus.ChainSpec) *all.BeaconState {
	valAddr0 := bellatrix.ExecutionAddress{0xaa}
	valAddr1 := bellatrix.ExecutionAddress{0xbb}
	valAddr2 := bellatrix.ExecutionAddress{0xcc}

	makeCreds := func(prefix byte, addr bellatrix.ExecutionAddress) []byte {
		creds := make([]byte, 32)
		creds[0] = prefix
		copy(creds[12:], addr[:])
		return creds
	}

	validators := []*all.Validator{
		{
			Version:               version,
			PublicKey:             all.PubKey{0x01},
			WithdrawalCredentials: makeCreds(0x02, valAddr0),
			EffectiveBalance:      32_000_000_000,
			ActivationEpoch:       0,
			ExitEpoch:             FarFutureEpoch,
			WithdrawableEpoch:     FarFutureEpoch,
		},
		{
			Version:               version,
			PublicKey:             all.PubKey{0x02},
			WithdrawalCredentials: makeCreds(0x02, valAddr1),
			EffectiveBalance:      32_000_000_000,
			ActivationEpoch:       0,
			ExitEpoch:             FarFutureEpoch,
			WithdrawableEpoch:     FarFutureEpoch,
		},
		{
			Version:               version,
			PublicKey:             all.PubKey{0x03},
			WithdrawalCredentials: makeCreds(0x01, valAddr2),
			EffectiveBalance:      32_000_000_000,
			ActivationEpoch:       0,
			ExitEpoch:             FarFutureEpoch,
			WithdrawableEpoch:     FarFutureEpoch,
		},
		{
			// Pending validator with 0x02 credentials: allowed to register PQ material.
			Version:               version,
			PublicKey:             all.PubKey{0x04},
			WithdrawalCredentials: makeCreds(0x02, valAddr0),
			EffectiveBalance:      32_000_000_000,
			ActivationEpoch:       FarFutureEpoch,
			ExitEpoch:             FarFutureEpoch,
			WithdrawableEpoch:     FarFutureEpoch,
		},
	}

	builders := []*all.Builder{
		{
			Version:           version,
			PublicKey:         all.PubKey{0xb1},
			ExecutionAddress:  bellatrix.ExecutionAddress{0xd1},
			Balance:           64_000_000_000,
			DepositEpoch:      0,
			WithdrawableEpoch: FarFutureEpoch,
		},
		{
			Version:           version,
			PublicKey:         all.PubKey{0xb2},
			ExecutionAddress:  bellatrix.ExecutionAddress{0xd2},
			Balance:           64_000_000_000,
			DepositEpoch:      0,
			WithdrawableEpoch: FarFutureEpoch,
		},
	}

	payments := make([]*gloas.BuilderPendingPayment, 2*specs.SlotsPerEpoch)
	for i := range payments {
		payments[i] = &gloas.BuilderPendingPayment{Withdrawal: &gloas.BuilderPendingWithdrawal{}}
	}

	ptcWindow := make([][]phase0.ValidatorIndex, (2+specs.MinSeedLookahead)*specs.SlotsPerEpoch)
	for i := range ptcWindow {
		ptcWindow[i] = make([]phase0.ValidatorIndex, specs.PtcSize)
	}

	return &all.BeaconState{
		Version:     version,
		Slot:        slot,
		Fork:        &phase0.Fork{PreviousVersion: specs.GloasForkVersion, CurrentVersion: specs.GloasForkVersion, Epoch: 0},
		BlockRoots:  make([]phase0.Root, specs.SlotsPerHistoricalRoot),
		StateRoots:  make([]phase0.Root, specs.SlotsPerHistoricalRoot),
		RANDAOMixes: make([]phase0.Root, specs.EpochsPerHistoricalVector),
		Slashings:   make([]phase0.Gwei, specs.EpochsPerSlashingVector),
		ETH1Data:    &phase0.ETH1Data{BlockHash: make([]byte, 32)},
		ETH1DataVotes: []*phase0.ETH1Data{
			{BlockHash: make([]byte, 32)},
		},
		ETH1DepositIndex:             5,
		DepositRequestsStartIndex:    5,
		Validators:                   validators,
		Balances:                     []phase0.Gwei{32_000_000_000, 32_000_000_000, 32_000_000_000, 32_000_000_000},
		PreviousEpochParticipation:   make([]altair.ParticipationFlags, len(validators)),
		CurrentEpochParticipation:    make([]altair.ParticipationFlags, len(validators)),
		InactivityScores:             make([]uint64, len(validators)),
		PreviousJustifiedCheckpoint:  &phase0.Checkpoint{},
		CurrentJustifiedCheckpoint:   &phase0.Checkpoint{},
		FinalizedCheckpoint:          &phase0.Checkpoint{Epoch: 1},
		JustificationBits:            []byte{0},
		CurrentSyncCommittee:         &altair.SyncCommittee{Pubkeys: make([]phase0.BLSPubKey, 32)},
		NextSyncCommittee:            &altair.SyncCommittee{Pubkeys: make([]phase0.BLSPubKey, 32)},
		LatestBlockHeader:            &phase0.BeaconBlockHeader{Slot: slot},
		ProposerLookahead:            make([]phase0.ValidatorIndex, (specs.MinSeedLookahead+1)*specs.SlotsPerEpoch),
		Builders:                     builders,
		ExecutionPayloadAvailability: make([]uint8, specs.SlotsPerHistoricalRoot/8),
		BuilderPendingPayments:       payments,
		BuilderPendingWithdrawals:    make([]*gloas.BuilderPendingWithdrawal, 0),
		PayloadExpectedWithdrawals:   make([]*capella.Withdrawal, 0),
		PTCWindow:                    ptcWindow,
		LatestExecutionPayloadBid: &all.ExecutionPayloadBid{
			Version:               version,
			Slot:                  slot,
			BlockHash:             phase0.Hash32{0x99},
			ExecutionRequestsRoot: phase0.Root{0x88},
		},
		ValidatorPQRegistrations: make([]*heze.ValidatorPQRegistration, 0),
		BuilderPQRegistrations:   make([]*heze.BuilderPQRegistration, 0),
	}
}

func TestUpgradeToHezeDropsEth1AndInitializesPQRegistrations(t *testing.T) {
	specs := testHezeSpecs(2)
	ds := dynssz.NewDynSsz(map[string]any{
		"SLOTS_PER_EPOCH":                                    specs.SlotsPerEpoch,
		"SLOTS_PER_HISTORICAL_ROOT":                          specs.SlotsPerHistoricalRoot,
		"EPOCHS_PER_HISTORICAL_VECTOR":                       specs.EpochsPerHistoricalVector,
		"EPOCHS_PER_SLASHINGS_VECTOR":                        specs.EpochsPerSlashingVector,
		"MIN_SEED_LOOKAHEAD":                                 specs.MinSeedLookahead,
		"PTC_SIZE":                                           specs.PtcSize,
		"SYNC_COMMITTEE_SIZE":                                uint64(32),
		"MAX_VALIDATOR_PQ_REGISTRATION_REQUESTS_PER_PAYLOAD": specs.MaxValidatorPQRegistrationRequestsPerPayload,
		"MAX_BUILDER_PQ_REGISTRATION_REQUESTS_PER_PAYLOAD":   specs.MaxBuilderPQRegistrationRequestsPerPayload,
	})
	st := NewStateTransition(specs, ds)

	state := testHezeState(spec.DataVersionGloas, phase0.Slot(2*specs.SlotsPerEpoch), specs)
	s, err := st.newAccessor(state)
	if err != nil {
		t.Fatalf("newAccessor: %v", err)
	}

	maybeUpgradeToHeze(s)

	if state.Version != spec.DataVersionHeze {
		t.Fatalf("version = %v, want heze", state.Version)
	}
	if state.Fork.CurrentVersion != specs.HezeForkVersion || state.Fork.Epoch != 2 {
		t.Fatalf("fork = %+v, want HezeForkVersion at epoch 2", state.Fork)
	}
	if state.ETH1Data != nil || state.ETH1DataVotes != nil || state.ETH1DepositIndex != 0 || state.DepositRequestsStartIndex != 0 {
		t.Fatalf("Eth1 bridge fields were not cleared during upgradeToHeze")
	}
	if state.LatestExecutionPayloadBid == nil || state.LatestExecutionPayloadBid.Version != spec.DataVersionHeze ||
		state.LatestExecutionPayloadBid.BlockHash != (phase0.Hash32{0x99}) {
		t.Fatalf("LatestExecutionPayloadBid not preserved across upgradeToHeze: %+v", state.LatestExecutionPayloadBid)
	}
	if state.ValidatorPQRegistrations == nil || len(state.ValidatorPQRegistrations) != 0 {
		t.Fatalf("ValidatorPQRegistrations not initialized empty")
	}
	if state.BuilderPQRegistrations == nil || len(state.BuilderPQRegistrations) != 0 {
		t.Fatalf("BuilderPQRegistrations not initialized empty")
	}

	// Verify SSZ encoding, round-trip decoding, and HashTreeRoot of the upgraded Heze state.
	raw, err := ds.MarshalSSZ(state)
	if err != nil {
		t.Fatalf("MarshalSSZ upgraded Heze state: %v", err)
	}
	if len(raw) == 0 {
		t.Fatalf("MarshalSSZ returned empty bytes")
	}
	root, err := ds.HashTreeRoot(state)
	if err != nil {
		t.Fatalf("HashTreeRoot upgraded Heze state: %v", err)
	}
	if root == ([32]byte{}) {
		t.Fatalf("HashTreeRoot returned zero root")
	}
	roundTrip := &all.BeaconState{Version: spec.DataVersionHeze}
	if err := ds.UnmarshalSSZ(roundTrip, raw); err != nil {
		t.Fatalf("UnmarshalSSZ upgraded Heze state: %v", err)
	}
	roundTripRoot, err := ds.HashTreeRoot(roundTrip)
	if err != nil {
		t.Fatalf("HashTreeRoot round-trip Heze state: %v", err)
	}
	if roundTripRoot != root {
		t.Fatalf("round-trip HTR mismatch: got %x, want %x", roundTripRoot, root)
	}
}

func TestHezePQRegistrationRequestsAndRemovals(t *testing.T) {
	specs := testHezeSpecs(1)
	ds := dynssz.GetGlobalDynSsz()
	st := NewStateTransition(specs, ds)

	state := testHezeState(spec.DataVersionHeze, phase0.Slot(16), specs)
	state.Fork.CurrentVersion = specs.HezeForkVersion
	state.Fork.Epoch = 1
	s, err := st.newAccessor(state)
	if err != nil {
		t.Fatalf("newAccessor: %v", err)
	}

	var pqDataA [72]byte
	pqDataA[0], pqDataA[36] = 0x11, 0x01
	var pqDataAUpdated [72]byte
	pqDataAUpdated[0], pqDataAUpdated[36] = 0x11, 0x02 // same first 36 bytes, updated second half (PR-5956/5980)
	var pqDataB [72]byte
	pqDataB[0], pqDataB[36] = 0x22, 0x01
	var pqDataC [72]byte
	pqDataC[0], pqDataC[36] = 0x33, 0x01

	var bldPQA [36]byte
	bldPQA[0] = 0x55
	var bldPQANew [36]byte
	bldPQANew[0] = 0x66

	// 1. Valid registration for active validator 0 (0x02) and pending validator 3 (0x02).
	processValidatorPQRegistrationRequest(s, &heze.ValidatorPQRegistrationRequest{
		SourceAddress:   bellatrix.ExecutionAddress{0xaa},
		ValidatorPubkey: phase0.BLSPubKey{0x01},
		PQData:          pqDataA,
	})
	processValidatorPQRegistrationRequest(s, &heze.ValidatorPQRegistrationRequest{
		SourceAddress:   bellatrix.ExecutionAddress{0xaa},
		ValidatorPubkey: phase0.BLSPubKey{0x04},
		PQData:          pqDataB,
	})
	if len(state.ValidatorPQRegistrations) != 2 {
		t.Fatalf("got %d validator PQ registrations, want 2", len(state.ValidatorPQRegistrations))
	}

	// 2. Validator 0 updates the second half of its PQ data keeping the same first 36 bytes (PR-5956/5980).
	processValidatorPQRegistrationRequest(s, &heze.ValidatorPQRegistrationRequest{
		SourceAddress:   bellatrix.ExecutionAddress{0xaa},
		ValidatorPubkey: phase0.BLSPubKey{0x01},
		PQData:          pqDataAUpdated,
	})
	if len(state.ValidatorPQRegistrations) != 2 || state.ValidatorPQRegistrations[0].PQData != pqDataAUpdated {
		t.Fatalf("validator 0 PQ registration was not updated in place: %+v", state.ValidatorPQRegistrations[0])
	}

	// 3. Invalid requests must be ignored, while 0x01 execution credentials are accepted (PR-5975):
	// - Validator 1 reusing validator 0's first 36 bytes -> rejected
	processValidatorPQRegistrationRequest(s, &heze.ValidatorPQRegistrationRequest{
		SourceAddress:   bellatrix.ExecutionAddress{0xbb},
		ValidatorPubkey: phase0.BLSPubKey{0x02},
		PQData:          pqDataA,
	})
	// - Wrong source address for validator 1 -> rejected
	processValidatorPQRegistrationRequest(s, &heze.ValidatorPQRegistrationRequest{
		SourceAddress:   bellatrix.ExecutionAddress{0xff},
		ValidatorPubkey: phase0.BLSPubKey{0x02},
		PQData:          [72]byte{0x44},
	})
	if len(state.ValidatorPQRegistrations) != 2 {
		t.Fatalf("invalid validator PQ requests should be ignored, got %d registrations", len(state.ValidatorPQRegistrations))
	}
	// - Validator 2 with 0x01 credentials -> accepted (PR-5975)
	processValidatorPQRegistrationRequest(s, &heze.ValidatorPQRegistrationRequest{
		SourceAddress:   bellatrix.ExecutionAddress{0xcc},
		ValidatorPubkey: phase0.BLSPubKey{0x03},
		PQData:          pqDataC,
	})
	if len(state.ValidatorPQRegistrations) != 3 || state.ValidatorPQRegistrations[2].ValidatorIndex != 2 {
		t.Fatalf("0x01 validator PQ registration should be accepted, got %+v", state.ValidatorPQRegistrations)
	}

	// 4. Builder PQ registration, duplicate rejection, and update.
	processBuilderPQRegistrationRequest(s, &heze.BuilderPQRegistrationRequest{
		SourceAddress: bellatrix.ExecutionAddress{0xd1},
		BuilderPubkey: phase0.BLSPubKey{0xb1},
		PQData:        bldPQA,
	})
	// Duplicate PQData by another builder rejected.
	processBuilderPQRegistrationRequest(s, &heze.BuilderPQRegistrationRequest{
		SourceAddress: bellatrix.ExecutionAddress{0xd2},
		BuilderPubkey: phase0.BLSPubKey{0xb2},
		PQData:        bldPQA,
	})
	// Wrong source address rejected.
	processBuilderPQRegistrationRequest(s, &heze.BuilderPQRegistrationRequest{
		SourceAddress: bellatrix.ExecutionAddress{0xff},
		BuilderPubkey: phase0.BLSPubKey{0xb2},
		PQData:        bldPQANew,
	})
	if len(state.BuilderPQRegistrations) != 1 || state.BuilderPQRegistrations[0].PQData != bldPQA {
		t.Fatalf("unexpected builder PQ registrations: %+v", state.BuilderPQRegistrations)
	}
	// Builder 0 updates its PQ data.
	processBuilderPQRegistrationRequest(s, &heze.BuilderPQRegistrationRequest{
		SourceAddress: bellatrix.ExecutionAddress{0xd1},
		BuilderPubkey: phase0.BLSPubKey{0xb1},
		PQData:        bldPQANew,
	})
	if len(state.BuilderPQRegistrations) != 1 || state.BuilderPQRegistrations[0].PQData != bldPQANew {
		t.Fatalf("builder 0 PQ registration not updated: %+v", state.BuilderPQRegistrations[0])
	}

	// 5. Removing validator PQ registration on consolidation and exit uses swap-and-pop (PR-5978),
	// and builder exit removes builder PQ registration.
	// List is currently [val 0, val 3, val 2]. Consolidating validator 0 swaps val 2 into index 0 -> [val 2, val 3].
	processConsolidationRequest(s, &electra.ConsolidationRequest{
		SourceAddress: bellatrix.ExecutionAddress{0xaa},
		SourcePubkey:  phase0.BLSPubKey{0x01},
		TargetPubkey:  phase0.BLSPubKey{0x02},
	})
	if len(state.ValidatorPQRegistrations) != 2 ||
		state.ValidatorPQRegistrations[0].ValidatorIndex != 2 ||
		state.ValidatorPQRegistrations[1].ValidatorIndex != 3 {
		t.Fatalf("consolidation did not swap-and-pop source validator PQ registration: %+v", state.ValidatorPQRegistrations)
	}

	// Exit validator 2 swaps val 3 into index 0 -> [val 3], then exit validator 3 -> [].
	initiateValidatorExit(s, 2)
	if len(state.ValidatorPQRegistrations) != 1 || state.ValidatorPQRegistrations[0].ValidatorIndex != 3 {
		t.Fatalf("initiateValidatorExit(2) did not swap-and-pop validator PQ registration: %+v", state.ValidatorPQRegistrations)
	}
	initiateValidatorExit(s, 3)
	if len(state.ValidatorPQRegistrations) != 0 {
		t.Fatalf("initiateValidatorExit(3) did not remove validator PQ registration: %+v", state.ValidatorPQRegistrations)
	}

	// Exit builder 0 removes its PQ registration.
	initiateBuilderExit(s, 0)
	if len(state.BuilderPQRegistrations) != 0 {
		t.Fatalf("initiateBuilderExit did not remove builder PQ registration: %+v", state.BuilderPQRegistrations)
	}
}

func TestHezeApplyBlockProcessesParentPQRegistrations(t *testing.T) {
	specs := testHezeSpecs(1)
	ds := dynssz.GetGlobalDynSsz()
	st := NewStateTransition(specs, ds)

	state := testHezeState(spec.DataVersionHeze, phase0.Slot(16), specs)
	state.Fork.CurrentVersion = specs.HezeForkVersion
	state.Fork.Epoch = 1

	var valPQ [72]byte
	valPQ[0] = 0x77
	var bldPQ [36]byte
	bldPQ[0] = 0x88

	block := &all.SignedBeaconBlock{
		Version: spec.DataVersionHeze,
		Message: &all.BeaconBlock{
			Version:       spec.DataVersionHeze,
			Slot:          17,
			ProposerIndex: 0,
			Body: &all.BeaconBlockBody{
				Version:       spec.DataVersionHeze,
				SyncAggregate: &altair.SyncAggregate{},
				SignedExecutionPayloadBid: &all.SignedExecutionPayloadBid{
					Version: spec.DataVersionHeze,
					Message: &all.ExecutionPayloadBid{
						Version:         spec.DataVersionHeze,
						Slot:            17,
						ParentBlockHash: state.LatestExecutionPayloadBid.BlockHash,
						BlockHash:       phase0.Hash32{0xaa},
						BuilderIndex:    0,
					},
				},
				ParentExecutionRequests: &all.ExecutionRequests{
					Version: spec.DataVersionHeze,
					ValidatorPQRegistrations: []*heze.ValidatorPQRegistrationRequest{{
						SourceAddress:   bellatrix.ExecutionAddress{0xaa},
						ValidatorPubkey: phase0.BLSPubKey{0x01},
						PQData:          valPQ,
					}},
					BuilderPQRegistrations: []*heze.BuilderPQRegistrationRequest{{
						SourceAddress: bellatrix.ExecutionAddress{0xd1},
						BuilderPubkey: phase0.BLSPubKey{0xb1},
						PQData:        bldPQ,
					}},
				},
			},
		},
	}

	if err := st.ApplyBlockWithStateRoot(state, block, phase0.Root{0x12}); err != nil {
		t.Fatalf("ApplyBlockWithStateRoot: %v", err)
	}

	if len(state.ValidatorPQRegistrations) != 1 || state.ValidatorPQRegistrations[0].ValidatorIndex != 0 ||
		state.ValidatorPQRegistrations[0].PQData != valPQ {
		t.Fatalf("parent validator PQ registration not applied: %+v", state.ValidatorPQRegistrations)
	}
	if len(state.BuilderPQRegistrations) != 1 || state.BuilderPQRegistrations[0].BuilderPubkey != (phase0.BLSPubKey{0xb1}) ||
		state.BuilderPQRegistrations[0].PQData != bldPQ {
		t.Fatalf("parent builder PQ registration not applied: %+v", state.BuilderPQRegistrations)
	}
}

func TestHezePQRegistrationEdgeCases(t *testing.T) {
	specs := testHezeSpecs(1)
	ds := dynssz.GetGlobalDynSsz()
	st := NewStateTransition(specs, ds)

	state := testHezeState(spec.DataVersionHeze, phase0.Slot(16), specs)
	state.Fork.CurrentVersion = specs.HezeForkVersion
	state.Fork.Epoch = 1

	// Add a 0x00 validator whose trailing 20 bytes match a source address (must still be rejected).
	blsCreds := make([]byte, 32)
	blsCreds[0] = 0x00
	blsAddr := bellatrix.ExecutionAddress{0xee}
	copy(blsCreds[12:], blsAddr[:])
	state.Validators = append(state.Validators, &all.Validator{
		Version:               spec.DataVersionHeze,
		PublicKey:             all.PubKey{0x05},
		WithdrawalCredentials: blsCreds,
		EffectiveBalance:      32_000_000_000,
		ActivationEpoch:       0,
		ExitEpoch:             FarFutureEpoch,
		WithdrawableEpoch:     FarFutureEpoch,
	})
	state.Balances = append(state.Balances, 32_000_000_000)

	// Add an exited validator and a slashed (exiting) validator with 0x02 credentials.
	exitedCreds := make([]byte, 32)
	exitedCreds[0] = 0x02
	exitedAddr := bellatrix.ExecutionAddress{0xef}
	copy(exitedCreds[12:], exitedAddr[:])
	state.Validators = append(state.Validators,
		&all.Validator{
			Version:               spec.DataVersionHeze,
			PublicKey:             all.PubKey{0x06},
			WithdrawalCredentials: exitedCreds,
			EffectiveBalance:      32_000_000_000,
			ActivationEpoch:       0,
			ExitEpoch:             5,
			WithdrawableEpoch:     261,
		},
		&all.Validator{
			Version:               spec.DataVersionHeze,
			PublicKey:             all.PubKey{0x07},
			WithdrawalCredentials: exitedCreds,
			EffectiveBalance:      32_000_000_000,
			Slashed:               true,
			ActivationEpoch:       0,
			ExitEpoch:             5,
			WithdrawableEpoch:     261,
		},
	)
	state.Balances = append(state.Balances, 32_000_000_000, 32_000_000_000)

	// Add an exited builder.
	state.Builders = append(state.Builders, &all.Builder{
		Version:           spec.DataVersionHeze,
		PublicKey:         all.PubKey{0xb3},
		ExecutionAddress:  bellatrix.ExecutionAddress{0xd3},
		Balance:           64_000_000_000,
		DepositEpoch:      0,
		WithdrawableEpoch: 5,
	})

	s, err := st.newAccessor(state)
	if err != nil {
		t.Fatalf("newAccessor: %v", err)
	}

	// 0x00 validator with matching trailing bytes, exited validator, and slashed validator are all rejected.
	processValidatorPQRegistrationRequest(s, &heze.ValidatorPQRegistrationRequest{
		SourceAddress:   blsAddr,
		ValidatorPubkey: phase0.BLSPubKey{0x05},
		PQData:          [72]byte{0x51},
	})
	processValidatorPQRegistrationRequest(s, &heze.ValidatorPQRegistrationRequest{
		SourceAddress:   exitedAddr,
		ValidatorPubkey: phase0.BLSPubKey{0x06},
		PQData:          [72]byte{0x61},
	})
	processValidatorPQRegistrationRequest(s, &heze.ValidatorPQRegistrationRequest{
		SourceAddress:   exitedAddr,
		ValidatorPubkey: phase0.BLSPubKey{0x07},
		PQData:          [72]byte{0x71},
	})
	if len(state.ValidatorPQRegistrations) != 0 {
		t.Fatalf("expected 0 validator PQ registrations for invalid/exited/slashed/0x00 validators, got %d", len(state.ValidatorPQRegistrations))
	}

	// Exited builder is rejected.
	processBuilderPQRegistrationRequest(s, &heze.BuilderPQRegistrationRequest{
		SourceAddress: bellatrix.ExecutionAddress{0xd3},
		BuilderPubkey: phase0.BLSPubKey{0xb3},
		PQData:        [36]byte{0x31},
	})
	if len(state.BuilderPQRegistrations) != 0 {
		t.Fatalf("expected 0 builder PQ registrations for exited builder, got %d", len(state.BuilderPQRegistrations))
	}

	// Builder resubmitting identical PQData is a no-op (no self-skip in spec).
	sameBldPQ := [36]byte{0x42}
	processBuilderPQRegistrationRequest(s, &heze.BuilderPQRegistrationRequest{
		SourceAddress: bellatrix.ExecutionAddress{0xd1},
		BuilderPubkey: phase0.BLSPubKey{0xb1},
		PQData:        sameBldPQ,
	})
	processBuilderPQRegistrationRequest(s, &heze.BuilderPQRegistrationRequest{
		SourceAddress: bellatrix.ExecutionAddress{0xd1},
		BuilderPubkey: phase0.BLSPubKey{0xb1},
		PQData:        sameBldPQ,
	})
	if len(state.BuilderPQRegistrations) != 1 || state.BuilderPQRegistrations[0].PQData != sameBldPQ {
		t.Fatalf("unexpected builder PQ registrations after identical resubmit: %+v", state.BuilderPQRegistrations)
	}

	// Validator 0 registers key1, rotates to key2 (first 36 bytes changed), freeing key1 for validator 1.
	key1 := [72]byte{0x91}
	key2 := [72]byte{0x92}
	processValidatorPQRegistrationRequest(s, &heze.ValidatorPQRegistrationRequest{
		SourceAddress:   bellatrix.ExecutionAddress{0xaa},
		ValidatorPubkey: phase0.BLSPubKey{0x01},
		PQData:          key1,
	})
	processValidatorPQRegistrationRequest(s, &heze.ValidatorPQRegistrationRequest{
		SourceAddress:   bellatrix.ExecutionAddress{0xaa},
		ValidatorPubkey: phase0.BLSPubKey{0x01},
		PQData:          key2,
	})
	processValidatorPQRegistrationRequest(s, &heze.ValidatorPQRegistrationRequest{
		SourceAddress:   bellatrix.ExecutionAddress{0xbb},
		ValidatorPubkey: phase0.BLSPubKey{0x02},
		PQData:          key1,
	})
	if len(state.ValidatorPQRegistrations) != 2 ||
		state.ValidatorPQRegistrations[0].PQData != key2 ||
		state.ValidatorPQRegistrations[1].ValidatorIndex != 1 ||
		state.ValidatorPQRegistrations[1].PQData != key1 {
		t.Fatalf("freed key1 was not claimable by validator 1: %+v", state.ValidatorPQRegistrations)
	}

	// Self-consolidation (source == target) must not remove a validator's PQ registration.
	processConsolidationRequest(s, &electra.ConsolidationRequest{
		SourceAddress: bellatrix.ExecutionAddress{0xaa},
		SourcePubkey:  phase0.BLSPubKey{0x01},
		TargetPubkey:  phase0.BLSPubKey{0x01},
	})
	if len(state.ValidatorPQRegistrations) != 2 {
		t.Fatalf("self-consolidation unexpectedly removed PQ registration: %+v", state.ValidatorPQRegistrations)
	}

	// Pre-Heze (Gloas) state ignores PQ requests in applyExecutionRequests and skips PQ removals.
	gloasState := testHezeState(spec.DataVersionGloas, phase0.Slot(8), specs)
	gloasState.ValidatorPQRegistrations = []*heze.ValidatorPQRegistration{{ValidatorIndex: 0, PQData: key1}}
	gloasState.BuilderPQRegistrations = []*heze.BuilderPQRegistration{{BuilderPubkey: phase0.BLSPubKey{0xb1}, PQData: sameBldPQ}}
	gs, err := st.newAccessor(gloasState)
	if err != nil {
		t.Fatalf("newAccessor gloas: %v", err)
	}
	applyExecutionRequests(gs, &all.ExecutionRequests{
		Version: spec.DataVersionGloas,
		ValidatorPQRegistrations: []*heze.ValidatorPQRegistrationRequest{{
			SourceAddress:   bellatrix.ExecutionAddress{0xbb},
			ValidatorPubkey: phase0.BLSPubKey{0x02},
			PQData:          key2,
		}},
		BuilderPQRegistrations: []*heze.BuilderPQRegistrationRequest{{
			SourceAddress: bellatrix.ExecutionAddress{0xd2},
			BuilderPubkey: phase0.BLSPubKey{0xb2},
			PQData:        [36]byte{0x43},
		}},
	})
	initiateValidatorExit(gs, 0)
	initiateBuilderExit(gs, 0)
	if len(gloasState.ValidatorPQRegistrations) != 1 || len(gloasState.BuilderPQRegistrations) != 1 {
		t.Fatalf("Gloas state should ignore PQ registration requests and removals: val=%d bld=%d",
			len(gloasState.ValidatorPQRegistrations), len(gloasState.BuilderPQRegistrations))
	}
}

func TestHezeApplyExecutionRequestsBatchPQUpdatesAndConflicts(t *testing.T) {
	specs := testHezeSpecs(1)
	ds := dynssz.GetGlobalDynSsz()
	st := NewStateTransition(specs, ds)

	state := testHezeState(spec.DataVersionHeze, phase0.Slot(16), specs)
	state.Fork.CurrentVersion = specs.HezeForkVersion
	state.Fork.Epoch = 1

	var pqA1, pqA2, pqAConflict, pqB, pqC [72]byte
	pqA1[0], pqA1[36] = 0x11, 0x01
	pqA2[0], pqA2[36] = 0x11, 0x02 // same first 36 bytes as pqA1
	pqAConflict[0], pqAConflict[36] = 0x11, 0x99
	pqB[0], pqB[36] = 0x22, 0x01
	pqC[0], pqC[36] = 0x33, 0x01

	s, err := st.newAccessor(state)
	if err != nil {
		t.Fatalf("newAccessor: %v", err)
	}

	// Single block batch exercising O(1) index maintenance across multiple requests:
	// 1. Validator 0 registers pqA1
	// 2. Validator 0 self-updates suffix to pqA2 (same prefix 0x11)
	// 3. Validator 1 conflicts with validator 0's prefix 0x11 -> rejected
	// 4. Validator 0 rotates to new prefix pqB (0x22), freeing prefix 0x11
	// 5. Validator 1 now claims freed prefix 0x11 (pqAConflict) -> accepted
	// 6. Validator 3 tries to conflict with validator 0's new prefix 0x22 -> rejected
	// 7. Validator 3 registers fresh prefix pqC (0x33) -> accepted
	applyExecutionRequests(s, &all.ExecutionRequests{
		Version: spec.DataVersionHeze,
		ValidatorPQRegistrations: []*heze.ValidatorPQRegistrationRequest{
			{SourceAddress: bellatrix.ExecutionAddress{0xaa}, ValidatorPubkey: phase0.BLSPubKey{0x01}, PQData: pqA1},
			{SourceAddress: bellatrix.ExecutionAddress{0xaa}, ValidatorPubkey: phase0.BLSPubKey{0x01}, PQData: pqA2},
			{SourceAddress: bellatrix.ExecutionAddress{0xbb}, ValidatorPubkey: phase0.BLSPubKey{0x02}, PQData: pqAConflict},
			{SourceAddress: bellatrix.ExecutionAddress{0xaa}, ValidatorPubkey: phase0.BLSPubKey{0x01}, PQData: pqB},
			{SourceAddress: bellatrix.ExecutionAddress{0xbb}, ValidatorPubkey: phase0.BLSPubKey{0x02}, PQData: pqAConflict},
			{SourceAddress: bellatrix.ExecutionAddress{0xaa}, ValidatorPubkey: phase0.BLSPubKey{0x04}, PQData: pqB},
			{SourceAddress: bellatrix.ExecutionAddress{0xaa}, ValidatorPubkey: phase0.BLSPubKey{0x04}, PQData: pqC},
		},
	})

	if len(state.ValidatorPQRegistrations) != 3 {
		t.Fatalf("got %d registrations, want 3: %+v", len(state.ValidatorPQRegistrations), state.ValidatorPQRegistrations)
	}
	want := []struct {
		idx  phase0.ValidatorIndex
		data [72]byte
	}{
		{0, pqB},
		{1, pqAConflict},
		{3, pqC},
	}
	for i, w := range want {
		got := state.ValidatorPQRegistrations[i]
		if got.ValidatorIndex != w.idx || got.PQData != w.data {
			t.Fatalf("reg[%d] = (idx=%d, prefix=%x), want (idx=%d, prefix=%x)",
				i, got.ValidatorIndex, got.PQData[:4], w.idx, w.data[:4])
		}
	}
}

func testSignedPendingDeposit(t *testing.T, seed byte, wcPrefix byte, amount phase0.Gwei, genesisForkVersion phase0.Version) *electra.PendingDeposit {
	t.Helper()
	var skBytes [32]byte
	skBytes[31] = seed
	sk := new(blsu.SecretKey)
	if err := sk.Deserialize(&skBytes); err != nil {
		t.Fatalf("deserialize secret key: %v", err)
	}
	pk, err := blsu.SkToPk(sk)
	if err != nil {
		t.Fatalf("derive public key: %v", err)
	}
	pubkey := phase0.BLSPubKey(pk.Serialize())
	wc := make([]byte, 32)
	wc[0] = wcPrefix
	wc[31] = seed

	domain := depositsig.Domain(genesisForkVersion)
	msg := &zrnt_common.DepositMessage{
		Pubkey:                zrnt_common.BLSPubkey(pubkey),
		WithdrawalCredentials: tree.Root(wc),
		Amount:                zrnt_common.Gwei(amount),
	}
	root := zrnt_common.ComputeSigningRoot(msg.HashTreeRoot(tree.GetHashFn()), domain)
	return &electra.PendingDeposit{
		Pubkey:                pubkey,
		WithdrawalCredentials: wc,
		Amount:                amount,
		Signature:             phase0.BLSSignature(blsu.Sign(sk, root[:]).Serialize()),
		Slot:                  1,
	}
}

// TestHezeForkCrossingBLSDepositBoundary verifies EIP-8365 across the Gloas->Heze
// fork boundary: a 0x00 deposit processed at the boundary into HezeForkEpoch F
// runs before upgrade_to_heze and IS created on chain, whereas a 0x00 deposit
// processed at epoch F -> F+1 (after upgrade_to_heze) IS skipped.
func TestHezeForkCrossingBLSDepositBoundary(t *testing.T) {
	const forkEpoch = uint64(2)
	specs := testHezeSpecs(forkEpoch)
	specs.MaxPendingDepositsPerEpoch = 1
	ds := dynssz.NewDynSsz(map[string]any{
		"SLOTS_PER_EPOCH":                                    specs.SlotsPerEpoch,
		"SLOTS_PER_HISTORICAL_ROOT":                          specs.SlotsPerHistoricalRoot,
		"EPOCHS_PER_HISTORICAL_VECTOR":                       specs.EpochsPerHistoricalVector,
		"EPOCHS_PER_SLASHINGS_VECTOR":                        specs.EpochsPerSlashingVector,
		"MIN_SEED_LOOKAHEAD":                                 specs.MinSeedLookahead,
		"PTC_SIZE":                                           specs.PtcSize,
		"SYNC_COMMITTEE_SIZE":                                uint64(32),
		"MAX_VALIDATOR_PQ_REGISTRATION_REQUESTS_PER_PAYLOAD": specs.MaxValidatorPQRegistrationRequestsPerPayload,
		"MAX_BUILDER_PQ_REGISTRATION_REQUESTS_PER_PAYLOAD":   specs.MaxBuilderPQRegistrationRequestsPerPayload,
	})
	st := NewStateTransition(specs, ds)

	// Start at slot 15 (last slot of epoch 1, Gloas) with two finalized 0x00 pending deposits.
	state := testHezeState(spec.DataVersionGloas, phase0.Slot(forkEpoch*specs.SlotsPerEpoch-1), specs)
	state.FinalizedCheckpoint = &phase0.Checkpoint{Epoch: 1}
	depBoundary := testSignedPendingDeposit(t, 0x21, 0x00, 32_000_000_000, specs.GenesisForkVersion)
	depPostFork := testSignedPendingDeposit(t, 0x22, 0x00, 32_000_000_000, specs.GenesisForkVersion)
	state.PendingDeposits = []*electra.PendingDeposit{depBoundary, depPostFork}
	initialValidators := len(state.Validators)

	// Advance across the Gloas -> Heze boundary into epoch F (slot 16).
	if err := st.PrepareEpochPreState(state, phase0.Epoch(forkEpoch), nil); err != nil {
		t.Fatalf("PrepareEpochPreState(epoch %d): %v", forkEpoch, err)
	}
	if state.Version != spec.DataVersionHeze {
		t.Fatalf("version after crossing fork = %v, want heze", state.Version)
	}
	if len(state.Validators) != initialValidators+1 {
		t.Fatalf("validator count after boundary transition = %d, want %d (0x00 deposit at boundary must be created)", len(state.Validators), initialValidators+1)
	}
	if phase0.BLSPubKey(state.Validators[initialValidators].PublicKey) != depBoundary.Pubkey {
		t.Fatalf("created validator pubkey = %x, want %x", state.Validators[initialValidators].PublicKey, depBoundary.Pubkey)
	}
	if len(state.PendingDeposits) != 1 {
		t.Fatalf("pending deposits after boundary = %d, want 1", len(state.PendingDeposits))
	}

	// Advance into epoch F+1 (slot 24): now under Heze rules, the second 0x00 deposit must be skipped.
	if err := st.PrepareEpochPreState(state, phase0.Epoch(forkEpoch+1), nil); err != nil {
		t.Fatalf("PrepareEpochPreState(epoch %d): %v", forkEpoch+1, err)
	}
	if len(state.Validators) != initialValidators+1 {
		t.Fatalf("validator count after post-Heze transition = %d, want %d (post-Heze 0x00 deposit must be skipped)", len(state.Validators), initialValidators+1)
	}
	if len(state.PendingDeposits) != 0 {
		t.Fatalf("pending deposits after post-Heze transition = %d, want 0", len(state.PendingDeposits))
	}
}

// TestHezePQRegistrationIndexedMatchesScan verifies that the O(1) indexed batch path
// produces the exact same ValidatorPQRegistrations state as the unindexed scan path.
func TestHezePQRegistrationIndexedMatchesScan(t *testing.T) {
	specs := testHezeSpecs(1)
	ds := dynssz.GetGlobalDynSsz()
	st := NewStateTransition(specs, ds)

	var pqA1, pqA2, pqAConflict, pqB, pqC [72]byte
	pqA1[0], pqA1[36] = 0x11, 0x01
	pqA2[0], pqA2[36] = 0x11, 0x02
	pqAConflict[0], pqAConflict[36] = 0x11, 0x99
	pqB[0], pqB[36] = 0x22, 0x01
	pqC[0], pqC[36] = 0x33, 0x01

	requests := []*heze.ValidatorPQRegistrationRequest{
		{SourceAddress: bellatrix.ExecutionAddress{0xaa}, ValidatorPubkey: phase0.BLSPubKey{0x01}, PQData: pqA1},
		{SourceAddress: bellatrix.ExecutionAddress{0xaa}, ValidatorPubkey: phase0.BLSPubKey{0x01}, PQData: pqA2},
		{SourceAddress: bellatrix.ExecutionAddress{0xbb}, ValidatorPubkey: phase0.BLSPubKey{0x02}, PQData: pqAConflict},
		{SourceAddress: bellatrix.ExecutionAddress{0xcc}, ValidatorPubkey: phase0.BLSPubKey{0x03}, PQData: pqC}, // 0x01 creds -> accepted (PR-5975)
		{SourceAddress: bellatrix.ExecutionAddress{0xaa}, ValidatorPubkey: phase0.BLSPubKey{0x01}, PQData: pqB},
		{SourceAddress: bellatrix.ExecutionAddress{0xbb}, ValidatorPubkey: phase0.BLSPubKey{0x02}, PQData: pqAConflict},
		{SourceAddress: bellatrix.ExecutionAddress{0xaa}, ValidatorPubkey: phase0.BLSPubKey{0x04}, PQData: pqB},
		{SourceAddress: bellatrix.ExecutionAddress{0xaa}, ValidatorPubkey: phase0.BLSPubKey{0x04}, PQData: pqC},
	}

	indexedState := testHezeState(spec.DataVersionHeze, phase0.Slot(16), specs)
	scanState := testHezeState(spec.DataVersionHeze, phase0.Slot(16), specs)

	sIdx, err := st.newAccessor(indexedState)
	if err != nil {
		t.Fatalf("newAccessor indexed: %v", err)
	}
	sScan, err := st.newAccessor(scanState)
	if err != nil {
		t.Fatalf("newAccessor scan: %v", err)
	}

	pqIdx := newValidatorPQRegistrationIndex(sIdx, requests)
	for _, req := range requests {
		processValidatorPQRegistrationRequestWithIndex(sIdx, req, pqIdx)
		processValidatorPQRegistrationRequest(sScan, req)
	}

	if len(indexedState.ValidatorPQRegistrations) != len(scanState.ValidatorPQRegistrations) {
		t.Fatalf("len mismatch: indexed=%d scan=%d", len(indexedState.ValidatorPQRegistrations), len(scanState.ValidatorPQRegistrations))
	}
	for i := range indexedState.ValidatorPQRegistrations {
		a := indexedState.ValidatorPQRegistrations[i]
		b := scanState.ValidatorPQRegistrations[i]
		if a.ValidatorIndex != b.ValidatorIndex || a.PQData != b.PQData {
			t.Fatalf("entry[%d] mismatch: indexed=%+v scan=%+v", i, a, b)
		}
	}
}

// TestHezePQRegistrationIndexDemandDrivenAndPrefixReuse verifies that
// newValidatorPQRegistrationIndex only populates map entries needed by the
// block's request batch (never O(N_validators) or O(N_registrations)) while
// remaining semantically identical to the unindexed scan across pre-existing
// registrations, unrelated prefix conflicts, and same-block self-updates that
// free a prefix for a later validator.
func TestHezePQRegistrationIndexDemandDrivenAndPrefixReuse(t *testing.T) {
	specs := testHezeSpecs(1)
	ds := dynssz.GetGlobalDynSsz()
	st := NewStateTransition(specs, ds)

	buildState := func() *all.BeaconState {
		state := testHezeState(spec.DataVersionHeze, phase0.Slot(16), specs)
		// Add 60 unrelated validators and pre-existing registrations not referenced by the batch.
		for i := 0; i < 60; i++ {
			var pk all.PubKey
			pk[0] = 0x80
			pk[1] = byte(i + 1)
			wc := make([]byte, 32)
			wc[0] = 0x02
			wc[31] = byte(i + 1)
			valIdx := phase0.ValidatorIndex(len(state.Validators))
			state.Validators = append(state.Validators, &all.Validator{
				Version:               spec.DataVersionHeze,
				PublicKey:             pk,
				WithdrawalCredentials: wc,
				EffectiveBalance:      32_000_000_000,
				ExitEpoch:             FarFutureEpoch,
				WithdrawableEpoch:     FarFutureEpoch,
			})
			state.Balances = append(state.Balances, 32_000_000_000)

			var pq [72]byte
			pq[0] = 0x70
			pq[1] = byte(i + 1)
			state.ValidatorPQRegistrations = append(state.ValidatorPQRegistrations, &heze.ValidatorPQRegistration{
				ValidatorIndex: valIdx,
				PQData:         pq,
			})
		}

		// Pre-existing registration for validator 0 (held prior to this block).
		var preExisting0 [72]byte
		preExisting0[0], preExisting0[36] = 0xa0, 0x01
		state.ValidatorPQRegistrations = append(state.ValidatorPQRegistrations, &heze.ValidatorPQRegistration{
			ValidatorIndex: 0,
			PQData:         preExisting0,
		})
		return state
	}

	var preExisting0Claim, pqV0Step1, pqV0Step2, pqUnrelatedConflict, pqV3Fresh [72]byte
	preExisting0Claim[0], preExisting0Claim[36] = 0xa0, 0x99 // same 36B prefix as validator 0's pre-existing registration
	pqV0Step1[0], pqV0Step1[36] = 0xa1, 0x01
	pqV0Step2[0], pqV0Step2[36] = 0xa2, 0x01
	pqUnrelatedConflict[0], pqUnrelatedConflict[1], pqUnrelatedConflict[36] = 0x70, 0x05, 0xff // collides with unrelated validator's pre-existing prefix
	pqV3Fresh[0], pqV3Fresh[36] = 0xa3, 0x01

	requests := []*heze.ValidatorPQRegistrationRequest{
		// 1. Validator 1 conflicts with validator 0's pre-existing prefix 0xa0 -> rejected.
		{SourceAddress: bellatrix.ExecutionAddress{0xbb}, ValidatorPubkey: phase0.BLSPubKey{0x02}, PQData: preExisting0Claim},
		// 2. Validator 0 updates pre-existing 0xa0 -> 0xa1, freeing 0xa0.
		{SourceAddress: bellatrix.ExecutionAddress{0xaa}, ValidatorPubkey: phase0.BLSPubKey{0x01}, PQData: pqV0Step1},
		// 3. Validator 1 now claims freed prefix 0xa0 -> accepted.
		{SourceAddress: bellatrix.ExecutionAddress{0xbb}, ValidatorPubkey: phase0.BLSPubKey{0x02}, PQData: preExisting0Claim},
		// 4. Validator 0 updates a second time in the same block (0xa1 -> 0xa2), freeing 0xa1.
		{SourceAddress: bellatrix.ExecutionAddress{0xaa}, ValidatorPubkey: phase0.BLSPubKey{0x01}, PQData: pqV0Step2},
		// 5. Validator 3 conflicts with an unrelated pre-existing registration (0x70, 0x05) -> rejected.
		{SourceAddress: bellatrix.ExecutionAddress{0xaa}, ValidatorPubkey: phase0.BLSPubKey{0x04}, PQData: pqUnrelatedConflict},
		// 6. Validator 3 claims validator 0's newly freed 0xa1 prefix -> accepted.
		{SourceAddress: bellatrix.ExecutionAddress{0xaa}, ValidatorPubkey: phase0.BLSPubKey{0x04}, PQData: pqV0Step1},
		// 7. Validator 3 self-updates 0xa1 -> 0xa3.
		{SourceAddress: bellatrix.ExecutionAddress{0xaa}, ValidatorPubkey: phase0.BLSPubKey{0x04}, PQData: pqV3Fresh},
	}

	indexedState := buildState()
	scanState := buildState()

	sIdx, err := st.newAccessor(indexedState)
	if err != nil {
		t.Fatalf("newAccessor indexed: %v", err)
	}
	sScan, err := st.newAccessor(scanState)
	if err != nil {
		t.Fatalf("newAccessor scan: %v", err)
	}

	pqIdx := newValidatorPQRegistrationIndex(sIdx, requests)

	// Verify demand-driven map sizing: only the 3 batch pubkeys, 2 pre-existing
	// conflicting/batch prefixes (0xa0 and 0x70/0x05), and 1 pre-existing batch
	// validator registration (validator 0) should be indexed before processing.
	if len(pqIdx.pubkeyToIndex) != 3 {
		t.Fatalf("pubkeyToIndex len = %d, want 3 (must not index all %d validators)", len(pqIdx.pubkeyToIndex), len(sIdx.Validators))
	}
	if len(pqIdx.prefixOwner) != 2 {
		t.Fatalf("prefixOwner len = %d, want 2 (must not index all %d registrations)", len(pqIdx.prefixOwner), len(sIdx.ValidatorPQRegistrations))
	}
	if len(pqIdx.regPos) != 1 {
		t.Fatalf("regPos len = %d, want 1 (only validator 0 had a pre-existing registration)", len(pqIdx.regPos))
	}

	for _, req := range requests {
		processValidatorPQRegistrationRequestWithIndex(sIdx, req, pqIdx)
		processValidatorPQRegistrationRequest(sScan, req)
	}

	if len(indexedState.ValidatorPQRegistrations) != len(scanState.ValidatorPQRegistrations) {
		t.Fatalf("len mismatch: indexed=%d scan=%d", len(indexedState.ValidatorPQRegistrations), len(scanState.ValidatorPQRegistrations))
	}
	for i := range indexedState.ValidatorPQRegistrations {
		a := indexedState.ValidatorPQRegistrations[i]
		b := scanState.ValidatorPQRegistrations[i]
		if a.ValidatorIndex != b.ValidatorIndex || a.PQData != b.PQData {
			t.Fatalf("entry[%d] mismatch: indexed=%+v scan=%+v", i, a, b)
		}
	}

	// Verify final entries for validators 0, 1, 3.
	tail := indexedState.ValidatorPQRegistrations[60:]
	if len(tail) != 3 {
		t.Fatalf("got %d batch registrations after pre-existing unrelated entries, want 3", len(tail))
	}
	if tail[0].ValidatorIndex != 0 || tail[0].PQData != pqV0Step2 {
		t.Fatalf("validator 0 final reg = %+v, want pqV0Step2", tail[0])
	}
	if tail[1].ValidatorIndex != 1 || tail[1].PQData != preExisting0Claim {
		t.Fatalf("validator 1 final reg = %+v, want preExisting0Claim", tail[1])
	}
	if tail[2].ValidatorIndex != 3 || tail[2].PQData != pqV3Fresh {
		t.Fatalf("validator 3 final reg = %+v, want pqV3Fresh", tail[2])
	}
}
