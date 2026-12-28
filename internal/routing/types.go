// Package routing compiles immutable policy snapshots; it performs no network I/O.
package routing

import (
	"github.com/wellboard/wellboard/internal/lan"
	"net/netip"
	"sort"
)

type Inventory = lan.Inventory
type Stage int

const (
	Infrastructure Stage = iota + 1
	Local
	Exempt
	Exception
	User
	Default
)
const (
	Direct  = "DIRECT"
	Bypass  = "BYPASS"
	Server  = "SERVER"
	Group   = "GROUP"
	GeoAuto = "GEO_AUTO"
	Mesh    = "MESH"
	Block   = "BLOCK"
)

// Local execution IR with stages, predicates and persisted positions.
type Action struct {
	Kind   string `json:"kind"`
	Target string `json:"target,omitempty"`
}
type Expr struct {
	Op       string `json:"op"`
	Value    string `json:"value,omitempty"`
	Children []Expr `json:"children,omitempty"`
}

func Is(op, value string) Expr { return Expr{Op: op, Value: value} }
func And(e ...Expr) Expr       { return Expr{Op: "AND", Children: e} }
func Or(e ...Expr) Expr        { return Expr{Op: "OR", Children: e} }
func Not(e Expr) Expr          { return Expr{Op: "NOT", Children: []Expr{e}} }
func keys[T any](m map[string]T) []string {
	var k []string
	for s := range m {
		k = append(k, s)
	}
	sort.Strings(k)
	return k
}

// Conditions is the shorthand used by the table editor. Complex graphs
// round trip directly as Expr, never flattened back to this shorthand.
func Conditions(fields map[string][]string) Expr {
	var all []Expr
	for _, k := range keys(fields) {
		var any []Expr
		for _, v := range fields[k] {
			any = append(any, Is(k, v))
		}
		all = append(all, Or(any...))
	}
	return And(all...)
}

type Rule struct {
	ID       string   `json:"rule_id"`
	Stage    Stage    `json:"stage"`
	Priority int      `json:"priority"`
	Position int      `json:"position"`
	When     Expr     `json:"when"`
	Action   Action   `json:"action"`
	Failover []Action `json:"failover,omitempty"`
	Disabled bool     `json:"disabled,omitempty"`
}
type Profile struct {
	Rules           []Rule   `json:"rules"`
	Default         Action   `json:"default"`
	DefaultFailover []Action `json:"default_failover,omitempty"`
}
type Endpoint struct {
	Unsupported           string `json:"-"`
	Available             bool
	Country, WAN, Adapter string
}
type Pool struct {
	HealthCheck string
	Unsupported string
	Selected    string
	Members     []string
	Ordered     bool
}
type Geography struct {
	Routes  map[string]Action
	Pool    string
	Unknown Action
}
type Sources struct {
	Servers, Mesh   map[string]Endpoint
	Groups          map[string]Pool
	Geo             map[string]Geography
	Services, Lists map[string]Expr
	// Copied by Compile for simulation. Never serialized into profiles.
	GeoIP   map[netip.Prefix]string
	GeoSite map[string][]string
	// Immutable category matchers, indexed by lowercase tag. Unlike countries,
	// IP categories may overlap and are evaluated in policy order.
	IPCategories   map[string]func(netip.Addr) bool
	SiteCategories map[string]func(string) bool
}
type Flow struct {
	Process                                      string
	Device, Domain, Protocol, UnknownReason, MAC string
	Source, IP                                   netip.Addr
	SrcPort, DstPort                             uint16
}
type Trace struct {
	RuleID, Reason           string
	Matched, Failed, Unknown []string
}
type Decision struct {
	RuleID, Country, WAN  string
	IP                    netip.Addr
	Primary, Action, Next Action
	Available             bool
	Failover              []Action
	Trace                 []Trace
	Warnings              []string
}
type NetworkRule struct {
	ID, RuleID string
	When       Expr
	Action     Action
	SkipFakeIP bool
}
type NetworkPlan struct {
	// Enforce IP + Ethernet source before interception. Rebuild on every lease
	// change; never accept an IP-only hit with mismatched identity.
	RequireMAC   bool
	Bindings     Inventory
	Groups       map[string][]string
	PreRouting   []NetworkRule
	PolicyRoutes map[string]string
}
type CoreConfig struct {
	Rules       []string         `yaml:"rules" json:"rules"`
	Fallback    map[int][]string `yaml:"-" json:"-"`
	HealthCheck map[int]string   `yaml:"-" json:"-"`
}
type CompileResult struct {
	CoreConfig                 CoreConfig
	NetworkPlan                NetworkPlan
	RuleMap                    map[string]string
	Errors, Warnings, Affected []string
	countryGuard               string
	countries                  []string
	adapters                   map[string]Action
	program                    []compiledRule
	sources                    Sources
}
