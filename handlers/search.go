package handlers

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ethpandaops/dora/types"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/gorilla/mux"
	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/dora/blockdb"
	bdbtypes "github.com/ethpandaops/dora/blockdb/types"
	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/services"
	"github.com/ethpandaops/dora/templates"
	"github.com/ethpandaops/dora/types/models"
	"github.com/ethpandaops/dora/utils"
)

var searchLikeRE = regexp.MustCompile(`^[0-9a-fA-F]{0,96}$`)

// ensNameRE loosely matches a complete ENS name: dot-separated non-empty labels
// without whitespace, ending in a TLD-like label of at least 3 chars (e.g. "eth").
var ensNameRE = regexp.MustCompile(`^[^\s.]+(\.[^\s.]+)*\.[^\s.]{3,}$`)

// ensSearchEnabled reports whether ENS names can be searched: the resolver must be
// active and the execution indexer enabled (resolved names redirect to /address).
func ensSearchEnabled() bool {
	return utils.Config.EnsResolver.Enabled && utils.Config.ExecutionIndexer.Enabled
}

// searchResolverResult is the cached outcome of resolving a search query (redirect URL or empty = not found).
type searchResolverResult struct {
	RedirectURL string `json:"redirect_url"`
}

// Search will return the main "search" page using a go template
func Search(w http.ResponseWriter, r *http.Request) {
	var notfoundTemplateFiles = append(layoutTemplateFiles,
		"search/notfound.html",
	)

	urlArgs := r.URL.Query()
	searchQuery := strings.TrimSpace(urlArgs.Get("q"))

	var result searchResolverResult
	var pageErr error
	if searchQuery != "" {
		pageCacheKey := fmt.Sprintf("search:%s", searchQuery)
		result, pageErr = getSearchResolverResult(pageCacheKey, searchQuery)
	}
	if pageErr != nil {
		handlePageError(w, r, pageErr)
		return
	}
	if result.RedirectURL != "" {
		http.Redirect(w, r, result.RedirectURL, http.StatusMovedPermanently)
		return
	}

	w.Header().Set("Content-Type", "text/html")
	data := InitPageData(w, r, "search", "/search", fmt.Sprintf("Search: %v", searchQuery), notfoundTemplateFiles)
	if handleTemplateError(w, r, "search.go", "Search", "", templates.GetTemplate(notfoundTemplateFiles...).ExecuteTemplate(w, "layout", data)) != nil {
		return
	}
}

func getSearchResolverResult(pageCacheKey, searchQuery string) (searchResolverResult, error) {
	pageData := searchResolverResult{}
	pageRes, pageErr := services.GlobalFrontendCache.ProcessCachedPage(pageCacheKey, true, &pageData, func(pageCall *services.FrontendCacheProcessingPage) interface{} {
		res, cacheTimeout := buildSearchResolverResult(pageCall.CallCtx, searchQuery)
		pageCall.CacheTimeout = cacheTimeout
		return &res
	})
	if pageErr != nil {
		return searchResolverResult{}, pageErr
	}
	if res, ok := pageRes.(*searchResolverResult); ok {
		return *res, nil
	}
	return searchResolverResult{}, ErrInvalidPageModel
}

