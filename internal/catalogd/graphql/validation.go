package graphql

import (
	"fmt"

	"github.com/graphql-go/graphql/language/ast"
	"github.com/graphql-go/graphql/language/parser"
)

const (
	maxQueryDepth   = 10
	maxQueryAliases = 50
	maxQueryFields  = 500
)

type queryComplexity struct {
	aliases   int
	fields    int
	fragments map[string]*ast.FragmentDefinition
}

// ValidateQueryComplexity parses the query AST and rejects it if it exceeds
// depth, alias, or total field count thresholds.
func ValidateQueryComplexity(query string) error {
	doc, err := parser.Parse(parser.ParseParams{Source: query})
	if err != nil {
		return fmt.Errorf("query parse error: %w", err)
	}

	c := &queryComplexity{
		fragments: make(map[string]*ast.FragmentDefinition),
	}
	for _, def := range doc.Definitions {
		if frag, ok := def.(*ast.FragmentDefinition); ok {
			c.fragments[frag.Name.Value] = frag
		}
	}
	for _, def := range doc.Definitions {
		if op, ok := def.(*ast.OperationDefinition); ok {
			if err := c.walkSelectionSet(op.SelectionSet, 1, make(map[string]bool)); err != nil {
				return err
			}
		}
	}
	return nil
}

// walkSelectionSet counts the fields and aliases in ss. visited holds the
// fragments already spread at this level of the response: like the executor,
// a fragment is expanded once per level, and again under every field that
// spreads it.
func (c *queryComplexity) walkSelectionSet(ss *ast.SelectionSet, depth int, visited map[string]bool) error {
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
			if err := c.walkSelectionSet(s.SelectionSet, depth+1, make(map[string]bool)); err != nil {
				return err
			}
		case *ast.InlineFragment:
			// Fragments add no level to the response, so they keep the depth.
			if err := c.walkSelectionSet(s.SelectionSet, depth, visited); err != nil {
				return err
			}
		case *ast.FragmentSpread:
			name := s.Name.Value
			if visited[name] {
				continue
			}
			visited[name] = true
			if frag, ok := c.fragments[name]; ok {
				if err := c.walkSelectionSet(frag.SelectionSet, depth, visited); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
