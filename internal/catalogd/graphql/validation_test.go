package graphql

import (
	"fmt"
	"strings"
	"testing"
)

func TestValidateQueryComplexity_ValidSimpleQuery(t *testing.T) {
	err := ValidateQueryComplexity(`{ olmpackages { name } }`)
	if err != nil {
		t.Fatalf("expected no error for simple query, got: %v", err)
	}
}

func TestValidateQueryComplexity_ParseError(t *testing.T) {
	err := ValidateQueryComplexity(`{ invalid query {{{{`)
	if err == nil {
		t.Fatal("expected parse error for malformed query")
	}
	if !strings.Contains(err.Error(), "query parse error") {
		t.Errorf("expected 'query parse error' in message, got: %v", err)
	}
}

func TestValidateQueryComplexity_ExceedsDepth(t *testing.T) {
	// Build a query that exceeds maxQueryDepth (10)
	var b strings.Builder
	b.WriteString("{ ")
	for i := 0; i <= maxQueryDepth+1; i++ {
		b.WriteString(fmt.Sprintf("f%d { ", i))
	}
	b.WriteString("leaf")
	for i := 0; i <= maxQueryDepth+1; i++ {
		b.WriteString(" }")
	}
	b.WriteString(" }")

	err := ValidateQueryComplexity(b.String())
	if err == nil {
		t.Fatal("expected depth error")
	}
	if !strings.Contains(err.Error(), "maximum depth") {
		t.Errorf("expected 'maximum depth' in error, got: %v", err)
	}
}

func TestValidateQueryComplexity_WithinDepthLimit(t *testing.T) {
	// Build a query at exactly maxQueryDepth (should pass)
	var b strings.Builder
	b.WriteString("{ ")
	for i := 1; i < maxQueryDepth; i++ {
		b.WriteString(fmt.Sprintf("f%d { ", i))
	}
	b.WriteString("leaf")
	for i := 1; i < maxQueryDepth; i++ {
		b.WriteString(" }")
	}
	b.WriteString(" }")

	err := ValidateQueryComplexity(b.String())
	if err != nil {
		t.Fatalf("query at depth limit should pass, got: %v", err)
	}
}

func TestValidateQueryComplexity_ExceedsAliases(t *testing.T) {
	var b strings.Builder
	b.WriteString("{ ")
	for i := 0; i <= maxQueryAliases; i++ {
		b.WriteString(fmt.Sprintf("a%d: name ", i))
	}
	b.WriteString("}")

	err := ValidateQueryComplexity(b.String())
	if err == nil {
		t.Fatal("expected alias count error")
	}
	if !strings.Contains(err.Error(), "maximum alias count") {
		t.Errorf("expected 'maximum alias count' in error, got: %v", err)
	}
}

func TestValidateQueryComplexity_ExceedsFieldCount(t *testing.T) {
	var b strings.Builder
	b.WriteString("{ ")
	for i := 0; i <= maxQueryFields; i++ {
		b.WriteString(fmt.Sprintf("f%d ", i))
	}
	b.WriteString("}")

	err := ValidateQueryComplexity(b.String())
	if err == nil {
		t.Fatal("expected field count error")
	}
	if !strings.Contains(err.Error(), "maximum field count") {
		t.Errorf("expected 'maximum field count' in error, got: %v", err)
	}
}

func TestValidateQueryComplexity_WithFragments(t *testing.T) {
	query := `
		fragment PkgFields on OlmPackage {
			name
			defaultChannel
		}
		{
			olmpackages {
				...PkgFields
			}
		}
	`
	err := ValidateQueryComplexity(query)
	if err != nil {
		t.Fatalf("expected no error for query with fragments, got: %v", err)
	}
}

func TestValidateQueryComplexity_WithInlineFragment(t *testing.T) {
	query := `
		{
			olmpackages {
				... on OlmPackage {
					name
				}
			}
		}
	`
	err := ValidateQueryComplexity(query)
	if err != nil {
		t.Fatalf("expected no error for query with inline fragment, got: %v", err)
	}
}

func TestValidateQueryComplexity_EmptyQuery(t *testing.T) {
	err := ValidateQueryComplexity(`{ __typename }`)
	if err != nil {
		t.Fatalf("expected no error for minimal query, got: %v", err)
	}
}

