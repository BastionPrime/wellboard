package contracts

import (
	"context"
	"encoding/json"
	"errors"
	v0 "github.com/wellboard/wellboard/contracts/v0"
	"github.com/wellboard/wellboard/internal/model"
)

const Version = "v0"

type NikkiImport struct {
	Revision uint64 `json:"revision"`
	Added    int    `json:"added"`
}

type NikkiRules struct {
	Revision uint64 `json:"revision"`
	Rules    int    `json:"rules"`
}

type NikkiPreview struct {
	ID      string   `json:"id"`
	Unique  int      `json:"unique"`
	Skipped int      `json:"skipped"`
	Names   []string `json:"names"`
}

type Method struct {
	Role     string
	Fields   []string
	Response string
	Async    bool `json:"async_task"`
	Seconds  int  `json:"timeout_seconds"`
	Max      int  `json:"max_bytes"`
}

func Methods() map[string]Method {
	var m map[string]Method
	if err := json.Unmarshal(v0.Catalog, &m); err != nil {
		panic(err)
	}
	return m
}

// Store must compare the active revision atomically and persist only confirmed profiles.
type Store interface {
	Active(context.Context) (model.Profile, error)
	Commit(context.Context, uint64, model.Profile) (model.ApplyTransaction, error)
	Rollback(context.Context, uint64) (model.ApplyTransaction, error)
}
type Module interface {
	Run(context.Context, string, Request) (any, error)
}
type Access interface {
	Allowed(context.Context, string, string) bool
}
type Request struct {
	Resolve     bool           `json:"resolve,omitempty"`
	Name        string         `json:"name,omitempty"`
	URL         string         `json:"url,omitempty"`
	Enabled     *bool          `json:"enabled,omitempty"`
	Since       string         `json:"since,omitempty"`
	Port        uint16         `json:"port,omitempty"`
	Family      int            `json:"family,omitempty"`
	ID          string         `json:"id,omitempty"`
	Revision    uint64         `json:"revision,omitempty"`
	Profile     *model.Profile `json:"profile,omitempty"`
	Destination string         `json:"destination,omitempty"`
	DeviceID    string         `json:"device_id,omitempty"`
	ServerID    string         `json:"server_id,omitempty"`
	RuleID      string         `json:"rule_id,omitempty"`
	Domain      string         `json:"domain,omitempty"`
	IP          string         `json:"ip,omitempty"`
	Protocol    string         `json:"protocol,omitempty"`
	Limit       int            `json:"limit,omitempty"`
	Offset      int            `json:"offset,omitempty"`
}

type Reply struct {
	Data  any    `json:"data,omitempty"`
	Error *Fault `json:"error,omitempty"`
}

type Fault struct {
	Message string `json:"message,omitempty"`
	Code    string `json:"code"`
}

type Task struct {
	Method string `json:"method"`
	ID     string `json:"id"`
	State  string `json:"state"`
	Result any    `json:"result,omitempty"`
	Error  *Fault `json:"error,omitempty"`
}

type SubscriptionCheck struct {
	ID      string `json:"id"`
	Result  string `json:"result"`
	Attempt int64  `json:"attempt"`
	Success int64  `json:"success,omitempty"`
	Next    int64  `json:"next"`
}

type SubscriptionUsage struct {
	ID       string `json:"id"`
	Observed int64  `json:"observed"`
	Upload   string `json:"upload,omitempty"`
	Download string `json:"download,omitempty"`
	Total    string `json:"total,omitempty"`
	Expire   int64  `json:"expire,omitempty"`
}

type WANChannel struct {
	Network  string `json:"network"`
	Link     string `json:"link"`
	Route    string `json:"route_ipv4"`
	Tracking string `json:"tracking"`
}

type Status struct {
	Channels []WANChannel        `json:"wan_channels,omitempty"`
	Usage    []SubscriptionUsage `json:"subscription_usage,omitempty"`
	Checks   []SubscriptionCheck `json:"subscription_checks,omitempty"`
	Revision uint64              `json:"revision"`
	Drift    bool                `json:"drift"`
}

type Valid struct {
	Valid bool `json:"valid"`
}

type Revision struct {
	Revision uint64 `json:"revision"`
}

type Diff struct {
	Active model.Profile `json:"active"`
	Draft  model.Profile `json:"draft"`
}

type Servers struct {
	Servers []model.ProfileServer `json:"servers"`
}

type Rules struct {
	Rules []model.Rule `json:"rules"`
}

type Connections struct {
	Cursor      string             `json:"cursor,omitempty"`
	BaseCursor  string             `json:"base_cursor,omitempty"`
	Removed     []string           `json:"removed,omitempty"`
	Total       int                `json:"total"`
	Connections []model.Connection `json:"connections"`
}

type Closed struct {
	Closed bool `json:"closed"`
}

type Check struct {
	DelayMS int `json:"delay_ms"`
}

type DiagnosticCheck struct {
	ID    string `json:"id"`
	State string `json:"state"`
}
type Diagnostics struct {
	Healthy            bool              `json:"healthy"`
	Revision           uint64            `json:"revision,omitempty"`
	AvailableMemoryKiB *uint64           `json:"available_memory_kib,omitempty"`
	AvailableDiskKiB   *uint64           `json:"available_disk_kib,omitempty"`
	Checks             []DiagnosticCheck `json:"checks,omitempty"`
}

type EncryptedBackup struct {
	Ciphertext string `json:"ciphertext"`
}

type Draft = Revision
type Profile = model.Profile
type Transaction = model.ApplyTransaction
type RouteGeoIP struct {
	Checked int                `json:"checked"`
	Matches model.List[string] `json:"matches"`
}

type RouteStep struct {
	RuleID  string `json:"rule_id"`
	Matched bool   `json:"matched"`
	Reason  string `json:"reason"`
}
type Route struct {
	GeoIP     *RouteGeoIP           `json:"geoip,omitempty"`
	IP        string                `json:"ip,omitempty"`
	TTL       *uint32               `json:"ttl,omitempty"`
	CNAME     string                `json:"cname,omitempty"`
	Country   string                `json:"country,omitempty"`
	Addresses []Route               `json:"addresses,omitempty"`
	Ambiguous bool                  `json:"ambiguous,omitempty"`
	Kind      string                `json:"kind"`
	TargetID  string                `json:"target_id,omitempty"`
	Revision  uint64                `json:"revision,omitempty"`
	RuleID    string                `json:"rule_id"`
	Trace     model.List[RouteStep] `json:"trace"`
	Reason    string                `json:"reason"`
	Warnings  model.List[string]    `json:"warnings"`
	Primary   model.RouteAction     `json:"primary"`
	Fallback  model.RouteAction     `json:"fallback"`
	Available bool                  `json:"available"`
	WAN       string                `json:"wan"`
}

var ErrUnsupportedProtocol = errors.New("протокол не поддерживается Core v0")

var ErrConflict = errors.New("revision conflict")
