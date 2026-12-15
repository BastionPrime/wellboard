// Package servers selects one outbound per new connection.
package servers

import (
	"context"
	"slices"
	"sync"
	"time"
)

type State string

const (
	Unknown  State = "UNKNOWN"
	Checking State = "CHECKING"
	Up       State = "UP"
	Degraded State = "DEGRADED"
	Down     State = "DOWN"
	WANDown  State = "WAN_DOWN"
	Disabled State = "DISABLED"
	Expired  State = "EXPIRED"
	Removed  State = "REMOVED"
)

type Binding struct{ Mode, WAN string }
type Card struct {
	ID, Name, Source, Protocol, Address, Country, Region, CountrySource string
	Port                                                                uint16
	Tags                                                                []string
	Binding                                                             Binding
	Health                                                              Health
	RX, TX, Bytes, Connections                                          uint64
}
type Health struct {
	State               State
	LastSuccess         time.Time
	Delay               time.Duration
	Failure             string
	Failures, Successes int
}
type Group struct {
	Kind, Value string
	IDs         []string
}

func (g Group) Members(cards []Card) []string {
	var ids []string
	switch g.Kind {
	case "manual", "fallback":
		return slices.Clone(g.IDs)
	}
	if g.Value == "" {
		return nil
	}
	for _, c := range cards {
		if g.Kind == "country" && c.Country == g.Value || g.Kind == "subscription" && c.Source == g.Value || g.Kind == "tag" && slices.Contains(c.Tags, g.Value) {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

type Policy struct {
	Action, Final string
	Reserve       []string
}

func (p Policy) Select(primary []string, states map[string]State) (action, id string) {
	for _, id := range primary {
		if states[id] == Up || states[id] == Degraded {
			return "VPN", id
		}
	}
	if p.Action == "FALLBACK" {
		for _, id := range p.Reserve {
			if states[id] == Up || states[id] == Degraded {
				return "VPN", id
			}
		}
		if p.Final == "DIRECT" {
			return "DIRECT", ""
		}
	}
	if p.Action == "DIRECT" {
		return "DIRECT", ""
	}
	return "BLOCK", ""
}

type Result struct {
	Address, Transport, Destination bool
	Delay                           time.Duration
}

// Probe must issue the control request through the selected outbound and WAN.
type Core interface {
	Probe(context.Context, string, Binding) Result
}
type Monitor struct {
	Core         Core
	WANAvailable func(string) bool
	slots        chan struct{}
}

func NewMonitor(core Core, wan func(string) bool) *Monitor {
	return &Monitor{core, wan, make(chan struct{}, 2)}
}
func (h Health) observe(r Result, fast bool) Health {
	switch {
	case !r.Address:
		h.Failure = "address"
	case !r.Transport:
		h.Failure = "transport"
	case !r.Destination:
		h.Failure = "destination"
	default:
		h.LastSuccess = time.Now().UTC()
		h.Delay = r.Delay
		h.Failure = ""
		h.Failures = 0
		h.Successes++
		if h.State != Down && h.State != WANDown || h.Successes >= 2 {
			h.State = Up
		}
		return h
	}
	h.Failures++
	h.Successes = 0
	if fast || h.Failures >= 3 || h.State == Down || h.State == WANDown {
		h.State = Down
	} else {
		h.State = Degraded
	}
	return h
}
func (h Health) ConnectionFailed() Health { return h.observe(Result{Address: true}, true) }
func (m *Monitor) check(ctx context.Context, c Card) Health {
	h := c.Health
	switch h.State {
	case Disabled, Expired, Removed:
		return h
	}
	b := c.Binding
	switch b.Mode {
	case "", "AUTO":
		b = Binding{Mode: "AUTO"}
	case "PIN":
		if m.missing(b) {
			return h.lostWAN()
		}
	default:
		h.State = Disabled
		return h
	}
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	r := m.Core.Probe(probe, c.ID, b)
	if b.Mode == "PIN" && m.missing(b) {
		return h.lostWAN()
	}
	if probe.Err() != nil {
		r.Destination = false
	}
	return h.observe(r, false)
}

// Check snapshots its input and does not wait for probes or hold apply locks.
func (m *Monitor) Check(ctx context.Context, cards []Card) <-chan Card {
	jobs := make(chan Card, len(cards))
	out := make(chan Card, len(cards))
	for _, c := range cards {
		jobs <- c
	}
	close(jobs)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for c := range jobs {
				select {
				case <-ctx.Done():
					return
				case m.slots <- struct{}{}:
				}
				c.Health = m.check(ctx, c)
				<-m.slots
				if ctx.Err() != nil {
					return
				}
				out <- c
			}
		}()
	}
	go func() { wg.Wait(); close(out) }()
	return out
}

// Run coalesces periodic checks with WAN, subscription and manual triggers.
func (m *Monitor) Run(ctx context.Context, events <-chan struct{}, snapshot func() []Card, report func(Card)) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	var results <-chan Card
	var cancel context.CancelFunc
	start := func(notify bool) {
		if cancel != nil {
			cancel()
		}
		round, stop := context.WithCancel(ctx)
		cancel = stop
		cards := snapshot()
		if notify {
			// Publish missing pins without waiting for either Core slot.
			pending := make([]Card, 0, len(cards))
			for _, c := range cards {
				if c.Binding.Mode == "PIN" && m.missing(c.Binding) {
					if c.Health.State != Disabled && c.Health.State != Expired && c.Health.State != Removed {
						c.Health = c.Health.lostWAN()
						report(c)
					}
				} else {
					pending = append(pending, c)
				}
			}
			cards = pending
		}
		results = m.Check(round, cards)
	}
	start(true)
	defer func() { cancel() }()
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-events:
			if !ok {
				return
			}
			start(true)
		case <-t.C:
			if results == nil {
				start(false)
			}
		case c, ok := <-results:
			if !ok {
				results = nil
				continue
			}
			report(c)
		}
	}
}
func (m *Monitor) missing(b Binding) bool {
	return b.WAN == "" || m.WANAvailable == nil || !m.WANAvailable(b.WAN)
}
func (h Health) lostWAN() Health { h.State = WANDown; h.Successes = 0; h.Failure = "wan"; return h }
