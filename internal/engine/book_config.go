package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	DefaultBookLanguage           = "en"
	DefaultMaxHeadingChars        = 42
	DefaultAnnouncementLinkLabel  = "Learn more →"
	MaxBookConfigBytes            = 32 * 1024
	MaxBookTitleRunes             = 120
	MaxBookKickerRunes            = 80
	MaxBookLanguageRunes          = 35
	MaxHeadingCharsLimit          = 200
	MaxBannedWordsCount           = 100
	MaxBannedWordRunes            = 64
	MaxTimelineGuidanceRunes      = 2000
	MaxExtraLLMsMarkdownRunes     = 16000
	MaxAnnouncementIDRunes        = 64
	MaxAnnouncementTextRunes      = 200
	MaxAnnouncementLinkLabelRunes = 60
	MaxAnnouncementLinkURLRunes   = 512
)

var (
	bcp47LanguageRe  = regexp.MustCompile(`^[a-zA-Z]{2,3}(?:-[a-zA-Z0-9]{2,8})*$`)
	announcementIDRe = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
)

// BookConfigFile represents the optional repository-level editorial configuration
// stored at src/book.json. Pointer fields allow distinguishing omitted keys
// (inherit CLI/env defaults) from explicit overrides (false, 0, "", or []).
type BookConfigFile struct {
	Title             *string                     `json:"title,omitempty"`
	Kicker            *string                     `json:"kicker,omitempty"`
	Language          *string                     `json:"language,omitempty"`
	HidePoweredBy     *bool                       `json:"hide_powered_by,omitempty"`
	Lint              *BookLintConfigFile         `json:"lint,omitempty"`
	Timeline          *BookTimelineConfigFile     `json:"timeline,omitempty"`
	Announcement      *BookAnnouncementConfigFile `json:"announcement,omitempty"`
	ExtraLLMsMarkdown *string                     `json:"extra_llms_markdown,omitempty"`
}

type BookAnnouncementConfigFile struct {
	ID          *string `json:"id,omitempty"`
	Text        *string `json:"text,omitempty"`
	LinkLabel   *string `json:"link_label,omitempty"`
	LinkURL     *string `json:"link_url,omitempty"`
	Dismissible *bool   `json:"dismissible,omitempty"`
}

// EffectiveAnnouncementConfig holds the resolved site-wide dismissible announcement bar.
type EffectiveAnnouncementConfig struct {
	ID          string
	Text        string
	LinkLabel   string
	LinkURL     string
	Dismissible bool
}

// Active reports whether an announcement banner should be rendered.
func (a EffectiveAnnouncementConfig) Active() bool {
	return strings.TrimSpace(a.Text) != ""
}

type BookLintConfigFile struct {
	MaxHeadingChars *int      `json:"max_heading_chars,omitempty"`
	ForbidEmDash    *bool     `json:"forbid_em_dash,omitempty"`
	BannedWords     *[]string `json:"banned_words,omitempty"`
}

type BookTimelineConfigFile struct {
	PromptGuidance *string `json:"prompt_guidance,omitempty"`
}

// EffectiveLintConfig holds the resolved runtime linter rules for chapter writes.
type EffectiveLintConfig struct {
	MaxHeadingChars int
	ForbidEmDash    bool
	BannedWords     []string
}

// EffectiveBookConfig holds the merged runtime book-level editorial configuration
// resolved from baseline CLI/env settings plus optional src/book.json overrides.
type EffectiveBookConfig struct {
	BookTitle         string
	BookKicker        string
	Language          string
	HidePoweredBy     bool
	Lint              EffectiveLintConfig
	TimelineGuidance  string
	Announcement      EffectiveAnnouncementConfig
	ExtraLLMsMarkdown string
	FromRepoFile      bool
}

