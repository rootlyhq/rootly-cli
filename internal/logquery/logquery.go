// Package logquery builds and edits Observability log queries.
package logquery

import (
	"regexp"
	"slices"
	"strings"
)

var needsQuotes = regexp.MustCompile(`[\s():"]|\*$`)

// Quote returns value in the form that a query matches literally.
func Quote(value string) string {
	if !needsQuotes.MatchString(value) {
		return value
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value) + `"`
}

// Field returns a clause that matches any of the values, or "" without values.
func Field(field string, values ...string) string {
	quoted := make([]string, 0, len(values))
	for _, value := range values {
		if value != "" {
			quoted = append(quoted, Quote(value))
		}
	}
	switch len(quoted) {
	case 0:
		return ""
	case 1:
		return field + ":" + quoted[0]
	default:
		return field + ":(" + strings.Join(quoted, " OR ") + ")"
	}
}

// Split splits a query into clauses on the spaces outside quotes and parentheses.
func Split(query string) []string {
	var clauses []string
	var current strings.Builder
	quoted, escaped, depth := false, false, 0
	for _, r := range query {
		if r == ' ' && !quoted && depth == 0 {
			if current.Len() > 0 {
				clauses = append(clauses, current.String())
				current.Reset()
			}
			continue
		}
		current.WriteRune(r)
		switch {
		case escaped:
			escaped = false
		case quoted && r == '\\':
			escaped = true
		case r == '"':
			quoted = !quoted
		case !quoted && r == '(':
			depth++
		case !quoted && r == ')' && depth > 0:
			depth--
		}
	}
	if current.Len() > 0 {
		clauses = append(clauses, current.String())
	}
	return clauses
}

// SplitLast returns the last clause of a query and everything before it.
func SplitLast(query string) (rest, last string) {
	clauses := Split(query)
	if len(clauses) == 0 {
		return "", ""
	}
	end := len(clauses) - 1
	return strings.Join(clauses[:end], " "), clauses[end]
}

// Keep narrows a query to one field value, replacing earlier filters on that field.
func Keep(query, field, value string) string {
	clauses := slices.DeleteFunc(Split(query), func(clause string) bool {
		return hasField(clause, field) || hasField(clause, "-"+field)
	})
	return strings.Join(append(clauses, Field(field, value)), " ")
}

// Exclude removes one field value from a query's results.
func Exclude(query, field, value string) string {
	clause := Field(field, value)
	clauses := slices.DeleteFunc(Split(query), func(existing string) bool {
		return strings.EqualFold(existing, clause) || strings.EqualFold(existing, "-"+clause)
	})
	return strings.Join(append(clauses, "-"+clause), " ")
}

func hasField(clause, field string) bool {
	name, _, found := strings.Cut(clause, ":")
	return found && strings.EqualFold(name, field)
}

// Text returns the words and phrases that a query searches for in messages.
func Text(query string) []string {
	var terms []string
	for _, clause := range Split(query) {
		if strings.HasPrefix(clause, "-") {
			continue
		}
		if strings.HasPrefix(clause, `"`) {
			clause = strings.TrimSuffix(clause[1:], `"`)
			clause = strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(clause)
		} else if strings.Contains(clause, ":") {
			continue
		}
		if clause = strings.TrimRight(clause, "*"); clause != "" {
			terms = append(terms, clause)
		}
	}
	return terms
}
