package renderer

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"html"
	"html/template"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/alecthomas/chroma/v2"
	chromahtml "github.com/alecthomas/chroma/v2/formatters/html"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/wjkoh/ghostbook/internal/store"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	ghtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
	xnethtml "golang.org/x/net/html"
)

type SummaryEntry struct {
	Slug          string
	SummaryTitle  string
	PartTitle     string
	StartsNewPart bool
	Depth         int32
	ParentSlug    string
	NumberLabel   string
}

type ChapterView struct {
	Slug                  string
	NumberLabel           string
	PartTitle             string
	StartsNewPart         bool
	Depth                 int32
	ParentSlug            string
	Title                 string
	Markdown              string
	RenderedHTML          template.HTML
	WordCount             int32
	OpenCommentCount      int32
	LastCommitSHA         string
	RevisionNumber        int32
	LastAuthor            string
	LastUpdatedISO        string
	PrevSlug              string
	PrevTitle             string
	NextSlug              string
	NextTitle             string
	IsPermalinkView       bool
	PermalinkURL          string
	LifecycleStatus       string
	IsLatest              bool
	CommitsBehind         int32
	LatestRevisionSHA     string
	LatestRevisionNumber  int32
	LatestLiveURL         string
	MovedToSlug           string
	MovedToTitle          string
	LifecycleCommitSHA    string
	LifecycleAuthor       string
	LifecycleTimestampISO string
	LifecycleMessage      string
	DiffToLatest          string
	Backlinks             []ChapterLinkView
	OutgoingLinks         []ChapterLinkView
	LinkedEntities        []ChapterEntityView
}

type ChapterLinkView struct {
	Slug  string `json:"slug"`
	Title string `json:"title"`
	Href  string `json:"href"`
}

type ChapterEntityView struct {
	ID                 string `json:"id"`
	EntityType         string `json:"entity_type"`
	Label              string `json:"label"`
	Summary            string `json:"summary,omitempty"`
	PrimaryChapterSlug string `json:"primary_chapter_slug,omitempty"`
	IsPrimary          bool   `json:"is_primary,omitempty"`
}

type GraphSnapshotView struct {
	EntityTypes         []string          `json:"entity_types"`
	RelationTypes       []string          `json:"relation_types"`
	Nodes               []store.GraphNode `json:"nodes"`
	Edges               []store.GraphEdge `json:"edges"`
	NodeLabels          map[string]string `json:"-"`
	OntologyRevisionSHA string            `json:"ontology_revision_sha,omitempty"`
}

// HasMath reports whether the chapter's rendered HTML contains KaTeX math delimiters.
func (c *ChapterView) HasMath() bool {
	if c == nil || c.RenderedHTML == "" {
		return false
	}
	s := string(c.RenderedHTML)
	return strings.Contains(s, `\(`) || strings.Contains(s, `\[`) || strings.Contains(s, `$$`)
}

// HasMermaid reports whether the chapter's rendered HTML contains a Mermaid diagram block.
func (c *ChapterView) HasMermaid() bool {
	if c == nil || c.RenderedHTML == "" {
		return false
	}
	return strings.Contains(string(c.RenderedHTML), `<pre class="mermaid">`)
}

// SlidePrintView holds a sanitized slide image extracted from a chapter's rendered HTML
// for zero-UI mixed landscape slide deck + portrait prose printing.
type SlidePrintView struct {
	DataURI template.URL
	Alt     string
	Order   int
}

// HasSlides reports whether the chapter's rendered HTML contains at least one fenced ```svg slide block.
func (c *ChapterView) HasSlides() bool {
	if c == nil || c.RenderedHTML == "" {
		return false
	}
	return strings.Contains(string(c.RenderedHTML), `data-svg-variant="slide"`)
}

