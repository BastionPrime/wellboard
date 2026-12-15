package model

const ProfileSchema = 1

type Subscription struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	URLRef  string `json:"url_ref"`
	Enabled bool   `json:"enabled"`
}

// ProfileServer excludes legacy Server.Raw credentials. Refs are opaque IDs.
type ProfileServer struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Type           string `json:"type"`
	SubscriptionID string `json:"subscription_id,omitempty"`
	SecretRef      string `json:"secret_ref,omitempty"`
	WanBindingID   string `json:"wan_binding_id,omitempty"`
	Disabled       bool   `json:"disabled"`
}

type ServerGroup struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Strategy  string   `json:"strategy"`
	ServerIDs []string `json:"server_ids"`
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
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	DeviceIDs []string `json:"device_ids"`
}

type Service struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Domains       []string `json:"domains"`
	CIDRs         []string `json:"cidrs"`
	Ports         []uint16 `json:"ports"`
	RuleSourceIDs []string `json:"rule_source_ids"`
}

type RuleSource struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	URLRef string `json:"url_ref"`
}

type Condition struct {
	Op       string      `json:"op"`
	Value    string      `json:"value,omitempty"`
	Children []Condition `json:"children,omitempty"`
}

type Rule struct {
	Condition      *Condition    `json:"condition,omitempty"`
	Exception      bool          `json:"exception,omitempty"`
	ID             string        `json:"id"`
	Name           string        `json:"name"`
	Priority       int           `json:"priority"`
	Enabled        bool          `json:"enabled"`
	DeviceIDs      []string      `json:"device_ids"`
	DeviceGroupIDs []string      `json:"device_group_ids"`
	ServiceIDs     []string      `json:"service_ids"`
	Action         RouteAction   `json:"action"`
	Failure        FailurePolicy `json:"failure"`
}

type RouteAction struct {
	Kind     string `json:"kind"`
	TargetID string `json:"target_id,omitempty"`
}

type FailurePolicy struct {
	Kind     string `json:"kind"`
	TargetID string `json:"target_id,omitempty"`
	Final    string `json:"final,omitempty"`
}

type Profile struct {
	SchemaVersion int             `json:"schema_version"`
	ID            string          `json:"id"`
	Revision      uint64          `json:"revision"`
	Subscriptions []Subscription  `json:"subscriptions"`
	Servers       []ProfileServer `json:"servers"`
	ServerGroups  []ServerGroup   `json:"server_groups"`
	WanBindings   []WanBinding    `json:"wan_bindings"`
	Devices       []Device        `json:"devices"`
	DeviceGroups  []DeviceGroup   `json:"device_groups"`
	Services      []Service       `json:"services"`
	RuleSources   []RuleSource    `json:"rule_sources"`
	Rules         []Rule          `json:"rules"`
	DefaultAction RouteAction     `json:"default_action"`
}

type Connection struct {
	Revision        uint64 `json:"revision,omitempty"`
	Action          string `json:"action,omitempty"`
	Reason          string `json:"reason,omitempty"`
	ID              string `json:"id"`
	DeviceID        string `json:"device_id"`
	SourceIP        string `json:"source_ip"`
	SourcePort      uint16 `json:"source_port"`
	DestinationIP   string `json:"destination_ip"`
	DestinationPort uint16 `json:"destination_port"`
	Domain          string `json:"domain,omitempty"`
	Protocol        string `json:"protocol"`
	Family          int    `json:"family"`
	RuleID          string `json:"rule_id"`
	RuleName        string `json:"rule_name"`
	ServerID        string `json:"server_id"`
	WAN             string `json:"wan"`
	FailureAction   string `json:"failure_action"`
	Bytes           uint64 `json:"bytes"`
	BytesPerSecond  uint64 `json:"bytes_per_second"`
	DurationMS      uint64 `json:"duration_ms"`
	State           string `json:"state"`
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
