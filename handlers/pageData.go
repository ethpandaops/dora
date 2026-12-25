package handlers

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"syscall"
	"time"

	"github.com/ethereum/go-ethereum/common"
	logger "github.com/sirupsen/logrus"

	"github.com/ethpandaops/dora/services"
	"github.com/ethpandaops/dora/types"
	"github.com/ethpandaops/dora/types/models"
	"github.com/ethpandaops/dora/utils"
)

var layoutTemplateFiles = []string{
	"_layout/layout.html",
	"_layout/header.html",
	"_layout/footer.html",
}

func InitPageData(w http.ResponseWriter, r *http.Request, active, path, title string, mainTemplates []string) *types.PageData {
	fullTitle := fmt.Sprintf("%v - %v", utils.Config.Frontend.SiteName, title)

	if title == "" {
		fullTitle = fmt.Sprintf("%v", utils.Config.Frontend.SiteName)
	}

	buildTime, _ := time.Parse("2006-01-02T15:04:05Z", utils.Buildtime)
	siteDomain := utils.Config.Frontend.SiteDomain
	if siteDomain == "" {
		siteDomain = r.Host
	}

	data := &types.PageData{
		Meta: &types.Meta{
			Title:       fullTitle,
			Description: "Dora the Explorer makes the Ethereum Beacon Chain accessible to non-technical end users",
			Domain:      siteDomain,
			Path:        path,
			Templates:   strings.Join(mainTemplates, ","),
		},
		Active:                  active,
		Data:                    &types.Empty{},
		Version:                 utils.GetExplorerVersion(),
		BuildTime:               fmt.Sprintf("%v", buildTime.Unix()),
		ServerTime:              time.Now().UnixMilli(),
		Year:                    time.Now().UTC().Year(),
		ExplorerTitle:           utils.Config.Frontend.SiteName,
		ExplorerSubtitle:        utils.Config.Frontend.SiteSubtitle,
		ExplorerLogo:            utils.Config.Frontend.SiteLogo,
		Lang:                    "en-US",
		Debug:                   utils.Config.Frontend.Debug,
		MainMenuItems:           createMenuItems(active),
		ApiEnabled:              utils.Config.Api.Enabled && !utils.Config.Api.RequireAuth,
		ExecutionIndexerEnabled: utils.Config.ExecutionIndexer.Enabled,
		EnsSearchEnabled:        ensSearchEnabled(),
	}

	chainState := services.GlobalBeaconService.GetChainState()
	if specs := chainState.GetSpecs(); specs != nil {
		data.IsReady = true
		data.ChainSlotsPerEpoch = specs.SlotsPerEpoch
		data.ChainSlotDurationMs = specs.SlotDurationMs
		data.ChainGenesisTimestamp = uint64(chainState.GetGenesis().GenesisTime.Unix())
		data.DepositContract = common.BytesToAddress(specs.DepositContractAddress).String()
		data.Mainnet = specs.ConfigName == "mainnet"
	}

	if utils.Config.Frontend.SiteDescription != "" {
		data.Meta.Description = utils.Config.Frontend.SiteDescription
	}

	acceptedLangs := strings.Split(r.Header.Get("Accept-Language"), ",")
	if len(acceptedLangs) > 0 {
		if strings.Contains(acceptedLangs[0], "ru") || strings.Contains(acceptedLangs[0], "RU") {
			data.Lang = "ru-RU"
		}
	}

	for _, v := range r.Cookies() {
		if v.Name == "language" {
			data.Lang = v.Value
			break
		}
	}

	return data
}