func buildSearchResolverResult(ctx context.Context, searchQuery string) (searchResolverResult, time.Duration) {
	cacheTimeout := 2 * time.Minute

	_, err := strconv.Atoi(searchQuery)
	if err == nil {
		// Check if it's a validator index first
		validatorIndex, err := strconv.ParseUint(searchQuery, 10, 64)
		if err == nil {
			validator := services.GlobalBeaconService.GetValidatorByIndex(phase0.ValidatorIndex(validatorIndex), false)
			if validator != nil {
				return searchResolverResult{RedirectURL: fmt.Sprintf("/validator/%v", validatorIndex)}, cacheTimeout
			}
		}

		blockResult := &dbtypes.SearchBlockResult{}
		err = db.ReaderDb.GetContext(ctx, blockResult, `
			SELECT slot, root, status
			FROM slots
			WHERE slot = $1 AND status != 0
			LIMIT 1`, searchQuery)
		if err == nil {
			if blockResult.Status == dbtypes.Orphaned {
				return searchResolverResult{RedirectURL: fmt.Sprintf("/slot/0x%x", blockResult.Root)}, cacheTimeout
			}
			return searchResolverResult{RedirectURL: fmt.Sprintf("/slot/%v", blockResult.Slot)}, cacheTimeout
		}
	}

	hashQuery := strings.Replace(searchQuery, "0x", "", -1)
	hashQuery = strings.Replace(hashQuery, "0X", "", -1)
	if len(hashQuery) == 96 {
		validatorPubkey, err := hex.DecodeString(hashQuery)
		if err == nil && len(validatorPubkey) == 48 {
			validatorIndex, found := services.GlobalBeaconService.GetValidatorIndexByPubkey(types.PubKey(validatorPubkey))
			if found {
				return searchResolverResult{RedirectURL: fmt.Sprintf("/validator/%v", validatorIndex)}, cacheTimeout
			}
		}
	} else if len(hashQuery) == 64 {
		if xmssPubkey, err := hex.DecodeString(hashQuery); err == nil {
			if pubkey, ok := types.PubKeyFromBytes(xmssPubkey); ok {
				if validatorIndex, found := services.GlobalBeaconService.GetValidatorIndexByPubkey(pubkey); found {
					return searchResolverResult{RedirectURL: fmt.Sprintf("/validator/%v", validatorIndex)}, cacheTimeout
				}
			}
		}

		if utils.Config.ExecutionIndexer.Enabled {
			txHashBytes, err := hex.DecodeString(hashQuery)
			if err == nil && len(txHashBytes) == 32 {
				txs, err := db.GetElTransactionsByHash(ctx, txHashBytes)
				if err == nil && len(txs) > 0 {
					return searchResolverResult{RedirectURL: fmt.Sprintf("/tx/0x%x", txHashBytes)}, cacheTimeout
				}
			}
		}
		blockHash, err := hex.DecodeString(hashQuery)
		if err == nil {
			blockResult := &dbtypes.SearchBlockResult{}
			err = db.ReaderDb.GetContext(ctx, blockResult, `
			SELECT slot, root, orphaned
			FROM slots
			WHERE root = $1 OR
				state_root = $1
			LIMIT 1`, blockHash)
			if err == nil {
				if blockResult.Status == dbtypes.Orphaned {
					return searchResolverResult{RedirectURL: fmt.Sprintf("/slot/0x%x", blockResult.Root)}, cacheTimeout
				}
				return searchResolverResult{RedirectURL: fmt.Sprintf("/slot/%v", blockResult.Slot)}, cacheTimeout
			}
		}
	} else if len(hashQuery) == 40 && utils.Config.ExecutionIndexer.Enabled {
		addressBytes, err := hex.DecodeString(hashQuery)
		if err == nil && len(addressBytes) == 20 {
			return searchResolverResult{RedirectURL: fmt.Sprintf("/address/0x%x", addressBytes)}, cacheTimeout
		}
	}

	if ensSearchEnabled() && ensNameRE.MatchString(searchQuery) {
		// matches are in network priority order (local first), so the first one wins
		if matches := services.GlobalBeaconService.GetEnsResolver().ResolveEnsName(ctx, searchQuery); len(matches) > 0 {
			return searchResolverResult{RedirectURL: fmt.Sprintf("/address/%s", strings.ToLower(matches[0].Address.Hex()))}, cacheTimeout
		}
	}

	if nameMatch, err := db.HasValidatorNameMatch(ctx, "%"+searchQuery+"%"); err == nil && nameMatch {
		return searchResolverResult{RedirectURL: "/slots/filtered?f&f.missing=1&f.orphaned=1&f.pname=" + searchQuery}, cacheTimeout
	}

	graffiti := &dbtypes.SearchGraffitiResult{}
	err = db.ReaderDb.GetContext(ctx, graffiti, db.EngineQuery(map[dbtypes.DBEngineType]string{
		dbtypes.DBEnginePgsql: `
			SELECT graffiti
			FROM slots
			WHERE graffiti_text ILIKE LOWER($1)
			LIMIT 1`,
		dbtypes.DBEngineSqlite: `
			SELECT graffiti
			FROM slots
			WHERE graffiti_text LIKE LOWER($1)
			LIMIT 1`,
	}), "%"+searchQuery+"%")
	if err == nil {
		return searchResolverResult{RedirectURL: "/slots/filtered?f&f.missing=1&f.orphaned=1&f.graffiti=" + searchQuery}, cacheTimeout
	}

	return searchResolverResult{}, cacheTimeout
}

