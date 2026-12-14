package brush

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"

	"github.com/sagan/ptool/client"
	"github.com/sagan/ptool/config"
	"github.com/sagan/ptool/site"
)

// The presence of the state file means brushing is stopped. Match both hash
// and addition time so a replacement torrent never inherits a resume action.
type ratioState struct {
	Paused map[string]int64 `json:"paused"`
}

func saveRatioState(path string, state ratioState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".ratio-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Called under the existing client lock, before strategy.Decide or any cleanup.
func checkAccountRatio(c client.Client, s site.Site, dir string, simulate bool) (bool, error) {
	cfg := s.GetSiteConfig()
	stop, resume := cfg.BrushStopRatio, cfg.BrushResumeRatio
	if stop == 0 && resume == 0 && !cfg.BrushPauseOnStop {
		return false, nil
	}
	if resume == 0 {
		resume = stop
	}
	if !(stop > 0 && resume > 0 && resume <= stop) || math.IsInf(stop, 0) {
		return true, errors.New("require 0 < brushResumeRatio <= brushStopRatio")
	}
	status, err := s.GetStatus()
	if err != nil {
		return true, fmt.Errorf("account ratio lookup: %w", err)
	}
	if status == nil || status.UserDownloaded <= 0 || status.UserUploaded < 0 {
		return true, errors.New("account ratio unavailable: invalid totals or zero download")
	}
	ratio := float64(status.UserUploaded) / float64(status.UserDownloaded)
	key := sha256.Sum256([]byte(c.GetName() + "\x00" + s.GetName() + "\x00" + status.UserName))
	path := filepath.Join(dir, fmt.Sprintf("brush-ratio-%x.json", key[:16]))
	state := ratioState{Paused: map[string]int64{}}
	data, err := os.ReadFile(path)
	stopped := err == nil
	if stopped {
		if json.Unmarshal(data, &state) != nil || state.Paused == nil {
			return true, errors.New("invalid brush ratio state")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return true, err
	}
	hold := ratio >= stop || (stopped && ratio >= resume)
	fmt.Printf("account site=%s ratio=%.6f stop=%g resumeBelow=%g stopped=%t dryRun=%t\n", s.GetName(), ratio, stop, resume, hold, simulate)
	if !hold && !stopped {
		return false, nil
	}

	var hashes []string
	pending := map[string]int64{}
	if (hold && cfg.BrushPauseOnStop) || (!hold && len(state.Paused) > 0) {
		ts, err := c.GetTorrents("", config.BRUSH_CAT, true)
		if err != nil {
			return true, err
		}
		for _, t := range ts {
			if t == nil || t.Category != config.BRUSH_CAT || t.GetSiteFromTag() != s.GetName() || t.InfoHash == "" || t.InfoHash == "all" {
				continue
			}
			if hold {
				if t.State != "downloading" && t.State != "seeding" {
					continue
				}
				pending[t.InfoHash] = t.Atime
			} else {
				at, ok := state.Paused[t.InfoHash]
				if !ok || at != t.Atime || (t.State != "completed" && t.State != "paused") {
					continue
				}
			}
			hashes = append(hashes, t.InfoHash)
		}
	}
	fmt.Printf("account managedActions=%d\n", len(hashes))
	if simulate {
		return hold || len(hashes) > 0, nil
	}
	if hold {
		if !stopped {
			if err := saveRatioState(path, state); err != nil {
				return true, err
			}
		}
		if len(hashes) > 0 {
			if err := c.PauseTorrents(hashes); err != nil {
				return true, err
			}
			for hash, added := range pending {
				state.Paused[hash] = added
			}
			if err := saveRatioState(path, state); err != nil {
				return true, fmt.Errorf("paused tasks, failed to record for resume: %w", err)
			}
		}
		return true, nil
	}
	if len(hashes) > 0 {
		if err := c.ResumeTorrents(hashes); err != nil {
			return true, err
		}
		c.PurgeCache()
	}
	if err := os.Remove(path); err != nil {
		return true, err
	}
	// Allow a full polling interval before running the normal cleanup strategy.
	return len(hashes) > 0, nil
}
