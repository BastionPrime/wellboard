package diagnostics

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"time"
)

type Flow struct {
	Source, Destination netip.AddrPort
	Protocol            string
	Revision            uint64
}
type Decision struct {
	Flow                              Flow
	At                                time.Time
	RuleID, ServerID, Action, Failure string
}
type Observation struct {
	Flow      Flow
	At        time.Time
	Mark      uint32
	Interface string
}
type Evidence struct {
	Actual Decision
	System *Observation
}

// Simulation and active probes are not inputs to correlation.
func Correlate(core Decision, system []Observation) Evidence {
	e := Evidence{Actual: core}
	f := core.Flow
	if f.Revision == 0 || !f.Source.IsValid() || !f.Destination.IsValid() || f.Protocol == "" || core.At.IsZero() {
		return e
	}
	for _, o := range system {
		if o.Flow == f && core.At.Sub(o.At).Abs() <= time.Second {
			if e.System != nil {
				e.System = nil
				break
			}
			e.System = &o
		}
	}
	return e
}

type Checks struct{ Core, DNS, VPN, Routes, Marks, WAN, Mesh, Subscriptions, Admin, Mwan3 bool }
type Event struct {
	At   int64
	Code uint16
}

// No raw logs, labels, config strings, addresses or error messages in exports.
type Report struct {
	Version                 [3]uint
	Revision                uint64
	Devices, Rules, Servers int
	FreeMemory, FreeDisk    uint64
	Checks                  Checks
	Events                  []Event
}

func Collect(ctx context.Context, r Report, probe func(context.Context) (Checks, error)) (Report, error) {
	if probe == nil {
		return r, errors.New("missing system probe")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	checks, err := probe(ctx)
	r.Checks = checks
	return r, errors.Join(err, ctx.Err())
}

func Archive(w io.Writer, r Report) error {
	if len(r.Events) > 100 {
		r.Events = r.Events[len(r.Events)-100:]
	}
	z := zip.NewWriter(w)
	f, e := z.Create("report.json")
	if e == nil {
		e = json.NewEncoder(f).Encode(r)
	}
	return errors.Join(e, z.Close())
}
