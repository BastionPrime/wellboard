package statistic

import "time"

type ConnectionEvent struct {
	EgressInterface string `json:"egress_interface,omitempty"`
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
	SocketInterface string `json:"socket_interface,omitempty"`
	InterfaceSource string `json:"interface_source,omitempty"`
	FailureAction   string `json:"failure_action"`
	FailureReason   string `json:"failure_reason,omitempty"`
	Bytes           uint64 `json:"bytes"`
	BytesPerSecond  uint64 `json:"bytes_per_second"`
	DurationMS      uint64 `json:"duration_ms"`
	State           string `json:"state"`
}

func (t *TrackerInfo) Event(now time.Time) (ConnectionEvent, bool) {
	m := t.Metadata
	if t.RouteInfo == nil || t.Revision == 0 || m == nil || m.SrcPort == 0 || m.DstPort == 0 {
		return ConnectionEvent{}, false
	}
	src := m.SrcIP.Unmap()
	dst := m.OriginalIP.Unmap()
	if !dst.IsValid() {
		dst = m.DstIP.Unmap()
	}
	proto := m.NetWork.String()
	if !dst.IsValid() || !src.IsValid() || (proto != "tcp" && proto != "udp") {
		return ConnectionEvent{}, false
	}
	device := t.Devices[src]
	if device == "" {
		device = "unknown"
	}
	e := ConnectionEvent{ID: t.UUID.String(), Revision: t.Revision, DeviceID: device, SourceIP: src.String(), DestinationIP: dst.String(), SourcePort: m.SrcPort, DestinationPort: m.DstPort, Protocol: proto, Domain: m.RuleHost(), Family: 4, RuleID: t.ID, RuleName: t.Name, ServerID: t.ActualServer, FailureAction: t.Failover, FailureReason: t.FailureReason, Reason: t.Reason, State: "active", Bytes: uint64(t.UploadTotal.Load()) + uint64(t.DownloadTotal.Load())}
	if proto == "tcp" && t.SocketInterface != "" && (t.InterfaceSource == "bound" || t.InterfaceSource == "local_address") {
		e.SocketInterface, e.InterfaceSource = t.SocketInterface, t.InterfaceSource
	}
	if dst.Is6() {
		e.Family = 6
	}
	if e.RuleName == "" {
		e.RuleName = e.RuleID
	}
	switch t.Chain.Last() {
	case "DIRECT":
		e.Action = "DIRECT"
	case "REJECT", "REJECT-DROP":
		e.Action = "BLOCK"
	case "":
		return ConnectionEvent{}, false
	default:
		e.Action = "SERVER"
	}
	if elapsed := now.Sub(t.Start); elapsed > 0 {
		e.DurationMS = uint64(elapsed.Milliseconds())
		if e.DurationMS > 0 {
			e.BytesPerSecond = uint64(float64(e.Bytes) / elapsed.Seconds())
		}
	}
	return e, true
}
