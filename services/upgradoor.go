package services

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/utils"
	"github.com/jmoiron/sqlx"
	"github.com/sirupsen/logrus"
)

var logger_upgradoor = logrus.StandardLogger().WithField("module", "upgradoor_maintenance")

const (
	upgradoorMaintenanceWindow = 14 * 24 * time.Hour
	upgradoorMaxResponseBytes  = 8 << 20

	// upgradoorStaleRefreshes is the number of refresh intervals without a
	// successful refresh after which open windows are treated as closed.
	upgradoorStaleRefreshes = 5
)

type UpgradoorMaintenance struct {
	ctx             context.Context
	url             string
	refreshInterval time.Duration

	pendingMutex sync.RWMutex
	pending      []upgradoorWindow
	stored       map[string]struct{}
	refreshed    time.Time
}

type UpgradeWindows struct {
	url   string
	spans []upgradeSpan
}

type upgradeSpan struct {
	lease    string
	host     string
	work     string
	failed   bool
	open     bool
	fromSlot uint64
	toSlot   uint64
	valStart uint64
	valEnd   uint64
}

type upgradoorRange struct {
	Start uint64 `json:"start"`
	End   uint64 `json:"end"`
}

type upgradoorWindow struct {
	Lease      string           `json:"lease"`
	Host       string           `json:"host"`
	Validators []upgradoorRange `json:"validators"`
	FromSlot   *uint64          `json:"fromSlot"`
	ToSlot     *uint64          `json:"toSlot"`
	Open       bool             `json:"open"`
	Work       string           `json:"work"`
	Failed     bool             `json:"failed"`
}

type upgradoorMaintenanceResponse struct {
	Windows []upgradoorWindow `json:"windows"`
}

func NewUpgradoorMaintenance(ctx context.Context) *UpgradoorMaintenance {
	return &UpgradoorMaintenance{ctx: ctx, stored: map[string]struct{}{}}
}

func (u *UpgradoorMaintenance) StartUpdater() {
	u.url = strings.TrimRight(utils.Config.Frontend.UpgradoorUrl, "/")
	if u.url == "" {
		return
	}

	u.refreshInterval = utils.Config.Frontend.UpgradoorRefreshInterval
	if u.refreshInterval <= 0 {
		u.refreshInterval = time.Minute
	}

	go u.runUpdaterLoop()
}

func (u *UpgradoorMaintenance) runUpdaterLoop() {
	defer utils.HandleSubroutinePanic("UpgradoorMaintenance.runUpdaterLoop", u.runUpdaterLoop)

	for {
		if err := u.refresh(); err != nil {
			logger_upgradoor.WithError(err).Warn("upgradoor maintenance refresh failed")
		}

		select {
		case <-u.ctx.Done():
			return
		case <-time.After(u.refreshInterval):
		}
	}
}

func (u *UpgradoorMaintenance) refresh() error {
	ctx, cancel := context.WithTimeout(u.ctx, 30*time.Second)
	defer cancel()

	url := fmt.Sprintf("%s/api/v1/public/maintenance?window=%d", u.url, int(upgradoorMaintenanceWindow.Seconds()))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %d", resp.StatusCode)
	}

	var body upgradoorMaintenanceResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, upgradoorMaxResponseBytes)).Decode(&body); err != nil {
		return fmt.Errorf("decode: %w", err)
	}

	u.apply(body.Windows)

	logger_upgradoor.Debugf("upgradoor maintenance refreshed: %d windows", len(body.Windows))

	return nil
}