// PrintSlides extracts already-sanitized base64 SVG slide images from RenderedHTML in document order.
// Only strict data:image/svg+xml;base64, URIs emitted by renderSVGBlock are accepted.
func (c *ChapterView) PrintSlides() []SlidePrintView {
	if !c.HasSlides() {
		return nil
	}
	doc, err := xnethtml.Parse(strings.NewReader(string(c.RenderedHTML)))
	if err != nil {
		return nil
	}
	var slides []SlidePrintView
	var walk func(*xnethtml.Node)
	walk = func(n *xnethtml.Node) {
		if n.Type == xnethtml.ElementNode && n.Data == "figure" {
			var isSlide bool
			for _, a := range n.Attr {
				if a.Key == "data-svg-variant" && a.Val == "slide" {
					isSlide = true
					break
				}
			}
			if isSlide {
				for child := n.FirstChild; child != nil; child = child.NextSibling {
					if child.Type == xnethtml.ElementNode && child.Data == "img" {
						var src, alt string
						for _, a := range child.Attr {
							switch a.Key {
							case "src":
								src = a.Val
							case "alt":
								alt = a.Val
							}
						}
						if strings.HasPrefix(src, "data:image/svg+xml;base64,") {
							slides = append(slides, SlidePrintView{
								DataURI: template.URL(src),
								Alt:     alt,
								Order:   len(slides) + 1,
							})
						}
						break
					}
				}
				return
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	return slides
}

type CommitSummaryView struct {
	ShortSHA       string
	FullSHA        string
	RevisionNumber int32
	AuthorName     string
	AuthorEmail    string
	TimestampISO   string
	CommitMessage  string
	FilesChanged   []string
}

type BriefingChapterLink struct {
	Slug  string
	Label string
}

type TimelineMilestoneView struct {
	ID                int64
	StartRevision     int32
	EndRevision       int32
	StartCommitSHA    string
	EndCommitSHA      string
	TimestampISO      string
	StartTimestampISO string
	CommitCount       int
	Title             string
	Summary           string
	Chapters          []BriefingChapterLink
	Authors           string
}

type OpenCalloutView struct {
	Kind        string
	AuthorLabel string
	DateISO     string
	AgeDays     int
	IsOverdue   bool
	ChapterSlug string
	ChapterName string
	ChapterHref string
	Excerpt     string
}

type BoardItemView struct {
	ID             string
	Kind           string
	AuthorLabel    string
	Owners         []string
	DateISO        string
	AgeDays        int
	IsOverdue      bool
	ChapterSlug    string
	ChapterName    string
	ChapterHref    string
	SectionHeading string
	Excerpt        string
	AIPrompt       string
}

type BoardResolvedItemView struct {
	ID              string
	Kind            string
	AuthorLabel     string
	Owners          []string
	ResolvedBy      string
	ResolvedDateISO string
	CommitSHA       string
	RevisionNumber  int32
	ChapterSlug     string
	ChapterName     string
	Excerpt         string
}

type BoardOwnerFilterView struct {
	Name  string
	Count int
}

type AuthorProfileView struct {
	ID          string
	DisplayName string
	Email       string
	RoleBadge   string
}

type AnnouncementView struct {
	ID          string
	Text        string
	LinkLabel   string
	LinkURL     string
	Dismissible bool
}

func (a AnnouncementView) Active() bool {
	return strings.TrimSpace(a.Text) != ""
}

func (a AnnouncementView) DisplayLinkLabel() string {
	if s := strings.TrimSpace(a.LinkLabel); s != "" {
		return s
	}
	return "Learn more →"
}

func (a AnnouncementView) IsExternal() bool {
	u := strings.ToLower(strings.TrimSpace(a.LinkURL))
	return strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://")
}

type BookConfigView struct {
	Language         string
	MaxHeadingChars  int
	ForbidEmDash     bool
	BannedWords      []string
	TimelineGuidance string
	HasExtraLLMs     bool
	HidePoweredBy    bool
	HasAnnouncement  bool
	AnnouncementID   string
	FromRepoFile     bool
	ConfigWarning    string
}

type RenderedBook struct {
	BookTitle              string
	BookKicker             string
	BookLanguage           string
	MCPName                string
	HidePoweredBy          bool
	Announcement           AnnouncementView
	BookConfig             BookConfigView
	Authors                []AuthorProfileView
	HeadCommitSHA          string
	HeadRevisionNumber     int32
	SummaryMarkdown        string
	Chapters               []*ChapterView
	BySlug                 map[string]*ChapterView
	RecentCommits          []CommitSummaryView
	RecentActivity         []store.AuditEntry
	TimelineEntries        []TimelineMilestoneView
	PendingTimelineCommits int
	PendingStartRevision   int32
	PendingEndRevision     int32
	OpenCallouts           []OpenCalloutView
	BoardOpenItems         []BoardItemView
	BoardResolvedItems     []BoardResolvedItemView
	BoardOwners            []BoardOwnerFilterView
	Graph                  *GraphSnapshotView
	CustomCSSURL           string
}

func (b *RenderedBook) DisplayTitle() string {
	if b != nil && strings.TrimSpace(b.BookTitle) != "" {
		return strings.TrimSpace(b.BookTitle)
	}
	return "GhostBook"
}

func (b *RenderedBook) DisplayKicker() string {
	if b != nil && strings.TrimSpace(b.BookKicker) != "" {
		return strings.TrimSpace(b.BookKicker)
	}
	return "Living Book"
}

func (b *RenderedBook) DisplayLanguage() string {
	if b != nil && strings.TrimSpace(b.BookLanguage) != "" {
		return strings.TrimSpace(b.BookLanguage)
	}
	return "en"
}

func (b *RenderedBook) DisplayMCPName() string {
	if b != nil && strings.TrimSpace(b.MCPName) != "" {
		return strings.TrimSpace(b.MCPName)
	}
	return "ghostbook"
}

// HasMath reports whether any chapter in the rendered book contains KaTeX math delimiters.
func (b *RenderedBook) HasMath() bool {
	if b == nil {
		return false
	}
	for _, ch := range b.Chapters {
		if ch.HasMath() {
			return true
		}
	}
	return false
}

// HasMermaid reports whether any chapter in the rendered book contains a Mermaid diagram block.
func (b *RenderedBook) HasMermaid() bool {
	if b == nil {
		return false
	}
	for _, ch := range b.Chapters {
		if ch.HasMermaid() {
			return true
		}
	}
	return false
}

var (
	mdEngine = goldmark.New(
		goldmark.WithExtensions(
			extension.GFM,
			extension.Footnote,
			extension.DefinitionList,
			&ghostbookASTExtension{},
		),
		goldmark.WithParserOptions(
			parser.WithAutoHeadingID(),
		),
	)
	textAmpRe       = regexp.MustCompile(`(\\text\{[^}]*?)&([^}]*?\})`)
	mermaidEscaper  = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	safeInlineTagRe = regexp.MustCompile(`(?i)^<\s*(?:br\s*/?|/?(?:sup|sub|kbd|mark))\s*>$`)
)

func sanitizeLaTeXMath(expr string) string {
	// Fix every unescaped & inside \text{...} with a bounded iteration cap
	for iter := 0; iter < 16; iter++ {
		updated := textAmpRe.ReplaceAllStringFunc(expr, func(m string) string {
			var b strings.Builder
			b.Grow(len(m) + 4)
			for i := 0; i < len(m); i++ {
				if m[i] == '&' && (i == 0 || m[i-1] != '\\') {
					b.WriteString(`\&`)
				} else {
					b.WriteByte(m[i])
				}
			}
			return b.String()
		})
		if updated == expr {
			break
		}
		expr = updated
	}
	expr = strings.ReplaceAll(expr, "&", "&amp;")
	expr = strings.ReplaceAll(expr, "<", "&lt;")
	expr = strings.ReplaceAll(expr, ">", "&gt;")
	return expr
}

func isASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func isMathStartByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '\\' || b == '(' || b == '{'
}

// findClosingDollar locates a closing unescaped '$' on the same line that is not
// preceded by whitespace and not followed by an alphanumeric character (preventing
// "$HOME and $PATH" or "$1B to $5B" from being misparsed as math).
func findClosingDollar(line []byte, start int) int {
	n := len(line)
	for j := start; j < n; j++ {
		if line[j] == '\n' {
			return -1
		}
		if line[j] == '$' && line[j-1] != '\\' && line[j-1] != ' ' && line[j-1] != '\t' {
			if j+1 < n && isASCIIAlphaNum(line[j+1]) {
				continue
			}
			return j
		}
	}
	return -1
}

// ============================================================================
// Goldmark AST Nodes & Extensions for Math Passthrough and Mermaid Diagrams
// ============================================================================

const maxChromaHighlightBytes = 64 * 1024

var (
	KindMathBlock        = ast.NewNodeKind("MathBlock")
	KindMathInline       = ast.NewNodeKind("MathInline")
	KindMermaidBlock     = ast.NewNodeKind("MermaidBlock")
	KindSVGBlock         = ast.NewNodeKind("SVGBlock")
	KindAlertCallout     = ast.NewNodeKind("AlertCallout")
	KindEditorialCallout = ast.NewNodeKind("EditorialCallout")

	githubAlertMarkerRe       = regexp.MustCompile(`(?i)^\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\][ \t]*$`)
	editorialCalloutRe        = regexp.MustCompile(`(?i)^(?:\[\s*(COMMENT|TODO|UPDATE|DECISION|OPEN\s+QUESTION|QUESTION|DRAFT|ARCHIVED?)\b[^\]]*\]\s*:?|(UPDATE|ARCHIVED|DRAFT)\s*(?:\([^)]+\))?\s*:)`)
	editorialCalloutBracketRe = regexp.MustCompile(`(?i)^\[\s*(COMMENT|TODO|UPDATE|DECISION|OPEN\s+QUESTION|QUESTION|DRAFT|ARCHIVED?)(?:\s*[·•|—–-]\s*|\s+)?([^\]]*)\]\s*:?\s*$`)
	editorialCalloutPlainRe   = regexp.MustCompile(`(?i)^(UPDATE|ARCHIVED|DRAFT)(?:\s*\(([^)]+)\))?\s*:\s*$`)
	editorialCalloutInlineRe  = regexp.MustCompile(`(?i)^(?:\[\s*(COMMENT|TODO|UPDATE|DECISION|OPEN\s+QUESTION|QUESTION|DRAFT|ARCHIVED?)(?:\s*[·•|—–-]\s*|\s+)?([^\]]*)\]\s*:?|(UPDATE|ARCHIVED|DRAFT)(?:\s*\(([^)]+)\))?\s*:)\s*`)
	isoDateTokenRe            = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	chromaHTMLFormatter       = chromahtml.New(
		chromahtml.WithClasses(true),
		chromahtml.PreventSurroundingPre(false),
	)
)

type alertCalloutNode struct {
	ast.BaseBlock
	KindName string
	Title    string
}

func (n *alertCalloutNode) Kind() ast.NodeKind { return KindAlertCallout }
func (n *alertCalloutNode) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, map[string]string{"Kind": n.KindName, "Title": n.Title}, nil)
}