func createMenuItems(active string) []types.MainMenuItem {
	chainState := services.GlobalBeaconService.GetChainState()
	specs := chainState.GetSpecs()
	hiddenFor := []string{"confirmation", "login", "register"}

	if utils.SliceContains(hiddenFor, active) {
		return []types.MainMenuItem{}
	}

	clientsMenu := []types.NavigationGroup{}
	blockchainMenu := []types.NavigationGroup{}
	validatorMenu := []types.NavigationGroup{}

	blockchainMenu = append(blockchainMenu, types.NavigationGroup{
		Links: []types.NavigationLink{
			{
				Label: "Overview",
				Path:  "/",
				Icon:  "fa-home",
			},
		},
	})
	blockchainMenu = append(blockchainMenu, types.NavigationGroup{
		Links: []types.NavigationLink{
			{
				Label: "Epochs",
				Path:  "/epochs",
				Icon:  "fa-history",
			},
			{
				Label: "Slots",
				Path:  "/slots",
				Icon:  "fa-table-list",
			},
			{
				Label: "Blocks",
				Path:  "/blocks",
				Icon:  "fa-cube",
			},
			{
				Label: "Blobs",
				Path:  "/blobs",
				Icon:  "fa-database",
			},
			/*
				{
					Label: "Chain Forks",
					Path:  "/chain-forks",
					Icon:  "fa-project-diagram",
				},
			*/
		},
	})
	blockchainMenu = append(blockchainMenu, types.NavigationGroup{
		Links: []types.NavigationLink{
			{
				Label: "Transactions",
				Path:  "/transactions",
				Icon:  "fa-right-left",
			},
			{
				Label: "Transfers",
				Path:  "/transfers",
				Icon:  "fa-arrow-right-arrow-left",
			},
			{
				Label: "Tokens",
				Path:  "/tokens",
				Icon:  "fa-coins",
			},
		},
	})
	if len(utils.Config.MevIndexer.Relays) > 0 {
		blockchainMenu = append(blockchainMenu, types.NavigationGroup{
			Links: []types.NavigationLink{
				{
					Label: "MEV Blocks",
					Path:  "/mev/blocks",
					Icon:  "fa-money-bill",
				},
			},
		})
	}

	clientLinks := []types.NavigationLink{
		{
			Label: "Consensus",
			Path:  "/clients/consensus",
			Icon:  "fa-server",
		},
	}

	if utils.Config.ExecutionApi.Endpoint != "" || len(utils.Config.ExecutionApi.Endpoints) > 0 {
		clientLinks = append(clientLinks, types.NavigationLink{
			Label: "Execution",
			Path:  "/clients/execution",
			Icon:  "fa-circle-nodes",
		})
	}

	clientLinks = append(clientLinks, types.NavigationLink{
		Label: "Forks",
		Path:  "/forks",
		Icon:  "fa-code-fork",
	})

	clientsMenu = append(clientsMenu, types.NavigationGroup{
		Links: clientLinks,
	})

	validatorMenuLinks := []types.NavigationLink{
		{
			Label: "Validators",
			Path:  "/validators",
			Icon:  "fa-table",
		},
	}

	if utils.Config.Frontend.ShowValidatorSummary {
		validatorMenuLinks = append(validatorMenuLinks, types.NavigationLink{
			Label: "Validator Summary",
			Path:  "/validators/summary",
			Icon:  "fa-chart-pie",
		})
	}

	validatorMenuLinks = append(validatorMenuLinks, types.NavigationLink{
		Label: "Validator Activity",
		Path:  "/validators/activity",
		Icon:  "fa-tachometer",
	})
	validatorMenuLinks = append(validatorMenuLinks, types.NavigationLink{
		Label: "Withdrawal Dashboard",
		Path:  "/validators/withdrawal-dashboard",
		Icon:  "fa-wallet",
	})

	if specs != nil && specs.IzarForkEpoch != nil && *specs.IzarForkEpoch < math.MaxUint64 {
		validatorMenuLinks = append(validatorMenuLinks, types.NavigationLink{
			Label: "Core & Orbit",
			Path:  "/validators/attesting_sets",
			Icon:  "fa-atom",
		})
	}

	validatorMenu = append(validatorMenu, types.NavigationGroup{
		Links: validatorMenuLinks,
	})

	validatorActionsGroup := types.NavigationGroup{
		Links: []types.NavigationLink{
			{
				Label: "Deposits",
				Path:  "/validators/deposits",
				Icon:  "fa-file-signature",
			},
			{
				Label: "Withdrawals",
				Path:  "/validators/withdrawals",
				Icon:  "fa-money-bill-transfer",
			},
		},
	}

	if specs != nil && specs.ElectraForkEpoch != nil && uint64(chainState.CurrentEpoch()) >= *specs.ElectraForkEpoch {
		validatorActionsGroup.Links = append(
			validatorActionsGroup.Links,
			types.NavigationLink{
				Label: "Consolidations",
				Path:  "/validators/consolidations",
				Icon:  "fa-square-plus",
			},
		)
	}

	hezeScheduled := specs != nil && specs.HezeForkEpoch != nil && *specs.HezeForkEpoch < math.MaxUint64
	var validatorPQRegistrations, builderPQRegistrations uint64
	if hezeScheduled {
		validatorPQRegistrations, builderPQRegistrations = services.GlobalBeaconService.GetPQRegistrationCounts()
		validatorActionsGroup.Links = append(
			validatorActionsGroup.Links,
			types.NavigationLink{
				Label: "PQ Registrations",
				Path:  "/validators/pq_registrations",
				Icon:  "fa-key",
				Badge: fmt.Sprintf("%v", validatorPQRegistrations),
			},
		)
	}

	validatorActionsGroup.Links = append(
		validatorActionsGroup.Links,
		types.NavigationLink{
			Label: "Exits",
			Path:  "/validators/exits",
			Icon:  "fa-door-open",
		},
		types.NavigationLink{
			Label: "Slashings",
			Path:  "/validators/slashings",
			Icon:  "fa-user-slash",
		},
	)

	validatorMenu = append(validatorMenu, validatorActionsGroup)

	submitLinks := []types.NavigationLink{}
	if utils.Config.Frontend.ShowSubmitDeposit {
		submitLinks = append(submitLinks, types.NavigationLink{
			Label: "Submit Deposits",
			Path:  "/validators/deposits/submit",
			Icon:  "fa-file-import",
		})
	}

	if utils.Config.Frontend.ShowSubmitElRequests {
		submitLinks = append(submitLinks, types.NavigationLink{
			Label: "Submit Consolidations",
			Path:  "/validators/submit_consolidations",
			Icon:  "fa-square-plus",
		})
		submitLinks = append(submitLinks, types.NavigationLink{
			Label: "Submit Withdrawals & Exits",
			Path:  "/validators/submit_withdrawals",
			Icon:  "fa-money-bill-transfer",
		})
	}

	if len(submitLinks) > 0 {
		validatorMenu = append(validatorMenu, types.NavigationGroup{
			Links: submitLinks,
		})
	}

	mainMenu := []types.MainMenuItem{
		{
			Label:    "Blockchain",
			IsActive: active == "blockchain",
			Groups:   blockchainMenu,
		},
		{
			Label:    "Validators",
			IsActive: active == "validators",
			Groups:   validatorMenu,
		},
	}

	// Builders menu group (Gloas/EIP-8282): builders are tracked separately from validators.
	// Shown as soon as Gloas is scheduled (a finite fork epoch), not only once it is active, so
	// the builder deposits page can surface the projected early-onboarded builders ahead of the fork.
	if specs != nil && specs.GloasForkEpoch != nil && *specs.GloasForkEpoch < math.MaxUint64 {
		buildersMenu := []types.NavigationGroup{
			{
				Links: []types.NavigationLink{
					{
						Label: "Builders",
						Path:  "/builders",
						Icon:  "fa-building",
					},
					{
						Label: "Deposits",
						Path:  "/builders/deposits",
						Icon:  "fa-file-signature",
					},
					{
						Label: "Exits",
						Path:  "/builders/exits",
						Icon:  "fa-door-open",
					},
				},
			},
		}
		if hezeScheduled {
			buildersMenu[0].Links = append(buildersMenu[0].Links, types.NavigationLink{
				Label: "PQ Registrations",
				Path:  "/builders/pq_registrations",
				Icon:  "fa-key",
				Badge: fmt.Sprintf("%v", builderPQRegistrations),
			})
		}

		builderSubmitLinks := []types.NavigationLink{}
		if utils.Config.Frontend.ShowSubmitDeposit {
			builderSubmitLinks = append(builderSubmitLinks, types.NavigationLink{
				Label: "Submit Deposit",
				Path:  "/builders/submit_deposit",
				Icon:  "fa-file-import",
			})
		}
		if utils.Config.Frontend.ShowSubmitElRequests {
			builderSubmitLinks = append(builderSubmitLinks, types.NavigationLink{
				Label: "Submit Exit",
				Path:  "/builders/submit_exit",
				Icon:  "fa-door-open",
			})
		}
		if len(builderSubmitLinks) > 0 {
			buildersMenu = append(buildersMenu, types.NavigationGroup{
				Links: builderSubmitLinks,
			})
		}

		mainMenu = append(mainMenu, types.MainMenuItem{
			Label:    "Builders",
			IsActive: active == "builders",
			Groups:   buildersMenu,
		})
	}

	mainMenu = append(mainMenu, types.MainMenuItem{
		Label:    "Clients",
		IsActive: active == "clients",
		Groups:   clientsMenu,
	})

	return mainMenu
}