// searchAheadCached is the cached result of one search-ahead query. Only the
// slice of the queried type is set; the result slices are typed per search
// type so the value is SSZ cacheable. Err carries a build failure so it is
// cached and demuxed like a result.
type searchAheadCached struct {
	Epochs         []models.SearchAheadEpochsResult        `json:"epochs"`
	Slots          []*models.SearchAheadSlotsResult        `json:"slots"`
	ExecBlocks     []*models.SearchAheadExecBlocksResult   `json:"execblocks"`
	Graffiti       []models.SearchAheadGraffitiResult      `json:"graffiti"`
	ValidatorNames []models.SearchAheadValidatorNameResult `json:"valname"`
	Validators     []models.SearchAheadValidatorResult     `json:"validator"`
	Addresses      []models.SearchAheadAddressResult       `json:"addresses"`
	Ens            []models.SearchAheadEnsResult           `json:"ens"`
	Transactions   []models.SearchAheadTransactionResult   `json:"transactions"`
	Err            string                                  `json:"err"`
}

// result returns the result slice for searchType as the search-ahead response body.
func (c *searchAheadCached) result(searchType string) any {
	switch searchType {
	case "epochs":
		return c.Epochs
	case "slots":
		return c.Slots
	case "execblocks":
		return c.ExecBlocks
	case "graffiti":
		return c.Graffiti
	case "valname":
		return c.ValidatorNames
	case "validator":
		return c.Validators
	case "addresses":
		return c.Addresses
	case "ens":
		return c.Ens
	case "transactions":
		return c.Transactions
	default:
		return nil
	}
}

// SearchAhead handles responses for the frontend search boxes
func SearchAhead(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	vars := mux.Vars(r)
	searchType := vars["type"]
	urlArgs := r.URL.Query()
	search := strings.Trim(urlArgs.Get("q"), " \t")
	if searchType != "ens" {
		// hex-based types accept queries with or without 0x prefix; ENS labels may
		// legitimately contain "0x", so the raw query is kept for them
		search = strings.ReplaceAll(search, "0x", "")
		search = strings.ReplaceAll(search, "0X", "")
	}

	// 404 before cache so we don't cache disabled/unknown types
	allowedTypes := map[string]bool{
		"epochs":       true,
		"slots":        true,
		"execblocks":   true,
		"graffiti":     true,
		"valname":      true,
		"validator":    true,
		"addresses":    utils.Config.ExecutionIndexer.Enabled,
		"transactions": utils.Config.ExecutionIndexer.Enabled,
		"ens":          ensSearchEnabled(),
	}
	if !allowedTypes[searchType] {
		http.Error(w, "Not found", 404)
		return
	}

	pageCacheKey := fmt.Sprintf("search_ahead:%s:%s", searchType, search)
	var pageData searchAheadCached
	pageRes, pageErr := services.GlobalFrontendCache.ProcessCachedPage(pageCacheKey, true, &pageData, func(pageCall *services.FrontendCacheProcessingPage) interface{} {
		out, cacheTimeout := buildSearchAheadResult(pageCall.CallCtx, searchType, search)
		pageCall.CacheTimeout = cacheTimeout
		return out
	})
	if pageErr != nil {
		logrus.WithError(pageErr).WithField("searchType", searchType).Error("search ahead error")
		http.Error(w, "Internal server error", http.StatusServiceUnavailable)
		return
	}
	var res searchAheadCached
	if pageRes, ok := pageRes.(*searchAheadCached); ok {
		res = *pageRes
	} else {
		http.Error(w, "Internal server error", http.StatusServiceUnavailable)
		return
	}
	if res.Err != "" {
		logrus.WithField("searchType", searchType).WithField("err", res.Err).Error("search ahead build error")
		http.Error(w, "Internal server error", http.StatusServiceUnavailable)
		return
	}
	if err := json.NewEncoder(w).Encode(res.result(searchType)); err != nil {
		logrus.WithError(err).Error("error encoding searchAhead")
		http.Error(w, "Internal server error", http.StatusServiceUnavailable)
	}
}