type editorialCalloutNode struct {
	ast.BaseBlock
	KindName  string
	Badge     string
	Author    string
	DateISO   string
	DateLabel string
}

func (n *editorialCalloutNode) Kind() ast.NodeKind { return KindEditorialCallout }
func (n *editorialCalloutNode) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, map[string]string{
		"Kind":   n.KindName,
		"Badge":  n.Badge,
		"Author": n.Author,
		"Date":   n.DateISO,
	}, nil)
}

type mathBlockNode struct {
	ast.BaseBlock
	closeDelim string
	buf        bytes.Buffer
}

func (n *mathBlockNode) Kind() ast.NodeKind { return KindMathBlock }
func (n *mathBlockNode) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, map[string]string{"Formula": n.buf.String()}, nil)
}

type mathInlineNode struct {
	ast.BaseInline
	Formula string
	Display bool
}

func (n *mathInlineNode) Kind() ast.NodeKind { return KindMathInline }
func (n *mathInlineNode) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, map[string]string{"Formula": n.Formula}, nil)
}

type mermaidBlockNode struct {
	ast.BaseBlock
	Source string
}

func (n *mermaidBlockNode) Kind() ast.NodeKind { return KindMermaidBlock }
func (n *mermaidBlockNode) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, map[string]string{"Source": n.Source}, nil)
}

type svgBlockNode struct {
	ast.BaseBlock
	Index       int
	Variant     string
	Source      string
	SlideOrder  int
	SlideTotal  int
	Figure      *SVGFigure
	SanitizeErr error
}

func (n *svgBlockNode) Kind() ast.NodeKind { return KindSVGBlock }
func (n *svgBlockNode) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, map[string]string{"Index": strconv.Itoa(n.Index), "Variant": n.Variant, "Source": n.Source}, nil)
}

type mathBlockParser struct{}

func (p *mathBlockParser) Trigger() []byte {
	return []byte{'$', '\\'}
}

func advanceLineContent(reader text.Reader, line []byte) {
	n := len(line)
	if n > 0 && line[n-1] == '\n' {
		n--
	}
	if n > 0 {
		reader.Advance(n)
	}
}

func (p *mathBlockParser) Open(parent ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	line, _ := reader.PeekLine()
	trimmed := bytes.TrimLeft(line, " \t")
	trimmedRight := bytes.TrimRight(trimmed, " \t\r\n")

	if bytes.HasPrefix(trimmed, []byte("$$")) {
		// Single-line $$...$$ (including empty $$$$) is handled inline so Goldmark never keeps the block open across subsequent lines.
		if len(trimmedRight) >= 4 && bytes.HasSuffix(trimmedRight, []byte("$$")) {
			return nil, parser.NoChildren
		}
		rest := bytes.TrimSpace(trimmedRight[2:])
		node := &mathBlockNode{closeDelim: "$$"}
		if len(rest) > 0 {
			node.buf.Write(rest)
			node.buf.WriteByte('\n')
		}
		advanceLineContent(reader, line)
		return node, parser.NoChildren
	}

	if bytes.HasPrefix(trimmed, []byte(`\[`)) {
		// Single-line \[...\] (including empty \[\]) is handled inline.
		if len(trimmedRight) >= 4 && bytes.HasSuffix(trimmedRight, []byte(`\]`)) {
			return nil, parser.NoChildren
		}
		rest := bytes.TrimSpace(trimmedRight[2:])
		node := &mathBlockNode{closeDelim: `\]`}
		if len(rest) > 0 {
			node.buf.Write(rest)
			node.buf.WriteByte('\n')
		}
		advanceLineContent(reader, line)
		return node, parser.NoChildren
	}

	return nil, parser.NoChildren
}

func (p *mathBlockParser) Continue(node ast.Node, reader text.Reader, pc parser.Context) parser.State {
	n := node.(*mathBlockNode)
	line, _ := reader.PeekLine()
	trimmed := bytes.TrimSpace(line)
	closeBytes := []byte(n.closeDelim)

	if bytes.HasSuffix(trimmed, closeBytes) {
		before := bytes.TrimSpace(trimmed[:len(trimmed)-len(closeBytes)])
		if len(before) > 0 {
			n.buf.Write(before)
		}
		advanceLineContent(reader, line)
		return parser.Close
	}

	n.buf.Write(line)
	advanceLineContent(reader, line)
	return parser.Continue | parser.NoChildren
}

func (p *mathBlockParser) Close(node ast.Node, reader text.Reader, pc parser.Context) {}
func (p *mathBlockParser) CanInterruptParagraph() bool                                { return true }
func (p *mathBlockParser) CanAcceptIndentedLine() bool                                { return true }

type mathInlineParser struct{}

func (p *mathInlineParser) Trigger() []byte {
	return []byte{'\\', '$'}
}

func (p *mathInlineParser) Parse(parent ast.Node, block text.Reader, pc parser.Context) ast.Node {
	line, _ := block.PeekLine()
	if len(line) < 2 {
		return nil
	}

	// 1. Handle \(...\) and \[...\] inline or single-line display delimiters
	if line[0] == '\\' {
		if line[1] == '(' {
			endIdx := bytes.Index(line[2:], []byte(`\)`))
			if endIdx >= 0 {
				inner := string(bytes.TrimSpace(line[2 : 2+endIdx]))
				block.Advance(2 + endIdx + 2)
				return &mathInlineNode{Formula: inner, Display: false}
			}
			return nil
		}
		if line[1] == '[' {
			endIdx := bytes.Index(line[2:], []byte(`\]`))
			if endIdx >= 0 {
				inner := string(bytes.TrimSpace(line[2 : 2+endIdx]))
				block.Advance(2 + endIdx + 2)
				return &mathInlineNode{Formula: inner, Display: true}
			}
			return nil
		}
		return nil
	}

	// 2. Handle $...$ and $$...$$ when not preceded by backslash or alphanumeric character
	if line[0] == '$' {
		prec := block.PrecendingCharacter()
		if prec == '\\' || (prec >= 0 && prec < 128 && isASCIIAlphaNum(byte(prec))) {
			return nil
		}

		// Inline/list-indented $$...$$ on a single line
		if line[1] == '$' {
			if len(line) < 5 {
				return nil
			}
			endIdx := bytes.Index(line[2:], []byte("$$"))
			if endIdx > 0 {
				inner := string(bytes.TrimSpace(line[2 : 2+endIdx]))
				block.Advance(2 + endIdx + 2)
				return &mathInlineNode{Formula: inner, Display: true}
			}
			return nil
		}

		// Currency & shell-variable safe single-dollar $...$ inline math
		if isMathStartByte(line[1]) {
			end := findClosingDollar(line, 2)
			if end > 1 {
				inner := string(line[1:end])
				block.Advance(end + 1)
				return &mathInlineNode{Formula: inner, Display: false}
			}
		}
	}

	return nil
}

