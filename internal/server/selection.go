package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/DemonGiggle/qwork/internal/config"
	"github.com/DemonGiggle/qwork/internal/llm"
	"github.com/DemonGiggle/qwork/internal/tools"
)

type modelChoice struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

type selection struct {
	modelChoice
	ThinkingLevel string `json:"thinking_level"`
}

type selectionState struct {
	ConfirmImages bool `json:"confirm_images"`
	selection
	Image   string        `json:"image_choice,omitempty"`
	Recents []modelChoice `json:"recents"`
}

type providerEntry struct {
	Type            string   `json:"type"`
	DisplayName     string   `json:"display_name,omitempty"`
	Name            string   `json:"name"`
	DefaultModel    string   `json:"default_model"`
	DefaultThinking string   `json:"default_thinking"`
	Levels          []string `json:"thinking_levels"`
	contextWindow   int
	client          llm.Provider
}

// A lookup is shared by all callers until it completes. Successful entries
// remain in this server instance, including an empty remote list.
type modelLookup struct {
	done   chan struct{}
	models []string
	err    error
}

// Catalog changes replace the entire slice. Existing turns keep their client.
type webSettings struct {
	catalogMu      sync.RWMutex
	config         config.Config
	providers      []providerEntry
	path           string
	mu             sync.RWMutex
	state          selectionState
	catalogs       map[string]*modelLookup
	contextWindows map[modelChoice]int
}

type unavailableProvider struct {
	name string
	err  error
}

func (p unavailableProvider) Name() string                                 { return p.name }
func (p unavailableProvider) ListModels(context.Context) ([]string, error) { return nil, p.err }
func (p unavailableProvider) Complete(context.Context, llm.Request, llm.StreamCallback) (llm.Response, error) {
	return llm.Response{}, p.err
}

func newWebSettings(cfg config.Config, path string) (*webSettings, error) {
	settings := &webSettings{config: cfg, path: path, catalogs: make(map[string]*modelLookup), contextWindows: make(map[modelChoice]int)}
	for _, p := range append([]config.Provider{cfg.Provider}, cfg.Providers...) {
		level := p.ThinkingLevel
		if p.Backend() != "chatgpt" {
			var err error
			level, err = llm.NormalizeThinkingLevel(level)
			if err != nil {
				return nil, err
			}
		}
		// Apply effort on each agent request. An empty selection must really
		// omit effort, even if the initial configured choice was nonempty.
		var client llm.Provider
		model := p.Model
		if p.KeyError != nil {
			client = unavailableProvider{p.Backend(), p.KeyError}
			if model == "" {
				model = backend(p.Backend()).Model
			}
		} else {
			var err error
			client, model, err = llm.NewProvider(p.Backend(), p.Model, p.APIKey, p.BaseURL)
			if err != nil {
				return nil, err
			}
		}
		name := p.ID()
		if settings.entry(name) != nil {
			return nil, fmt.Errorf("duplicate configured provider %q", name)
		}
		levels := backend(p.Backend()).Levels
		switch p.Backend() {
		case "ollama":
			if level == "minimal" {
				level = "low"
			}
			if level == "xhigh" {
				level = "high"
			}
		case "echo":
			level = ""
		default:
			if level == "off" {
				level = ""
			}
		}
		settings.providers = append(settings.providers, providerEntry{p.Backend(), p.DisplayName, name, model, level, levels, p.ContextWindow, client})
	}
	first := settings.providers[0]
	settings.state = selectionState{ConfirmImages: true, selection: selection{modelChoice{first.Name, first.DefaultModel}, first.DefaultThinking}, Recents: []modelChoice{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return settings, nil
	}
	if err != nil {
		return nil, err
	}
	saved := selectionState{ConfirmImages: true}
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, fmt.Errorf("read web selection %s: %w", path, err)
	}
	if settings.validateSettings(saved.selection) == nil {
		settings.state.selection = saved.selection
	}
	settings.state.Image = saved.Image
	settings.state.ConfirmImages = saved.ConfirmImages
	for _, item := range saved.Recents {
		entry := settings.entry(item.Provider)
		if entry != nil && strings.TrimSpace(item.Model) != "" && (entry.Type != "echo" || item.Model == entry.DefaultModel) && !slices.Contains(settings.state.Recents, item) {
			settings.state.Recents = append(settings.state.Recents, item)
			if len(settings.state.Recents) == 2 {
				break
			}
		}
	}
	return settings, nil
}

func (w *webSettings) entry(name string) *providerEntry {
	for i := range w.providers {
		if w.providers[i].Name == name {
			return &w.providers[i]
		}
	}
	return nil
}

func (w *webSettings) validateSettings(s selection) error {
	p := w.entry(s.Provider)
	if p == nil {
		return fmt.Errorf("unknown configured provider %q", s.Provider)
	}
	if strings.TrimSpace(s.Model) == "" || (p.Type == "echo" && s.Model != p.DefaultModel) {
		return fmt.Errorf("invalid model for %s", p.Name)
	}
	if !validLevel(backend(p.Type), s.ThinkingLevel) {
		return fmt.Errorf("unsupported thinking level %q for %s", s.ThinkingLevel, p.Name)
	}
	return nil
}