func defaultEffectiveBookConfig(base EngineConfig) EffectiveBookConfig {
	title := strings.TrimSpace(base.BookTitle)
	if title == "" {
		title = "Ghostbook"
	}
	kicker := strings.TrimSpace(base.BookKicker)
	if kicker == "" {
		kicker = "Living Book"
	}
	return EffectiveBookConfig{
		BookTitle:     title,
		BookKicker:    kicker,
		Language:      DefaultBookLanguage,
		HidePoweredBy: base.HidePoweredBy,
		Lint: EffectiveLintConfig{
			MaxHeadingChars: DefaultMaxHeadingChars,
			ForbidEmDash:    true,
			BannedWords:     dedupeWords(base.BannedWords),
		},
		ExtraLLMsMarkdown: strings.TrimSpace(base.ExtraLLMsMarkdown),
		FromRepoFile:      false,
	}
}

func dedupeWords(words []string) []string {
	if len(words) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(words))
	var out []string
	for _, raw := range words {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		key := strings.ToLower(clean)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, clean)
	}
	return out
}

// ParseAndValidateBookConfig strictly decodes and validates src/book.json bytes.
func ParseAndValidateBookConfig(raw []byte) (*BookConfigFile, error) {
	if len(raw) > MaxBookConfigBytes {
		return nil, fmt.Errorf("%w: src/book.json exceeds %d bytes (%d bytes)", ErrInvalidArgument, MaxBookConfigBytes, len(raw))
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: src/book.json must be a JSON object", ErrInvalidArgument)
	}
	if trimmed[0] != '{' {
		return nil, fmt.Errorf("%w: src/book.json must be a top-level JSON object", ErrInvalidArgument)
	}

	var cfg BookConfigFile
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("%w: invalid src/book.json: %v", ErrInvalidArgument, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("%w: src/book.json contains unexpected trailing content", ErrInvalidArgument)
	}

	if cfg.Title != nil {
		if strings.ContainsAny(*cfg.Title, "\r\n") {
			return nil, fmt.Errorf("%w: title must be a single line", ErrInvalidArgument)
		}
		clean := strings.TrimSpace(*cfg.Title)
		if utf8.RuneCountInString(clean) > MaxBookTitleRunes {
			return nil, fmt.Errorf("%w: title exceeds %d characters", ErrInvalidArgument, MaxBookTitleRunes)
		}
		cfg.Title = &clean
	}

	if cfg.Kicker != nil {
		if strings.ContainsAny(*cfg.Kicker, "\r\n") {
			return nil, fmt.Errorf("%w: kicker must be a single line", ErrInvalidArgument)
		}
		clean := strings.TrimSpace(*cfg.Kicker)
		if utf8.RuneCountInString(clean) > MaxBookKickerRunes {
			return nil, fmt.Errorf("%w: kicker exceeds %d characters", ErrInvalidArgument, MaxBookKickerRunes)
		}
		cfg.Kicker = &clean
	}

	if cfg.Language != nil {
		if strings.ContainsAny(*cfg.Language, "\r\n") {
			return nil, fmt.Errorf("%w: language must be a single line", ErrInvalidArgument)
		}
		clean := strings.TrimSpace(*cfg.Language)
		if clean != "" {
			if utf8.RuneCountInString(clean) > MaxBookLanguageRunes || !bcp47LanguageRe.MatchString(clean) {
				return nil, fmt.Errorf("%w: language %q must be a valid BCP-47 tag (e.g. en, ko, en-US)", ErrInvalidArgument, clean)
			}
		}
		cfg.Language = &clean
	}

	if cfg.Lint != nil {
		if cfg.Lint.MaxHeadingChars != nil {
			v := *cfg.Lint.MaxHeadingChars
			if v < 0 || v > MaxHeadingCharsLimit {
				return nil, fmt.Errorf("%w: lint.max_heading_chars must be between 0 and %d", ErrInvalidArgument, MaxHeadingCharsLimit)
			}
		}
		if cfg.Lint.BannedWords != nil {
			words := *cfg.Lint.BannedWords
			if len(words) > MaxBannedWordsCount {
				return nil, fmt.Errorf("%w: lint.banned_words exceeds %d entries", ErrInvalidArgument, MaxBannedWordsCount)
			}
			cleanWords := make([]string, 0, len(words))
			seen := make(map[string]bool, len(words))
			for _, w := range words {
				if strings.ContainsAny(w, "\r\n") {
					return nil, fmt.Errorf("%w: lint.banned_words entries must be single-line strings", ErrInvalidArgument)
				}
				clean := strings.TrimSpace(w)
				if clean == "" {
					continue
				}
				if utf8.RuneCountInString(clean) > MaxBannedWordRunes {
					return nil, fmt.Errorf("%w: banned word %q exceeds %d characters", ErrInvalidArgument, clean, MaxBannedWordRunes)
				}
				key := strings.ToLower(clean)
				if !seen[key] {
					seen[key] = true
					cleanWords = append(cleanWords, clean)
				}
			}
			cfg.Lint.BannedWords = &cleanWords
		}
	}

	if cfg.Timeline != nil && cfg.Timeline.PromptGuidance != nil {
		clean := strings.TrimSpace(*cfg.Timeline.PromptGuidance)
		if utf8.RuneCountInString(clean) > MaxTimelineGuidanceRunes {
			return nil, fmt.Errorf("%w: timeline.prompt_guidance exceeds %d characters", ErrInvalidArgument, MaxTimelineGuidanceRunes)
		}
		cfg.Timeline.PromptGuidance = &clean
	}

	if cfg.Announcement != nil {
		if cfg.Announcement.ID != nil {
			if strings.ContainsAny(*cfg.Announcement.ID, "\r\n") {
				return nil, fmt.Errorf("%w: announcement.id must be a single line", ErrInvalidArgument)
			}
			clean := strings.TrimSpace(*cfg.Announcement.ID)
			if clean != "" {
				if utf8.RuneCountInString(clean) > MaxAnnouncementIDRunes || !announcementIDRe.MatchString(clean) {
					return nil, fmt.Errorf("%w: announcement.id %q must use 1-%d characters from [A-Za-z0-9._-]", ErrInvalidArgument, clean, MaxAnnouncementIDRunes)
				}
			}
			cfg.Announcement.ID = &clean
		}
		if cfg.Announcement.Text != nil {
			if strings.ContainsAny(*cfg.Announcement.Text, "\r\n") {
				return nil, fmt.Errorf("%w: announcement.text must be a single line", ErrInvalidArgument)
			}
			clean := strings.TrimSpace(*cfg.Announcement.Text)
			if utf8.RuneCountInString(clean) > MaxAnnouncementTextRunes {
				return nil, fmt.Errorf("%w: announcement.text exceeds %d characters", ErrInvalidArgument, MaxAnnouncementTextRunes)
			}
			cfg.Announcement.Text = &clean
		}
		if cfg.Announcement.LinkLabel != nil {
			if strings.ContainsAny(*cfg.Announcement.LinkLabel, "\r\n") {
				return nil, fmt.Errorf("%w: announcement.link_label must be a single line", ErrInvalidArgument)
			}
			clean := strings.TrimSpace(*cfg.Announcement.LinkLabel)
			if utf8.RuneCountInString(clean) > MaxAnnouncementLinkLabelRunes {
				return nil, fmt.Errorf("%w: announcement.link_label exceeds %d characters", ErrInvalidArgument, MaxAnnouncementLinkLabelRunes)
			}
			cfg.Announcement.LinkLabel = &clean
		}
		if cfg.Announcement.LinkURL != nil {
			if strings.ContainsAny(*cfg.Announcement.LinkURL, "\r\n") {
				return nil, fmt.Errorf("%w: announcement.link_url must be a single line", ErrInvalidArgument)
			}
			clean := strings.TrimSpace(*cfg.Announcement.LinkURL)
			if clean != "" {
				if err := validateAnnouncementLinkURL(clean); err != nil {
					return nil, err
				}
			}
			cfg.Announcement.LinkURL = &clean
		}
		hasLabel := cfg.Announcement.LinkLabel != nil && *cfg.Announcement.LinkLabel != ""
		hasURL := cfg.Announcement.LinkURL != nil && *cfg.Announcement.LinkURL != ""
		if hasLabel && !hasURL {
			return nil, fmt.Errorf("%w: announcement.link_label requires a non-empty announcement.link_url", ErrInvalidArgument)
		}
	}

	if cfg.ExtraLLMsMarkdown != nil {
		clean := strings.TrimSpace(*cfg.ExtraLLMsMarkdown)
		if utf8.RuneCountInString(clean) > MaxExtraLLMsMarkdownRunes {
			return nil, fmt.Errorf("%w: extra_llms_markdown exceeds %d characters", ErrInvalidArgument, MaxExtraLLMsMarkdownRunes)
		}
		cfg.ExtraLLMsMarkdown = &clean
	}

	return &cfg, nil
}

