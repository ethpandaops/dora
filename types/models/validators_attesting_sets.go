package models

// AttestingSetsPageData is a struct to hold info for the Izar core and orbit page
type AttestingSetsPageData struct {
	Epoch             uint64   `json:"epoch"`
	CurrentEpoch      uint64   `json:"current_epoch"`
	IzarForkEpoch     uint64   `json:"izar_fork_epoch"`
	IsIzarActive      bool     `json:"is_izar_active"`
	IsAvailable       bool     `json:"is_available"`
	UnavailableReason string   `json:"unavailable_reason"`
	HasPrevEpoch      bool     `json:"has_prev_epoch"`
	PrevEpoch         uint64   `json:"prev_epoch"`
	PrevEpochLink     string   `json:"prev_epoch_link"`
	HasNextEpoch      bool     `json:"has_next_epoch"`
	NextEpoch         uint64   `json:"next_epoch"`
	NextEpochLink     string   `json:"next_epoch_link"`
	AvailableEpochs   []uint64 `json:"available_epochs"`
	ViewQuery         string   `json:"view_query"`

	Summary *AttestingSetsSummary `json:"summary" ssz-type:"optional"`

	Tab           string                         `json:"tab"`
	Filter        string                         `json:"filter"`
	PageSize      uint64                         `json:"page_size"`
	FilteredCount uint64                         `json:"filtered_count"`
	FirstItem     uint64                         `json:"first_item"`
	LastItem      uint64                         `json:"last_item"`
	CoreRows      []*AttestingSetsPageDataMember `json:"core_rows"`
	OrbitRows     []*AttestingSetsPageDataMember `json:"orbit_rows"`
	ChangeRows    []*AttestingSetsPageDataChange `json:"change_rows"`
	Pager         *PagerData                     `json:"pager" ssz-type:"optional"`
}

// AttestingSetsSummary holds the totals of the attesting set of an epoch
type AttestingSetsSummary struct {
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

	HasPreviousSet    bool   `json:"has_previous_set"`
	EnteredCoreCount  uint64 `json:"entered_core_count"`
	LeftCoreCount     uint64 `json:"left_core_count"`
	EnteredOrbitCount uint64 `json:"entered_orbit_count"`
	LeftOrbitCount    uint64 `json:"left_orbit_count"`
	ChangeCount       uint64 `json:"change_count"`

	VizOutsideCount uint64 `json:"viz_outside_count"`
	VizOutsideDrawn uint64 `json:"viz_outside_drawn"`
}

// AttestingSetsEpochData is the cached attesting set of one epoch that the page and its data endpoint are built from
type AttestingSetsEpochData struct {
	Epoch             uint64                         `json:"epoch"`
	IsAvailable       bool                           `json:"is_available"`
	UnavailableReason string                         `json:"unavailable_reason"`
	IsFinal           bool                           `json:"is_final"`
	Summary           AttestingSetsSummary           `json:"summary"`
	CoreMembers       []*AttestingSetsPageDataMember `json:"core_members"`
	OrbitMembers      []*AttestingSetsPageDataMember `json:"orbit_members"`
	Changes           []*AttestingSetsPageDataChange `json:"changes"`
	Viz               AttestingSetsViz               `json:"viz"`
}

// AttestingSetsViz holds the columns of the orbital view: every core and orbit member and a bounded sample of the validators outside them, sorted by index
type AttestingSetsViz struct {
	Indices       []uint64 `json:"indices"`
	Roles         []uint8  `json:"roles"`
	PrevRoles     []uint8  `json:"prev_roles"`
	Balances      []uint32 `json:"balances"`
	Attested      []uint8  `json:"attested"`
	NameRefs      []uint32 `json:"name_refs"`
	Names         []string `json:"names"`
	CorePositions []uint32 `json:"core_positions"`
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
