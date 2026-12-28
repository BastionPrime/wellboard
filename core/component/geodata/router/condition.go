package router

import (
	"fmt"
	"net/netip"
	"sort"
	"strings"

	"github.com/metacubex/mihomo/component/geodata/strmatcher"
	"github.com/metacubex/mihomo/component/trie"
)

var matcherTypeMap = map[Domain_Type]strmatcher.Type{
	Domain_Plain:  strmatcher.Substr,
	Domain_Regex:  strmatcher.Regex,
	Domain_Domain: strmatcher.Domain,
	Domain_Full:   strmatcher.Full,
}

func domainToMatcher(domain *Domain) (strmatcher.Matcher, error) {
	matcherType, f := matcherTypeMap[domain.Type]
	if !f {
		return nil, fmt.Errorf("unsupported domain type %v", domain.Type)
	}

	matcher, err := matcherType.New(domain.Value)
	if err != nil {
		return nil, fmt.Errorf("failed to create domain matcher, base error: %s", err.Error())
	}

	return matcher, nil
}

type DomainMatcher interface {
	ApplyDomain(string) bool
	Count() int
}

type succinctDomainMatcher struct {
	set           *trie.DomainSet
	otherMatchers []strmatcher.Matcher
	count         int
}

func (m *succinctDomainMatcher) ApplyDomain(domain string) bool {
	isMatched := m.set.Has(domain)
	if !isMatched {
		for _, matcher := range m.otherMatchers {
			isMatched = matcher.Match(domain)
			if isMatched {
				break
			}
		}
	}
	return isMatched
}

func (m *succinctDomainMatcher) Count() int {
	return m.count
}

func NewSuccinctMatcherGroup(domains []*Domain) (DomainMatcher, error) {
	var builder trie.DomainSetBuilder
	m := &succinctDomainMatcher{
		count: len(domains),
	}
	for _, d := range domains {
		switch d.Type {
		case Domain_Plain, Domain_Regex:
			matcher, err := matcherTypeMap[d.Type].New(d.Value)
			if err != nil {
				return nil, err
			}
			m.otherMatchers = append(m.otherMatchers, matcher)

		case Domain_Domain:
			err := builder.Insert("+." + d.Value)
			if err != nil {
				return nil, err
			}

		case Domain_Full:
			err := builder.Insert(d.Value)
			if err != nil {
				return nil, err
			}
		}
	}
	m.set = builder.Build()
	return m, nil
}

type v2rayDomainMatcher struct {
	matchers strmatcher.IndexMatcher
	count    int
}

func NewMphMatcherGroup(domains []*Domain) (DomainMatcher, error) {
	g := strmatcher.NewMphMatcherGroup()
	for _, d := range domains {
		matcherType, f := matcherTypeMap[d.Type]
		if !f {
			return nil, fmt.Errorf("unsupported domain type %v", d.Type)
		}
		_, err := g.AddPattern(d.Value, matcherType)
		if err != nil {
			return nil, err
		}
	}
	g.Build()
	return &v2rayDomainMatcher{
		matchers: g,
		count:    len(domains),
	}, nil
}

func (m *v2rayDomainMatcher) ApplyDomain(domain string) bool {
	return len(m.matchers.Match(strings.ToLower(domain))) > 0
}

func (m *v2rayDomainMatcher) Count() int {
	return m.count
}

type notDomainMatcher struct {
	DomainMatcher
}

func (m notDomainMatcher) ApplyDomain(domain string) bool {
	return !m.DomainMatcher.ApplyDomain(domain)
}

func NewNotDomainMatcherGroup(matcher DomainMatcher) DomainMatcher {
	return notDomainMatcher{matcher}
}

type IPMatcher interface {
	Match(ip netip.Addr) bool
	Count() int
}

type geoIPMatcher struct {
	prefixes []netip.Prefix
	count    int
}

func (m *geoIPMatcher) Match(ip netip.Addr) bool {
	ip = ip.WithZone("")
	i := sort.Search(len(m.prefixes), func(i int) bool { return ip.Less(m.prefixes[i].Addr()) })
	return i > 0 && m.prefixes[i-1].Contains(ip)
}

func (m *geoIPMatcher) Count() int {
	return m.count
}

func NewGeoIPMatcher(cidrList []*CIDR) (IPMatcher, error) {
	prefixes := make([]netip.Prefix, len(cidrList))
	for i, c := range cidrList {
		addr, ok := netip.AddrFromSlice(c.GetIp())
		if !ok || c.Prefix > uint32(addr.BitLen()) {
			return nil, fmt.Errorf("error when loading GeoIP: invalid IP or prefix")
		}
		prefixes[i] = netip.PrefixFrom(addr, int(c.Prefix)).Masked()
	}
	less := func(i, j int) bool {
		a, b := prefixes[i], prefixes[j]
		if a.Addr() == b.Addr() {
			return a.Bits() < b.Bits()
		}
		return a.Addr().Less(b.Addr())
	}
	if !sort.SliceIsSorted(prefixes, less) {
		sort.Slice(prefixes, less)
	}
	// Aligned CIDRs are disjoint or nested. Sorting wider prefixes first at
	// equal starts makes the last retained prefix the only possible parent.
	disjoint := prefixes[:0]
	for _, p := range prefixes {
		if len(disjoint) == 0 || !disjoint[len(disjoint)-1].Contains(p.Addr()) {
			disjoint = append(disjoint, p)
		}
	}
	return &geoIPMatcher{prefixes: disjoint, count: len(cidrList)}, nil
}

type notIPMatcher struct {
	IPMatcher
}

func (m notIPMatcher) Match(ip netip.Addr) bool {
	return !m.IPMatcher.Match(ip)
}

func NewNotIpMatcherGroup(matcher IPMatcher) IPMatcher {
	return notIPMatcher{matcher}
}