// used to handle errors constructed by Template.ExecuteTemplate correctly
func handleTemplateError(w http.ResponseWriter, r *http.Request, fileIdentifier string, functionIdentifier string, infoIdentifier string, err error) error {
	// ignore network related errors
	if err != nil && !errors.Is(err, syscall.EPIPE) && !errors.Is(err, syscall.ETIMEDOUT) {
		logger.WithFields(logger.Fields{
			"file":       fileIdentifier,
			"function":   functionIdentifier,
			"info":       infoIdentifier,
			"error type": fmt.Sprintf("%T", err),
			"route":      r.URL.String(),
		}).WithError(err).Error("error executing template")
		http.Error(w, "Internal server error", http.StatusServiceUnavailable)
	}
	return err
}

// resolveEnsNames resolves the ENS names for the given execution addresses on all
// configured networks via the ENS resolver service. It returns a map from lowercase
// 0x-hex address to the per-network names (display name first; empty map when the
// resolver is disabled) and enqueues unresolved/stale addresses for asynchronous
// resolution.
//
// Handlers call this once per page build with all addresses shown on the page; the
// result is stored on the page model (models.EnsNameData) and rendered client-side.
func resolveEnsNames(ctx context.Context, addrs [][]byte) map[string][]models.EnsNameEntry {
	ensResolver := services.GlobalBeaconService.GetEnsResolver()
	if ensResolver == nil {
		return nil
	}
	resolved := ensResolver.ResolveNames(ctx, addrs)
	names := make(map[string][]models.EnsNameEntry, len(resolved))
	for addr, entries := range resolved {
		list := make([]models.EnsNameEntry, 0, len(entries))
		for _, entry := range entries {
			list = append(list, models.EnsNameEntry{Name: entry.Name, Network: entry.Network, Local: entry.Local})
		}
		names[addr] = list
	}
	return names
}

// appendEnsHexAddrs appends the 20-byte form of 0x-hex address strings to dst, skipping
// empty or invalid entries. Used to include addresses that page models carry as hex
// strings (e.g. the TxOrigin/TxTarget in tx-detail callouts) in the ENS resolve set.
func appendEnsHexAddrs(dst [][]byte, hexAddrs ...string) [][]byte {
	for _, hexAddr := range hexAddrs {
		if hexAddr == "" || !common.IsHexAddress(hexAddr) {
			continue
		}
		dst = append(dst, common.HexToAddress(hexAddr).Bytes())
	}
	return dst
}