func (u *UpgradoorMaintenance) apply(reported []upgradoorWindow) {
	finished := []upgradoorWindow{}
	pending := []upgradoorWindow{}
	stored := make(map[string]struct{}, len(reported))

	for i := range reported {
		w := reported[i]

		switch _, ok := u.stored[w.Lease]; {
		case w.FromSlot == nil:
		case ok:
			stored[w.Lease] = struct{}{}
		case w.Lease != "" && !w.Open && w.ToSlot != nil && len(w.Validators) > 0:
			finished = append(finished, w)
		default:
			pending = append(pending, w)
		}
	}

	if err := storeUpgradoorWindows(u.ctx, finished); err != nil {
		logger_upgradoor.WithError(err).Warn("storing upgradoor maintenance windows failed")

		pending = append(pending, finished...)
	} else {
		for i := range finished {
			stored[finished[i].Lease] = struct{}{}
		}
	}

	u.pendingMutex.Lock()
	u.pending = pending
	u.stored = stored
	u.refreshed = time.Now()
	u.pendingMutex.Unlock()
}

func storeUpgradoorWindows(ctx context.Context, windows []upgradoorWindow) error {
	if len(windows) == 0 {
		return nil
	}

	return db.RunDBTransaction(func(tx *sqlx.Tx) error {
		for i := range windows {
			w := &windows[i]

			for _, r := range w.Validators {
				err := db.InsertUpgradoorWindow(ctx, tx, &dbtypes.UpgradoorWindow{
					Lease:    w.Lease,
					ValStart: r.Start,
					ValEnd:   r.End,
					Host:     w.Host,
					FromSlot: *w.FromSlot,
					ToSlot:   *w.ToSlot,
					Work:     w.Work,
					Failed:   w.Failed,
				})
				if err != nil {
					return err
				}
			}
		}

		return nil
	})
}

func (u *UpgradoorMaintenance) Windows(ctx context.Context, minSlot uint64, maxSlot uint64, validator *uint64) *UpgradeWindows {
	if u.url == "" || minSlot > maxSlot {
		return nil
	}

	grace := uint64(0)
	if GlobalBeaconService != nil {
		if specs := GlobalBeaconService.GetChainState().GetSpecs(); specs != nil {
			grace = specs.SlotsPerEpoch
		}
	}

	windows := &UpgradeWindows{url: u.url}

	rows, err := db.GetUpgradoorWindows(ctx, minSlot-min(minSlot, grace), maxSlot, validator)
	if err != nil {
		logger_upgradoor.WithError(err).Warn("loading upgradoor maintenance windows failed")
	}

	for _, row := range rows {
		windows.spans = append(windows.spans, upgradeSpan{
			lease:    row.Lease,
			host:     row.Host,
			work:     row.Work,
			failed:   row.Failed,
			fromSlot: row.FromSlot,
			toSlot:   row.ToSlot + grace,
			valStart: row.ValStart,
			valEnd:   row.ValEnd,
		})
	}

	u.pendingMutex.RLock()
	defer u.pendingMutex.RUnlock()

	// An open window is only open-ended while upgradoor keeps confirming it.
	// Without recent refreshes it ends at the last slot upgradoor reported.
	stale := time.Since(u.refreshed) > upgradoorStaleRefreshes*u.refreshInterval

	for i := range u.pending {
		w := &u.pending[i]
		if *w.FromSlot > maxSlot {
			continue
		}

		span := upgradeSpan{lease: w.Lease, host: w.Host, work: w.Work, failed: w.Failed, open: w.Open && !stale, fromSlot: *w.FromSlot}

		if !span.open {
			if w.ToSlot == nil || *w.ToSlot+grace < minSlot {
				continue
			}

			span.toSlot = *w.ToSlot + grace
		}

		for _, r := range w.Validators {
			span.valStart, span.valEnd = r.Start, r.End
			windows.spans = append(windows.spans, span)
		}
	}

	return windows
}

func (w *UpgradeWindows) Marker(slot uint64, proposer uint64) (link string, title string, icon string) {
	if w == nil {
		return "", "", ""
	}

	for i := range w.spans {
		span := &w.spans[i]
		if slot < span.fromSlot || (!span.open && slot > span.toSlot) || proposer < span.valStart || proposer >= span.valEnd {
			continue
		}

		window := utils.UpgradeWindow{Lease: span.lease, Host: span.host, URL: w.url, Work: span.work, Failed: span.failed}

		return window.Marker()
	}

	return "", "", ""
}