type mermaidASTTransformer struct{}

func (t *mermaidASTTransformer) Transform(doc *ast.Document, reader text.Reader, pc parser.Context) {
	source := reader.Source()
	var toReplace []*ast.FencedCodeBlock

	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if cb, ok := n.(*ast.FencedCodeBlock); ok {
			lang := strings.TrimSpace(string(cb.Language(source)))
			if strings.EqualFold(lang, "mermaid") {
				toReplace = append(toReplace, cb)
			}
		}
		return ast.WalkContinue, nil
	})

	for _, cb := range toReplace {
		var buf bytes.Buffer
		lines := cb.Lines()
		for i := 0; i < lines.Len(); i++ {
			seg := lines.At(i)
			buf.Write(seg.Value(source))
		}
		mNode := &mermaidBlockNode{Source: buf.String()}
		if parent := cb.Parent(); parent != nil {
			parent.ReplaceChild(parent, cb, mNode)
		}
	}
}

// ParseSVGFenceInfo classifies a Markdown code fence info string as a rendered
// GhostBook SVG figure (default or "slide" variant) versus literal code ("svg raw",
// "svg code", "svg source", or any non-SVG language).
func ParseSVGFenceInfo(info string) (bool, string) {
	fields := strings.Fields(strings.TrimSpace(info))
	if len(fields) == 0 || !strings.EqualFold(fields[0], "svg") {
		return false, ""
	}
	variant := ""
	for _, tok := range fields[1:] {
		switch strings.ToLower(tok) {
		case "raw", "code", "source":
			return false, ""
		case "slide":
			variant = "slide"
		}
	}
	return true, variant
}

type svgASTTransformer struct{}

func (t *svgASTTransformer) Transform(doc *ast.Document, reader text.Reader, pc parser.Context) {
	source := reader.Source()
	type svgReplacement struct {
		cb      *ast.FencedCodeBlock
		variant string
	}
	var toReplace []svgReplacement

	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if cb, ok := n.(*ast.FencedCodeBlock); ok {
			info := ""
			if cb.Info != nil {
				info = string(cb.Info.Segment.Value(source))
			} else {
				info = string(cb.Language(source))
			}
			if okRender, variant := ParseSVGFenceInfo(info); okRender {
				toReplace = append(toReplace, svgReplacement{cb: cb, variant: variant})
			}
		}
		return ast.WalkContinue, nil
	})

	nodes := make([]*svgBlockNode, 0, len(toReplace))
	totalValidSlides := 0
	for idx, rep := range toReplace {
		var buf bytes.Buffer
		lines := rep.cb.Lines()
		for i := 0; i < lines.Len(); i++ {
			seg := lines.At(i)
			buf.Write(seg.Value(source))
		}
		src := buf.String()
		fig, err := SanitizeSVG(src)
		sNode := &svgBlockNode{
			Index:       idx + 1,
			Variant:     rep.variant,
			Source:      src,
			Figure:      fig,
			SanitizeErr: err,
		}
		if rep.variant == "slide" && err == nil {
			totalValidSlides++
			sNode.SlideOrder = totalValidSlides
		}
		nodes = append(nodes, sNode)
	}
	for idx, rep := range toReplace {
		sNode := nodes[idx]
		if sNode.Variant == "slide" && sNode.SanitizeErr == nil {
			sNode.SlideTotal = totalValidSlides
		}
		if parent := rep.cb.Parent(); parent != nil {
			parent.ReplaceChild(parent, rep.cb, sNode)
		}
	}
}

type githubAlertASTTransformer struct{}

func alertKindMeta(raw string) (string, string, bool) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "NOTE":
		return "note", "Note", true
	case "TIP":
		return "tip", "Tip", true
	case "IMPORTANT":
		return "important", "Important", true
	case "WARNING":
		return "warning", "Warning", true
	case "CAUTION":
		return "caution", "Caution", true
	default:
		return "", "", false
	}
}

func (t *githubAlertASTTransformer) Transform(doc *ast.Document, reader text.Reader, pc parser.Context) {
	source := reader.Source()
	type alertReplacement struct {
		bq        *ast.Blockquote
		firstPara *ast.Paragraph
		lineNodes []ast.Node
		kind      string
		title     string
	}
	var replacements []alertReplacement

	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		bq, ok := n.(*ast.Blockquote)
		if !ok {
			return ast.WalkContinue, nil
		}
		firstPara, ok := bq.FirstChild().(*ast.Paragraph)
		if !ok {
			return ast.WalkContinue, nil
		}

		// Collect all contiguous *ast.Text nodes comprising line 1 of the first paragraph
		// (Goldmark splits punctuation such as '[' and ']' into adjacent Text nodes).
		var lineNodes []ast.Node
		var lineBuf bytes.Buffer
		validLine := true
		for c := firstPara.FirstChild(); c != nil; c = c.NextSibling() {
			txt, isText := c.(*ast.Text)
			if !isText {
				validLine = false
				break
			}
			lineNodes = append(lineNodes, txt)
			lineBuf.Write(txt.Segment.Value(source))
			if txt.SoftLineBreak() || txt.HardLineBreak() {
				break
			}
		}
		if !validLine || len(lineNodes) == 0 {
			return ast.WalkContinue, nil
		}
		segVal := strings.TrimSpace(lineBuf.String())
		m := githubAlertMarkerRe.FindStringSubmatch(segVal)
		if len(m) != 2 {
			return ast.WalkContinue, nil
		}
		kind, title, valid := alertKindMeta(m[1])
		if !valid {
			return ast.WalkContinue, nil
		}
		replacements = append(replacements, alertReplacement{
			bq:        bq,
			firstPara: firstPara,
			lineNodes: lineNodes,
			kind:      kind,
			title:     title,
		})
		return ast.WalkContinue, nil
	})

	for _, rep := range replacements {
		for _, ln := range rep.lineNodes {
			rep.firstPara.RemoveChild(rep.firstPara, ln)
		}
		if rep.firstPara.ChildCount() == 0 {
			rep.bq.RemoveChild(rep.bq, rep.firstPara)
		}
		callout := &alertCalloutNode{
			KindName: rep.kind,
			Title:    rep.title,
		}
		for c := rep.bq.FirstChild(); c != nil; {
			next := c.NextSibling()
			rep.bq.RemoveChild(rep.bq, c)
			callout.AppendChild(callout, c)
			c = next
		}
		if parent := rep.bq.Parent(); parent != nil {
			parent.ReplaceChild(parent, rep.bq, callout)
		}
	}
}

