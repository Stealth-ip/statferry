package config

import (
	"errors"
	"strconv"

	"go.yaml.in/yaml/v3"
)

// CompactWiredClients is explicit opt-in; true enables the existing auto
// bridge selection with no synthetic untagged VLAN fallback. Object form
// provides only the existing typed bridge and VLAN settings.
type CompactWiredClients struct {
	enabled  bool
	settings WiredClients
}

func (c *CompactWiredClients) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!bool" {
		switch n.Value {
		case "true":
			c.enabled = true
			return nil
		case "false":
			return nil
		}
	}
	if n.Kind != yaml.MappingNode {
		return errors.New("compact wired_clients requires a boolean or typed bridge/VLAN mapping")
	}
	c.enabled = true
	seen := map[string]bool{}
	for i := 0; i < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if k.Kind != yaml.ScalarNode || k.Tag != "!!str" || seen[k.Value] {
			return errors.New("invalid compact wired_clients field")
		}
		seen[k.Value] = true
		switch k.Value {
		case "bridge":
			if v.Kind != yaml.ScalarNode || v.Tag != "!!str" {
				return errors.New("compact wired_clients bridge must be a string")
			}
			c.settings.Bridge = v.Value
		case "untagged_vlan":
			if !compactDecimal(v) {
				return errors.New("compact wired_clients VLAN must be a canonical integer")
			}
			c.settings.UntaggedVLAN, _ = strconv.Atoi(v.Value)
		default:
			return errors.New("unsupported compact wired_clients setting")
		}
	}
	return c.settings.validate(true)
}
