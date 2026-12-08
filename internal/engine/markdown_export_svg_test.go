package engine_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/wjkoh/ghostbook/internal/engine"
)

func TestAssembleFullBookMarkdown_CollapsesSVGToPinnedURLs(t *testing.T) {
	ctx := context.Background()
	eng, _ := setupTestEngine(t)

	const chartV1 = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 400 200"><title>Q4 [Draft] Flows</title><desc>Peer inflows comparing Bitwise and BlackRock.</desc><rect x="0" y="0" width="400" height="200" fill="#fff"/></svg>`
	const slideV1 = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 960 540"><title>Executive Deck Slide</title><desc>Board summary of Q4 targets.</desc><rect x="0" y="0" width="960" height="540" fill="#fff"/></svg>`
	const tildeChart = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 200 100" aria-label="Tilde Fallback Label"><rect x="0" y="0" width="200" height="100" fill="#eee"/></svg>`
	const rawLiteral = `<svg viewBox="0 0 10 10"><circle cx="5" cy="5" r="4"/></svg>`

	chapterMD := strings.Join([]string{
		"# Chapter 9: Visual Charts & Diagrams",
		"",
		"Outer four-backtick doc example must NOT collapse or shift figure numbers:",
		"",
		"````markdown",
		"```svg",
		"<svg viewBox=\"0 0 20 20\"><title>Nested Doc Example</title><rect width=\"20\" height=\"20\"/></svg>",
		"```",
		"````",
		"",
		"Real figure 1:",
		"",
		"```svg",
		chartV1,
		"```",
		"",
		"Real figure 2 (slide):",
		"",
		"```svg slide",
		slideV1,
		"```",
		"",
		"Literal SVG code block must stay verbatim:",
		"",
		"```svg raw",
		rawLiteral,
		"```",
		"",
		"Real figure 3 (tilde fence, aria-label only, no desc):",
		"",
		"~~~svg",
		tildeChart,
		"~~~",
		"",
	}, "\n")

	created, err := eng.CreateChapter(ctx, &engine.CreateChapterInput{
		Slug:            "09-visual-charts",
		Title:           "Chapter 9: Visual Charts & Diagrams",
		InitialMarkdown: chapterMD,
		CommitMessage:   "Add chapter with svg, svg slide, svg raw, nested, and tilde fences",
	})
	if err != nil {
		t.Fatalf("CreateChapter: %v", err)
	}
	v1SHA := created.NewRevisionSHA

	full, err := eng.AssembleFullBookMarkdown(ctx, "")
	if err != nil {
		t.Fatalf("AssembleFullBookMarkdown: %v", err)
	}

	wantFig1 := fmt.Sprintf("![Q4 \\[Draft\\] Flows](https://docs.example.com/rev/%s/chapters/09-visual-charts/figures/1.svg)\n*Figure 1 Description: Peer inflows comparing Bitwise and BlackRock.*", v1SHA)
	wantFig2 := fmt.Sprintf("![Executive Deck Slide](https://docs.example.com/rev/%s/chapters/09-visual-charts/figures/2.svg)\n*Slide 1 Description: Board summary of Q4 targets.*", v1SHA)
	wantFig3 := fmt.Sprintf("![Tilde Fallback Label](https://docs.example.com/rev/%s/chapters/09-visual-charts/figures/3.svg)", v1SHA)

	for _, want := range []string{
		wantFig1,
		wantFig2,
		wantFig3,
		"```svg raw\n" + rawLiteral + "\n```",
		"<title>Nested Doc Example</title>",
	} {
		if !strings.Contains(full.Markdown, want) {
			t.Fatalf("expected collapsed full-book export to contain:\n%s\n\ngot excerpt:\n%s", want, full.Markdown[strings.Index(full.Markdown, "09-visual-charts"):])
		}
	}

	// Raw XML of rendered figures 1..3 must be stripped from default export
	for _, forbidden := range []string{
		`<rect x="0" y="0" width="400" height="200"`,
		`<rect x="0" y="0" width="960" height="540"`,
		`<rect x="0" y="0" width="200" height="100"`,
		"Figure 3 Description:",
	} {
		if strings.Contains(full.Markdown, forbidden) {
			t.Fatalf("expected default full-book export NOT to contain %q", forbidden)
		}
	}

	// ?raw=exact (rawExact=true) preserves raw SVG XML verbatim
	rawFull, err := eng.AssembleFullBookMarkdownWithOptions(ctx, "", true)
	if err != nil {
		t.Fatalf("AssembleFullBookMarkdownWithOptions(rawExact=true): %v", err)
	}
	if !strings.Contains(rawFull.Markdown, chartV1) || !strings.Contains(rawFull.Markdown, slideV1) {
		t.Fatalf("expected rawExact=true full-book export to retain verbatim inline SVG XML")
	}

	// Historical snapshot immutability: patch Chart V1 -> Chart V2 and verify historical v1SHA export still pins V1
	const chartV2 = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 400 200"><title>Updated V2 Flows</title><desc>Revised numbers after Q4 close.</desc><rect x="0" y="0" width="400" height="200" fill="#000"/></svg>`
	patched, err := eng.PatchChapter(ctx, &engine.PatchChapterInput{
		Slug:          "09-visual-charts",
		OldText:       chartV1,
		NewText:       chartV2,
		CommitMessage: "Update chart 1 to V2",
	})
	if err != nil {
		t.Fatalf("PatchChapter: %v", err)
	}
	v2SHA := patched.NewRevisionSHA

	histFull, err := eng.AssembleFullBookMarkdown(ctx, v1SHA)
	if err != nil {
		t.Fatalf("AssembleFullBookMarkdown(v1SHA): %v", err)
	}
	if !strings.Contains(histFull.Markdown, wantFig1) {
		t.Fatalf("expected historical export at %s to retain V1 pinned figure URL and description", v1SHA)
	}

	headFull, err := eng.AssembleFullBookMarkdown(ctx, "")
	if err != nil {
		t.Fatalf("AssembleFullBookMarkdown(HEAD after V2): %v", err)
	}
	wantV2 := fmt.Sprintf("![Updated V2 Flows](https://docs.example.com/rev/%s/chapters/09-visual-charts/figures/1.svg)\n*Figure 1 Description: Revised numbers after Q4 close.*", v2SHA)
	if !strings.Contains(headFull.Markdown, wantV2) {
		t.Fatalf("expected HEAD export to emit V2 pinned figure URL and description:\n%s", wantV2)
	}
}

func TestAssembleFullBookMarkdown_UnclosedSVGFenceAtEOF(t *testing.T) {
	ctx := context.Background()
	eng, _ := setupTestEngine(t)

	if _, err := eng.CreateChapter(ctx, &engine.CreateChapterInput{
		Slug:            "09-unclosed-svg",
		Title:           "Chapter 9: Unclosed SVG Fence",
		InitialMarkdown: "# Chapter 9: Unclosed SVG Fence\n\n```svg\n<svg viewBox=\"0 0 10 10\"><title>Unclosed</title>",
		CommitMessage:   "Add unclosed svg fence at EOF",
	}); err != nil {
		t.Fatalf("CreateChapter: %v", err)
	}

	full, err := eng.AssembleFullBookMarkdown(ctx, "")
	if err != nil {
		t.Fatalf("AssembleFullBookMarkdown: %v", err)
	}
	if !strings.Contains(full.Markdown, "<title>Unclosed</title>\n```\n") {
		t.Fatalf("expected unclosed svg fence at EOF to be preserved and safely balanced, got:\n%s", full.Markdown)
	}
}
