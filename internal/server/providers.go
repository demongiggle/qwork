package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/DemonGiggle/qwork/internal/config"
	"github.com/DemonGiggle/qwork/internal/llm"
	"github.com/DemonGiggle/qwork/internal/secretstore"
)

type providerType struct {
	Type     string   `json:"type"`
	Label    string   `json:"label"`
	URL      string   `json:"base_url"`
	Model    string   `json:"model"`
	Required bool     `json:"key_required"`
	Levels   []string `json:"thinking_levels"`
}

var cloudLevels = []string{"", "minimal", "low", "medium", "high", "xhigh"}
var providerTypes = []providerType{
	{"ollama", "Ollama", llm.DefaultOllamaBaseURL, llm.DefaultOllamaModel, false, []string{"", "off", "low", "medium", "high"}},
	{"opencode-go", "OpenCode Go", llm.DefaultOpenCodeGoBaseURL, llm.DefaultOpenCodeGoModel, true, cloudLevels},
	{"chatgpt", "ChatGPT", "", llm.DefaultChatGPTModel, false, []string{""}},
	{"openai", "OpenAI", llm.DefaultOpenAIBaseURL, llm.DefaultOpenAIModel, true, cloudLevels},
	{"echo", "Echo", "", "echo", false, []string{""}},
}

func backend(kind string) *providerType {
	for i := range providerTypes {
		if providerTypes[i].Type == kind {
			return &providerTypes[i]
		}
	}
	return nil
}

type effortCatalog interface {
	ThinkingLevels() map[string][]string
}

func validLevel(kind *providerType, level string) bool {
	if kind.Type == "chatgpt" {
		return level == "" || config.ValidID(level)
	}
	return slices.Contains(kind.Levels, level)
}

// Keep the original array format for callers that only need IDs.
func writeModels(w http.ResponseWriter, r *http.Request, client llm.Provider, ids []string) {
	if r.URL.Query().Get("details") == "1" {
		var levels map[string][]string
		if l, ok := client.(effortCatalog); ok {
			levels = l.ThinkingLevels()
		}
		writeJSON(w, 200, map[string]any{"models": ids, "efforts": levels})
		return
	}
	writeJSON(w, 200, ids)
}

type providerForm struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Type       string `json:"type"`
	URL        string `json:"base_url"`
	Model      string `json:"model"`
	Level      string `json:"thinking_level"`
	Auth       string `json:"auth"`
	Credential string `json:"credential,omitempty"`
}

func publicForm(p config.Provider) providerForm {
	auth := "default"
	switch {
	case p.Backend() == "chatgpt":
		auth = "chatgpt"
	case p.APIKeyRef != "":
		auth = "store"
	case p.APIKeyPath != "":
		auth = "file"
	case p.NoAuth || p.Backend() == "echo":
		auth = "none"
	}
	// Older manually configured URLs may contain inline credentials.
	if u, err := url.Parse(p.BaseURL); err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		p.BaseURL = ""
	}
	return providerForm{ID: p.ID(), Name: p.DisplayName, Type: p.Backend(), URL: p.BaseURL, Model: p.Model, Level: p.ThinkingLevel, Auth: auth}
}