type editorialCalloutBlockquoteTransformer struct{}

func extractPlainTextPrefix(n ast.Node, source []byte, limit int) string {
	var b strings.Builder
	_ = ast.Walk(n, func(cur ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering || b.Len() >= limit {
			return ast.WalkContinue, nil
		}
		switch v := cur.(type) {
		case *ast.Text:
			b.Write(v.Segment.Value(source))
			if v.SoftLineBreak() || v.HardLineBreak() {
				b.WriteByte(' ')
			}
		case *ast.String:
			b.Write(v.Value)
		case *ast.CodeSpan:
			for c := v.FirstChild(); c != nil; c = c.NextSibling() {
				if t, ok := c.(*ast.Text); ok {
					b.Write(t.Segment.Value(source))
				}
			}
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	return strings.TrimSpace(b.String())
}

func classifyEditorialCallout(rawTag string) string {
	switch strings.ToUpper(strings.Join(strings.Fields(rawTag), " ")) {
	case "COMMENT":
		return "comment"
	case "TODO":
		return "todo"
	case "UPDATE":
		return "update"
	case "DECISION":
		return "decision"
	case "QUESTION", "OPEN QUESTION":
		return "question"
	case "DRAFT", "ARCHIVE", "ARCHIVED":
		return "archive"
	default:
		return ""
	}
}

func editorialCalloutBadgeLabel(kind, rawTag string) string {
	upper := strings.ToUpper(strings.Join(strings.Fields(rawTag), " "))
	switch kind {
	case "todo":
		return "TODO"
	case "comment":
		return "Comment"
	case "update":
		return "Update"
	case "decision":
		return "Decision"
	case "question":
		if upper == "OPEN QUESTION" {
			return "Open Question"
		}
		return "Question"
	case "archive":
		if upper == "DRAFT" {
			return "Draft"
		}
		return "Archived"
	default:
		return upper
	}
}

func parseEditorialCalloutMeta(rest string) (author, dateISO, dateLabel string) {
	raw := strings.TrimSpace(rest)
	if raw == "" {
		return "", "", ""
	}
	// Split on common metadata separators: middot, bullet, pipe, or spaced dashes
	normalized := strings.NewReplacer("·", "\x1f", "•", "\x1f", "|", "\x1f", " — ", "\x1f", " – ", "\x1f", " - ", "\x1f").Replace(raw)
	parts := strings.Split(normalized, "\x1f")
	var authors []string
	for _, p := range parts {
		tok := strings.TrimSpace(p)
		if tok == "" {
			continue
		}
		if dateISO == "" && isoDateTokenRe.MatchString(tok) {
			if parsed, err := time.Parse("2006-01-02", tok); err == nil {
				dateISO = tok
				dateLabel = parsed.Format("Jan 2, 2006")
				continue
			}
		}
		authors = append(authors, tok)
	}
	return strings.Join(authors, " · "), dateISO, dateLabel
}

func trimLeadingCalloutSeparators(firstPara *ast.Paragraph, source []byte) {
	for first := firstPara.FirstChild(); first != nil; first = firstPara.FirstChild() {
		t, ok := first.(*ast.Text)
		if !ok {
			return
		}
		seg := t.Segment
		val := seg.Value(source)
		i := 0
		for i < len(val) && (val[i] == ':' || val[i] == ' ' || val[i] == '\t') {
			i++
		}
		if i > 0 {
			t.Segment = text.NewSegment(seg.Start+i, seg.Stop)
		}
		if t.Segment.Len() == 0 {
			firstPara.RemoveChild(firstPara, t)
			continue
		}
		return
	}
}

func extractEditorialCalloutFromParagraph(firstPara *ast.Paragraph, source []byte) (kind, badge, author, dateISO, dateLabel string, stripped bool) {
	first := firstPara.FirstChild()
	if first == nil {
		return "", "", "", "", "", false
	}

	// Case 1: Bold lead-in, e.g. **[TODO · Author · 2026-12-08]:** Body...
	if emp, ok := first.(*ast.Emphasis); ok && emp.Level == 2 {
		lead := strings.TrimSpace(extractPlainTextPrefix(emp, source, 240))
		var rawTag, rest string
		if m := editorialCalloutBracketRe.FindStringSubmatch(lead); len(m) == 3 {
			rawTag, rest = m[1], m[2]
		} else if m := editorialCalloutPlainRe.FindStringSubmatch(lead); len(m) == 3 {
			rawTag, rest = m[1], m[2]
		}
		if rawTag != "" {
			kind = classifyEditorialCallout(rawTag)
			if kind != "" {
				badge = editorialCalloutBadgeLabel(kind, rawTag)
				author, dateISO, dateLabel = parseEditorialCalloutMeta(rest)
				firstPara.RemoveChild(firstPara, emp)
				trimLeadingCalloutSeparators(firstPara, source)
				return kind, badge, author, dateISO, dateLabel, true
			}
		}
	}

	// Case 2: Plain text lead-in, e.g. [TODO · Author · 2026-12-08]: Body...
	if t, ok := first.(*ast.Text); ok {
		seg := t.Segment
		raw := string(seg.Value(source))
		if m := editorialCalloutInlineRe.FindStringSubmatchIndex(raw); len(m) >= 10 && m[0] == 0 {
			var rawTag, rest string
			if m[2] >= 0 {
				rawTag = raw[m[2]:m[3]]
				if m[4] >= 0 {
					rest = raw[m[4]:m[5]]
				}
			} else if m[6] >= 0 {
				rawTag = raw[m[6]:m[7]]
				if m[8] >= 0 {
					rest = raw[m[8]:m[9]]
				}
			}
			kind = classifyEditorialCallout(rawTag)
			if kind != "" {
				badge = editorialCalloutBadgeLabel(kind, rawTag)
				author, dateISO, dateLabel = parseEditorialCalloutMeta(rest)
				t.Segment = text.NewSegment(seg.Start+m[1], seg.Stop)
				if t.Segment.Len() == 0 {
					firstPara.RemoveChild(firstPara, t)
				}
				trimLeadingCalloutSeparators(firstPara, source)
				return kind, badge, author, dateISO, dateLabel, true
			}
		}
	}

	return "", "", "", "", "", false
}

func (t *editorialCalloutBlockquoteTransformer) Transform(doc *ast.Document, reader text.Reader, pc parser.Context) {
	source := reader.Source()
	type pendingSwap struct {
		bq   *ast.Blockquote
		node *editorialCalloutNode
	}
	var swaps []pendingSwap

	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		bq, ok := n.(*ast.Blockquote)
		if !ok {
			return ast.WalkContinue, nil
		}
		firstPara, ok := bq.FirstChild().(*ast.Paragraph)
		if !ok {
			return ast.WalkContinue, nil
		}
		if kind, badge, author, dateISO, dateLabel, ok := extractEditorialCalloutFromParagraph(firstPara, source); ok {
			if firstPara.ChildCount() == 0 {
				bq.RemoveChild(bq, firstPara)
			}
			node := &editorialCalloutNode{
				KindName:  kind,
				Badge:     badge,
				Author:    author,
				DateISO:   dateISO,
				DateLabel: dateLabel,
			}
			swaps = append(swaps, pendingSwap{bq: bq, node: node})
			return ast.WalkSkipChildren, nil
		}

		// Graceful fallback for exotic AST shapes matching editorialCalloutRe
		lead := extractPlainTextPrefix(firstPara, source, 120)
		m := editorialCalloutRe.FindStringSubmatch(lead)
		if len(m) < 3 {
			return ast.WalkContinue, nil
		}
		rawTag := m[1]
		if rawTag == "" {
			rawTag = m[2]
		}
		kind := classifyEditorialCallout(rawTag)
		if kind == "" {
			return ast.WalkContinue, nil
		}
		bq.SetAttributeString("class", []byte("editorial-callout editorial-callout-"+kind))
		bq.SetAttributeString("data-callout", []byte(kind))
		return ast.WalkContinue, nil
	})

	for _, sw := range swaps {
		for c := sw.bq.FirstChild(); c != nil; {
			next := c.NextSibling()
			sw.bq.RemoveChild(sw.bq, c)
			sw.node.AppendChild(sw.node, c)
			c = next
		}
		if parent := sw.bq.Parent(); parent != nil {
			parent.ReplaceChild(parent, sw.bq, sw.node)
		}
	}
}

type ghostbookASTHTMLRenderer struct{}

func (r *ghostbookASTHTMLRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(KindMathBlock, r.renderMathBlock)
	reg.Register(KindMathInline, r.renderMathInline)
	reg.Register(KindMermaidBlock, r.renderMermaidBlock)
	reg.Register(KindSVGBlock, r.renderSVGBlock)
	reg.Register(KindAlertCallout, r.renderAlertCallout)
	reg.Register(KindEditorialCallout, r.renderEditorialCallout)
	reg.Register(extast.KindTable, r.renderTableWrapper)
	reg.Register(ast.KindFencedCodeBlock, r.renderFencedCodeBlock)
	reg.Register(ast.KindRawHTML, r.renderSafeRawHTML)
}

func (r *ghostbookASTHTMLRenderer) renderAlertCallout(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*alertCalloutNode)
	if entering {
		_, _ = w.WriteString(`<div class="callout callout-` + n.KindName + `" role="note"><p class="callout-title">` + n.Title + "</p>\n")
	} else {
		_, _ = w.WriteString("</div>\n")
	}
	return ast.WalkContinue, nil
}

