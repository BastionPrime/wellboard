package subscription

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/wellboard/wellboard/internal/convert"
	"github.com/wellboard/wellboard/internal/hwid"
	"github.com/wellboard/wellboard/internal/model"
)

// Store is the persistence contract the Updater needs (implemented by
// *store.Store).
type Store interface {
	Load() (*model.State, error)
}

// Updater performs subscription update rounds: fetch every enabled
// subscription, parse, merge into a private candidate, submit. Failed sources
// record last_error and KEEP their servers (5.7.4: network failure never
// deletes the old list; NFR-5).
type Updater struct {
	mu sync.Mutex
	// Submit delegates persistence and safe apply to the v2 coordinator.
	Submit func(context.Context, *Candidate) error
	// ExpectedSHA256 is supplied by trusted source configuration, not the response.
	ExpectedSHA256 map[string]string `json:"-"`
	// Fetcher pulls subscription bodies (production: *Client).
	Fetcher Fetcher
	// Store provides the current state; only the coordinator may publish.
	Store Store
	// HWID is the device hardware ID sent with every request (FR-2.3).
	// When empty, the updater lazily resolves it via the hwid Manager.
	HWID string `json:"-"`
	// HWIDManager resolves the HWID when HWID is empty; nil disables
	// lazy resolution (Update then fails with errNoHWID).
	HWIDManager *hwid.Manager
	// Device supplies the optional FR-2.3 headers; when nil, the device
	// facts are discovered from the router filesystem.
	Device *DeviceInfo
	// Now is injectable for tests; nil means time.Now.
	Now func() time.Time
	// Log receives human-readable update traces (never URLs — guardrail 5).
	Log func(format string, args ...any)
}

func (u *Updater) now() time.Time {
	if u.Now != nil {
		return u.Now()
	}
	return time.Now()
}

func (u *Updater) logf(format string, args ...any) {
	if u.Log != nil {
		u.Log(format, args...)
	}
}

// resolveHWID returns the HWID to send: the explicit field, else the
// manager's persistent identity.
func (u *Updater) resolveHWID() (string, error) {
	if u.HWID != "" {
		return u.HWID, nil
	}
	if u.HWIDManager == nil {
		return "", errNoHWID
	}
	id, err := u.HWIDManager.Load()
	if err != nil {
		return "", fmt.Errorf("subscription: resolve hwid: %w", err)
	}
	if !hwid.ValidPattern.MatchString(id.HWID) {
		return "", errors.New("subscription: invalid HWID")
	}
	return id.HWID, nil
}

// resolveDevice returns the FR-2.3 device headers.
func (u *Updater) resolveDevice() DeviceInfo {
	if u.Device != nil {
		return *u.Device
	}
	d := hwid.DiscoverDevice()
	return DeviceInfo{OS: d.OS, OSVersion: d.OSVersion, Model: d.Model}
}

// UpdateResult reports per-source outcomes of one round.
type UpdateResult struct {
	// Errors maps source ID → human-readable error (absent = success).
	Errors map[string]string
	// Servers maps source ID → live (non-stale) server count after merge.
	Servers map[string]int
}

// Update runs one scheduled update round for all enabled subscription
// sources. Sources whose per-source interval has not elapsed since their
// last update are SKIPPED (review follow-up B2 / D8: the scheduler tick
// refreshes only due sources). Per-source failures are recorded in the
// result (and in each source's last_error); only a total store failure
// returns a non-nil error.
func (u *Updater) Update(ctx context.Context) (*UpdateResult, error) {
	return u.update(ctx, false)
}

// UpdateForced runs one full round ignoring the per-source interval gate
// (the manual "update now" trigger, FR-1.4).
func (u *Updater) UpdateForced(ctx context.Context) (*UpdateResult, error) {
	return u.update(ctx, true)
}

var (
	ErrConflictingServers = errors.New("conflicting server definitions in subscription")
	ErrIntegrity          = errors.New("subscription integrity failure")
	ErrRemoved            = errors.New("subscription removed")
	ErrRevoked            = errors.New("subscription revoked")
	ErrExpired            = errors.New("subscription expired")
)

type SourceVersion struct {
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
}