func (f providerForm) provider(old *config.Provider) (config.Provider, error) {
	p := config.Provider{Name: f.ID, Type: f.Type, DisplayName: strings.TrimSpace(f.Name), BaseURL: strings.TrimSpace(f.URL), Model: strings.TrimSpace(f.Model), ThinkingLevel: f.Level}
	if old != nil {
		p.ContextWindow = old.ContextWindow
	}
	kind := backend(f.Type)
	if !config.ValidID(f.ID) || kind == nil || !validLevel(kind, f.Level) {
		return p, errors.New("check ID, provider type and thinking level")
	}
	if reserved := backend(f.ID); reserved != nil && reserved != kind {
		return p, errors.New("this ID belongs to another backend")
	}
	if p.BaseURL != "" {
		u, err := url.Parse(p.BaseURL)
		if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http") {
			return p, errors.New("enter an HTTP or HTTPS base URL without credentials, query or fragment")
		}
	}
	if f.Auth == "key" || f.Auth == "env" || f.Auth != "file" && f.Auth != "store" && f.Credential != "" {
		return p, errors.New("choose the OS credential store or an API key file")
	}
	if f.Type == "chatgpt" {
		if p.BaseURL != "" || f.Credential != "" || (f.Auth != "default" && f.Auth != "chatgpt" && f.Auth != "keep") {
			return p, errors.New("use Sign in with ChatGPT without a custom endpoint or key")
		}
		return p, nil
	}
	if f.Type == "echo" {
		if f.Credential != "" || f.Auth == "store" {
			return p, errors.New("echo does not use credentials")
		}
		p.BaseURL = ""
		return p, nil
	}
	value := strings.TrimSpace(f.Credential)
	switch f.Auth {
	case "default":
		// No credential fields: resolveProviderKey falls back to the
		// backend's ambient environment (e.g. OPENAI_API_KEY).
	case "keep":
		if old == nil || old.Backend() != f.Type || old.BaseURL != p.BaseURL {
			return p, errors.New("choose authentication again for the new endpoint")
		}
		p.APIKeyPath, p.NoAuth, p.APIKeyRef = old.APIKeyPath, old.NoAuth, old.APIKeyRef
	case "store":
		if value == "" || value == "-" || strings.ContainsAny(f.Credential, "\r\n\x00") {
			return p, errors.New("enter a single-line API key")
		}
		p.APIKey = value
	case "none":
		if kind.Required {
			return p, errors.New("this provider requires an API key")
		}
		p.NoAuth = true
	case "file":
		if value == "" || strings.ContainsAny(f.Credential, "\r\n\x00") || value == "-" {
			return p, errors.New("enter an API key file path")
		}
		p.APIKeyPath = value
	default:
		return p, errors.New("choose an authentication method")
	}
	return p, nil
}

// Browser GETs may omit Origin. Require a custom header and the same
// loopback host/peer checks as approvals. Writes always need a real Origin.
func managementRequest(r *http.Request) bool {
	if r.Method == "GET" && r.Header.Get("Origin") == "" {
		r = r.Clone(r.Context())
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		r.Header.Set("Origin", scheme+"://"+r.Host)
	}
	return localApprovalRequest(r)
}