func (r *ghostbookASTHTMLRenderer) renderEditorialCallout(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*editorialCalloutNode)
	if entering {
		dateAttr := ""
		if n.DateISO != "" {
			dateAttr = ` data-callout-date="` + html.EscapeString(n.DateISO) + `"`
		}
		_, _ = w.WriteString(`<blockquote class="editorial-callout editorial-callout-` + n.KindName + `" data-callout="` + n.KindName + `"` + dateAttr + ">\n")
		_, _ = w.WriteString(`<div class="editorial-callout-header"><div class="editorial-callout-header-left"><span class="editorial-callout-badge">` + html.EscapeString(n.Badge) + `</span>`)
		if n.Author != "" {
			_, _ = w.WriteString(`<span class="editorial-callout-author">` + html.EscapeString(n.Author) + `</span>`)
		}
		_, _ = w.WriteString(`</div><div class="editorial-callout-header-right">`)
		if n.DateLabel != "" {
			_, _ = w.WriteString(`<time class="editorial-callout-date" datetime="` + html.EscapeString(n.DateISO) + `" title="` + html.EscapeString(n.DateISO) + `">` + html.EscapeString(n.DateLabel) + `</time>`)
		}
		_, _ = w.WriteString("</div></div>\n<div class=\"editorial-callout-body\">\n")
	} else {
		_, _ = w.WriteString("</div>\n</blockquote>\n")
	}
	return ast.WalkContinue, nil
}

func (r *ghostbookASTHTMLRenderer) renderTableWrapper(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		_, _ = w.WriteString(`<div class="table-outer"><table`)
		if node.Attributes() != nil {
			ghtml.RenderAttributes(w, node, nil)
		}
		_, _ = w.WriteString(">\n")
	} else {
		_, _ = w.WriteString("</table></div>\n")
	}
	return ast.WalkContinue, nil
}

func (r *ghostbookASTHTMLRenderer) renderFencedCodeBlock(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkSkipChildren, nil
	}
	cb := node.(*ast.FencedCodeBlock)
	rawLang := strings.TrimSpace(string(cb.Language(source)))
	langToken := ""
	if rawLang != "" {
		fields := strings.Fields(rawLang)
		if len(fields) > 0 {
			langToken = fields[0]
		}
	}

	var codeBuf bytes.Buffer
	lines := cb.Lines()
	for i := 0; i < lines.Len(); i++ {
		seg := lines.At(i)
		codeBuf.Write(seg.Value(source))
	}
	codeStr := codeBuf.String()

	_, _ = w.WriteString(`<div class="code-frame"><div class="code-header"><span class="code-lang">`)
	if langToken != "" {
		_, _ = w.WriteString(html.EscapeString(langToken))
	}
	_, _ = w.WriteString(`</span><button type="button" class="code-copy-btn" aria-label="Copy code">Copy</button></div>`)

	highlighted := false
	if langToken != "" && len(codeStr) <= maxChromaHighlightBytes {
		if lexer := lexers.Get(langToken); lexer != nil {
			lexer = chroma.Coalesce(lexer)
			if iter, err := lexer.Tokenise(nil, codeStr); err == nil {
				var hlBuf bytes.Buffer
				if fErr := chromaHTMLFormatter.Format(&hlBuf, styles.Fallback, iter); fErr == nil {
					_, _ = w.Write(hlBuf.Bytes())
					highlighted = true
				}
			}
		}
	}
	if !highlighted {
		_, _ = w.WriteString(`<pre class="chroma"><code>` + html.EscapeString(codeStr) + `</code></pre>`)
	}
	_, _ = w.WriteString("</div>\n")
	return ast.WalkSkipChildren, nil
}

