package server

import (
	"context"
	"fmt"
	"net/http"
	"os/exec"
	"regexp"

	"github.com/forgelinehq/forgeline/internal/authn"
)

// The harness and model of a chat (design note 070). The administrator's setting is the default; under the message box a
// person picks another harness that is set up here, and a model for it. The choice travels with that one message: agents,
// workflows and schedules keep using the setting.

const (
	harnessForgeline = "forgeline" // Forgeline's own loop, on an API key, a provider or a Claude Code token
	harnessClaude    = "claude"    // Claude Code
)

type chatChoiceKey struct{}

// chatModelRE is the shape of a model name typed by a person for a program that knows its own list.
var chatModelRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,79}$`)

type harnessModel struct {
	ID    string `json:"id"` // "" is the harness's own default
	Label string `json:"label"`
}

type chatHarness struct {
	ID     string         `json:"id"`
	Label  string         `json:"label"`
	Note   string         `json:"note"`
	Models []harnessModel `json:"models"`
	// CustomModel says a model name may be typed in: the program has its own list, which Forgeline cannot read.
	CustomModel bool `json:"custom_model,omitempty"`
	// settings is what the chat runs with for a model of this harness.
	settings func(model string) assistantSettings `json:"-"`
}

// harnessOf names the harness a setting runs.
func harnessOf(st assistantSettings) string {
	switch st.Backend {
	case assistEngine:
		return harnessClaude
	case assistCopilot:
		return "copilot"
	case assistACP:
		return st.Harness
	}
	return harnessForgeline
}

var onPath = func(name string) bool { _, err := exec.LookPath(name); return err == nil } // a variable so a test decides

// chatHarnesses lists what this person can chat with now: the administrator's choice, and any other harness that is set
// up. A program that would run on the server itself, with the server user's login, is offered to administrators only,
// unless the administrator chose it for everyone.
func (s *Server) chatHarnesses(ctx context.Context) []chatHarness {
	cfg := s.configuredAssistant(ctx)
	if cfg.Backend == assistOff {
		return nil
	}
	def, inBox, admin := harnessOf(cfg), s.engineInContainer(ctx), principalFrom(ctx).Role.AtLeast(authn.Admin)
	has := func(name string) bool { _, ok := s.internalSecretValue(ctx, name); return ok }
	hasKey, hasToken := has(assistantKeyName), has(claudeTokenName)
	// base is a setting of another harness that keeps what belongs to the installation.
	base := func(backend, model string) assistantSettings {
		return assistantSettings{Backend: backend, Model: model, APIBase: cfg.APIBase}
	}
	var claudeModels []harnessModel
	for _, m := range providerCatalog["anthropic"].Models {
		claudeModels = append(claudeModels, harnessModel{m.ID, m.Label})
	}

	var out []chatHarness

	// Forgeline's own loop.
	var own []harnessModel
	if def == harnessForgeline {
		label := "Default"
		if cfg.Model != "" {
			label = "Default (" + cfg.Model + ")"
		}
		own = append(own, harnessModel{"", label})
	}
	providers, _ := s.listProviders(ctx)
	for _, p := range providers {
		for _, m := range p.Models {
			if m.On && s.checkModelRef(ctx, p.ID+"/"+m.ID) == "" {
				own = append(own, harnessModel{p.ID + "/" + m.ID, p.ID + " · " + firstNonEmpty(m.Label, m.ID)})
			}
		}
	}
	if hasKey || hasToken {
		own = append(own, claudeModels...)
	}
	if len(own) > 0 {
		out = append(out, chatHarness{ID: harnessForgeline, Label: "Forgeline", Note: "Forgeline's own loop, with its tools and views.", Models: own,
			settings: func(model string) assistantSettings {
				if model == "" && def == harnessForgeline {
					return cfg
				}
				if model == "" {
					model = own[0].ID
				}
				if _, _, ref := splitModelRef(model); ref {
					return base(assistProvider, model)
				}
				if hasKey {
					return base(assistAPI, model)
				}
				return base(assistToken, model)
			}})
	}

	// Claude Code.
	if def == harnessClaude || (inBox && hasToken) || (!inBox && admin && onPath("claude")) {
		out = append(out, chatHarness{ID: harnessClaude, Label: "Claude Code", Note: "Claude Code does the work; Forgeline is its tools and permission prompt.",
			Models: append([]harnessModel{{"", "Claude Code's default"}}, claudeModels...),
			settings: func(model string) assistantSettings {
				if model == "" && def == harnessClaude {
					return cfg
				}
				return base(assistEngine, model)
			}})
	}

	// Copilot, Codex, Antigravity: programs that speak the Agent Client Protocol.
	acp := func(id, label, note, token string, hostToo, custom bool) {
		if def != id && !(inBox && has(token)) && !(hostToo && !inBox && admin && onPath(id)) {
			return
		}
		out = append(out, chatHarness{ID: id, Label: label, Note: note, Models: []harnessModel{{"", label + "'s default"}}, CustomModel: custom,
			settings: func(model string) assistantSettings {
				st := cfg
				if def != id {
					st = base(assistACP, "")
					st.Harness = id
					if id == "copilot" && !inBox {
						st = base(assistCopilot, "")
					}
				}
				if model != "" {
					st.Model, st.agentModel = model, model
				}
				return st
			}})
	}
	acp("copilot", "Copilot", "GitHub Copilot CLI as the agent.", "COPILOT_GITHUB_TOKEN", true, true)
	acp("codex", "Codex", "OpenAI Codex as the agent, in the sandbox.", "CODEX_API_KEY", false, false)
	acp("antigravity", "Antigravity", "Google Antigravity as the agent, in the sandbox.", geminiKeyName, false, false)
	if def == "custom" {
		out = append(out, chatHarness{ID: "custom", Label: "Custom agent", Note: "The command the administrator set.",
			Models: []harnessModel{{"", "Its default"}}, settings: func(string) assistantSettings { return cfg }})
	}
	return out
}

// chooseHarness checks the harness and model a chat message asked for and returns the context that carries them. Nothing
// asked leaves the context as it is.
func (s *Server) chooseHarness(ctx context.Context, harness, model string) (context.Context, error) {
	if harness == "" && model == "" {
		return ctx, nil
	}
	list := s.chatHarnesses(ctx)
	if harness == "" {
		harness = harnessOf(s.configuredAssistant(ctx))
	}
	for _, h := range list {
		if h.ID != harness {
			continue
		}
		known := model == "" || (h.CustomModel && chatModelRE.MatchString(model))
		for _, m := range h.Models {
			known = known || m.ID == model
		}
		if !known {
			return ctx, fmt.Errorf("model: %q is not one %s offers here", truncate(model, 80), h.Label)
		}
		return context.WithValue(ctx, chatChoiceKey{}, h.settings(model)), nil
	}
	return ctx, fmt.Errorf("harness: %q is not set up here", truncate(harness, 40))
}

func (s *Server) handleListHarnesses(w http.ResponseWriter, r *http.Request) {
	list := s.chatHarnesses(r.Context())
	if list == nil {
		list = []chatHarness{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"default": harnessOf(s.configuredAssistant(r.Context())), "harnesses": list})
}

// noteHarness remembers which harness a conversation last ran on. A program that keeps its own session has not seen the
// turns another one answered, so after a switch its old session is dropped and it is given the conversation again.
func (s *Server) noteHarness(ctx context.Context, conv, harness string) {
	if conv == "" || !conversationIDRE.MatchString(conv) {
		return
	}
	id := "chat-harness-" + conv
	var was struct{ Harness string }
	_ = s.docs.Get(ctx, kindSettings, id, &was)
	if was.Harness == harness {
		return
	}
	if was.Harness != "" {
		_ = s.docs.Delete(ctx, kindSettings, "engine-session-"+conv)
		for _, h := range []string{"copilot", "codex", "antigravity", "custom"} {
			_ = s.docs.Delete(ctx, kindSettings, "engine-session-acp-"+h+"-"+conv)
		}
	}
	was.Harness = harness
	_ = s.docs.Put(ctx, kindSettings, id, was)
}
