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
	if len(providers) < 30 {
		t.Fatalf("providers = %d", len(providers))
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
