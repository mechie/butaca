package hardcover

import (
	"context"
	"fmt"
	"regexp"
	"strconv"

	"github.com/mechie/butaca/internal/provider"
)

var slug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,200}$`)

const slugQuery = `query ($slug: String!) { books(where: {slug: {_eq: $slug}}, limit: 1) { id } }`

var _ provider.Resolver = (*Source)(nil)

// Resolve finds a book by the slug in its hardcover.app/books/<slug> URL.
func (s *Source) Resolve(ctx context.Context, kind, ref string) (typ, id string, err error) {
	if kind != provider.RefSlug || !slug.MatchString(ref) {
		return "", "", fmt.Errorf("hardcover: can't resolve %s %q", kind, ref)
	}
	var resp struct {
		Books []struct {
			ID int `json:"id"`
		} `json:"books"`
	}
	if _, err := s.query(ctx, slugQuery, map[string]any{"slug": ref}, fetchTTL, &resp); err != nil {
		return "", "", err
	}
	if len(resp.Books) == 0 {
		return "", "", provider.ErrNotFound
	}
	return "book", strconv.Itoa(resp.Books[0].ID), nil
}