func buildSearchAheadResult(ctx context.Context, searchType, search string) (*searchAheadCached, time.Duration) {
	cacheTimeout := 30 * time.Second
	out := &searchAheadCached{}
	var err error

	indexer := services.GlobalBeaconService.GetBeaconIndexer()
	_, pruneEpoch := indexer.GetBlockCacheState()
	chainState := services.GlobalBeaconService.GetChainState()
	minSlotIdx := chainState.EpochStartSlot(pruneEpoch)

	switch searchType {
	case "epochs":
		dbres := &dbtypes.SearchAheadEpochsResult{}
		err = db.ReaderDb.SelectContext(ctx, dbres, "SELECT epoch FROM epochs WHERE CAST(epoch AS text) LIKE $1 ORDER BY epoch LIMIT 10", search+"%")
		if err == nil {
			model := make([]models.SearchAheadEpochsResult, len(*dbres))
			for idx, entry := range *dbres {
				model[idx] = models.SearchAheadEpochsResult{
					Epoch: fmt.Sprintf("%v", entry.Epoch),
				}
			}
			out.Epochs = model
		}
	case "slots":
		if len(search) == 0 {
			break
		}
		if !searchLikeRE.MatchString(search) {
			break
		}
		if len(search) == 64 {
			blockHash, decErr := hex.DecodeString(search)
			if decErr != nil {
				return &searchAheadCached{Err: decErr.Error()}, cacheTimeout
			}

			cachedBlock := indexer.GetBlockByRoot(phase0.Root(blockHash))
			if cachedBlock == nil {
				cachedBlock = indexer.GetBlockByStateRoot(phase0.Root(blockHash))
			}
			if cachedBlock != nil {
				header := cachedBlock.GetHeader()
				out.Slots = []*models.SearchAheadSlotsResult{
					{
						Slot:     fmt.Sprintf("%v", uint64(header.Message.Slot)),
						Root:     phase0.Root(cachedBlock.Root),
						Orphaned: !indexer.IsCanonicalBlock(cachedBlock, nil),
					},
				}
			} else {
				dbres := &dbtypes.SearchAheadSlotsResult{}
				err = db.ReaderDb.SelectContext(ctx, dbres, `
				SELECT slot, root, status
				FROM slots
				WHERE slot < $1 AND (root = $2 OR state_root = $2)
				ORDER BY slot LIMIT 1`, minSlotIdx, blockHash)
				if err != nil {
					return &searchAheadCached{Err: err.Error()}, cacheTimeout
				}
				if len(*dbres) > 0 {
					out.Slots = []*models.SearchAheadSlotsResult{
						{
							Slot:     fmt.Sprintf("%v", (*dbres)[0].Slot),
							Root:     phase0.Root((*dbres)[0].Root),
							Orphaned: (*dbres)[0].Status == dbtypes.Orphaned,
						},
					}
				}
			}
		} else if blockNumber, convertErr := strconv.ParseUint(search, 10, 32); convertErr == nil {
			cachedBlocks := indexer.GetBlocksBySlot(phase0.Slot(blockNumber))
			if len(cachedBlocks) > 0 {
				res := make([]*models.SearchAheadSlotsResult, 0)
				for _, cachedBlock := range cachedBlocks {
					header := cachedBlock.GetHeader()
					if header == nil {
						continue
					}
					res = append(res, &models.SearchAheadSlotsResult{
						Slot:     fmt.Sprintf("%v", uint64(header.Message.Slot)),
						Root:     phase0.Root(cachedBlock.Root),
						Orphaned: !indexer.IsCanonicalBlock(cachedBlock, nil),
					})
				}
				out.Slots = res
			} else {
				dbres := &dbtypes.SearchAheadSlotsResult{}
				err = db.ReaderDb.SelectContext(ctx, dbres, `
				SELECT slot, root, status
				FROM slots
				WHERE slot = $1 AND status != 0
				ORDER BY slot LIMIT 10`, blockNumber)
				if err == nil {
					model := make([]*models.SearchAheadSlotsResult, len(*dbres))
					for idx, entry := range *dbres {
						model[idx] = &models.SearchAheadSlotsResult{
							Slot:     fmt.Sprintf("%v", entry.Slot),
							Root:     phase0.Root(entry.Root),
							Orphaned: entry.Status == dbtypes.Orphaned,
						}
					}
					out.Slots = model
				}
			}
		}
	case "execblocks":
		if len(search) == 0 {
			break
		}
		if !searchLikeRE.MatchString(search) {
			break
		}
		if len(search) == 64 {
			blockHash, decErr := hex.DecodeString(search)
			if decErr != nil {
				return &searchAheadCached{Err: decErr.Error()}, cacheTimeout
			}

			cachedBlocks := indexer.GetBlocksByExecutionBlockHash(phase0.Hash32(blockHash))
			if len(cachedBlocks) > 0 {
				res := make([]*models.SearchAheadExecBlocksResult, len(cachedBlocks))
				for idx, cachedBlock := range cachedBlocks {
					header := cachedBlock.GetHeader()
					index := cachedBlock.GetBlockIndex(ctx)
					res[idx] = &models.SearchAheadExecBlocksResult{
						Slot:       fmt.Sprintf("%v", uint64(header.Message.Slot)),
						Root:       phase0.Root(cachedBlock.Root),
						ExecHash:   phase0.Hash32(index.ExecutionHash),
						ExecNumber: index.ExecutionNumber,
						Orphaned:   !indexer.IsCanonicalBlock(cachedBlock, nil),
					}
				}
				out.ExecBlocks = res
			} else {
				dbres := &dbtypes.SearchAheadExecBlocksResult{}
				err = db.ReaderDb.SelectContext(ctx, dbres, `
				SELECT slot, root, eth_block_hash, eth_block_number, status
				FROM slots
				WHERE slot < $1 AND eth_block_hash = $2
				ORDER BY slot LIMIT 10`, minSlotIdx, blockHash)
				if err != nil {
					return &searchAheadCached{Err: err.Error()}, cacheTimeout
				}
				if len(*dbres) > 0 {
					out.ExecBlocks = []*models.SearchAheadExecBlocksResult{
						{
							Slot:       fmt.Sprintf("%v", (*dbres)[0].Slot),
							Root:       phase0.Root((*dbres)[0].Root),
							ExecHash:   phase0.Hash32((*dbres)[0].ExecHash),
							ExecNumber: (*dbres)[0].ExecNumber,
							Orphaned:   (*dbres)[0].Status == dbtypes.Orphaned,
						},
					}
				}

			}
		} else if blockNumber, convertErr := strconv.ParseUint(search, 10, 32); convertErr == nil {
			cachedBlocks := indexer.GetBlocksByExecutionBlockNumber(blockNumber)
			if len(cachedBlocks) > 0 {
				res := make([]*models.SearchAheadExecBlocksResult, 0)
				for _, cachedBlock := range cachedBlocks {
					header := cachedBlock.GetHeader()
					index := cachedBlock.GetBlockIndex(ctx)
					res = append(res, &models.SearchAheadExecBlocksResult{
						Slot:       fmt.Sprintf("%v", uint64(header.Message.Slot)),
						Root:       phase0.Root(cachedBlock.Root),
						ExecHash:   phase0.Hash32(index.ExecutionHash),
						ExecNumber: index.ExecutionNumber,
						Orphaned:   !indexer.IsCanonicalBlock(cachedBlock, nil),
					})
				}
				out.ExecBlocks = res
			} else {
				dbres := &dbtypes.SearchAheadExecBlocksResult{}
				err = db.ReaderDb.SelectContext(ctx, dbres, `
				SELECT slot, root, eth_block_hash, eth_block_number, status
				FROM slots
				WHERE slot < $1 AND eth_block_number = $2
				ORDER BY slot LIMIT 10`, minSlotIdx, blockNumber)
				if err == nil {
					model := make([]*models.SearchAheadExecBlocksResult, len(*dbres))
					for idx, entry := range *dbres {
						model[idx] = &models.SearchAheadExecBlocksResult{
							Slot:       fmt.Sprintf("%v", entry.Slot),
							Root:       phase0.Root(entry.Root),
							ExecHash:   phase0.Hash32(entry.ExecHash),
							ExecNumber: entry.ExecNumber,
							Orphaned:   entry.Status == dbtypes.Orphaned,
						}
					}
					out.ExecBlocks = model
				}
			}
		}
	case "graffiti":
		graffiti := &dbtypes.SearchAheadGraffitiResult{}
		err = db.ReaderDb.SelectContext(ctx, graffiti, db.EngineQuery(map[dbtypes.DBEngineType]string{
			dbtypes.DBEnginePgsql: `
				SELECT graffiti, count(*) as count
				FROM slots
				WHERE graffiti_text ILIKE LOWER($1)
				GROUP BY graffiti
				ORDER BY count desc
				LIMIT 10`,
			dbtypes.DBEngineSqlite: `
				SELECT graffiti, count(*) as count
				FROM slots
				WHERE graffiti_text LIKE LOWER($1)
				GROUP BY graffiti
				ORDER BY count desc
				LIMIT 10`,
		}), "%"+search+"%")
		if err == nil {
			model := make([]models.SearchAheadGraffitiResult, len(*graffiti))
			for i, entry := range *graffiti {
				model[i] = models.SearchAheadGraffitiResult{
					Graffiti: utils.FormatGraffitiString(entry.Graffiti),
					Count:    fmt.Sprintf("%v", entry.Count),
				}
			}
			out.Graffiti = model
		}
	case "valname":
		var names dbtypes.SearchAheadValidatorNameResult
		names, err = db.SearchValidatorNameCounts(ctx, "%"+search+"%", 10)
		if err == nil {
			model := make([]models.SearchAheadValidatorNameResult, len(names))
			for i, entry := range names {
				model[i] = models.SearchAheadValidatorNameResult{
					Name:  utils.FormatGraffitiString(entry.Name),
					Count: fmt.Sprintf("%v", entry.Count),
				}
			}
			out.ValidatorNames = model
		}
	case "validator":
		if len(search) == 0 {
			break
		}
		if !searchLikeRE.MatchString(search) {
			break
		}

		// Check if search is numeric (validator index)
		if validatorIndex, convertErr := strconv.ParseUint(search, 10, 64); convertErr == nil {
			validator := services.GlobalBeaconService.GetValidatorByIndex(phase0.ValidatorIndex(validatorIndex), false)
			if validator != nil {
				out.Validators = []models.SearchAheadValidatorResult{
					{
						Index:  fmt.Sprintf("%v", validatorIndex),
						Pubkey: types.ValidatorKey(validator.Validator).String(),
						Name:   services.GlobalBeaconService.GetValidatorName(validatorIndex),
					},
				}
			}
		} else if len(search) >= 2 && len(search) <= 96 {
			// Search by pubkey prefix. On a pq chain stored keys start with 16 zero bytes.
			pubkeyPattern := search
			if chainState := services.GlobalBeaconService.GetChainState(); len(search) <= 64 && chainState.GetSpecs().IsPqActive(chainState.CurrentEpoch()) {
				pubkeyPattern = strings.Repeat("0", 32) + search
			}

			validators := &dbtypes.SearchAheadValidatorResult{}
			err = db.ReaderDb.SelectContext(ctx, validators, db.EngineQuery(map[dbtypes.DBEngineType]string{
				dbtypes.DBEnginePgsql: `
					SELECT v.validator_index, v.pubkey
					FROM validators v
					WHERE ENCODE(v.pubkey, 'hex') ILIKE $1
					ORDER BY v.validator_index
					LIMIT 10`,
				dbtypes.DBEngineSqlite: `
					SELECT v.validator_index, v.pubkey
					FROM validators v
					WHERE HEX(v.pubkey) LIKE UPPER($1)
					ORDER BY v.validator_index
					LIMIT 10`,
			}), pubkeyPattern+"%")
			if err == nil {
				model := make([]models.SearchAheadValidatorResult, len(*validators))
				for i, entry := range *validators {
					model[i] = models.SearchAheadValidatorResult{
						Index:  fmt.Sprintf("%v", entry.Index),
						Pubkey: types.PubKey(entry.Pubkey).String(),
						Name:   services.GlobalBeaconService.GetValidatorName(entry.Index),
					}
				}
				out.Validators = model
			}
		}
	case "addresses":
		if len(search) == 0 {
			break
		}
		if !searchLikeRE.MatchString(search) {
			break
		}
		if len(search) == 40 {
			// Full 20-byte address - always recognize even if not in DB
			addressBytes, err := hex.DecodeString(search)
			if err == nil && len(addressBytes) == 20 {
				// Try to get from DB first
				account, _ := db.GetElAccountByAddress(ctx, addressBytes)
				out.Addresses = []models.SearchAheadAddressResult{
					{
						Address:    fmt.Sprintf("0x%x", addressBytes),
						IsContract: account != nil && account.IsContract,
						HasData:    account != nil && account.ID > 0,
					},
				}
			}
		} else if len(search) >= 2 && len(search) < 40 {
			// Search by address prefix in DB
			addresses := &dbtypes.SearchAheadAddressResult{}
			err = db.ReaderDb.SelectContext(ctx, addresses, db.EngineQuery(map[dbtypes.DBEngineType]string{
				dbtypes.DBEnginePgsql: `
					SELECT address, is_contract
					FROM el_accounts
					WHERE ENCODE(address, 'hex') ILIKE $1
					ORDER BY funded DESC, id ASC
					LIMIT 10`,
				dbtypes.DBEngineSqlite: `
					SELECT address, is_contract
					FROM el_accounts
					WHERE HEX(address) LIKE UPPER($1)
					ORDER BY funded DESC, id ASC
					LIMIT 10`,
			}), search+"%")
			if err == nil {
				model := make([]models.SearchAheadAddressResult, len(*addresses))
				for i, entry := range *addresses {
					model[i] = models.SearchAheadAddressResult{
						Address:    fmt.Sprintf("0x%x", entry.Address),
						IsContract: entry.IsContract,
						HasData:    true,
					}
				}
				out.Addresses = model
			}
		}
	case "ens":
		if len(search) < 2 {
			break
		}
		ensResolver := services.GlobalBeaconService.GetEnsResolver()
		results := make([]models.SearchAheadEnsResult, 0, 10)
		seen := make(map[string]struct{}, 10)

		// complete names are forward-resolved (EIP-137) on every configured network
		if ensNameRE.MatchString(search) {
			for _, match := range ensResolver.ResolveEnsName(ctx, search) {
				results = append(results, models.SearchAheadEnsResult{
					EnsName: utils.FormatGraffitiString(strings.ToLower(search)),
					Address: strings.ToLower(match.Address.Hex()),
					Network: match.Network,
					Local:   match.Local,
				})
				seen[strings.ToLower(search)+"\x00"+match.Network] = struct{}{}
			}
		}

		// suggest already-known (reverse-resolved) names matching the prefix
		for _, match := range ensResolver.GetCachedNamesByPrefix(ctx, search, 10) {
			if _, ok := seen[strings.ToLower(match.Name)+"\x00"+match.Network]; ok {
				continue
			}
			if len(results) >= 10 {
				break
			}
			results = append(results, models.SearchAheadEnsResult{
				EnsName: utils.FormatGraffitiString(match.Name),
				Address: strings.ToLower(match.Address.Hex()),
				Network: match.Network,
				Local:   match.Local,
			})
		}

		for i := range results {
			addrBytes := common.HexToAddress(results[i].Address).Bytes()
			account, _ := db.GetElAccountByAddress(ctx, addrBytes)
			results[i].IsContract = account != nil && account.IsContract
			results[i].HasData = account != nil && account.ID > 0
		}
		if len(results) > 0 {
			out.Ens = results
		}
	case "transactions":
		if len(search) == 0 {
			break
		}
		if !searchLikeRE.MatchString(search) {
			break
		}
		if len(search) == 64 {
			// Full 32-byte transaction hash
			txHashBytes, err := hex.DecodeString(search)
			if err == nil && len(txHashBytes) == 32 {
				txs, err := db.GetElTransactionsByHash(ctx, txHashBytes)
				if err == nil && len(txs) > 0 {
					// Use the first (canonical) transaction
					tx := txs[0]
					out.Transactions = []models.SearchAheadTransactionResult{
						{
							TxHash:          fmt.Sprintf("0x%x", txHashBytes),
							BlockNumber:     tx.BlockNumber,
							Reverted:        txSearchReverted(tx),
							FrameIncomplete: txSearchFrameIncomplete(tx),
						},
					}
				}
			}
		} else if len(search) >= 2 && len(search) < 64 {
			// Partial hash: resolve via the tx-hash prefix index (the dedicated
			// tx_hash column index was dropped). Covers prefixes up to 20 hex
			// chars; the result set is then resolved to currently-stored rows.
			if blockdb.GlobalBlockDb != nil && blockdb.GlobalBlockDb.SupportsTxHashIndex() {
				if lo, hi, ok := txHashPrefixBounds(search); ok {
					uids, lerr := blockdb.GlobalBlockDb.LookupTxHashRange(ctx, lo, hi)
					if lerr == nil && len(uids) > 0 {
						txs, terr := db.GetElTransactionsByTxUids(ctx, uids)
						if terr == nil {
							out.Transactions = buildTxSearchAheadResults(txs)
						}
					}
				}
			}
		}
	}

	if err != nil {
		return &searchAheadCached{Err: err.Error()}, cacheTimeout
	}
	return out, cacheTimeout
}