func (s *Server) manageProviders(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !managementRequest(r) {
		writeErr(w, 403, errors.New("open QWork on localhost to manage providers"))
		return
	}
	if r.URL.Path == "/api/provider-types" {
		writeJSON(w, 200, providerTypes)
		return
	}
	var f providerForm
	if r.Method == "PUT" || r.Method == "POST" {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&f) != nil || dec.Decode(new(any)) != io.EOF {
			writeErr(w, 400, errors.New("expected provider settings"))
			return
		}
	}
	settings := s.settings
	test := r.URL.Path == "/api/providers/test"
	if test || r.Method == "GET" {
		settings.catalogMu.RLock()
	} else {
		settings.catalogMu.Lock()
		defer settings.catalogMu.Unlock()
	}
	cfg := settings.config
	raw := cfg.RawProviders()
	id := r.PathValue("id")
	if test {
		id = f.ID
	}
	var old *config.Provider
	var forms []providerForm
	for i, p := range raw {
		if p.ID() == id {
			old = &raw[i]
		}
		form := publicForm(p)
		if e := settings.entry(p.ID()); e != nil {
			form.Level = e.DefaultThinking
		}
		forms = append(forms, form)
	}
	if test || r.Method == "GET" {
		settings.catalogMu.RUnlock()
	}
	if r.Method == "GET" {
		writeJSON(w, 200, forms)
		return
	}
	if !test {
		if cfg.Path == "" {
			writeErr(w, 409, errors.New("no editable configuration file"))
			return
		}
		if r.Method == "POST" && (settings.entry(f.ID) != nil || slices.ContainsFunc(raw, func(p config.Provider) bool { return p.ID() == f.ID })) {
			writeErr(w, 409, errors.New("provider ID already exists"))
			return
		}
		if r.Method != "POST" && old == nil {
			writeErr(w, 404, errors.New("provider not found"))
			return
		}
		if r.Method == "PUT" && (f.ID != id || f.Type != old.Backend()) {
			writeErr(w, 400, errors.New("provider ID and type cannot change"))
			return
		}
	}
	var replacement *config.Provider
	committed := false
	if r.Method != "DELETE" {
		p, err := f.provider(old)
		if err != nil {
			writeErr(w, 400, err)
			return
		}
		if test {
			if err := s.tools.CheckPrivatePaths(config.Config{Path: cfg.Path, Provider: p}); err != nil {
				writeErr(w, 400, err)
				return
			}
			testConnection(w, r, cfg, p)
			return
		}
		if f.Auth == "store" {
			ref, err := p.StoreKey(p.APIKey)
			if err != nil {
				writeErr(w, 400, err)
				return
			}
			p.APIKeyRef, p.APIKey = ref, ""
			defer func() {
				if !committed {
					_ = p.DeleteKey()
				}
			}()
		}
		replacement = &p
	}
	next, err := cfg.EditProvider(id, replacement)
	if err != nil {
		writeErr(w, 400, errors.New("check the configuration, key file paths and file permissions"))
		return
	}
	if replacement != nil && replacement.APIKeyRef != "" {
		for _, p := range append([]config.Provider{next.Provider}, next.Providers...) {
			if p.ID() == replacement.ID() && p.KeyError != nil {
				writeErr(w, 400, p.KeyError)
				return
			}
		}
	}
	if err := s.tools.CheckPrivatePaths(next); err != nil {
		writeErr(w, 400, err)
		return
	}
	candidate, err := newWebSettings(next, settings.path)
	if err != nil {
		writeErr(w, 400, errors.New("check for missing API keys or duplicate provider IDs"))
		return
	}
	if err = cfg.Commit(next); err != nil {
		if errors.Is(err, config.ErrChanged) {
			writeErr(w, 409, err)
		} else {
			writeErr(w, 500, errors.New("could not write the config file"))
		}
		return
	}
	committed = true
	// Purge removed selections so reusing an ID cannot revive an old account's model.
	if replacement == nil {
		if _, err := candidate.persist(candidate.state); err != nil {
			s.log.Storef("save selection after provider deletion: %v", err)
		}
	}
	settings.mu.Lock()
	settings.config = next
	settings.providers = candidate.providers
	settings.catalogs = candidate.catalogs
	settings.contextWindows = candidate.contextWindows
	settings.state = candidate.state
	settings.mu.Unlock()
	if old != nil && old.APIKeyRef != "" && (replacement == nil || replacement.APIKeyRef != old.APIKeyRef) {
		if err := old.DeleteKey(); err != nil {
			writeJSON(w, 200, map[string]any{"saved": true, "warning": "Changes saved. The previous key could not be removed from the OS credential store. Remove it manually."})
			return
		}
	}
	writeJSON(w, 200, map[string]bool{"saved": true})
}

func testConnection(w http.ResponseWriter, r *http.Request, cfg config.Config, p config.Provider) {
	p, err := cfg.Resolve(p)
	if err != nil {
		if p.KeyError != nil {
			writeErr(w, 400, p.KeyError)
			return
		}
		writeErr(w, 400, errors.New("could not read the credential source. Check the key file path, owner and permissions"))
		return
	}
	client, model, err := llm.NewProvider(p.Backend(), p.Model, p.APIKey, p.BaseURL)
	if err != nil {
		writeErr(w, 400, errors.New("check provider type and API key"))
		return
	}
	ids := []string{model}
	if lister, ok := client.(llm.ModelLister); ok {
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		ids, err = lister.ListModels(ctx)
		if err != nil {
			if p.Backend() == "chatgpt" {
				if message := chatGPTCredentialError(err); message != nil {
					writeErr(w, 400, message)
					return
				}
				writeErr(w, 502, errors.New("Could not load ChatGPT models. Check your connection and ChatGPT plan access, then try again."))
				return
			}
			writeErr(w, 502, errors.New("Could not list models. Check the URL and credentials."))
			return
		}
	}
	if ids == nil {
		ids = []string{}
	}
	writeModels(w, r, client, ids)
}

// Surface only fixed, actionable authentication errors to the browser.
func chatGPTCredentialError(err error) error {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return errors.New("Sign in with ChatGPT before connecting.")
	case errors.Is(err, secretstore.ErrUnavailable):
		return secretstore.ErrUnavailable
	case errors.Is(err, secretstore.ErrVerify):
		return secretstore.ErrVerify
	}
	return nil
}
