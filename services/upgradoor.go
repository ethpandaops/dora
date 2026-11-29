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

	"github.com/ethpandaops/dora/utils"
	"github.com/sirupsen/logrus"
)

var logger_upgradoor = logrus.StandardLogger().WithField("module", "upgradoor_maintenance")

const (
	upgradoorMaintenanceWindow = 14 * 24 * time.Hour
	upgradoorMaxResponseBytes  = 8 << 20
)

type UpgradoorMaintenance struct {
	ctx             context.Context
	url             string
	refreshInterval time.Duration

	windowsMutex sync.RWMutex
	windows      []upgradoorWindow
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
	return &UpgradoorMaintenance{ctx: ctx}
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

	utils.UpgradeWindowLookup = u.Lookup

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

	u.windowsMutex.Lock()
	u.windows = body.Windows
	u.windowsMutex.Unlock()

	logger_upgradoor.Debugf("upgradoor maintenance refreshed: %d windows", len(body.Windows))

	return nil
}

func (u *UpgradoorMaintenance) Lookup(slot uint64, proposer uint64) *utils.UpgradeWindow {
	grace := uint64(0)
	if GlobalBeaconService != nil {
		if specs := GlobalBeaconService.GetChainState().GetSpecs(); specs != nil {
			grace = specs.SlotsPerEpoch
		}
	}

	u.windowsMutex.RLock()
	defer u.windowsMutex.RUnlock()

	for i := range u.windows {
		w := &u.windows[i]
		if w.FromSlot == nil || slot < *w.FromSlot {
			continue
		}

		if !w.Open && (w.ToSlot == nil || slot > *w.ToSlot+grace) {
			continue
		}

		for _, r := range w.Validators {
			if proposer >= r.Start && proposer < r.End {
				return &utils.UpgradeWindow{Lease: w.Lease, Host: w.Host, URL: u.url, Work: w.Work, Open: w.Open, Failed: w.Failed}
			}
		}
	}

	return nil
}
