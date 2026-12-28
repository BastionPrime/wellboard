package model

import "encoding/json"

// List preserves missing vs empty on input but never writes JSON null.
type List[T any] []T

func (l List[T]) MarshalJSON() ([]byte, error) {
	if l == nil {
		return []byte("[]"), nil
	}
	return json.Marshal([]T(l))
}

const ProfileSchema = 1

// HealthCheckHTTPS204 identifies the managed HTTPS 204 check at 60-second intervals.
const HealthCheckHTTPS204 = "https_204_60s"

type Subscription struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	URLRef      string `json:"url_ref"`
	Enabled     bool   `json:"enabled"`
	AutoMinutes uint16 `json:"auto_minutes,omitempty"`
	ExpiresAt   int64  `json:"expires_at,omitempty"`
	Unavailable string `json:"unavailable,omitempty"`
}

// ProfileServer excludes legacy Server.Raw credentials. Refs are opaque IDs.
type ProfileServer struct {
	ID             string       `json:"id"`
	Name           string       `json:"name"`
	Type           string       `json:"type"`
	SubscriptionID string       `json:"subscription_id,omitempty"`
	SecretRef      string       `json:"secret_ref,omitempty"`
	WanBindingID   string       `json:"wan_binding_id,omitempty"`
	Disabled       bool         `json:"disabled"`
	Missing        bool         `json:"missing,omitempty"`
	Tags           List[string] `json:"tags,omitempty"`
}

type ServerGroup struct {
	ID             string       `json:"id"`
	Name           string       `json:"name"`
	Strategy       string       `json:"strategy"`
	ServerIDs      List[string] `json:"server_ids"`
	SelectedID     string       `json:"selected_id,omitempty"`
	HealthCheck    string       `json:"health_check,omitempty"`
	SubscriptionID string       `json:"subscription_id,omitempty"`
	Tag            string       `json:"tag,omitempty"`
}

type WanBinding struct {
	ID        string `json:"id"`
	Interface string `json:"interface"`
	Strict    bool   `json:"strict"`
}

type Device struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	MAC  string `json:"mac,omitempty"`
	IP   string `json:"ip,omitempty"`
}

type DeviceGroup struct {
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	DeviceIDs List[string] `json:"device_ids"`
}

type Service struct {
	ID            string       `json:"id"`
	Name          string       `json:"name"`
	Domains       List[string] `json:"domains"`
	CIDRs         List[string] `json:"cidrs"`
	Ports         List[uint16] `json:"ports"`
	RuleSourceIDs List[string] `json:"rule_source_ids"`
}

type RuleSource struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	URLRef string `json:"url_ref"`
}

type Condition struct {
	Op       string          `json:"op"`
	Value    string          `json:"value,omitempty"`
	Children List[Condition] `json:"children,omitempty"`
}

type Rule struct {
	Condition      *Condition   `json:"condition,omitempty"`
	Exception      bool         `json:"exception,omitempty"`
	ID             string       `json:"id"`
	Name           string       `json:"name"`
	Priority       int          `json:"priority"`
	Enabled        bool         `json:"enabled"`
	DeviceIDs      List[string] `json:"device_ids"`
	DeviceGroupIDs List[string] `json:"device_group_ids"`
	ServiceIDs     List[string] `json:"service_ids"`
	Action         RouteAction  `json:"action"`
	// ActionChoices lists mutually exclusive alternatives in display order. Only Action is routed.
	ActionChoices []RouteAction `json:"action_choices,omitempty"`
	Failure       FailurePolicy `json:"failure"`
}

type RouteAction struct {
	Kind     string `json:"kind"`
	TargetID string `json:"target_id,omitempty"`
}

func (a RouteAction) MarshalJSON() ([]byte, error) {
	switch a.Kind {
	case "DIRECT", "BLOCK", "BYPASS":
		if a.TargetID != "" {
			return nil, ErrProfile
		}
	}
	type wire RouteAction
	return json.Marshal(wire(a))
}

type GeoPolicy struct {
	ID        string                 `json:"id"`
	Countries map[string]RouteAction `json:"countries"`
	Default   RouteAction            `json:"default"`
}
type MeshEndpoint struct {
	ID        string `json:"id"`
	Interface string `json:"interface"`
}
type FailurePolicy struct {
	Targets  []string `json:"targets,omitempty"`
	Kind     string   `json:"kind"`
	TargetID string   `json:"target_id,omitempty"`
	Final    string   `json:"final,omitempty"`
}