func (r *ghostbookASTHTMLRenderer) renderSafeRawHTML(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkSkipChildren, nil
	}
	n := node.(*ast.RawHTML)
	var buf bytes.Buffer
	for i := 0; i < n.Segments.Len(); i++ {
		seg := n.Segments.At(i)
		buf.Write(seg.Value(source))
	}
	raw := strings.TrimSpace(buf.String())
	if safeInlineTagRe.MatchString(raw) {
		lower := strings.ToLower(raw)
		if strings.HasPrefix(lower, "<br") {
			_, _ = w.WriteString("<br>")
		} else {
			_, _ = w.WriteString(strings.NewReplacer(" ", "", "\t", "", "\n", "", "\r", "").Replace(lower))
		}
	}
	return ast.WalkSkipChildren, nil
}

func (r *ghostbookASTHTMLRenderer) renderMathBlock(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	n := node.(*mathBlockNode)
	formula := sanitizeLaTeXMath(strings.TrimSpace(n.buf.String()))
	_, _ = w.WriteString(`<p>\[` + formula + `\]</p>` + "\n")
	return ast.WalkContinue, nil
}

func (r *ghostbookASTHTMLRenderer) renderMathInline(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	n := node.(*mathInlineNode)
	formula := sanitizeLaTeXMath(n.Formula)
	if n.Display {
		_, _ = w.WriteString(`\[` + formula + `\]`)
	} else {
		_, _ = w.WriteString(`\(` + formula + `\)`)
	}
	return ast.WalkContinue, nil
}

func (r *ghostbookASTHTMLRenderer) renderMermaidBlock(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	n := node.(*mermaidBlockNode)
	_, _ = w.WriteString(`<div class="mermaid-container"><pre class="mermaid">` + mermaidEscaper.Replace(n.Source) + `</pre></div>` + "\n")
	return ast.WalkContinue, nil
}

func formatSlidePrintRef(order, total int, title string) string {
	if order <= 0 {
		order = 1
	}
	var label string
	if total > 1 {
		label = fmt.Sprintf("Slide %d of %d", order, total)
	} else {
		label = fmt.Sprintf("Slide %d", order)
	}
	if t := strings.TrimSpace(title); t != "" {
		label += " · " + t
	}
	return fmt.Sprintf("%s — printed on landscape page %d", label, order)
}

func (r *ghostbookASTHTMLRenderer) renderSVGBlock(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	n := node.(*svgBlockNode)
	fig, err := n.Figure, n.SanitizeErr
	if fig == nil && err == nil {
		fig, err = SanitizeSVG(n.Source)
	}
	if err != nil {
		_, _ = w.WriteString(`<div class="callout callout-caution svg-figure-error" role="note"><p class="callout-title">Invalid SVG Figure</p><p>` + html.EscapeString(err.Error()) + `</p></div>` + "\n")
		return ast.WalkContinue, nil
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(fig.SanitizedSVG))
	altAttr := html.EscapeString(fig.AltText)
	idxAttr := strconv.Itoa(n.Index)
	figClass := "svg-figure"
	extraAttrs := ""
	if n.Variant == "slide" {
		figClass = "svg-figure svg-figure-slide"
		extraAttrs = ` data-svg-variant="slide"`
		if fig.Title != "" {
			extraAttrs += ` data-svg-title="` + html.EscapeString(fig.Title) + `"`
		}
		printRef := formatSlidePrintRef(n.SlideOrder, n.SlideTotal, fig.Title)
		extraAttrs += ` data-svg-print-ref="` + html.EscapeString(printRef) + `"`
	}
	_, _ = w.WriteString(`<figure class="` + figClass + `" data-svg-index="` + idxAttr + `"` + extraAttrs + `><img class="svg-figure-img" src="data:image/svg+xml;base64,` + encoded + `" alt="` + altAttr + `" decoding="async"></figure>` + "\n")
	return ast.WalkContinue, nil
}

type ghostbookASTExtension struct{}

func (e *ghostbookASTExtension) Extend(m goldmark.Markdown) {
	m.Parser().AddOptions(
		parser.WithBlockParsers(
			util.Prioritized(&mathBlockParser{}, 50),
		),
		parser.WithInlineParsers(
			util.Prioritized(&mathInlineParser{}, 50),
		),
		parser.WithASTTransformers(
			util.Prioritized(&mermaidASTTransformer{}, 50),
			util.Prioritized(&svgASTTransformer{}, 55),
			util.Prioritized(&githubAlertASTTransformer{}, 60),
			util.Prioritized(&editorialCalloutBlockquoteTransformer{}, 70),
		),
	)
	m.Renderer().AddOptions(
		renderer.WithNodeRenderers(
			util.Prioritized(&ghostbookASTHTMLRenderer{}, 50),
		),
	)
}

// ChapterHeadingAnchor represents a parsed Markdown H2/H3 heading and its exact Goldmark-generated HTML id.
type ChapterHeadingAnchor struct {
	Level int
	Text  string
	ID    string
}

func extractHeadingPlainText(h *ast.Heading, source []byte) string {
	var b strings.Builder
	_ = ast.Walk(h, func(cur ast.Node, childEntering bool) (ast.WalkStatus, error) {
		if !childEntering {
			return ast.WalkContinue, nil
		}
		switch v := cur.(type) {
		case *ast.Text:
			b.Write(v.Segment.Value(source))
			if v.SoftLineBreak() || v.HardLineBreak() {
				b.WriteByte(' ')
			}
		case *ast.String:
			b.Write(v.Value)
		case *ast.CodeSpan:
			for c := v.FirstChild(); c != nil; c = c.NextSibling() {
				if t, ok := c.(*ast.Text); ok {
					b.Write(t.Segment.Value(source))
				}
			}
			return ast.WalkSkipChildren, nil
		case *mathInlineNode:
			b.WriteString(v.Formula)
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	hText := strings.Join(strings.Fields(strings.TrimSpace(b.String())), " ")
	if hText == "" {
		var raw bytes.Buffer
		lines := h.Lines()
		for i := 0; i < lines.Len(); i++ {
			seg := lines.At(i)
			raw.Write(seg.Value(source))
		}
		hText = strings.TrimSpace(raw.String())
	}
	hText = strings.ReplaceAll(hText, `\$`, `$`)
	hText = strings.ReplaceAll(hText, `\~`, `~`)
	return hText
}

// ExtractHeadingAnchors parses md with GhostBook's exact Goldmark engine and returns
// every H2/H3 heading in document order together with its rendered plain text and exact HTML id attribute.
func ExtractHeadingAnchors(md string) []ChapterHeadingAnchor {
	source := []byte(md)
	reader := text.NewReader(source)
	doc := mdEngine.Parser().Parse(reader)
	var out []ChapterHeadingAnchor
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		h, ok := n.(*ast.Heading)
		if !ok || (h.Level != 2 && h.Level != 3) {
			return ast.WalkContinue, nil
		}
		if _, isTopLevel := h.Parent().(*ast.Document); !isTopLevel {
			return ast.WalkSkipChildren, nil
		}
		idStr := ""
		if rawID, found := h.AttributeString("id"); found {
			switch v := rawID.(type) {
			case []byte:
				idStr = string(v)
			case string:
				idStr = v
			}
		}
		out = append(out, ChapterHeadingAnchor{
			Level: h.Level,
			Text:  extractHeadingPlainText(h, source),
			ID:    idStr,
		})
		return ast.WalkSkipChildren, nil
	})
	return out
}

func extractHeadingsFromAST(doc ast.Node, source []byte) (string, []string) {
	var title string
	var headings []string

	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		h, ok := n.(*ast.Heading)
		if !ok || h.Level > 3 {
			return ast.WalkContinue, nil
		}
		hText := extractHeadingPlainText(h, source)
		if title == "" && h.Level == 1 {
			title = hText
		}
		headings = append(headings, hText)
		return ast.WalkSkipChildren, nil
	})

	if title == "" && len(headings) > 0 {
		title = headings[0]
	}
	return title, headings
}

