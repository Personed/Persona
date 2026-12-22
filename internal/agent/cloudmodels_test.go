package agent

import (
	"context"
	"testing"
)

func TestCloudModelsOpenRouterCatalog(t *testing.T) {
	t.Setenv("OPENROUTER_API_KEY", "test-key")
	models, err := NewCloudModels(nil)
	if err != nil {
		t.Fatal(err)
	}
	available, err := models.Available(context.Background(), "openrouter")
	if err != nil {
		t.Fatal(err)
	}
	if len(available) < 100 {
		t.Fatalf("openrouter models = %d", len(available))
	}
	found := false
	for _, model := range available {
		if model.ID == "openrouter/free" {
			found = true
			if model.Name != "Free Models Router" || !model.Reasoning {
				t.Fatalf("free router = %+v", model)
			}
		}
	}
	if !found {
		t.Fatal("openrouter/free missing")
	}
	providers, err := models.Providers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(providers) != 43 {
		t.Fatalf("providers = %d", len(providers))
	}
	byID := map[string]Provider{}
	for _, provider := range providers {
		byID[provider.ID] = provider
	}
	for _, id := range []string{"amazon-bedrock", "google-vertex", "radius", "typesafe"} {
		if _, ok := byID[id]; !ok {
			t.Fatalf("%s missing", id)
		}
	}
	if byID["anthropic"].Name != "Anthropic" {
		t.Fatalf("anthropic provider = %+v", byID["anthropic"])
	}
	for _, id := range []string{"bearer-token", "api-key"} {
		if _, ok := byID[id]; ok {
			t.Fatalf("pseudo-provider %s present", id)
		}
	}
}

func TestCloudflareModelsRequireCompleteEnvironment(t *testing.T) {
	for _, name := range []string{"CLOUDFLARE_API_KEY", "CLOUDFLARE_ACCOUNT_ID", "CLOUDFLARE_GATEWAY_ID"} {
		t.Setenv(name, "")
	}
	models, err := NewCloudModels(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLOUDFLARE_API_KEY", "test-key")
	for _, provider := range []string{"cloudflare-workers-ai", "cloudflare-ai-gateway"} {
		available, err := models.Available(context.Background(), provider)
		if err != nil {
			t.Fatal(err)
		}
		if len(available) != 0 {
			t.Fatalf("%s with only API key = %d", provider, len(available))
		}
	}
	t.Setenv("CLOUDFLARE_ACCOUNT_ID", "account")
	workers, err := models.Available(context.Background(), "cloudflare-workers-ai")
	if err != nil {
		t.Fatal(err)
	}
	if len(workers) == 0 {
		t.Fatal("complete workers-ai environment has no models")
	}
	gateway, err := models.Available(context.Background(), "cloudflare-ai-gateway")
	if err != nil {
		t.Fatal(err)
	}
	if len(gateway) != 0 {
		t.Fatalf("gateway without gateway ID = %d", len(gateway))
	}
	t.Setenv("CLOUDFLARE_GATEWAY_ID", "gateway")
	gateway, err = models.Available(context.Background(), "cloudflare-ai-gateway")
	if err != nil {
		t.Fatal(err)
	}
	if len(gateway) == 0 {
		t.Fatal("complete ai-gateway environment has no models")
	}
}

func TestCloudModelsRequireConfiguration(t *testing.T) {
	t.Setenv("OPENROUTER_API_KEY", "")
	models, err := NewCloudModels(nil)
	if err != nil {
		t.Fatal(err)
	}
	available, err := models.Available(context.Background(), "openrouter")
	if err != nil {
		t.Fatal(err)
	}
	if len(available) != 0 {
		t.Fatalf("unconfigured models = %d", len(available))
	}
}
