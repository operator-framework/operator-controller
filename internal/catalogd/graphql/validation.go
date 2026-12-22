package graphql

import (
	"fmt"

	"github.com/graphql-go/graphql/language/ast"
	"github.com/graphql-go/graphql/language/parser"
)

const (
	maxQueryDepth     = 10
	maxQueryAliases   = 50
	maxQueryFields    = 500
	maxQueryFragments = 100
)

type queryComplexity struct {
	aliases      int
	fields       int
	fragmentUses int
	fragments    map[string]*ast.FragmentDefinition
	used         map[string]bool
}

// ValidateQueryComplexity parses the query AST and rejects it if it exceeds
// depth, alias, total field count or fragment count thresholds, or if it
// defines a fragment that no operation spreads. A fragment is counted as if
// its selections were written out wherever it is spread.
func ValidateQueryComplexity(query string) error {
	doc, err := parser.Parse(parser.ParseParams{Source: query})
	if err != nil {
		return fmt.Errorf("query parse error: %w", err)
	}

	c := &queryComplexity{
		fragments: make(map[string]*ast.FragmentDefinition),
		used:      make(map[string]bool),
	}
	for _, def := range doc.Definitions {
		if frag, ok := def.(*ast.FragmentDefinition); ok {
			c.fragments[frag.Name.Value] = frag
		}
	}
	for _, def := range doc.Definitions {
		if op, ok := def.(*ast.OperationDefinition); ok {
			if err := c.walkSelectionSet(op.SelectionSet, 1); err != nil {
				return err
			}
		}
	}
	// graphql-go validates every fragment before it reports the unused ones,
	// and the walk above never sees them.
	for _, def := range doc.Definitions {
		if frag, ok := def.(*ast.FragmentDefinition); ok && !c.used[frag.Name.Value] {
			return fmt.Errorf("fragment %q is never used", frag.Name.Value)
		}
	}
	return nil
}

// walkSelectionSet counts the fields and aliases in ss and walks every
// fragment spread in place. Only fields add a level of depth: the selections
// of a fragment merge into the selection set that holds it. Every fragment
// spread and inline fragment also counts against maxQueryFragments, which
// stops the walk when fragments spread each other through many paths or in a
// cycle.
func (c *queryComplexity) walkSelectionSet(ss *ast.SelectionSet, depth int) error {
	if ss == nil {
		return nil
	}
	if depth > maxQueryDepth {
		return fmt.Errorf("query exceeds maximum depth of %d", maxQueryDepth)
	}

	for _, sel := range ss.Selections {
		switch s := sel.(type) {
		case *ast.Field:
			c.fields++
			if c.fields > maxQueryFields {
				return fmt.Errorf("query exceeds maximum field count of %d", maxQueryFields)
			}
			if s.Alias != nil && s.Alias.Value != "" {
				c.aliases++
				if c.aliases > maxQueryAliases {
					return fmt.Errorf("query exceeds maximum alias count of %d", maxQueryAliases)
				}
			}
			if err := c.walkSelectionSet(s.SelectionSet, depth+1); err != nil {
				return err
			}
		case *ast.InlineFragment:
			if err := c.countFragmentUse(); err != nil {
				return err
			}
			if err := c.walkSelectionSet(s.SelectionSet, depth); err != nil {
				return err
			}
		case *ast.FragmentSpread:
			if err := c.countFragmentUse(); err != nil {
				return err
			}
			c.used[s.Name.Value] = true
			if frag, ok := c.fragments[s.Name.Value]; ok {
				if err := c.walkSelectionSet(frag.SelectionSet, depth); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// countFragmentUse counts one fragment spread or inline fragment against
// maxQueryFragments.
func (c *queryComplexity) countFragmentUse() error {
	c.fragmentUses++
	if c.fragmentUses > maxQueryFragments {
		return fmt.Errorf("query exceeds maximum fragment count of %d", maxQueryFragments)
	}
	return nil
}
