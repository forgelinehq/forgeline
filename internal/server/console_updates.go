package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/forgelinehq/forgeline/internal/store"
	"github.com/forgelinehq/forgeline/internal/update"
	"github.com/forgelinehq/forgeline/internal/version"
)

// A server that updates itself (design note 058): from GitHub's releases of this project, only when an administrator
// chose a channel, and by itself only if they also chose that. It waits until nothing is running, and keeps the old program
// so a version that cannot stay up is undone at the next start.

const (
	idUpdates         = "updates"
	updateCheckEvery  = 6 * time.Hour
	updateTickEvery   = 10 * time.Minute
	updateFirstTickIn = time.Minute
)

// UpdateSettings is the choice and what the last check found.
type UpdateSettings struct {
	Channel       string         `json:"channel"` // off, stable or edge
	Auto          bool           `json:"auto"`    // apply an update by itself, when idle
	LastCheck     time.Time      `json:"last_check,omitzero"`
	LatestVersion string         `json:"latest_version,omitempty"`
	LastError     string         `json:"last_error,omitempty"`
	Applied       *UpdateApplied `json:"applied,omitempty"`
	UpdatedBy     string         `json:"updated_by,omitempty"`
}

// UpdateApplied is the last update this server made to itself.
type UpdateApplied struct {
	From string    `json:"from"`
	To   string    `json:"to"`
	At   time.Time `json:"at"`
	By   string    `json:"by"`
}

func (s *Server) loadUpdates(ctx context.Context) UpdateSettings {
	var st UpdateSettings
	_ = s.docs.Get(ctx, kindSettings, idUpdates, &st)
	if st.Channel == "" {
		st.Channel = update.Off
	}
	return st
}

func (s *Server) currentVersion() string {
	if s.versionOverride != "" {
		return s.versionOverride
	}
	return version.Version
}

func (s *Server) updateClientOrDefault() *update.Client {
	if s.updateClient != nil {
		return s.updateClient
	}
	return update.NewClient()
}

