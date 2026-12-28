package tunnel

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"syscall"
	"time"

	C "github.com/metacubex/mihomo/constant"
)

var errNoCandidate = errors.New("no usable route candidate")

func primaryFailure(err error) string {
	var timeout net.Error
	var dnsErr *net.DNSError
	var untrusted x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	switch {
	case errors.Is(err, errNoCandidate):
		return "expired"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, syscall.ETIMEDOUT), errors.As(err, &timeout) && timeout.Timeout():
		return "timeout"
	case errors.As(err, &dnsErr):
		return "dns"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "refused"
	case errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH):
		return "unreachable"
	case errors.As(err, &untrusted), errors.As(err, &hostname), errors.As(err, &invalid):
		return "certificate"
	default:
		return "connect_failed"
	}
}

// Only setup can fail over. Never replay payload after a successful dial.
func dialRoute[T any](ctx context.Context, primary C.Proxy, rule C.Rule, udp bool, cause *string, dial func(context.Context, C.Proxy) (T, error), report func(C.Proxy, error)) (zero T, err error) {
	r, managed := rule.(*C.CompiledRule)
	if managed && len(r.ExpiresAt) > 0 {
		original := dial
		dial = func(c context.Context, p C.Proxy) (T, error) {
			until := r.ExpiresAt[p.Name()]
			if until <= 0 {
				return original(c, p)
			}
			deadline := time.Unix(until, 0)
			if !time.Now().Before(deadline) {
				return zero, errNoCandidate
			}
			limited, cancel := context.WithDeadline(c, deadline)
			defer cancel()
			return original(limited, p)
		}
	}
	measured := managed && r.HealthCheck204
	if measured && (!isManagedHealthProxy(primary) || primary.Name() != r.Primary || len(r.Fallback) == 0) {
		return zero, errNoCandidate
	}
	if !managed || len(r.Fallback) == 0 || primary.Name() != r.Primary {
		return retry(ctx, func(c context.Context) (T, error) { return dial(c, primary) }, func(e error) { report(primary, e) })
	}

	fallback := r.Fallback
	first := -1
	if measured {
		// Budget the dial only across candidates that can actually be tried.
		var available [63]C.Proxy
		fallback = available[:0]
		now := time.Now()
		eligible := func(p C.Proxy) (bool, string) {
			switch {
			case !isManagedHealthProxy(p):
				return false, "unreachable"
			case udp && !p.SupportUDP():
				return false, "udp_unsupported"
			case r.ExpiresAt[p.Name()] > 0 && !now.Before(time.Unix(r.ExpiresAt[p.Name()], 0)):
				return false, "expired"
			case !p.AliveForTestUrl(C.DefaultTestURL):
				return false, "unreachable"
			}
			return true, ""
		}
		if ok, reason := eligible(primary); !ok {
			first = 0
			if cause != nil {
				*cause = reason
			}
		}
		for _, p := range r.Fallback {
			if ok, _ := eligible(p); ok {
				fallback = append(fallback, p)
			}
		}
	}
	if ctx.Err() != nil {
		return zero, ctx.Err()
	}
	err = errNoCandidate
	for i := first; i < len(fallback); i++ {
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		p := primary
		if i >= 0 {
			p = fallback[i]
		}
		if udp && !p.SupportUDP() {
			if i < 0 && cause != nil {
				*cause = "udp_unsupported"
			}
			continue
		}
		attempt := ctx
		var cancel context.CancelFunc
		if deadline, ok := ctx.Deadline(); ok && i < len(fallback)-1 {
			attempt, cancel = context.WithTimeout(ctx, time.Until(deadline)/time.Duration(len(fallback)-i))
		}
		conn, e := dial(attempt, p)
		if e != nil && i < 0 && cause != nil {
			*cause = primaryFailure(e)
			if *cause == "connect_failed" && errors.Is(attempt.Err(), context.DeadlineExceeded) {
				*cause = "timeout"
			}
		}
		if cancel != nil {
			cancel()
		}
		if e == nil {
			return conn, nil
		}
		report(p, e)
		err = e
		if !errors.Is(e, errNoCandidate) && shouldStopRetry(e) {
			break
		}
	}
	return zero, err
}
