package engine

import (
	"context"
	"fmt"
	"strings"

	"github.com/wjkoh/ghostbook/internal/store"
)

// ErrPermissionDenied is returned when an authenticated author lacks the required scope
// or allowed_chapter_prefixes permission for an operation.
var ErrPermissionDenied = store.ErrPermissionDenied

func requireReadScope(ctx context.Context) error {
	a := AuthorFromContext(ctx)
	if a == nil {
		return nil
	}
	if !a.CanRead() {
		return fmt.Errorf("%w: author %q lacks required scope %q", ErrPermissionDenied, a.ID, store.ScopeRead)
	}
	return nil
}

func requireWriteChapterScope(ctx context.Context, slugs ...string) error {
	a := AuthorFromContext(ctx)
	if a == nil {
		return nil
	}
	if !a.HasScope(store.ScopeWriteChapters) {
		return fmt.Errorf("%w: author %q lacks required scope %q", ErrPermissionDenied, a.ID, store.ScopeWriteChapters)
	}
	for _, slug := range slugs {
		if !a.CanWriteChapter(slug) {
			return fmt.Errorf("%w: author %q is not permitted to write chapter %q (allowed_chapter_prefixes: %s)",
				ErrPermissionDenied, a.ID, slug, strings.Join(a.AllowedChapterPrefixes, ", "))
		}
	}
	return nil
}

func requireWriteOntologyScope(ctx context.Context) error {
	a := AuthorFromContext(ctx)
	if a == nil {
		return nil
	}
	if !a.CanWriteOntology() {
		return fmt.Errorf("%w: author %q lacks required scope %q", ErrPermissionDenied, a.ID, store.ScopeWriteOntology)
	}
	return nil
}