func TestValidateQueryComplexity_DuplicateFragmentSpreadSkipped(t *testing.T) {
	query := `
		fragment F on OlmPackage {
			name
		}
		{
			olmpackages {
				...F
				...F
			}
		}
	`
	err := ValidateQueryComplexity(query)
	if err != nil {
		t.Fatalf("expected no error with duplicate fragment spreads, got: %v", err)
	}
}

// numbered formats each number from 1 to n with format and joins the results.
func numbered(format string, n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, format, i)
	}
	return b.String()
}

// The executor expands a fragment again under every field that spreads it, so
// the check has to count it each time, as if its selections were inline.
func TestValidateQueryComplexity_CountsFragmentUnderEachField(t *testing.T) {
	tests := []struct {
		name    string
		query   string
		wantErr string
	}{
		{
			name:    "fragment aliases spread under 25 root aliases",
			query:   "fragment F on OlmPackage { " + numbered("a%d: name ", 25) + "} { " + numbered("p%d: olmpackages { ...F } ", 25) + "}",
			wantErr: "maximum alias count",
		},
		{
			name:    "same aliases written inline",
			query:   "{ " + numbered("p%d: olmpackages { "+numbered("a%d: name ", 25)+"} ", 25) + "}",
			wantErr: "maximum alias count",
		},
		{
			name:    "fragment fields spread under 10 root aliases",
			query:   "fragment F on OlmPackage { " + numbered("f%d ", 50) + "} { " + numbered("p%d: olmpackages { ...F } ", 10) + "}",
			wantErr: "maximum field count",
		},
		{
			name:    "fragment spread through another fragment",
			query:   "fragment F on OlmPackage { ...G } fragment G on OlmPackage { " + numbered("a%d: name ", 25) + "} { " + numbered("p%d: olmpackages { ...F } ", 25) + "}",
			wantErr: "maximum alias count",
		},
		{
			name:  "fragment spread twice in one selection set",
			query: "fragment F on OlmPackage { " + numbered("a%d: name ", 30) + "} { olmpackages { ...F ...F } }",
		},
		{
			name:  "fragment cycle in one selection set",
			query: "fragment A on OlmPackage { name ...B } fragment B on OlmPackage { ...A } { olmpackages { ...A } }",
		},
		{
			name:    "fragment that spreads itself under a field",
			query:   "fragment F on OlmPackage { name bundles { ...F } } { olmpackages { ...F } }",
			wantErr: "maximum depth",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateQueryComplexity(tt.query)
			if tt.wantErr == "" {
				if err != nil {
					t.Errorf("ValidateQueryComplexity() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("ValidateQueryComplexity() = %v, want error containing %q", err, tt.wantErr)
			}
		})
	}
}

// nestedFields returns the fields from to to, each nested in the previous one,
// with a leaf field in the last.
func nestedFields(from, to int) string {
	var b strings.Builder
	for i := from; i <= to; i++ {
		fmt.Fprintf(&b, "f%d { ", i)
	}
	b.WriteString("leaf")
	for i := from; i <= to; i++ {
		b.WriteString(" }")
	}
	return b.String()
}

// Fragments add no level to the response, so moving levels into a fragment
// must not change the depth the check sees.
func TestValidateQueryComplexity_FragmentsAddNoDepth(t *testing.T) {
	tests := []struct {
		name    string
		query   string
		wantErr string
	}{
		{
			name:  "levels 2 to 10 in a fragment",
			query: "fragment F on OlmPackage { " + nestedFields(2, 9) + " } { f1 { ...F } }",
		},
		{
			name:  "levels 2 to 10 in an inline fragment",
			query: "{ f1 { ... on OlmPackage { " + nestedFields(2, 9) + " } } }",
		},
		{
			name:    "levels 2 to 11 in a fragment",
			query:   "fragment F on OlmPackage { " + nestedFields(2, 10) + " } { f1 { ...F } }",
			wantErr: "maximum depth",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateQueryComplexity(tt.query)
			if tt.wantErr == "" {
				if err != nil {
					t.Errorf("ValidateQueryComplexity() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("ValidateQueryComplexity() = %v, want error containing %q", err, tt.wantErr)
			}
		})
	}
}
