package models

// AttestingSetsPageData is a struct to hold info for the pq core and orbit page
type AttestingSetsPageData struct {
	Epoch             uint64   `json:"epoch"`
	CurrentEpoch      uint64   `json:"current_epoch"`
	PqForkEpoch       uint64   `json:"pq_fork_epoch"`
	IsPqActive        bool     `json:"is_pq_active"`
	IsAvailable       bool     `json:"is_available"`
	UnavailableReason string   `json:"unavailable_reason"`
	HasPrevEpoch      bool     `json:"has_prev_epoch"`
	PrevEpoch         uint64   `json:"prev_epoch"`
	HasNextEpoch      bool     `json:"has_next_epoch"`
	NextEpoch         uint64   `json:"next_epoch"`
	AvailableEpochs   []uint64 `json:"available_epochs"`

	CoreSize            uint64  `json:"core_size"`
	OrbitSize           uint64  `json:"orbit_size"`
	CoreCount           uint64  `json:"core_count"`
	OrbitCount          uint64  `json:"orbit_count"`
	OrbitCandidateCount uint64  `json:"orbit_candidate_count"`
	UnselectedCount     uint64  `json:"unselected_count"`
	IneligibleCount     uint64  `json:"ineligible_count"`
	ActiveCount         uint64  `json:"active_count"`
	HasCoreEntryBalance bool    `json:"has_core_entry_balance"`
	CoreEntryBalance    uint64  `json:"core_entry_balance"`
	CoreBalance         uint64  `json:"core_balance"`
	OrbitBalance        uint64  `json:"orbit_balance"`
	UnselectedBalance   uint64  `json:"unselected_balance"`
	ActiveBalance       uint64  `json:"active_balance"`
	CoreBalancePercent  float64 `json:"core_balance_percent"`
	OrbitBalancePercent float64 `json:"orbit_balance_percent"`

	HasParticipation   bool   `json:"has_participation"`
	ParticipationNote  string `json:"participation_note"`
	IsPendingEpoch     bool   `json:"is_pending_epoch"`
	CoreAttestedCount  uint64 `json:"core_attested_count"`
	OrbitAttestedCount uint64 `json:"orbit_attested_count"`

	HasPreviousSet    bool                           `json:"has_previous_set"`
	EnteredCoreCount  uint64                         `json:"entered_core_count"`
	LeftCoreCount     uint64                         `json:"left_core_count"`
	EnteredOrbitCount uint64                         `json:"entered_orbit_count"`
	LeftOrbitCount    uint64                         `json:"left_orbit_count"`
	Changes           []*AttestingSetsPageDataChange `json:"changes"`

	CoreMembers  []*AttestingSetsPageDataMember `json:"core_members"`
	OrbitMembers []*AttestingSetsPageDataMember `json:"orbit_members"`

	VizIndices          []uint64 `json:"viz_indices"`
	VizRoles            []uint8  `json:"viz_roles"`
	VizPrevRoles        []uint8  `json:"viz_prev_roles"`
	VizBalances         []uint32 `json:"viz_balances"`
	VizAttested         []uint8  `json:"viz_attested"`
	VizNames            []string `json:"viz_names"`
	VizCoreOrder        []uint64 `json:"viz_core_order"`
	VizHiddenCandidates uint64   `json:"viz_hidden_candidates"`
}

type AttestingSetsPageDataMember struct {
	Index            uint64 `json:"index"`
	Name             string `json:"name"`
	EffectiveBalance uint64 `json:"effective_balance"`
	Rank             uint64 `json:"rank"`
	Attested         uint8  `json:"attested"`
	Change           string `json:"change"`
}

type AttestingSetsPageDataChange struct {
	Index            uint64 `json:"index"`
	Name             string `json:"name"`
	EffectiveBalance uint64 `json:"effective_balance"`
	FromRole         string `json:"from_role"`
	ToRole           string `json:"to_role"`
}
