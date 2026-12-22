package state

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// builtinPolicies are the canned policies MinIO ships with. They cannot be
// deleted (the server refuses), so they are never pruned.
var builtinPolicies = map[string]bool{
	"readwrite":    true,
	"readonly":     true,
	"writeonly":    true,
	"diagnostics":  true,
	"consoleAdmin": true,
}

// IsBuiltinPolicy reports whether name is a MinIO built-in canned policy.
func IsBuiltinPolicy(name string) bool { return builtinPolicies[name] }

// setKeys are the statement keys whose value is an unordered set: IAM accepts a
// single string or an array, and MinIO returns the elements in arbitrary order.
var setKeys = []string{"Action", "NotAction", "Resource", "NotResource"}

// policyEqual reports whether two IAM policy documents are semantically equal:
// key order, the order of statements and of Action/Resource elements, a string
// vs. a one-element array, and empty Sid/Condition do not matter. Documents
// that cannot be parsed fall back to a JSON comparison.
func policyEqual(a, b []byte) bool {
	ca, errA := canonicalPolicy(a)
	cb, errB := canonicalPolicy(b)
	if errA != nil || errB != nil {
		return jsonEqual(a, b)
	}
	return ca.version == cb.version && slices.Equal(ca.statements, cb.statements)
}

type normalizedPolicy struct {
	version    string
	statements []string
}

// canonicalPolicy re-encodes an IAM policy document in a canonical form.
func canonicalPolicy(doc []byte) (normalizedPolicy, error) {
	var p struct {
		Version   string           `json:"Version"`
		Statement []map[string]any `json:"Statement"`
	}
	if err := json.Unmarshal(doc, &p); err != nil {
		return normalizedPolicy{}, fmt.Errorf("canonical policy: %w", err)
	}

	stmts := make([]string, 0, len(p.Statement))
	for _, st := range p.Statement {
		for _, k := range setKeys {
			if v, ok := st[k]; ok {
				st[k] = sortedSet(v)
			}
		}
		if sid, ok := st["Sid"].(string); ok && sid == "" {
			delete(st, "Sid")
		}
		if cond, ok := st["Condition"].(map[string]any); ok && len(cond) == 0 {
			delete(st, "Condition")
		}
		b, err := json.Marshal(st) // map keys are sorted by encoding/json
		if err != nil {
			return normalizedPolicy{}, fmt.Errorf("canonical policy: %w", err)
		}
		stmts = append(stmts, string(b))
	}
	slices.Sort(stmts)

	return normalizedPolicy{p.Version, stmts}, nil
}

// StatementDiff keeps actions, effects and resources together. Comparing
// global sets would hide permissions moved between statements.
func (p PolicyUpdate) StatementDiff() []string {
	old, a := canonicalPolicy(p.Current.Document)
	next, b := canonicalPolicy(p.Desired.Document)
	if a != nil || b != nil {
		return []string{"! policy document changed (unable to parse statements)"}
	}
	var lines []string
	if old.version != next.version {
		lines = append(lines, fmt.Sprintf("Version: %q → %q", old.version, next.version))
	}
	left, right := old.statements, next.statements
	for len(left) > 0 || len(right) > 0 {
		switch {
		case len(right) == 0 || len(left) > 0 && left[0] < right[0]:
			lines = append(lines, "- "+describeStatement(left[0]))
			left = left[1:]
		case len(left) == 0 || right[0] < left[0]:
			lines = append(lines, "+ "+describeStatement(right[0]))
			right = right[1:]
		default:
			left = left[1:]
			right = right[1:]
		}
	}
	return lines
}

func describeStatement(statement string) string {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(statement), &fields); err != nil {
		return statement
	}
	var parts []string
	for _, k := range []string{"Effect", "Action", "NotAction", "Resource", "NotResource"} {
		if v, ok := fields[k]; ok {
			parts = append(parts, k+"="+string(v))
			delete(fields, k)
		}
	}
	if len(fields) > 0 {
		rest, _ := json.Marshal(fields)
		parts = append(parts, string(rest))
	}
	return strings.Join(parts, " ")
}

// sortedSet turns a string or a list of strings into a sorted, de-duplicated
// list. Other values are returned unchanged.
func sortedSet(v any) any {
	var out []string
	switch t := v.(type) {
	case string:
		out = []string{t}
	case []any:
		for _, e := range t {
			s, ok := e.(string)
			if !ok {
				return v
			}
			out = append(out, s)
		}
	default:
		return v
	}
	slices.Sort(out)
	return slices.Compact(out)
}