func (s *Server) updateExePath() (string, error) {
	if s.updateExe != "" {
		return s.updateExe, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}

// updateSupported says whether this server can swap its own program, and if not, why.
func (s *Server) updateSupported() (bool, string) {
	switch {
	case runtime.GOOS == "windows":
		return false, "on Windows a server cannot replace its own program: update it by hand"
	case update.InContainer() && s.updateExe == "":
		return false, "this server runs in a container: update by pulling a new image, or download the new program"
	}
	if _, err := update.Newer(s.currentVersion(), "v999.0.0"); err != nil {
		return false, err.Error()
	}
	exe, err := s.updateExePath()
	if err != nil {
		return false, "cannot tell where the program is: " + err.Error()
	}
	if err := update.Writable(exe); err != nil {
		return false, err.Error()
	}
	return true, ""
}

// updateBusy counts what an update would interrupt: runs that are queued or running, and assistant runs that are working.
func (s *Server) updateBusy(ctx context.Context) int {
	n := s.feeds.runningCount()
	if runs, err := s.cfg.Store.ListRuns(ctx, store.ListOptions{Limit: 500}); err == nil {
		for _, r := range runs {
			if r.Status == store.RunRunning || r.Status == store.RunQueued {
				n++
			}
		}
	}
	return n
}

// UpdateViewJSON is what the Updates page shows.
type UpdateViewJSON struct {
	UpdateSettings
	Current        string          `json:"current"`
	Supported      bool            `json:"supported"`
	Why            string          `json:"why,omitempty"`
	Available      bool            `json:"available"`
	Busy           int             `json:"busy"`
	Verifying      *update.Pending `json:"verifying,omitempty"`
	BadVersions    []string        `json:"bad_versions,omitempty"`
	RestartPending bool            `json:"restart_pending"`
}

func (s *Server) updateView(ctx context.Context) UpdateViewJSON {
	st := s.loadUpdates(ctx)
	v := UpdateViewJSON{UpdateSettings: st, Current: s.currentVersion(), Busy: s.updateBusy(ctx), BadVersions: update.BadVersions(s.cfg.DataDir)}
	v.Supported, v.Why = s.updateSupported()
	if st.LatestVersion != "" {
		newer, err := update.Newer(v.Current, st.LatestVersion)
		v.Available = err == nil && newer && !contains(v.BadVersions, st.LatestVersion)
	}
	if p, ok := update.LoadPending(s.cfg.DataDir); ok {
		v.Verifying = &p
	}
	select {
	case <-s.restartC():
		v.RestartPending = true
	default:
	}
	return v
}

// restartC is closed when the server should stop and start again, to run the program that was swapped in.
func (s *Server) restartC() chan struct{} {
	s.restartOnce.Do(func() { s.restart = make(chan struct{}) })
	return s.restart
}

// RestartRequested is closed when the server has swapped in a new program and wants to be started again.
func (s *Server) RestartRequested() <-chan struct{} { return s.restartC() }

func (s *Server) requestRestart() {
	c := s.restartC()
	select {
	case <-c:
	default:
		close(c)
	}
}

// checkForUpdate asks GitHub what the chosen channel offers, and keeps the answer.
func (s *Server) checkForUpdate(ctx context.Context) (UpdateSettings, error) {
	st := s.loadUpdates(ctx)
	if st.Channel == update.Off {
		return st, errors.New("choose a channel first: stable or edge")
	}
	rel, err := s.updateClientOrDefault().Latest(ctx, st.Channel)
	st.LastCheck = time.Now().UTC()
	if err != nil {
		st.LastError = err.Error()
	} else {
		st.LastError, st.LatestVersion = "", rel.Version
	}
	if perr := s.docs.Put(ctx, kindSettings, idUpdates, st); perr != nil {
		return st, perr
	}
	return st, err
}

var errUpdateBusy = errors.New("something is running")

// applyUpdate downloads, checks and swaps in the newest version of the channel, and asks to be restarted.
func (s *Server) applyUpdate(ctx context.Context, by string, force bool) (UpdateApplied, error) {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	if ok, why := s.updateSupported(); !ok {
		return UpdateApplied{}, errors.New(why)
	}
	select {
	case <-s.restartC():
		return UpdateApplied{}, errors.New("an update has already been applied; the server is about to restart")
	default:
	}
	st := s.loadUpdates(ctx)
	if st.Channel == update.Off {
		return UpdateApplied{}, errors.New("choose a channel first: stable or edge")
	}
	if n := s.updateBusy(ctx); n > 0 && !force {
		return UpdateApplied{}, fmt.Errorf("%w: %d run(s) are working, and a restart would stop them", errUpdateBusy, n)
	}
	c := s.updateClientOrDefault()
	rel, err := c.Latest(ctx, st.Channel)
	if err != nil {
		return UpdateApplied{}, err
	}
	cur := s.currentVersion()
	if newer, err := update.Newer(cur, rel.Version); err != nil || !newer {
		return UpdateApplied{}, fmt.Errorf("%s is already the newest on the %s channel", cur, st.Channel)
	}
	if contains(update.BadVersions(s.cfg.DataDir), rel.Version) {
		return UpdateApplied{}, fmt.Errorf("%s was tried before and could not stay up, so it is not tried again", rel.Version)
	}
	exe, err := s.updateExePath()
	if err != nil {
		return UpdateApplied{}, err
	}
	file, err := c.Fetch(ctx, rel, runtime.GOOS, runtime.GOARCH, filepath.Dir(exe))
	if err != nil {
		return UpdateApplied{}, err
	}
	// Written before the swap, so that a start after a bad swap knows what to undo.
	if err := update.WritePending(s.cfg.DataDir, update.Pending{From: cur, To: rel.Version, Previous: exe + ".previous", At: time.Now().UTC()}); err != nil {
		os.Remove(file)
		return UpdateApplied{}, fmt.Errorf("recording the update: %w", err)
	}
	if _, err := update.Swap(exe, file); err != nil {
		update.ClearPending(s.cfg.DataDir)
		os.Remove(file)
		return UpdateApplied{}, err
	}
	done := UpdateApplied{From: cur, To: rel.Version, At: time.Now().UTC(), By: by}
	st.Applied, st.LatestVersion = &done, rel.Version
	_ = s.docs.Put(ctx, kindSettings, idUpdates, st)
	s.requestRestart()
	return done, nil
}

// startUpdater checks the chosen channel now and then, and applies an update by itself when that was chosen and nothing is
// running.
func (s *Server) startUpdater(ctx context.Context) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		t := time.NewTimer(s.updateFirst())
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			s.updaterTick(ctx)
			t.Reset(updateTickEvery)
		}
	}()
}

