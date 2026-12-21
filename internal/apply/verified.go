package apply

import (
	"maps"
	"sync/atomic"

	"github.com/wellboard/wellboard/internal/coreclient"
	"github.com/wellboard/wellboard/internal/store"
)

// VerifiedManifest tracks the artifact checked by Health, not a fresh compile
// against mutable LAN leases. Health alone does not establish a durable commit.
type VerifiedManifest struct {
	active atomic.Pointer[verifiedPlan]
}

type verifiedPlan struct {
	profile string
	sources map[string]string
	id      coreclient.ManifestIdentity
}

func (v *VerifiedManifest) record(p Plan, id coreclient.ManifestIdentity) {
	v.active.Store(&verifiedPlan{profile: store.Digest(p.Profile), sources: maps.Clone(p.Sources), id: id})
}

func (v *VerifiedManifest) clear() {
	if v != nil {
		v.active.Store(nil)
	}
}

// Lookup must be paired with ConfirmedPlan and a live Core identity check.
func (v *VerifiedManifest) Lookup(p Plan) (coreclient.ManifestIdentity, bool) {
	if v != nil {
		a := v.active.Load()
		if a != nil && a.profile == store.Digest(p.Profile) && maps.Equal(a.sources, p.Sources) {
			return a.id, true
		}
	}
	return coreclient.ManifestIdentity{}, false
}
