package codex

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/guptap504/agentyard/internal/harness"
)

// listModels asks Codex for its model catalog (codex debug models: JSON),
// refreshed for the user's own login; the models it hides aren't offered.
var listModels = &harness.ModelLister{
	Args:  []string{"debug", "models"},
	Parse: parseModels,
}

func parseModels(out []byte) ([]harness.Model, error) {
	var cat struct {
		Models []struct {
			Slug        string `json:"slug"`
			DisplayName string `json:"display_name"`
			Description string `json:"description"`
			Visibility  string `json:"visibility"`
		} `json:"models"`
	}
	if err := json.Unmarshal(out, &cat); err != nil {
		return nil, fmt.Errorf("Codex's model catalog isn't JSON: %w", err)
	}
	var ms []harness.Model
	for _, m := range cat.Models {
		if m.Slug == "" || m.Visibility == "hide" {
			continue
		}
		ms = append(ms, harness.Model{ID: m.Slug, Label: cmp(m.DisplayName, m.Slug), Detail: m.Description})
	}
	if len(ms) == 0 {
		return nil, errors.New("Codex listed no models")
	}
	return ms, nil
}

func cmp(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
