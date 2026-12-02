package agent

import (
	"context"
	_ "embed"
	"encoding/json"
	"os"
	"slices"
	"sync"
)

//go:embed modeldata/catalog.json
var cloudCatalogJSON []byte

type cloudCatalog struct {
	Providers []cloudProvider `json:"providers"`
}

type cloudProvider struct {
	ID         string       `json:"id"`
	Name       string       `json:"name"`
	APIKeyName string       `json:"apiKeyName,omitempty"`
	EnvVars    []string     `json:"envVars"`
	EnvGroups  [][]string   `json:"envGroups"`
	OAuth      bool         `json:"oauth"`
	Models     []cloudModel `json:"models"`
}

type cloudModel struct {
	ID               string             `json:"id"`
	Name             string             `json:"name"`
	Reasoning        bool               `json:"reasoning"`
	ThinkingLevelMap map[string]*string `json:"thinkingLevelMap,omitempty"`
	Input            []string           `json:"input,omitempty"`
}

// CredentialConfigured reports whether a provider has a stored credential. It
// must never return the secret itself to the model registry.
type CredentialConfigured func(ctx context.Context, provider string) (bool, error)

// CloudModels is the static Pi provider catalog, ported for the Go service.
// Availability follows Pi's model registry: a provider's models are available
// when its key is in the service environment or the hosting credential store.
type CloudModels struct {
	providers  []cloudProvider
	configured CredentialConfigured
	mu         sync.Mutex
	refresh    map[string]bool
}

// NewCloudModels loads Pi's embedded cloud provider catalog.
func NewCloudModels(configured CredentialConfigured) (*CloudModels, error) {
	var catalog cloudCatalog
	if err := json.Unmarshal(cloudCatalogJSON, &catalog); err != nil {
		return nil, err
	}
	return &CloudModels{providers: catalog.Providers, configured: configured, refresh: map[string]bool{}}, nil
}

func (m *CloudModels) provider(id string) *cloudProvider {
	for i := range m.providers {
		if m.providers[i].ID == id {
			return &m.providers[i]
		}
	}
	return nil
}

func (m *CloudModels) isConfigured(ctx context.Context, provider *cloudProvider) (bool, error) {
	for _, group := range provider.EnvGroups {
		complete := len(group) != 0
		for _, name := range group {
			if os.Getenv(name) == "" {
				complete = false
				break
			}
		}
		if complete {
			return true, nil
		}
	}
	if len(provider.EnvGroups) == 0 {
		for _, name := range provider.EnvVars {
			if os.Getenv(name) != "" {
				return true, nil
			}
		}
	}
	if m.configured != nil {
		return m.configured(ctx, provider.ID)
	}
	return false, nil
}

// Available lists chat models of configured cloud providers.
func (m *CloudModels) Available(ctx context.Context, providerID string) ([]Model, error) {
	out := []Model{}
	for i := range m.providers {
		provider := &m.providers[i]
		if providerID != "" && provider.ID != providerID {
			continue
		}
		configured, err := m.isConfigured(ctx, provider)
		if err != nil || !configured {
			continue
		}
		for _, item := range provider.Models {
			input := item.Input
			if len(input) == 0 {
				input = []string{"text"}
			}
			out = append(out, Model{Provider: provider.ID, ID: item.ID, Name: item.Name, Reasoning: item.Reasoning,
				ThinkingLevelMap: item.ThinkingLevelMap, Input: slices.Clone(input)})
		}
	}
	return out, nil
}

// Providers lists every static cloud provider Pi supports.
func (m *CloudModels) Providers(context.Context) ([]Provider, error) {
	out := make([]Provider, 0, len(m.providers))
	for _, item := range m.providers {
		methods := []AuthMethod{}
		if item.APIKeyName != "" || len(item.EnvVars) != 0 {
			name := item.APIKeyName
			if name == "" {
				name = item.Name + " API key"
			}
			methods = append(methods, AuthMethod{Type: "api_key", Name: name})
		}
		if item.OAuth {
			methods = append(methods, AuthMethod{Type: "oauth", Name: item.Name + " OAuth"})
		}
		out = append(out, Provider{ID: item.ID, Name: item.Name, Methods: methods})
	}
	return out, nil
}

// Configured reports whether a cloud provider has complete credentials.
func (m *CloudModels) Configured(ctx context.Context, providerID string) (bool, error) {
	provider := m.provider(providerID)
	if provider == nil {
		return false, nil
	}
	return m.isConfigured(ctx, provider)
}

// Refresh validates the provider. Pi's built-in cloud catalogs are static;
// personalized remote limits are applied by Pi on the work computer.
func (m *CloudModels) Refresh(_ context.Context, providerID string) error {
	if m.provider(providerID) == nil {
		return errUnknownCloudProvider(providerID)
	}
	m.mu.Lock()
	m.refresh[providerID] = true
	m.mu.Unlock()
	return nil
}

type unknownCloudProvider string

func (e unknownCloudProvider) Error() string {
	return "agent: unknown cloud model provider " + string(e)
}
func errUnknownCloudProvider(provider string) error { return unknownCloudProvider(provider) }

// CompositeModels concatenates independent model registries. Cloud providers
// should come first so a static catalog answer does not depend on local server
// discovery timing.
type CompositeModels struct {
	registries []Models
}

// NewCompositeModels combines model registries in priority order.
func NewCompositeModels(registries ...Models) *CompositeModels {
	out := make([]Models, 0, len(registries))
	for _, registry := range registries {
		if registry != nil {
			out = append(out, registry)
		}
	}
	return &CompositeModels{registries: out}
}

// Available lists configured models from every registry.
func (m *CompositeModels) Available(ctx context.Context, provider string) ([]Model, error) {
	out := []Model{}
	for _, registry := range m.registries {
		models, err := registry.Available(ctx, provider)
		if err != nil {
			return nil, err
		}
		out = append(out, models...)
	}
	return out, nil
}

// Providers lists unique providers from every registry.
func (m *CompositeModels) Providers(ctx context.Context) ([]Provider, error) {
	out := []Provider{}
	seen := map[string]bool{}
	for _, registry := range m.registries {
		providers, err := registry.Providers(ctx)
		if err != nil {
			return nil, err
		}
		for _, provider := range providers {
			if seen[provider.ID] {
				continue
			}
			seen[provider.ID] = true
			out = append(out, provider)
		}
	}
	return out, nil
}

// Configured reports whether any registry has provider credentials.
func (m *CompositeModels) Configured(ctx context.Context, provider string) (bool, error) {
	for _, registry := range m.registries {
		configured, err := registry.Configured(ctx, provider)
		if err != nil || configured {
			return configured, err
		}
	}
	return false, nil
}

// Refresh validates and refreshes a provider in every registry.
func (m *CompositeModels) Refresh(ctx context.Context, provider string) error {
	providers, err := m.Providers(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(providers, func(item Provider) bool { return item.ID == provider }) {
		return errUnknownCloudProvider(provider)
	}
	for _, registry := range m.registries {
		known, err := registry.Providers(ctx)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(known, func(item Provider) bool { return item.ID == provider }) {
			return registry.Refresh(ctx, provider)
		}
	}
	return errUnknownCloudProvider(provider)
}