type Candidate struct {
	Usage       map[string]Usage         `json:"-"`
	Versions    map[string]SourceVersion `json:"versions"`
	State       *model.State             `json:"-"`
	Result      *UpdateResult
	Changes     map[string]MergeResult
	Unavailable map[string][]string
}

// Prepare never saves. The apply coordinator owns validation and publication.
func (u *Updater) Prepare(ctx context.Context, base *model.State, only string, force bool) (*Candidate, error) {
	// Detach nested routes, groups, source pointers and proxy maps before handing off.
	data, err := json.Marshal(base)
	if err != nil || base == nil {
		return nil, errors.New("invalid subscription snapshot")
	}
	var st model.State
	if json.Unmarshal(data, &st) != nil {
		return nil, errors.New("invalid subscription snapshot")
	}
	hw, err := u.resolveHWID()
	if err != nil {
		return nil, err
	}
	dev := u.resolveDevice()
	now := u.now()
	res := &UpdateResult{Errors: map[string]string{}, Servers: map[string]int{}}
	c := &Candidate{Usage: map[string]Usage{}, Versions: map[string]SourceVersion{}, State: &st, Result: res, Changes: map[string]MergeResult{}, Unavailable: map[string][]string{}}
	found := false
	for i := range st.Sources {
		src := &st.Sources[i]
		if src.Kind != string(model.SourceSubscription) || only != "" && src.ID != only {
			continue
		}
		found = true
		if only == "" && (!src.Enabled || src.Disabled || src.URL == "" || !force && !intervalElapsed(*src, now)) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		body, h, e := u.Fetcher.Fetch(ctx, src.URL, hw, dev)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if e == nil {
			e = h.deviceRefusal()
		}
		if e == nil && len(body) > maxBodyBytes {
			e = ErrBodyTooLarge
		}
		var version SourceVersion
		if e == nil {
			version = SourceVersion{Size: len(body), SHA256: fmt.Sprintf("%x", sha256.Sum256(body))}
			if want := u.ExpectedSHA256[src.ID]; want != "" && !strings.EqualFold(want, version.SHA256) {
				e = ErrIntegrity
			}
		}
		info, usage := parseUsage(h.Userinfo)
		if e == nil && info != nil && info.Expire > 0 && now.Unix() >= info.Expire {
			e = ErrExpired
			src.UserInfo = info
		}
		var proxies []map[string]any
		if e == nil {
			proxies, e = ParseBody(body)
		}
		if e == nil {
			for _, p := range proxies {
				if convert.Validate(p) != nil {
					e = ErrUnknownFormat
					break
				}
			}
		}
		var merge MergeResult
		if e == nil {
			merge = Merge(&st, src.ID, proxies)
			if merge.Conflict {
				e = ErrConflictingServers
			}
		}
		if e != nil {
			recordFailure(src, now)
			src.LastError = errString(e)
			res.Errors[src.ID] = *src.LastError
			if errors.Is(e, ErrRevoked) || errors.Is(e, ErrRemoved) || errors.Is(e, ErrExpired) || src.UserInfo != nil && src.UserInfo.Expire > 0 && src.UserInfo.Expire <= now.Unix() {
				for j := range st.Servers {
					if st.Servers[j].SourceID == src.ID {
						st.Servers[j].Stale = true
					}
				}
			}
			u.logf("source %s: update failed: %s", src.ID, *src.LastError)
		} else {
			c.Versions[src.ID] = version
			c.Usage[src.ID] = usage
			c.Changes[src.ID] = merge
			src.LastError = nil
			src.FailCount = 0
			src.NextRetryAt = ""
			src.LastUpdate = now.UTC().Format(time.RFC3339)
			src.UserInfo = info
			src.Announce = announcePtr(DecodeMaybeBase64(h.Announce))
			src.HWIDStatus = hwidStatusOf(h)
			if src.UpdateIntervalSec == 0 {
				src.UpdateIntervalSec = DefaultIntervalSec
				if iv, ok := ParseIntervalSec(h.UpdateInterval); ok {
					src.UpdateIntervalSec = iv
				}
			}
			res.Servers[src.ID] = countLive(&st, src.ID)
			u.logf("source %s: +%d ~%d stale %d del %d", src.ID, merge.Added, merge.Updated, merge.Stale, merge.Deleted)
		}
		c.Unavailable[src.ID] = StaleServerIDs(&st, src.ID)
	}
	if only != "" && !found {
		return nil, errors.New("subscription not found")
	}
	return c, nil
}

