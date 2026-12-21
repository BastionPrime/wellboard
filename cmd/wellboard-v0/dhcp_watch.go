package main

import (
	"bytes"
	"context"
	"errors"
	"log"
	"maps"
	"time"

	"github.com/wellboard/wellboard/internal/api"
	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/cli"
	"github.com/wellboard/wellboard/internal/coreclient"
	"github.com/wellboard/wellboard/internal/lan"
)

type dhcpSnapshot struct {
	coreclient.ManifestIdentity
	Bindings map[string]string `json:"bindings"`
}

func snapshotDHCP(ctx context.Context, p apply.Plan) (dhcpSnapshot, error) {
	var result dhcpSnapshot
	err := invoke(ctx, "dhcp-snapshot", p, &result)
	return result, err
}

func captureDHCP(ctx context.Context, p apply.Plan, digest string) (map[string]string, error) {
	snap, err := snapshotDHCP(ctx, p)
	if err != nil {
		return nil, err
	}
	if snap.SHA256 != digest || snap.Bindings == nil {
		return nil, coreclient.ErrManifestMismatch
	}
	return snap.Bindings, nil
}

type dhcpWatcher struct {
	snapshot func(context.Context, apply.Plan) (dhcpSnapshot, error)
	runtime  apply.Local
	manager  *apply.SafeManager
	api      *api.Manager
	prove    func(context.Context, rebindProof) error
	seen     map[string]string
	revision uint64
}

func (w *dhcpWatcher) run(ctx context.Context) {
	reader := lan.Reader{LeaseFile: lan.LeaseFile}
	delay := 2 * time.Second
	ticker := time.NewTimer(delay)
	defer ticker.Stop()
	var warning bool
	var wanRetry <-chan struct{}
	defer func() {
		if wanRetry != nil {
			<-wanRetry
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			wanRetry = scheduleWANRetry(ctx, wanPendingPath, wanRetry, retryWAN)
			attempt, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := w.refresh(attempt, &reader)
			cancel()
			if err != nil && !errors.Is(err, apply.ErrBusy) {
				if !warning {
					log.Print("wellboard: DHCP rebind deferred; bindings not verified")
					warning = true
				}
				delay = min(delay*2, 16*time.Second)
			} else {
				delay = 2 * time.Second
				if err == nil {
					warning = false
				}
			}
			ticker.Reset(delay)
		}
	}
}

func (w *dhcpWatcher) refresh(ctx context.Context, reader *lan.Reader) error {
	if !w.api.DHCPReady() {
		return apply.ErrBusy
	}
	plan, err := w.manager.ConfirmedPlan(ctx)
	if err != nil {
		return err
	}
	p, err := cli.ReadProfile(bytes.NewReader(plan.Profile))
	if err != nil {
		return err
	}
	if len(p.Devices) == 0 {
		return nil
	}
	live, ok := w.runtime.Verified.Lookup(plan)
	if !ok || live.Revision != p.Revision {
		return coreclient.ErrManifestMismatch
	}
	previous := lan.Inventory{}
	for _, dev := range p.Devices {
		previous[dev.ID] = lan.Device{MACs: []string{dev.MAC}}
	}
	leases, err := reader.Discover(previous, nil)
	if err != nil {
		return err
	}
	bindings := make(map[string]string, len(previous))
	for id := range previous {
		if addrs := leases[id].Addresses; len(addrs) == 1 {
			bindings[id] = addrs[0].String()
		}
	}
	if w.revision == p.Revision && maps.Equal(bindings, w.seen) {
		return nil
	}
	snapshot, err := w.snapshot(ctx, plan)
	if err != nil {
		return err
	}
	want := snapshot.ManifestIdentity
	if snapshot.Bindings == nil || !maps.Equal(snapshot.Bindings, bindings) || want.Revision != live.Revision {
		return coreclient.ErrManifestMismatch
	}
	if live == want {
		w.revision = p.Revision
		w.seen = bindings
		return nil
	}
	if err := w.prove(ctx, rebindProof{Plan: plan, Previous: live.SHA256, Current: want.SHA256}); err != nil {
		return err
	}
	network, ok := w.runtime.Network.(interface {
		VerifyActive(context.Context, string, uint64, bool) error
	})
	if !ok {
		return coreclient.ErrManifestUnknown
	}
	verify := func() error {
		if err := network.VerifyActive(ctx, p.ID, p.Revision, p.Standalone()); err != nil {
			return err
		}
		if actual, e := w.runtime.Core.SettledManifest(ctx); e != nil || actual != live {
			return coreclient.ErrManifestMismatch
		}
		return nil
	}
	if err := w.api.RebindDHCP(ctx, plan, p.Revision, live.SHA256, want.SHA256, verify); err != nil {
		return err
	}
	w.revision = p.Revision + 1
	w.seen = bindings
	return nil
}