// ResolveEffectiveBookConfig merges baseline CLI/env config with optional src/book.json bytes.
// If raw is non-empty and malformed, it fails safely back to baseline config and returns a warning.
func ResolveEffectiveBookConfig(base EngineConfig, raw []byte) (EffectiveBookConfig, string) {
	eff := defaultEffectiveBookConfig(base)
	if len(raw) == 0 {
		return eff, ""
	}
	parsed, err := ParseAndValidateBookConfig(raw)
	if err != nil {
		msg := strings.TrimSpace(strings.TrimPrefix(err.Error(), ErrInvalidArgument.Error()+":"))
		return eff, fmt.Sprintf("src/book.json could not be loaded (%s); falling back to server defaults.", msg)
	}
	eff.FromRepoFile = true
	if parsed.Title != nil && *parsed.Title != "" {
		eff.BookTitle = *parsed.Title
	}
	if parsed.Kicker != nil && *parsed.Kicker != "" {
		eff.BookKicker = *parsed.Kicker
	}
	if parsed.Language != nil && *parsed.Language != "" {
		eff.Language = *parsed.Language
	}
	if parsed.HidePoweredBy != nil {
		eff.HidePoweredBy = *parsed.HidePoweredBy
	}
	if parsed.Lint != nil {
		if parsed.Lint.MaxHeadingChars != nil {
			eff.Lint.MaxHeadingChars = *parsed.Lint.MaxHeadingChars
		}
		if parsed.Lint.ForbidEmDash != nil {
			eff.Lint.ForbidEmDash = *parsed.Lint.ForbidEmDash
		}
		if parsed.Lint.BannedWords != nil {
			eff.Lint.BannedWords = slices.Clone(*parsed.Lint.BannedWords)
		}
	}
	if parsed.Timeline != nil && parsed.Timeline.PromptGuidance != nil {
		eff.TimelineGuidance = *parsed.Timeline.PromptGuidance
	}
	if parsed.Announcement != nil {
		text := ""
		if parsed.Announcement.Text != nil {
			text = *parsed.Announcement.Text
		}
		if text != "" {
			linkURL := ""
			if parsed.Announcement.LinkURL != nil {
				linkURL = *parsed.Announcement.LinkURL
			}
			linkLabel := ""
			if parsed.Announcement.LinkLabel != nil {
				linkLabel = *parsed.Announcement.LinkLabel
			}
			if linkURL != "" && linkLabel == "" {
				linkLabel = DefaultAnnouncementLinkLabel
			}
			id := ""
			if parsed.Announcement.ID != nil {
				id = *parsed.Announcement.ID
			}
			if id == "" {
				id = deriveAnnouncementID(text, linkLabel, linkURL)
			}
			dismissible := true
			if parsed.Announcement.Dismissible != nil {
				dismissible = *parsed.Announcement.Dismissible
			}
			eff.Announcement = EffectiveAnnouncementConfig{
				ID:          id,
				Text:        text,
				LinkLabel:   linkLabel,
				LinkURL:     linkURL,
				Dismissible: dismissible,
			}
		} else {
			eff.Announcement = EffectiveAnnouncementConfig{}
		}
	}
	if parsed.ExtraLLMsMarkdown != nil {
		eff.ExtraLLMsMarkdown = *parsed.ExtraLLMsMarkdown
	}
	return eff, ""
}