func (u *Updater) update(ctx context.Context, force bool) (*UpdateResult, error) {
	return u.syncStore(ctx, "", force)
}
func (u *Updater) UpdateOne(ctx context.Context, id string) (*UpdateResult, error) {
	if id == "" {
		return nil, ErrNotFound
	}
	return u.syncStore(ctx, id, true)
}

var ErrNoCoordinator = errors.New("subscription candidate coordinator unavailable")

func (u *Updater) syncStore(ctx context.Context, id string, force bool) (*UpdateResult, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	base, err := u.Store.Load()
	if err != nil {
		return nil, err
	}
	c, err := u.Prepare(ctx, base, id, force)
	if err != nil {
		return nil, err
	}
	if len(c.Unavailable) > 0 {
		if u.Submit == nil {
			return c.Result, ErrNoCoordinator
		}
		if ctx.Err() != nil {
			return c.Result, ctx.Err()
		}
		return c.Result, u.Submit(ctx, c)

	}
	return c.Result, err
}

func hwidStatusOf(hdr ResponseHeaders) *model.HWIDStatus {
	st := &model.HWIDStatus{
		Active:       hdr.HWIDActive,
		LimitReached: hdr.HWIDMaxDevices || hdr.HWIDLimit,
		NotSupported: hdr.HWIDNotSupp,
	}
	if !st.Active && !st.LimitReached && !st.NotSupported {
		return nil // no HWID signals on this response
	}
	return st
}

// announcePtr returns a *string for the source announce field.
func announcePtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// countLive counts non-stale servers of the source.
func countLive(st *model.State, sourceID string) int {
	n := 0
	for _, s := range st.Servers {
		if s.SourceID == sourceID && !s.Stale {
			n++
		}
	}
	return n
}

// errString wraps an error for the state's last_error field. Guardrail 5:
// subscription URLs are secrets — anything that looks like a URL fragment
// leaking into a network error is redacted to its host.
func errString(err error) *string {
	s := redactError(err)
	return &s
}

// redactError returns the error text with any URL fragment replaced by the
// "[url redacted]" marker (guardrail 5 / review follow-up B1: the same
// redaction that guarded last_error now also guards UpdateResult.Errors
// and the Log callback, so a secret token can never reach logs or the API
// surface).
func redactError(err error) string {
	for _, safe := range []error{ErrConflictingServers, ErrIntegrity, ErrExpired, ErrRemoved, ErrRevoked, ErrHWIDLimit, ErrHWIDNotSupported, ErrForbidden, ErrNotFound, ErrEmptySubscription, ErrBodyTooLarge, ErrUnknownFormat} {
		if errors.Is(err, safe) {
			return safe.Error()
		}
	}
	if strings.Contains(err.Error(), "http") {
		return "subscription failed [url redacted]"
	}
	return "temporary subscription failure"
}

// intervalElapsed reports whether src is due for a scheduled update at
// time now (review follow-up B2 / D8). A source with no last update or no
// interval is always due; otherwise the elapsed time since LastUpdate
// must be ≥ the per-source interval.
func intervalElapsed(src model.Source, now time.Time) bool {
	if src.FailCount > 0 && src.NextRetryAt != "" {
		next, err := time.Parse(time.RFC3339, src.NextRetryAt)
		if err == nil {
			return !now.Before(next)
		}
	}
	if src.LastUpdate == "" || src.UpdateIntervalSec <= 0 {
		return true
	}
	last, err := time.Parse(time.RFC3339, src.LastUpdate)
	if err != nil {
		return true // unreadable timestamp: safer to fetch than to starve
	}
	return now.Sub(last) >= time.Duration(src.UpdateIntervalSec)*time.Second
}

const (
	baseRetryDelay = 30 * time.Second
	maxRetryDelay  = 30 * time.Minute
)

func recordFailure(src *model.Source, now time.Time) {
	src.FailCount++
	delay := baseRetryDelay
	for n := 1; n < src.FailCount && delay < maxRetryDelay; n++ {
		delay *= 2
	}
	if delay > maxRetryDelay {
		delay = maxRetryDelay
	}
	src.NextRetryAt = now.Add(delay).UTC().Format(time.RFC3339)
}
