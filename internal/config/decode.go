package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

func decodeConfig(data []byte, file string) (*Config, *yaml.Node, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var cfg Config
	if err := decoder.Decode(&cfg); err != nil {
		return nil, nil, yamlError(file, err)
	}

	// Decode the node tree separately: KnownFields applies to structs, while
	// only the tree retains positions and the distinction between absent and zero.
	tree := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := tree.Decode(&doc); err != nil {
		return nil, nil, yamlError(file, err)
	}
	var extra yaml.Node
	switch err := tree.Decode(&extra); {
	case errors.Is(err, io.EOF):
	case err != nil:
		return nil, nil, yamlError(file, err)
	default:
		return nil, nil, cfgErr(file, extra.Line, "(document)", "expected a single YAML document")
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, nil, cfgErr(file, root.Line, "(document)", "expected a YAML mapping")
	}
	var problems []error
	checkNulls(root, "", file, &problems)
	if err := errors.Join(problems...); err != nil {
		return nil, nil, err
	}
	return &cfg, root, nil
}

// Inspect the syntax tree before Go zero values hide null entries.
func checkNulls(node *yaml.Node, path, file string, problems *[]error) {
	if node.ShortTag() == "!!null" {
		*problems = append(*problems, cfgErr(file, node.Line, path, "null is not allowed, omit the field or specify a value"))
		return
	}
	switch node.Kind {
	case yaml.MappingNode:
		if path != "" {
			path += "."
		}
		for pair := range slices.Chunk(node.Content, 2) {
			checkNulls(pair[1], path+pair[0].Value, file, problems)
		}
	case yaml.SequenceNode:
		for i, n := range node.Content {
			checkNulls(n, fmt.Sprintf("%s[%d]", path, i), file, problems)
		}
	}
}

var (
	yamlLineError   = regexp.MustCompile(`^line ([0-9]+): (.*)$`)
	yamlUnknownKey  = regexp.MustCompile(`^field ([^[:space:]]+) not found in type `)
	yamlRepeatedKey = regexp.MustCompile(`^mapping key .+ already defined at line ([0-9]+)$`)
)

func yamlError(file string, err error) error {
	if errors.Is(err, io.EOF) {
		return cfgErr(file, 0, "(document)", "expected a YAML mapping, config is empty")
	}
	if typeErr, ok := errors.AsType[*yaml.TypeError](err); ok {
		var diagnostics []error
		for _, message := range typeErr.Errors {
			line, detail := splitYAMLLine(message)
			field := "(document)"
			switch {
			case yamlUnknownKey.MatchString(detail):
				field = strconv.QuoteToASCII(yamlUnknownKey.FindStringSubmatch(detail)[1])
				detail = "unknown field"
			case yamlRepeatedKey.MatchString(detail):
				detail = "duplicate mapping key, first declared at line " + yamlRepeatedKey.FindStringSubmatch(detail)[1]
			default:
				// TypeError can include the raw scalar, including a password.
				// Keep only the expected type supplied by the decoder.
				detail = "invalid YAML value or type"
				if _, expected, ok := strings.Cut(message, " into "); ok {
					switch expected {
					case "string", "bool", "int", "int64":
						detail += ", expected " + expected
					}
				}
			}
			diagnostics = append(diagnostics, cfgErr(file, line, field, detail))
		}
		return errors.Join(diagnostics...)
	}
	line, message := splitYAMLLine(strings.TrimPrefix(err.Error(), "yaml: "))
	if line == 0 {
		// Parser errors with no source location can contain raw YAML values.
		message = "invalid YAML syntax"
	}
	return cfgErr(file, line, "(document)", message)
}

func splitYAMLLine(message string) (int, string) {
	match := yamlLineError.FindStringSubmatch(message)
	if match == nil {
		return 0, message
	}
	line, _ := strconv.Atoi(match[1])
	return line, match[2]
}

// recordFieldLines records only positions. For a merged mapping, an explicit
// key wins, then keys from earlier mappings in the merge sequence.
func recordFieldLines(lines map[string]int, node *yaml.Node, path string) {
	if node.ShortTag() != "!!null" {
		lines[path] = node.Line
	}
	if node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	switch node.Kind {
	case yaml.MappingNode:
		recordMappingLines(lines, node, path, make(map[string]bool))
	case yaml.SequenceNode:
		for i, child := range node.Content {
			recordFieldLines(lines, child, fmt.Sprintf("%s[%d]", path, i))
		}
	}
}

func recordMappingLines(lines map[string]int, node *yaml.Node, path string, seen map[string]bool) {
	if node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	if node.Kind == yaml.SequenceNode {
		for _, mapping := range node.Content {
			recordMappingLines(lines, mapping, path, seen)
		}
		return
	}
	if node.Kind != yaml.MappingNode {
		return
	}

	var merges []*yaml.Node
	if path != "" {
		path += "."
	}
	for pair := range slices.Chunk(node.Content, 2) {
		key, value := pair[0], pair[1]
		if key.ShortTag() == "!!merge" {
			merges = append(merges, value)
		} else if !seen[key.Value] {
			seen[key.Value] = true
			recordFieldLines(lines, value, path+key.Value)
		}
	}
	for _, merge := range merges {
		recordMappingLines(lines, merge, strings.TrimSuffix(path, "."), seen)
	}
}