// txHashPrefixBounds converts a hex hash prefix (no 0x, up to 20 chars) into the
// [lo, hi) byte range covering every hash with that prefix. ok is false for an
// undecodable or all-0xFF prefix.
func txHashPrefixBounds(hexPrefix string) (lo, hi []byte, ok bool) {
	p := strings.ToLower(strings.TrimPrefix(hexPrefix, "0x"))
	if maxLen := 2 * bdbtypes.TxHashPrefixLen; len(p) > maxLen {
		p = p[:maxLen]
	}

	loStr, hiStr := p, p
	if len(p)%2 != 0 {
		loStr += "0"
		hiStr += "f"
	}

	loBytes, err := hex.DecodeString(loStr)
	if err != nil {
		return nil, nil, false
	}
	hiBytes, err := hex.DecodeString(hiStr)
	if err != nil {
		return nil, nil, false
	}
	hiBytes = incrementBytes(hiBytes)
	if hiBytes == nil {
		return nil, nil, false // all-0xFF prefix
	}
	return loBytes, hiBytes, true
}

// incrementBytes returns b+1 as a big-endian integer, or nil on overflow.
func incrementBytes(b []byte) []byte {
	out := make([]byte, len(b))
	copy(out, b)
	for i := len(out) - 1; i >= 0; i-- {
		out[i]++
		if out[i] != 0 {
			return out
		}
	}
	return nil
}

