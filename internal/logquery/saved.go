package logquery

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/rootlyhq/rootly-cli/internal/config"
)

const savedFile = "log-queries.yaml"

var savedName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Saved returns the user's saved queries by name.
func Saved() (map[string]string, error) {
	queries := map[string]string{}
	if err := config.ReadData(savedFile, &queries); err != nil {
		return nil, fmt.Errorf("failed to read saved queries: %w", err)
	}
	return queries, nil
}

// Save stores a query that Expand replaces @name with.
func Save(name, query string) error {
	if !savedName.MatchString(name) {
		return fmt.Errorf("invalid name %q: use letters, digits, dots, dashes and underscores", name)
	}
	queries, err := Saved()
	if err != nil {
		return err
	}
	// Expanding now keeps saved queries free of references to each other.
	if query, err = Expand(query); err != nil {
		return err
	}
	if query == "" {
		return fmt.Errorf("the query is empty")
	}
	queries[name] = query
	return config.WriteData(savedFile, queries)
}

// Delete removes a saved query.
func Delete(name string) error {
	queries, err := Saved()
	if err != nil {
		return err
	}
	if _, ok := queries[name]; !ok {
		return unknownName(name)
	}
	delete(queries, name)
	return config.WriteData(savedFile, queries)
}

// Expand replaces every @name in a query with the saved query of that name.
// Attribute filters such as @http.status_code:502 stay as they are.
func Expand(query string) (string, error) {
	clauses := Split(query)
	var queries map[string]string
	for i, clause := range clauses {
		name, isReference := strings.CutPrefix(clause, "@")
		if !isReference || !savedName.MatchString(name) {
			continue
		}
		if queries == nil {
			var err error
			if queries, err = Saved(); err != nil {
				return "", err
			}
		}
		saved, ok := queries[name]
		if !ok {
			return "", unknownName(name)
		}
		clauses[i] = saved
	}
	return strings.Join(clauses, " "), nil
}

func unknownName(name string) error {
	return fmt.Errorf("no saved query named %q: run 'rootly logs queries list' to see them", name)
}