func (w *webSettings) lookupModels(p *providerEntry) *modelLookup {
	lister, remote := p.client.(llm.ModelLister)
	if !remote {
		return &modelLookup{models: []string{p.DefaultModel}}
	}
	w.mu.Lock()
	lookup := w.catalogs[p.Name]
	if lookup == nil {
		lookup = &modelLookup{done: make(chan struct{})}
		w.catalogs[p.Name] = lookup
		// A tab closing must not cancel a lookup shared with another tab.
		go w.fetchModels(p, lister, lookup)
	}
	w.mu.Unlock()
	return lookup
}

func (l *modelLookup) wait(ctx context.Context) ([]string, error) {
	if l.done == nil {
		return l.models, l.err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-l.done:
		return l.models, l.err
	}
}

func (w *webSettings) models(ctx context.Context, p *providerEntry) ([]string, error) {
	return w.lookupModels(p).wait(ctx)
}

func (w *webSettings) fetchModels(p *providerEntry, lister llm.ModelLister, lookup *modelLookup) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	ids, err := lister.ListModels(ctx)
	if err == nil {
		seen := map[string]bool{p.DefaultModel: true}
		lookup.models = []string{p.DefaultModel}
		for _, id := range ids {
			id = strings.TrimSpace(id)
			if id != "" && !seen[id] {
				seen[id] = true
				lookup.models = append(lookup.models, id)
			}
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	lookup.err = err
	if err != nil && w.catalogs[p.Name] == lookup {
		delete(w.catalogs, p.Name)
	}
	close(lookup.done)
}

func (s *Server) handleProviderModels(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	s.settings.catalogMu.RLock()
	p := s.settings.entry(r.PathValue("provider"))
	if p == nil {
		s.settings.catalogMu.RUnlock()
		writeErr(w, 404, fmt.Errorf("unknown configured provider"))
		return
	}
	lookup := s.settings.lookupModels(p)
	name := p.Name
	s.settings.catalogMu.RUnlock()
	models, err := lookup.wait(r.Context())
	if err != nil {
		if unavailable, ok := p.client.(unavailableProvider); ok {
			writeErr(w, 400, unavailable.err)
			return
		}
		if p.Type == "chatgpt" {
			if message := chatGPTCredentialError(err); message != nil {
				writeErr(w, 400, message)
				return
			}
		}
		writeErr(w, 502, fmt.Errorf("could not load models from %s", name))
		return
	}
	writeModels(w, r, p.client, models)
}

func (w *webSettings) snapshot() selectionState {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.state // recents are replaced, never modified in place
}

// Call after validating the provider, model, and effort.
func (w *webSettings) save(s selection, image *string, confirmImages *bool) (selectionState, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	next := w.state
	next.selection = s
	next.Recents = []modelChoice{s.modelChoice}
	if confirmImages != nil {
		next.ConfirmImages = *confirmImages
	}
	if image != nil {
		next.Image = *image
	}
	for _, old := range w.state.Recents {
		if old != s.modelChoice {
			next.Recents = append(next.Recents, old)
			break
		}
	}
	return w.persist(next)
}

func (w *webSettings) persist(next selectionState) (selectionState, error) {
	f, err := os.CreateTemp(filepath.Dir(w.path), "selection-*.tmp")
	if err != nil {
		return selectionState{}, err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(next)
	closeErr := f.Close()
	if err != nil {
		return selectionState{}, err
	}
	if closeErr != nil {
		return selectionState{}, closeErr
	}
	if err := os.Rename(f.Name(), w.path); err != nil {
		return selectionState{}, err
	}
	w.state = next
	return next, nil
}

// ActiveSelection reports the effective web settings, including a restored choice.
func (s *Server) ActiveSelection() (provider, model, thinking string) {
	choice := s.settings.snapshot()
	return choice.Provider, choice.Model, choice.ThinkingLevel
}

func (s *Server) handlePublicConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var state selectionState
	var providers []providerEntry
	switch r.Method {
	case http.MethodGet:
		s.settings.catalogMu.RLock()
		state = s.settings.snapshot()
		providers = s.settings.providers
		s.settings.catalogMu.RUnlock()
	case http.MethodPut:
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		var request struct {
			selection
			Image         *string `json:"image_choice"`
			ConfirmImages *bool   `json:"confirm_images"`
		}
		if err != nil || json.Unmarshal(data, &request) != nil {
			writeErr(w, 400, fmt.Errorf("expected a JSON selection"))
			return
		}
		if request.ConfirmImages != nil && !*request.ConfirmImages && !localApprovalRequest(r) {
			writeErr(w, http.StatusForbidden, fmt.Errorf("disabling image confirmation requires the local qwork UI"))
			return
		}
		choice := request.selection
		if v := request.Image; v != nil && *v != "" && *v != "off" && !slices.Contains(s.imageOptions(), *v) {
			writeErr(w, 400, fmt.Errorf("image model unavailable"))
			return
		}
		var checked *providerEntry
		for {
			s.settings.catalogMu.RLock()
			if err := s.settings.validateSettings(choice); err != nil {
				s.settings.catalogMu.RUnlock()
				writeErr(w, 400, err)
				return
			}
			p := s.settings.entry(choice.Provider)
			checkModel := choice.Model != p.DefaultModel && choice.modelChoice != s.settings.snapshot().modelChoice
			checkEffort := p.Type == "chatgpt" && choice.ThinkingLevel != ""
			if p != checked && (checkModel || checkEffort) {
				lookup := s.settings.lookupModels(p)
				name := p.Name
				s.settings.catalogMu.RUnlock()
				ids, err := lookup.wait(r.Context())
				if err != nil {
					writeErr(w, 502, fmt.Errorf("could not load models from %s", name))
					return
				}
				if checkEffort {
					l, ok := p.client.(effortCatalog)
					if !ok || !slices.Contains(l.ThinkingLevels()[choice.Model], choice.ThinkingLevel) {
						// A provider default or older tab can carry a stale effort.
						choice.ThinkingLevel = ""
					}
				}
				if checkModel && !slices.Contains(ids, choice.Model) {
					writeErr(w, 400, fmt.Errorf("unknown model %q for %s", choice.Model, name))
					return
				}
				checked = p
				continue
			}
			state, err = s.settings.save(choice, request.Image, request.ConfirmImages)
			providers = s.settings.providers
			s.settings.catalogMu.RUnlock()
			if err != nil {
				s.log.Storef("save web selection: %v", err)
				writeErr(w, 500, fmt.Errorf("could not save the web selection"))
				return
			}
			break
		}
		if request.ConfirmImages != nil && *request.ConfirmImages {
			s.mu.Lock()
			clear(s.imageGrants)
			s.mu.Unlock()
		}
	default:
		w.Header().Set("Allow", "GET, PUT")
		writeErr(w, 405, fmt.Errorf("method not allowed"))
		return
	}
	writeJSON(w, 200, struct {
		selectionState
		ImageOptions []string        `json:"image_options"`
		ImageDefault string          `json:"image_default"`
		ImageWarning string          `json:"image_warning,omitempty"`
		ImageActive  string          `json:"image_active"`
		Listen       string          `json:"listen"`
		MaxSteps     int             `json:"max_steps"`
		Providers    []providerEntry `json:"providers"`
	}{state, s.imageOptions(), s.tools.ImageModel(), s.imageWarning(), s.activeImage(state.Image), s.cfg.Server.Listen, s.cfg.Agent.MaxSteps, providers})
}

// Keep raw configuration values out of the public diagnostic.
func (s *Server) imageWarning() string {
	cfg := s.cfg.ImageGen
	if cfg.Provider == "" || s.tools.ImageModel() != "" {
		return ""
	}
	p, ok := cfg.Providers[cfg.Provider]
	switch {
	case !ok:
		return "The default image provider has no matching configuration block."
	case strings.TrimSpace(p.Model) == "":
		return "The default image provider needs a model."
	case strings.TrimSpace(p.Key) == "":
		return "The default image provider needs a key. Check api_key_path."
	default:
		return "Choose openai or gemini as the default image provider."
	}
}

// Offer configured models for supported providers. Credentials stay in the server.
func (s *Server) imageOptions() []string {
	options := []string{}
	cfg := s.cfg.ImageGen
	for name := range cfg.Providers {
		cfg.Provider = name
		var reg tools.Registry
		reg.ConfigureImages(cfg)
		if model := reg.ImageModel(); model != "" {
			options = append(options, model)
		}
	}
	slices.Sort(options)
	return options
}

func (s *Server) activeImage(choice string) string {
	if choice == "" {
		return s.tools.ImageModel()
	}
	if slices.Contains(s.imageOptions(), choice) {
		return choice
	}
	// A removed or changed provider must never redirect a paid call.
	return ""
}

func (s *Server) applyImageChoice(reg *tools.Registry, choice string) {
	cfg := s.cfg.ImageGen
	cfg.Provider, _, _ = strings.Cut(s.activeImage(choice), "/")
	reg.ConfigureImages(cfg)
}

func (w *webSettings) configuredContextWindow(name string) int {
	w.catalogMu.RLock()
	defer w.catalogMu.RUnlock()
	if p := w.entry(name); p != nil && p.contextWindow > 0 {
		return p.contextWindow
	}
	return 0
}

func (w *webSettings) capture() (selectionState, llm.Provider, []string) {
	w.catalogMu.RLock()
	defer w.catalogMu.RUnlock()
	choice := w.snapshot()
	return choice, w.entry(choice.Provider).client, w.config.ProviderSecrets()
}