// buildTxSearchAheadResults dedupes resolved transactions by hash (keeping the
// highest block), capped to 10 search-ahead entries.
func buildTxSearchAheadResults(txs []*dbtypes.ElTransaction) []models.SearchAheadTransactionResult {
	seen := make(map[string]int, len(txs))
	results := make([]models.SearchAheadTransactionResult, 0, 10)
	for _, tx := range txs {
		key := string(tx.TxHash)
		if idx, exists := seen[key]; exists {
			if tx.BlockNumber > results[idx].BlockNumber {
				results[idx].BlockNumber = tx.BlockNumber
				results[idx].Reverted = txSearchReverted(tx)
				results[idx].FrameIncomplete = txSearchFrameIncomplete(tx)
			}
			continue
		}
		if len(results) >= 10 {
			continue
		}
		seen[key] = len(results)
		results = append(results, models.SearchAheadTransactionResult{
			TxHash:          fmt.Sprintf("0x%x", tx.TxHash),
			BlockNumber:     tx.BlockNumber,
			Reverted:        txSearchReverted(tx),
			FrameIncomplete: txSearchFrameIncomplete(tx),
		})
	}
	return results
}

// txSearchReverted reports whether a transaction reverted. A frame transaction never
// does: it reaches the chain only once its validation frames succeed, so a failure
// status on its row means frames within it failed, which txSearchFrameIncomplete reports.
func txSearchReverted(tx *dbtypes.ElTransaction) bool {
	return tx.RevertID > 0 && !dbtypes.IsMultiTarget(tx.TxType)
}

// txSearchFrameIncomplete reports whether a frame transaction had frames fail.
func txSearchFrameIncomplete(tx *dbtypes.ElTransaction) bool {
	return tx.RevertID > 0 && dbtypes.IsMultiTarget(tx.TxType)
}