type Profile struct {
	Geography       []GeoPolicy         `json:"geography,omitempty"`
	MeshEndpoints   []MeshEndpoint      `json:"mesh_endpoints,omitempty"`
	DefaultFailover *FailurePolicy      `json:"default_failover,omitempty"`
	SchemaVersion   int                 `json:"schema_version"`
	ID              string              `json:"id"`
	Revision        uint64              `json:"revision"`
	Subscriptions   List[Subscription]  `json:"subscriptions"`
	Servers         List[ProfileServer] `json:"servers"`
	ServerGroups    List[ServerGroup]   `json:"server_groups"`
	WanBindings     List[WanBinding]    `json:"wan_bindings"`
	Devices         List[Device]        `json:"devices"`
	DeviceGroups    List[DeviceGroup]   `json:"device_groups"`
	Services        List[Service]       `json:"services"`
	RuleSources     List[RuleSource]    `json:"rule_sources"`
	Rules           List[Rule]          `json:"rules"`
	DefaultAction   RouteAction         `json:"default_action"`
}

func ManagedProtocol(kind string) bool {
	switch kind {
	case "vless", "hysteria2", "trojan", "ss", "vmess", "tuic":
		return true
	}
	return false
}

// Standalone permits a missing mesh selector, never a conflicting one.
// Validate resolves every group and fallback to ordinary server IDs.
func (p Profile) Standalone() bool {
	if p.Validate() != nil || len(p.MeshEndpoints)+len(p.Geography) != 0 || len(p.WanBindings) > 2 {
		return false
	}
	for i, w := range p.WanBindings {
		if !w.Strict || w.Interface == "lo" || len(w.Interface) > 15 || (i == 1 && w.Interface == p.WanBindings[0].Interface) {
			return false
		}
	}
	for _, s := range p.Servers {
		if !ManagedProtocol(s.Type) {
			return false
		}
	}
	for _, g := range p.ServerGroups {
		switch g.Strategy {
		case "ordered", "fallback":
		case "select":
			if g.SelectedID == "" {
				return false
			}
		default:
			return false
		}
	}
	allowed := func(a RouteAction) bool {
		switch a.Kind {
		case "DIRECT", "BLOCK", "SERVER", "GROUP":
			return true
		}
		return false
	}
	if !allowed(p.DefaultAction) {
		return false
	}
	for _, r := range p.Rules {
		if !allowed(r.Action) {
			return false
		}
	}
	return true
}

type Connection struct {
	EgressInterface string   `json:"egress_interface,omitempty"`
	EgressNetworks  []string `json:"egress_networks,omitempty"`
	Revision        uint64   `json:"revision,omitempty"`
	Action          string   `json:"action,omitempty"`
	Reason          string   `json:"reason,omitempty"`
	ID              string   `json:"id"`
	DeviceID        string   `json:"device_id"`
	SourceIP        string   `json:"source_ip"`
	SourcePort      uint16   `json:"source_port"`
	DestinationIP   string   `json:"destination_ip"`
	DestinationPort uint16   `json:"destination_port"`
	Domain          string   `json:"domain,omitempty"`
	Protocol        string   `json:"protocol"`
	Family          int      `json:"family"`
	RuleID          string   `json:"rule_id"`
	RuleName        string   `json:"rule_name"`
	ServerID        string   `json:"server_id"`
	WAN             string   `json:"wan"`
	SocketInterface string   `json:"socket_interface,omitempty"`
	InterfaceSource string   `json:"interface_source,omitempty"`
	SocketNetworks  []string `json:"socket_networks,omitempty"`
	FailureAction   string   `json:"failure_action"`
	FailureReason   string   `json:"failure_reason,omitempty"`
	Bytes           uint64   `json:"bytes"`
	BytesPerSecond  uint64   `json:"bytes_per_second"`
	DurationMS      uint64   `json:"duration_ms"`
	State           string   `json:"state"`
}

type ApplyTransaction struct {
	Deadline     string `json:"deadline,omitempty"`
	ID           string `json:"id"`
	ProfileID    string `json:"profile_id"`
	BaseRevision uint64 `json:"base_revision"`
	Revision     uint64 `json:"revision"`
	State        string `json:"state"`
	StartedAt    string `json:"started_at"`
	CompletedAt  string `json:"completed_at,omitempty"`
}
