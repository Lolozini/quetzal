package configfile

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// applyYAML sets values in a YAML file and leaves the rest as it is written:
// decoded and written again, `enabled: yes` came back as "yes", which is text
// to the game, and a date gained a time.
func applyYAML(path string, vals map[string]string) error {
	cur, err := readExisting(path)
	if err != nil {
		return err
	}
	root := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	// The document holds the comments before and after the map.
	doc := yaml.Node{Kind: yaml.DocumentNode}
	if b := bytes.TrimSpace(bytes.TrimPrefix(cur, []byte("\xef\xbb\xbf"))); len(b) > 0 {
		// yaml.v3 takes a Windows line ending in a comment for two.
		b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
		// Decoded first: it refuses what is not a map, a key given twice and
		// aliases that grow without end.
		plain := map[string]any{}
		if err := yaml.Unmarshal(b, &plain); err != nil {
			return fmt.Errorf("parse existing configuration: %w", err)
		}
		if plain == nil {
			return errors.New("existing configuration must be an object")
		}
		if err := yaml.Unmarshal(b, &doc); err != nil {
			return fmt.Errorf("parse existing configuration: %w", err)
		}
		if len(doc.Content) > 0 {
			root = withoutAliases(doc.Content[0])
		} else if b[0] == '#' {
			doc = yaml.Node{Kind: yaml.DocumentNode, HeadComment: string(b)}
		}
	}
	for _, k := range slices.Sorted(maps.Keys(vals)) {
		value := &yaml.Node{}
		if err := value.Encode(coerce(vals[k])); err != nil {
			return err
		}
		setNode(root, strings.Split(k, "."), value)
	}
	doc.Content = []*yaml.Node{root}
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return err
	}
	return writeFile(path, out)
}

// withoutAliases is n with each alias and merge replaced by a copy of what it
// names, so that a value set in one place changes there alone.
func withoutAliases(n *yaml.Node) *yaml.Node {
	if n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	c := *n
	c.Anchor, c.Content = "", nil
	if c.Style&yaml.FoldedStyle != 0 {
		// yaml.v3 writes a folded text that has an indented line with one more
		// blank line than it read, each time.
		c.Style = c.Style&^yaml.FoldedStyle | yaml.LiteralStyle
	}
	if n.Kind != yaml.MappingNode {
		for _, child := range n.Content {
			c.Content = append(c.Content, withoutAliases(child))
		}
		return &c
	}
	var merged []*yaml.Node
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := withoutAliases(n.Content[i]), withoutAliases(n.Content[i+1])
		switch {
		case k.Tag != "!!merge":
			c.Content = append(c.Content, k, v)
		case v.Kind == yaml.SequenceNode:
			merged = append(merged, v.Content...)
		default:
			merged = append(merged, v)
		}
	}
	// The map's own keys win, then those of the first map merged.
	for _, m := range merged {
		for i := 0; i+1 < len(m.Content); i += 2 {
			if valueAt(&c, m.Content[i].Value) == nil {
				c.Content = append(c.Content, m.Content[i], m.Content[i+1])
			}
		}
	}
	return &c
}

// valueAt is the value of a map's key, whatever the key's type: a path names
// the number or the boolean that reads the same.
func valueAt(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// setNode is setNested for a YAML document.
func setNode(m *yaml.Node, path []string, value *yaml.Node) {
	for i, name := range path {
		next := valueAt(m, name)
		if next == nil {
			next = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			key := &yaml.Node{}
			key.SetString(name)
			m.Content = append(m.Content, key, next)
			m.Style = 0
		}
		if i == len(path)-1 {
			value.HeadComment, value.LineComment, value.FootComment = next.HeadComment, next.LineComment, next.FootComment
			*next = *value
			return
		}
		if next.Kind != yaml.MappingNode {
			*next = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		}
		m = next
	}
}
