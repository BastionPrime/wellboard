package api

import (
	"errors"
	"strconv"
	"sync"
	"time"

	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/subscription"
)

type scheduleChecks struct {
	mu      sync.RWMutex
	records map[scheduleKey]c.SubscriptionCheck
	usage   map[usageKey]c.SubscriptionUsage
}

func (s *scheduleChecks) retain(live map[scheduleKey]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key := range s.records {
		if !live[key] {
			delete(s.records, key)
		}
	}
}

func (s *scheduleChecks) record(key scheduleKey, now, due time.Time, result string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.records == nil {
		s.records = make(map[scheduleKey]c.SubscriptionCheck)
	}
	last := s.records[key].Success
	if result == "updated" || result == "unchanged" {
		last = now.Unix()
	}
	s.records[key] = c.SubscriptionCheck{ID: key.id, Result: result, Attempt: now.Unix(), Success: last, Next: due.Unix()}
}

func (m *Manager) SubscriptionChecks(p model.Profile) []c.SubscriptionCheck {
	m.checks.mu.RLock()
	defer m.checks.mu.RUnlock()
	var out []c.SubscriptionCheck
	for _, sub := range p.Subscriptions {
		if !sub.Enabled || sub.AutoMinutes == 0 {
			continue
		}
		if row, ok := m.checks.records[scheduleKey{p.ID, sub.ID, sub.URLRef, sub.AutoMinutes}]; ok {
			out = append(out, row)
		}
	}
	return out
}

func scheduleError(err error) string {
	switch {
	case errors.Is(err, subscription.ErrHWIDLimit):
		return "device_limit"
	case errors.Is(err, subscription.ErrHWIDNotSupported):
		return "hwid_rejected"
	case errors.Is(err, subscription.ErrRemoved), errors.Is(err, subscription.ErrRevoked):
		return "revoked"
	case errors.Is(err, subscription.ErrExpired):
		return "expired"
	case errors.Is(err, subscription.ErrForbidden):
		return "forbidden"
	case errors.Is(err, subscription.ErrNotFound):
		return "not_found"
	case errors.Is(err, subscription.ErrEmptySubscription):
		return "empty"
	case errors.Is(err, subscription.ErrBodyTooLarge):
		return "too_large"
	case errors.Is(err, subscription.ErrConflictingServers), errors.Is(err, subscription.ErrIntegrity), errors.Is(err, subscription.ErrUnknownFormat):
		return "invalid"
	default:
		return "fetch_failed"
	}
}

type usageKey struct{ profile, id, ref string }

func (s *scheduleChecks) recordUsage(p model.Profile, id string, candidate *subscription.Candidate) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.usage == nil {
		s.usage = make(map[usageKey]c.SubscriptionUsage)
	}
	for _, sub := range p.Subscriptions {
		if sub.ID != id {
			continue
		}
		key := usageKey{p.ID, id, sub.URLRef}
		if candidate == nil {
			delete(s.usage, key)
			return
		}
		usage := candidate.Usage[id]
		if usage.Upload == nil && usage.Download == nil && usage.Total == nil && usage.Expire == 0 {
			delete(s.usage, key)
			return
		}
		number := func(v *int64) string {
			if v == nil {
				return ""
			}
			return strconv.FormatInt(*v, 10)
		}
		s.usage[key] = c.SubscriptionUsage{ID: id, Observed: time.Now().Unix(), Upload: number(usage.Upload), Download: number(usage.Download), Total: number(usage.Total), Expire: usage.Expire}
		return
	}
}

func (s *scheduleChecks) retainUsage(p model.Profile) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.usage) == 0 {
		return
	}
	keep := map[usageKey]bool{}
	for _, sub := range p.Subscriptions {
		if sub.Enabled && sub.Unavailable == "" {
			keep[usageKey{p.ID, sub.ID, sub.URLRef}] = true
		}
	}
	for key := range s.usage {
		if !keep[key] {
			delete(s.usage, key)
		}
	}
}

func (m *Manager) SubscriptionUsage(p model.Profile) []c.SubscriptionUsage {
	m.checks.mu.RLock()
	defer m.checks.mu.RUnlock()
	var out []c.SubscriptionUsage
	for _, sub := range p.Subscriptions {
		if !sub.Enabled || sub.Unavailable != "" {
			continue
		}
		if row, ok := m.checks.usage[usageKey{p.ID, sub.ID, sub.URLRef}]; ok {
			out = append(out, row)
		}
	}
	return out
}