func validateAnnouncementLinkURL(clean string) error {
	if utf8.RuneCountInString(clean) > MaxAnnouncementLinkURLRunes {
		return fmt.Errorf("%w: announcement.link_url exceeds %d characters", ErrInvalidArgument, MaxAnnouncementLinkURLRunes)
	}
	for _, r := range clean {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return fmt.Errorf("%w: announcement.link_url must not contain whitespace or control characters", ErrInvalidArgument)
		}
	}
	if strings.HasPrefix(clean, "/") {
		if strings.HasPrefix(clean, "//") {
			return fmt.Errorf("%w: announcement.link_url must not use a protocol-relative URL", ErrInvalidArgument)
		}
		return nil
	}
	u, err := url.Parse(clean)
	if err != nil {
		return fmt.Errorf("%w: announcement.link_url is invalid: %v", ErrInvalidArgument, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "https" && scheme != "http") || strings.TrimSpace(u.Host) == "" {
		return fmt.Errorf("%w: announcement.link_url must be an https://, http://, or root-relative / path", ErrInvalidArgument)
	}
	return nil
}

func deriveAnnouncementID(text, linkLabel, linkURL string) string {
	sum := sha256.Sum256([]byte(text + "\x00" + linkLabel + "\x00" + linkURL))
	return hex.EncodeToString(sum[:])[:12]
}

