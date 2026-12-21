package migration

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/wellboard/wellboard/internal/backup"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"github.com/wellboard/wellboard/internal/subscription"
)

// StageInventory104 preserves the group graph, not a boot policy. Strategies
// without a standalone executor remain visible for review, never rewritten.
func StageInventory104(archive, dest string, password []byte) (Inventory104, error) {
	return stage104(archive, dest, password, prepareInventory104)
}

func prepareInventory104(stage string, files map[string][]byte, _ backup.Bundle) (Inventory104, error) {
	return prepareProfile104(stage, files, withInventory104)
}

func (old Staged) public104(text string) bool {
	return !strings.Contains(text, "://") && !strings.Contains(text, old.Identity.HWID) && !strings.Contains(text, old.Identity.Salt)
}

func addInventory104(old Staged, p *model.Profile, vault store.Vault) error {
	sources := make(map[string]model.Source, len(old.State.Sources))
	for _, src := range old.State.Sources {
		if _, ok := sources[src.ID]; ok || !model.ValidID(src.ID) || !old.public104(src.ID) {
			return ErrSnapshot
		}
		sources[src.ID] = src
	}
	subs := make(map[string]model.Subscription, len(p.Subscriptions))
	for _, sub := range p.Subscriptions {
		subs[sub.ID] = sub
	}
	if err := os.Mkdir(vault.Root, 0700); err != nil {
		return ErrSnapshot
	}
	wroteProxy := false
	for _, server := range old.State.Servers {
		src, ok := sources[server.SourceID]
		if !ok || !old.public104(server.Name) || !old.public104(server.ID) || server.Pinned || !model.ManagedProtocol(server.Type) {
			return ErrSnapshot
		}
		switch strings.ToUpper(server.ID) {
		case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "GLOBAL", "COMPATIBLE":
			return ErrSnapshot
		}
		s := model.ProfileServer{ID: server.ID, Name: server.Name, Type: server.Type, Disabled: server.Disabled, Missing: server.Stale}
		switch src.Kind {
		case string(model.SourceManual):
			s.Disabled = s.Disabled || src.Disabled
			if server.Stale {
				return ErrSnapshot
			}
		case string(model.SourceSubscription):
			sub, ok := subs[src.ID]
			if !ok {
				return ErrSnapshot
			}
			s.SubscriptionID = src.ID
			s.Missing = s.Missing || sub.Unavailable != ""
		default:
			return ErrSnapshot
		}
		if !s.Missing {
			data, err := subscription.ProxySource(server)
			if err != nil {
				return ErrSnapshot
			}
			ref, err := vault.PutProxySource(data)
			if err != nil {
				return ErrSnapshot
			}
			if same, err := vault.SameProxySource(ref, data); err != nil || !same {
				return ErrSnapshot
			}
			s.SecretRef = ref
			wroteProxy = true
		}
		p.Servers = append(p.Servers, s)
	}
	for _, g := range old.State.Groups {
		if !old.public104(g.ID) || !old.public104(g.Name) {
			return ErrSnapshot
		}
		switch g.Type {
		case model.GroupSelect, model.GroupFallback, model.GroupURLTest, model.GroupLoadBalance:
		default:
			return ErrSnapshot
		}
		p.ServerGroups = append(p.ServerGroups, model.ServerGroup{ID: g.ID, Name: g.Name, Strategy: string(g.Type), ServerIDs: g.Members})
	}
	if wroteProxy {
		return sync104(filepath.Join(filepath.Dir(vault.Root), "sources"))
	}
	return nil
}
