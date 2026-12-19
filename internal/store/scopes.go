package store

import (
	"encoding/json"
	"fmt"
	"strings"
)

const (
	ScopeRead          = "read"
	ScopeWriteChapters = "write_chapters"
	ScopeWriteOntology = "write_ontology"
)

var validAuthorScopes = map[string]bool{
	ScopeRead:          true,
	ScopeWriteChapters: true,
	ScopeWriteOntology: true,
}

func normalizeAuthorScopes(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		s := strings.ToLower(strings.TrimSpace(item))
		if s == "" {
			return nil, fmt.Errorf("author scope must not be empty")
		}
		if !validAuthorScopes[s] {
			return nil, fmt.Errorf("unknown author scope %q (allowed: %s, %s, %s)", s, ScopeRead, ScopeWriteChapters, ScopeWriteOntology)
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out, nil
}

func normalizeAllowedChapterPrefixes(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		p := strings.ToLower(strings.TrimSpace(item))
		if p == "" {
			return nil, fmt.Errorf("allowed_chapter_prefixes entry must not be empty")
		}
		if strings.ContainsAny(p, " \t\r\n/:\\") || strings.Contains(p, "..") {
			return nil, fmt.Errorf("invalid allowed_chapter_prefixes entry %q", item)
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out, nil
}

func marshalStringSliceJSON(vals []string) (string, error) {
	if len(vals) == 0 {
		return "[]", nil
	}
	raw, err := json.Marshal(vals)
	if err != nil {
		return "", fmt.Errorf("marshal string slice JSON: %w", err)
	}
	return string(raw), nil
}

// unmarshalStringSliceJSON decodes a JSON string array fail-closed.
// Any malformed JSON, null, non-array payload, or null element returns an error
// rather than falling back to nil or empty strings (which could silently escalate
// corrupt policy rows).
func unmarshalStringSliceJSON(raw string) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("invalid string slice JSON: empty payload")
	}
	if trimmed[0] != '[' {
		return nil, fmt.Errorf("invalid string slice JSON: expected JSON array, got %q", trimmed)
	}
	var rawItems []*string
	if err := json.Unmarshal([]byte(trimmed), &rawItems); err != nil {
		return nil, fmt.Errorf("unmarshal string slice JSON: %w", err)
	}
	if rawItems == nil {
		return nil, fmt.Errorf("invalid string slice JSON: decoded nil slice")
	}
	out := make([]string, 0, len(rawItems))
	for i, item := range rawItems {
		if item == nil {
			return nil, fmt.Errorf("invalid string slice JSON: null element at index %d", i)
		}
		out = append(out, *item)
	}
	return out, nil
}

func unmarshalAuthorScopesJSON(raw string) ([]string, error) {
	vals, err := unmarshalStringSliceJSON(raw)
	if err != nil {
		return nil, err
	}
	return normalizeAuthorScopes(vals)
}

func unmarshalAllowedChapterPrefixesJSON(raw string) ([]string, error) {
	vals, err := unmarshalStringSliceJSON(raw)
	if err != nil {
		return nil, err
	}
	return normalizeAllowedChapterPrefixes(vals)
}

// HasScope reports whether the author holds the requested scope.
// When Scopes is omitted or empty, full backwards-compatible access is granted.
func (a Author) HasScope(scope string) bool {
	if len(a.Scopes) == 0 {
		return true
	}
	target := strings.ToLower(strings.TrimSpace(scope))
	for _, s := range a.Scopes {
		if strings.ToLower(strings.TrimSpace(s)) == target {
			return true
		}
	}
	return false
}

// CanRead reports whether the author may perform read operations.
func (a Author) CanRead() bool {
	return a.HasScope(ScopeRead)
}

// CanWriteOntology reports whether the author may mutate src/ONTOLOGY.json.
func (a Author) CanWriteOntology() bool {
	return a.HasScope(ScopeWriteOntology)
}

// CanWriteChapter reports whether the author may mutate the given chapter slug.
func (a Author) CanWriteChapter(slug string) bool {
	if !a.HasScope(ScopeWriteChapters) {
		return false
	}
	if len(a.AllowedChapterPrefixes) == 0 {
		return true
	}
	cleanSlug := strings.ToLower(strings.TrimSpace(slug))
	for _, prefix := range a.AllowedChapterPrefixes {
		cleanPrefix := strings.ToLower(strings.TrimSpace(prefix))
		if cleanPrefix != "" && strings.HasPrefix(cleanSlug, cleanPrefix) {
			return true
		}
	}
	return false
}