func ExtractMermaidDiagrams(md string) []string {
	source := []byte(md)
	reader := text.NewReader(source)
	doc := mdEngine.Parser().Parse(reader)
	var diagrams []string
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if m, ok := n.(*mermaidBlockNode); ok {
			diagrams = append(diagrams, strings.TrimSpace(m.Source))
		}
		return ast.WalkContinue, nil
	})
	return diagrams
}

// ExtractSVGFigures extracts all renderable fenced ```svg blocks from a chapter's Markdown
// in document order. Raw source strings are returned so callers can sanitize or lint them.
func ExtractSVGFigures(md string) []string {
	source := []byte(md)
	reader := text.NewReader(source)
	doc := mdEngine.Parser().Parse(reader)
	var figures []string
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if s, ok := n.(*svgBlockNode); ok {
			figures = append(figures, strings.TrimSpace(s.Source))
		}
		return ast.WalkContinue, nil
	})
	return figures
}

func RenderMarkdownToHTML(md string) (template.HTML, string, []string, int32, error) {
	source := []byte(md)
	reader := text.NewReader(source)
	doc := mdEngine.Parser().Parse(reader)
	title, headings := extractHeadingsFromAST(doc, source)

	var buf bytes.Buffer
	if err := mdEngine.Renderer().Render(&buf, source, doc); err != nil {
		return "", "", nil, 0, fmt.Errorf("goldmark render: %w", err)
	}
	rawHTML := buf.String()

	// Normalize relative Markdown chapter links (e.g. href="01-system-architecture.md") to /chapters/<slug>
	rawHTML = relativeMDLinkRe.ReplaceAllString(rawHTML, `href="/chapters/$1$2"`)

	words := int32(len(strings.Fields(md)))
	return template.HTML(rawHTML), title, headings, words, nil
}

var (
	relativeMDLinkRe     = regexp.MustCompile(`href="(?:\./)?([a-z0-9][a-z0-9-]*)\.md(#[^"]*)?"`)
	summaryPartHeadingRe = regexp.MustCompile(`^#{1,3}\s+(.+?)\s*$`)
	summaryBulletLinkRe  = regexp.MustCompile(`^([ \t]*)[-*+]\s+\[([^\]]+)\]\(([^)]+\.md)\)\s*$`)
	summaryPlainLinkRe   = regexp.MustCompile(`^\s*\[([^\]]+)\]\(([^)]+\.md)\)\s*$`)
)

// ParseSummaryMarkdown parses an mdBook-compatible src/SUMMARY.md file into ordered
// SummaryEntry records with first-class Part headers (# Part I — ...), indentation
// depth, parent slug tracking, and hierarchical chapter numbering (1, 1.1, 1.2, 2).
func ParseSummaryMarkdown(summaryText string) []SummaryEntry {
	lines := strings.Split(summaryText, "\n")
	var entries []SummaryEntry
	seen := make(map[string]bool)

	currentPart := ""
	pendingNewPart := false
	var counters [4]int
	var parentByDepth [4]string
	var indentStack []int

	for _, rawLine := range lines {
		line := strings.TrimRight(rawLine, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}

		if m := summaryPartHeadingRe.FindStringSubmatch(trimmed); len(m) == 2 {
			heading := strings.TrimSpace(m[1])
			lower := strings.ToLower(heading)
			if lower != "summary" && lower != "table of contents" {
				currentPart = heading
				pendingNewPart = true
				indentStack = indentStack[:0]
			}
			continue
		}

		if m := summaryBulletLinkRe.FindStringSubmatch(line); len(m) == 4 {
			indentRaw := strings.ReplaceAll(m[1], "\t", "  ")
			indentCols := len(indentRaw)
			// Resolve nesting depth from actual indentation levels so both 2-space and 4-space
			// nested Markdown lists produce contiguous depths (0 -> 1 -> 2 -> 3) with valid ParentSlug.
			for len(indentStack) > 0 && indentCols < indentStack[len(indentStack)-1] {
				indentStack = indentStack[:len(indentStack)-1]
			}
			if len(indentStack) == 0 || indentCols > indentStack[len(indentStack)-1] {
				indentStack = append(indentStack, indentCols)
			}
			depth := int32(len(indentStack) - 1)
			if depth > 3 {
				depth = 3
			}
			title := strings.TrimSpace(m[2])
			slug := strings.TrimSuffix(strings.TrimSpace(m[3]), ".md")
			slug = strings.TrimPrefix(slug, "./")
			slug = strings.TrimPrefix(slug, "src/")
			if slug == "" || seen[slug] {
				continue
			}
			seen[slug] = true

			counters[depth]++
			for d := depth + 1; d < 4; d++ {
				counters[d] = 0
				parentByDepth[d] = ""
			}
			parentByDepth[depth] = slug

			parentSlug := ""
			if depth > 0 {
				parentSlug = parentByDepth[depth-1]
			}

			var numParts []string
			for d := int32(0); d <= depth; d++ {
				n := counters[d]
				if n == 0 {
					n = 1
				}
				numParts = append(numParts, fmt.Sprintf("%d", n))
			}

			entries = append(entries, SummaryEntry{
				Slug:          slug,
				SummaryTitle:  title,
				PartTitle:     currentPart,
				StartsNewPart: pendingNewPart,
				Depth:         depth,
				ParentSlug:    parentSlug,
				NumberLabel:   strings.Join(numParts, "."),
			})
			pendingNewPart = false
			continue
		}

		if m := summaryPlainLinkRe.FindStringSubmatch(trimmed); len(m) == 3 {
			title := strings.TrimSpace(m[1])
			slug := strings.TrimSuffix(strings.TrimSpace(m[2]), ".md")
			slug = strings.TrimPrefix(slug, "./")
			slug = strings.TrimPrefix(slug, "src/")
			if slug == "" || seen[slug] {
				continue
			}
			seen[slug] = true
			parentByDepth[0] = slug
			entries = append(entries, SummaryEntry{
				Slug:          slug,
				SummaryTitle:  title,
				PartTitle:     currentPart,
				StartsNewPart: pendingNewPart,
				Depth:         0,
				ParentSlug:    "",
				NumberLabel:   "",
			})
			pendingNewPart = false
		}
	}

	return entries
}
