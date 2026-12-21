package subscription

import (
	"context"
	"errors"
	"net/url"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

var ErrSourceUnavailable = errors.New("subscription source unavailable")

// PrepareSource reads one committed reference. The caller must recheck the
// active revision before merging its servers into a draft.
func (u *Updater) PrepareSource(ctx context.Context, v store.Vault, active model.Profile, id string) (*Candidate, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if u.Fetcher == nil || active.Validate() != nil || !model.ValidID(id) {
		return nil, ErrSourceUnavailable
	}
	for _, sub := range active.Subscriptions {
		if sub.ID != id || !sub.Enabled {
			continue
		}
		var candidate *Candidate
		err := v.WithURL(active.ID, sub.URLRef, func(raw string) error {
			endpoint, err := url.Parse(raw)
			if err != nil || endpoint.Scheme != "https" || endpoint.User != nil || endpoint.Hostname() == "" || endpoint.Fragment != "" {
				return ErrSourceUnavailable
			}
			base := &model.State{Sources: []model.Source{{ID: sub.ID, Name: sub.Name, Kind: string(model.SourceSubscription), Enabled: true, URL: raw}}}
			candidate, err = u.Prepare(ctx, base, id, true)
			if err != nil {
				return err
			}
			candidate.State.Sources[0].URL = ""
			return nil
		})
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil || candidate == nil {
			return nil, ErrSourceUnavailable
		}
		if reason, failed := candidate.Result.Errors[id]; failed {
			for _, known := range []error{ErrConflictingServers, ErrHWIDLimit, ErrHWIDNotSupported, ErrExpired, ErrRevoked, ErrRemoved, ErrForbidden, ErrNotFound, ErrEmptySubscription, ErrBodyTooLarge, ErrIntegrity, ErrUnknownFormat} {
				if reason == known.Error() {
					return nil, known
				}
			}
			return nil, ErrSourceUnavailable
		}
		if candidate.Result.Servers[id] == 0 {
			return nil, ErrEmptySubscription
		}
		return candidate, nil
	}
	return nil, ErrSourceUnavailable
}
