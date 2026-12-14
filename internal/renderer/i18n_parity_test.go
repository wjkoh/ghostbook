package renderer

import (
	"path/filepath"
	"regexp"
	"testing"
)

func TestUIStrings_EnKoKeyParityAndTemplateUsage(t *testing.T) {
	enDict := uiStrings["en"]
	koDict := uiStrings["ko"]

	for k, v := range enDict {
		if v == "" {
			t.Errorf("en uiStrings[%q] must not be empty", k)
		}
		if _, ok := koDict[k]; !ok {
			t.Errorf("key %q exists in en uiStrings but is missing in ko", k)
		}
	}
	for k, v := range koDict {
		if _, ok := enDict[k]; !ok {
			t.Errorf("key %q exists in ko uiStrings but is missing in en", k)
		}
		// timeline_*_lead_prefix keys are intentionally empty in Korean word order.
		if v == "" && k != "timeline_lead_prefix" && k != "timeline_fallback_lead_prefix" {
			t.Errorf("ko uiStrings[%q] must not be empty", k)
		}
	}

	// Verify every template ui key exists in en/ko and no dead keys accumulate.
	uiCallRe := regexp.MustCompile(`ui\s+[^\s"]+\s+"([^"]+)"`)
	entries, err := templatesFS.ReadDir("templates")
	if err != nil {
		t.Fatalf("read embedded templates: %v", err)
	}
	usedKeys := make(map[string]bool)
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".html" {
			continue
		}
		raw, err := templatesFS.ReadFile("templates/" + entry.Name())
		if err != nil {
			t.Fatalf("read template %s: %v", entry.Name(), err)
		}
		for _, m := range uiCallRe.FindAllStringSubmatch(string(raw), -1) {
			key := m[1]
			usedKeys[key] = true
			if _, ok := enDict[key]; !ok {
				t.Errorf("template %s references unknown ui key %q", entry.Name(), key)
			}
		}
	}
	for k := range enDict {
		if !usedKeys[k] {
			t.Errorf("uiStrings key %q is unused across embedded templates", k)
		}
	}
}