// FormatEffectiveBookConfigJSON serializes an EffectiveBookConfig into canonical 2-space JSON.
func FormatEffectiveBookConfigJSON(eff EffectiveBookConfig) string {
	banned := eff.Lint.BannedWords
	if banned == nil {
		banned = []string{}
	}
	lang := strings.TrimSpace(eff.Language)
	if lang == "" {
		lang = DefaultBookLanguage
	}
	type formattedAnnouncement struct {
		ID          string `json:"id"`
		Text        string `json:"text"`
		LinkLabel   string `json:"link_label,omitempty"`
		LinkURL     string `json:"link_url,omitempty"`
		Dismissible bool   `json:"dismissible"`
	}
	payload := struct {
		Title         string `json:"title"`
		Kicker        string `json:"kicker"`
		Language      string `json:"language"`
		HidePoweredBy bool   `json:"hide_powered_by"`
		Lint          struct {
			MaxHeadingChars int      `json:"max_heading_chars"`
			ForbidEmDash    bool     `json:"forbid_em_dash"`
			BannedWords     []string `json:"banned_words"`
		} `json:"lint"`
		Timeline struct {
			PromptGuidance string `json:"prompt_guidance"`
		} `json:"timeline"`
		Announcement      *formattedAnnouncement `json:"announcement,omitempty"`
		ExtraLLMsMarkdown string                 `json:"extra_llms_markdown"`
	}{
		Title:             eff.BookTitle,
		Kicker:            eff.BookKicker,
		Language:          lang,
		HidePoweredBy:     eff.HidePoweredBy,
		ExtraLLMsMarkdown: eff.ExtraLLMsMarkdown,
	}
	payload.Lint.MaxHeadingChars = eff.Lint.MaxHeadingChars
	payload.Lint.ForbidEmDash = eff.Lint.ForbidEmDash
	payload.Lint.BannedWords = banned
	payload.Timeline.PromptGuidance = eff.TimelineGuidance
	if eff.Announcement.Active() {
		payload.Announcement = &formattedAnnouncement{
			ID:          eff.Announcement.ID,
			Text:        eff.Announcement.Text,
			LinkLabel:   eff.Announcement.LinkLabel,
			LinkURL:     eff.Announcement.LinkURL,
			Dismissible: eff.Announcement.Dismissible,
		}
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(payload)
	return buf.String()
}
