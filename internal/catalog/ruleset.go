package catalog

import (
	"bytes"
	"errors"
	"io"
	"net/netip"
	"strings"

	"github.com/wellboard/wellboard/internal/model"
	"gopkg.in/yaml.v3"
)

var ErrRuleSet = errors.New("invalid rule set")

func NormalizeRuleSet(raw []byte, kind string) ([]byte, error) {
	if len(raw) == 0 || len(raw) > 1<<20 {
		return nil, ErrRuleSet
	}
	d := yaml.NewDecoder(bytes.NewReader(raw))
	var doc yaml.Node
	if d.Decode(&doc) != nil || len(doc.Content) != 1 || d.Decode(new(yaml.Node)) != io.EOF {
		return nil, ErrRuleSet
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode || len(root.Content) != 2 || root.Content[0].Value != "payload" || root.Content[1].Kind != yaml.SequenceNode {
		return nil, ErrRuleSet
	}
	entries := root.Content[1].Content
	if len(entries) == 0 || len(entries) > 8190 {
		return nil, ErrRuleSet
	}
	var text strings.Builder
	for _, entry := range entries {
		if entry.Kind != yaml.ScalarNode || entry.ShortTag() != "!!str" {
			return nil, ErrRuleSet
		}
		if kind == "ip" || kind == "cidr_no_resolve" {
			prefix, err := netip.ParsePrefix(entry.Value)
			if err != nil || prefix.Addr().Is4In6() || prefix.Masked() != prefix {
				return nil, ErrRuleSet
			}
			text.WriteString(kind + "," + prefix.String() + "\n")
			continue
		}
		if kind != "domain" {
			return nil, ErrRuleSet
		}
		domain, suffix := strings.CutPrefix(entry.Value, "+.")
		if !model.ValidDomain(domain) {
			return nil, ErrRuleSet
		}
		if suffix {
			text.WriteString("suffix,")
		} else {
			text.WriteString("domain,")
		}
		text.WriteString(domain)
		text.WriteByte('\n')
	}
	list, err := Parse(text.String())
	if err != nil {
		return nil, ErrRuleSet
	}
	data := []byte(list.Export())
	if len(data) > 1<<20 {
		return nil, ErrRuleSet
	}
	return data, nil
}
