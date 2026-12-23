package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/forgelinehq/forgeline/internal/executor"
	"github.com/forgelinehq/forgeline/internal/pipeline"
	"github.com/forgelinehq/forgeline/internal/store"
)

// Linux capabilities of step containers (design note 005, T2). Every step container drops all of them. The administrator
// chooses what every step gets back: "relaxed" (the default while the effect on real pipelines is measured) or "strict"
// (nothing). A step can list more in permissions.capabilities, and each such grant is in the audit log.

const idStepCaps = "step-capabilities"

// StepCapsSettings is the administrator's choice of what every step container gets.
type StepCapsSettings struct {
	Mode string `json:"mode"` // relaxed (default) or strict
	// The default limits of a step (T11). Nil is never chosen, so executor.DefaultLimits; zero is no limit.
	MemoryMB  *int      `json:"memory_mb"`
	CPUs      *int      `json:"cpus"`
	PIDs      *int      `json:"pids"`
	UpdatedBy string    `json:"updated_by,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
}

func (s *Server) loadStepCaps(ctx context.Context) StepCapsSettings {
	var st StepCapsSettings
	_ = s.docs.Get(ctx, kindSettings, idStepCaps, &st)
	if st.Mode != executor.CapsStrict {
		st.Mode = executor.CapsRelaxed
	}
	or := func(v **int, d int) {
		if *v == nil {
			*v = &d
		}
	}
	or(&st.MemoryMB, executor.DefaultLimits.MemoryMB)
	or(&st.CPUs, executor.DefaultLimits.CPUs)
	or(&st.PIDs, executor.DefaultLimits.PIDs)
	return st
}

// limits is the settings as the scheduler takes them. Only for settings from loadStepCaps, which fills every field.
func (st StepCapsSettings) limits() executor.Limits {
	return executor.Limits{MemoryMB: *st.MemoryMB, CPUs: *st.CPUs, PIDs: *st.PIDs}
}

type stepCapsJSON struct {
	StepCapsSettings
	Baseline  []string `json:"baseline"`  // what every step gets in the current mode
	Dropped   []string `json:"dropped"`   // what relaxed mode still drops
	Grantable []string `json:"grantable"` // what a step may list
}

func stepCapsView(st StepCapsSettings) stepCapsJSON {
	v := stepCapsJSON{StepCapsSettings: st, Baseline: []string{}, Grantable: append([]string(nil), pipeline.GrantableCapabilities...)}
	if st.Mode == executor.CapsRelaxed {
		v.Baseline = append(v.Baseline, executor.RelaxedCapabilities...)
	}
	for _, c := range pipeline.GrantableCapabilities {
		if !contains(executor.RelaxedCapabilities, c) {
			v.Dropped = append(v.Dropped, c)
		}
	}
	return v
}

func (s *Server) handleGetStepCaps(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, stepCapsView(s.loadStepCaps(r.Context())))
}

func (s *Server) handlePutStepCaps(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Mode     *string `json:"mode"`
		MemoryMB *int    `json:"memory_mb"`
		CPUs     *int    `json:"cpus"`
		PIDs     *int    `json:"pids"`
	}
	if !readJSON(w, r, &q) {
		return
	}
	if q.Mode == nil && q.MemoryMB == nil && q.CPUs == nil && q.PIDs == nil {
		writeError(w, http.StatusBadRequest, "set mode, memory_mb, cpus or pids")
		return
	}
	if q.Mode != nil && *q.Mode != executor.CapsRelaxed && *q.Mode != executor.CapsStrict {
		writeError(w, http.StatusBadRequest, "mode: relaxed or strict")
		return
	}
	cur := s.loadStepCaps(r.Context())
	var changes []string
	for _, f := range []struct {
		name     string
		want     *int
		to       *int
		min, max int
	}{
		{"memory_mb", q.MemoryMB, cur.MemoryMB, pipeline.MinMemoryMB, 1 << 30},
		{"cpus", q.CPUs, cur.CPUs, 1, 1024},
		{"pids", q.PIDs, cur.PIDs, 16, 4194304},
	} {
		if f.want == nil {
			continue
		}
		if *f.want != 0 && (*f.want < f.min || *f.want > f.max) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("%s: 0 for no limit, or %d to %d", f.name, f.min, f.max))
			return
		}
		if *f.to != *f.want {
			changes = append(changes, fmt.Sprintf("%s %d to %d", f.name, *f.to, *f.want))
		}
		*f.to = *f.want
	}
	if q.Mode != nil {
		if cur.Mode != *q.Mode {
			changes = append(changes, fmt.Sprintf("%s to %s", cur.Mode, *q.Mode))
		}
		cur.Mode = *q.Mode
	}
	p := principalFrom(r.Context())
	cur.UpdatedBy, cur.UpdatedAt = p.Name, time.Now().UTC()
	if err := s.docs.Put(r.Context(), kindSettings, idStepCaps, cur); err != nil {
		s.internalError(w, "saving the step container limits", err)
		return
	}
	s.auditReq(r, "settings.step_capabilities", "settings/step-capabilities", strings.Join(changes, ", "), true)
	writeJSON(w, http.StatusOK, stepCapsView(cur))
}

// auditLimitsRaised records that a step got more than the default limits.
func (s *Server) auditLimitsRaised(ctx context.Context, run store.Run, stepID string, got executor.Limits) {
	_ = s.audit(ctx, runActor(run), "", "run.limits.raised", "run/"+run.ID+"/"+stepID,
		fmt.Sprintf("memory %dm, cpus %d, pids %d (0 is no limit); run started by %s (%s)", got.MemoryMB, got.CPUs, got.PIDs, run.Trigger, trustOf(run)), true)
}

// auditCapabilityGrant records that a step asked for capabilities its mode did not give.
func (s *Server) auditCapabilityGrant(ctx context.Context, run store.Run, stepID string, names []string, mode string) {
	_ = s.audit(ctx, runActor(run), "", "run.capability.grant", "run/"+run.ID+"/"+stepID,
		fmt.Sprintf("capabilities %s on top of the %s baseline; run started by %s (%s)", strings.Join(names, ", "), mode, run.Trigger, trustOf(run)), true)
}