func (s *Server) updateFirst() time.Duration {
	if s.updateFirstIn > 0 {
		return s.updateFirstIn
	}
	return updateFirstTickIn
}

// updaterTick is one look: it is separate so a test can run it.
func (s *Server) updaterTick(ctx context.Context) {
	st := s.loadUpdates(ctx)
	if st.Channel == update.Off {
		return
	}
	if time.Since(st.LastCheck) >= updateCheckEvery || st.LastCheck.IsZero() {
		if _, err := s.checkForUpdate(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("checking for an update", "err", err)
			return
		}
		st = s.loadUpdates(ctx)
	}
	if !st.Auto || st.LatestVersion == "" {
		return
	}
	if newer, err := update.Newer(s.currentVersion(), st.LatestVersion); err != nil || !newer {
		return
	}
	done, err := s.applyUpdate(ctx, "automatic update", false)
	switch {
	case errors.Is(err, errUpdateBusy):
		s.log.Info("an update is waiting for the server to be idle", "to", st.LatestVersion)
	case err != nil:
		s.log.Warn("applying an update", "err", err)
		st.LastError = err.Error()
		_ = s.docs.Put(ctx, kindSettings, idUpdates, st)
	default:
		_ = s.audit(ctx, Principal{Name: "automatic update", Role: "admin"}, "", "update.apply", "server", fmt.Sprintf("%s to %s, by itself", done.From, done.To), true)
		s.log.Info("updated by itself; restarting", "from", done.From, "to", done.To)
	}
}

func (s *Server) handleGetUpdates(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.updateView(r.Context()))
}

func (s *Server) handlePutUpdates(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Channel string `json:"channel"`
		Auto    bool   `json:"auto"`
	}
	if !readJSON(w, r, &q) {
		return
	}
	if q.Channel != update.Off && q.Channel != update.Stable && q.Channel != update.Edge {
		writeError(w, http.StatusBadRequest, "channel: off, stable or edge")
		return
	}
	if q.Channel != update.Off {
		if ok, why := s.updateSupported(); !ok && q.Auto {
			writeError(w, http.StatusBadRequest, "this server cannot update itself: "+why)
			return
		}
	}
	ctx := r.Context()
	st := s.loadUpdates(ctx)
	changed := st.Channel != q.Channel
	st.Channel, st.Auto, st.UpdatedBy = q.Channel, q.Auto && q.Channel != update.Off, principalFrom(ctx).Name
	if changed {
		st.LatestVersion, st.LastError, st.LastCheck = "", "", time.Time{} // another channel offers other versions
	}
	if err := s.docs.Put(ctx, kindSettings, idUpdates, st); err != nil {
		s.internalError(w, "saving the update setting", err)
		return
	}
	s.auditReq(r, "settings.updates", "server", fmt.Sprintf("channel %s, automatic: %v", st.Channel, st.Auto), true)
	writeJSON(w, http.StatusOK, s.updateView(ctx))
}

func (s *Server) handleCheckUpdates(w http.ResponseWriter, r *http.Request) {
	if _, err := s.checkForUpdate(r.Context()); err != nil {
		if s.loadUpdates(r.Context()).Channel == update.Off {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.auditReq(r, "update.check", "server", s.loadUpdates(r.Context()).LatestVersion, true)
	writeJSON(w, http.StatusOK, s.updateView(r.Context()))
}

func (s *Server) handleApplyUpdate(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Force bool `json:"force"`
	}
	if !readJSON(w, r, &q) {
		return
	}
	done, err := s.applyUpdate(r.Context(), principalFrom(r.Context()).Name, q.Force)
	switch {
	case errors.Is(err, errUpdateBusy):
		writeError(w, http.StatusConflict, err.Error())
		return
	case err != nil:
		s.auditReq(r, "update.apply", "server", "refused: "+err.Error(), false)
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.auditReq(r, "update.apply", "server", fmt.Sprintf("%s to %s", done.From, done.To), true)
	writeJSON(w, http.StatusAccepted, map[string]any{"from": done.From, "to": done.To, "restarting": true})
}
