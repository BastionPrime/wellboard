// Command wellboard serves the Manager on a private Unix socket and acts as an rpcd exec plugin.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/wellboard/wellboard/internal/api"
	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/auth"
	"github.com/wellboard/wellboard/internal/cli"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/coreclient"
	"github.com/wellboard/wellboard/internal/hwid"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/netclient"
	"github.com/wellboard/wellboard/internal/profilecmd"
	"github.com/wellboard/wellboard/internal/store"
	"github.com/wellboard/wellboard/internal/subscription"
	"github.com/wellboard/wellboard/internal/telemetry"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

var version = "dev"

const runtimeDir = "/var/run/wellboard"
const socket = runtimeDir + "/manager.sock"

func manager(access c.Access, v store.Vault, rt apply.Runtime, resolve func(context.Context, model.Profile) (apply.Change, error), pages *telemetry.Pages) (*api.Manager, error) {
	return managerAt(access, v, rt, resolve, pages, 0, nil)
}

func managerAt(access c.Access, v store.Vault, rt apply.Runtime, resolve func(context.Context, model.Profile) (apply.Change, error), pages *telemetry.Pages, base uint64, watcher *dhcpWatcher) (*api.Manager, error) {
	if rt == nil || resolve == nil {
		return nil, errors.New("runtime unavailable")
	}
	sm := apply.NewSafe(v, rt, base)
	if err := sm.Recover(); err != nil {
		return nil, err
	}
	adapter := apply.Adapter[model.Profile, model.ApplyTransaction]{Manager: sm, Resolve: resolve}
	m := api.NewManager(access, adapter)
	m.EnableNikki(v)
	m.EnableSubscriptions(v, &subscription.Updater{
		Fetcher:     subscription.NewClient(version),
		HWIDManager: hwid.NewManager(filepath.Dir(v.Root), true),
	})
	if local, ok := rt.(apply.Local); ok && local.Core != nil {
		if watcher != nil {
			*watcher = dhcpWatcher{runtime: local, manager: sm, api: m, prove: proveDHCP, snapshot: snapshotDHCP}
		}
		if err := m.Register("servers.check", &serverCheck{manager: sm, lookup: local.Verified.Lookup, probe: local.Core.CheckServer, slots: make(chan struct{}, 2)}); err != nil {
			return nil, err
		}
		if err := m.Register("diagnostics.run", newSystemChecks(sm, local, m.SubscriptionChecks, filepath.Dir(v.Root))); err != nil {
			return nil, err
		}
	}
	if err := m.Register("routes.explain", &routeForecast{manager: sm, invoke: invoke}); err != nil {
		return nil, err
	}
	if err := m.Register("config.validate", profileValidator{}); err != nil {
		return nil, err
	}
	for _, name := range []string{"config.transaction", "config.confirm", "config.abort"} {
		if err := m.Register(name, sm); err != nil {
			return nil, err
		}
	}
	if pages != nil {
		if local, ok := rt.(apply.Local); ok && local.Core != nil && pages.Snapshot != nil {
			if err := m.Register("connections.close", connectionCloser{local.Core}); err != nil {
				return nil, err
			}
		}
		if err := m.Register("connections.list", pages); err != nil {
			return nil, err
		}
	}
	if err := m.Register("status", health{adapter, m.SubscriptionChecks, m.SubscriptionUsage}); err != nil {
		return nil, err
	}
	return m, nil
}

type health struct {
	store  c.Store
	checks func(model.Profile) []c.SubscriptionCheck
	usage  func(model.Profile) []c.SubscriptionUsage
}

func (h health) Run(ctx context.Context, name string, _ c.Request) (any, error) {
	p, e := h.store.Active(ctx)
	if e == nil {
		e = p.Validate()
	}
	status := c.Status{Revision: p.Revision}
	if e == nil {
		status.Channels = netclient.Client{}.Channels(ctx, p.ID, p.Revision)
	}
	if e == nil && h.checks != nil {
		status.Checks = h.checks(p)
	}
	if e == nil && h.usage != nil {
		status.Usage = h.usage(p)
	}
	return status, e
}
func serve() error {
	if err := os.MkdirAll(runtimeDir, 0700); err != nil {
		return err
	}
	if prior, e := net.DialTimeout("unix", socket, time.Second); e == nil {
		prior.Close()
		return errors.New("already running")
	} else if errors.Is(e, syscall.ECONNREFUSED) {
		if err := os.Remove(socket); err != nil {
			return err
		}
	}
	l, e := net.Listen("unix", socket)
	if e != nil {
		return e
	}
	defer l.Close()
	if e = os.Chmod(socket, 0600); e != nil {
		return e
	}
	core := coreclient.New(runtimeDir + "/core.sock")
	v := store.Vault{Root: "/etc/wellboard/profiles"}
	rt := apply.Local{Verified: new(apply.VerifiedManifest), Network: netclient.Client{}, Core: core, Compile: compile, Probe: probe,
		LeaseSnapshot: captureDHCP,
		VerifyLeaseChange: func(ctx context.Context, p apply.Plan, previous, current string, bindings *map[string]string) error {
			return proveDHCP(ctx, rebindProof{Plan: p, Previous: previous, Current: current, Bindings: bindings})
		}}
	var m *api.Manager
	var watcher dhcpWatcher
	if e = startRuntime(v, rt); errors.Is(e, errMesh) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		holdErr := rt.SafeMode(ctx)
		cancel()
		if holdErr != nil {
			return errors.Join(e, errStartupHold, holdErr)
		}
		fmt.Fprintln(os.Stderr, errMesh)
		m = api.NewBlockedManager(auth.RPCD{}, errMesh.Error())
	} else if e != nil {
		return e
	} else {
		m, e = managerAt(auth.RPCD{}, v, rt, resolve, &telemetry.Pages{Snapshot: core.Connections, Networks: netclient.Client{}.Networks}, 0, &watcher)
		if e != nil {
			return e
		}
	}
	if state := m.ExpireSubscriptions(context.Background(), time.Now()); state == "recovery" || state == "apply_failed" || state == "invalid" {
		return errors.New("subscription expiration check failed")
	}
	if e = os.WriteFile(runtimeDir+"/manager.ready", []byte(fmt.Sprint(os.Getpid())), 0600); e != nil {
		return e
	}
	defer os.Remove(runtimeDir + "/manager.ready")
	schedule, stopSchedule := context.WithCancel(context.Background())
	defer stopSchedule()
	go m.RunSubscriptionSchedule(schedule)
	if watcher.manager != nil {
		go watcher.run(schedule)
	}
	slots := make(chan struct{}, 8)
	for {
		conn, e := l.Accept()
		if e != nil {
			return e
		}
		select {
		case slots <- struct{}{}:
			go func() {
				defer func() { conn.Close(); <-slots }()
				conn.SetDeadline(time.Now().Add(6 * time.Second))
				var q cli.Call
				if json.NewDecoder(io.LimitReader(conn, 2<<20)).Decode(&q) == nil {
					json.NewEncoder(conn).Encode(m.Call(context.Background(), q.Session, q.Method, []byte(q.Payload)))
				}
			}()
		default:
			conn.Close()
		}
	}
}

var errStartupHold = errors.New("startup protection failed")

// Do not log helper output, source URLs or file paths from wrapped errors.
func startupDiagnostic(err error) string {
	phase, op, reason := "manager", "none", "failed"
	var startup *startupError
	if errors.As(err, &startup) {
		phase = startup.phase
	}
	var netErr *netclient.CommandError
	if errors.As(err, &netErr) {
		op = netErr.Operation()
	}
	var exit *exec.ExitError
	var http *coreclient.HTTPError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		reason = "timeout"
	case errors.Is(err, context.Canceled):
		reason = "cancelled"
	case errors.Is(err, coreclient.ErrManifestMismatch):
		reason = "manifest-mismatch"
	case errors.As(err, &http):
		reason = fmt.Sprintf("core-http-%d", http.StatusCode)
	case errors.Is(err, coreclient.ErrManifestUnavailable):
		reason = "manifest-unavailable"
	case errors.As(err, &exit):
		reason = fmt.Sprintf("exit-%d", exit.ExitCode())
	case errors.Is(err, os.ErrNotExist):
		reason = "missing-file"
	case errors.Is(err, os.ErrPermission):
		reason = "permission"
	}
	message := fmt.Sprintf("manager unavailable: stage=%s network=%s reason=%s", phase, op, reason)
	if errors.Is(err, errStartupHold) {
		message += " safe-mode=failed"
	}
	return message
}

func main() {
	switch filepath.Base(os.Args[0]) {
	case "profile", "profile-x86_64", "profile-aarch64_cortex-a53", "profile-aarch64_generic", "profile-arm_cortex-a7_neon-vfpv4", "profile-mipsel_24kc":
		profilecmd.Main(version)
		return
	}
	args := os.Args[1:]
	if len(args) == 0 || len(args) == 1 && args[0] == "serve" {
		if err := serve(); err != nil {
			fmt.Fprintln(os.Stderr, startupDiagnostic(err))
			os.Exit(1)
		}
		return
	}
	if len(args) == 1 && args[0] == "version" {
		fmt.Println(version)
		return
	}
	os.Exit(cli.Run(args, os.Stdin, os.Stdout, socket))
}

// Optional trusted local compiler. No shell, no secrets in argv, no fallback
// to the legacy generator. Missing helper blocks activation, including restore.
type profileValidator struct{}

func (profileValidator) Run(ctx context.Context, _ string, r c.Request) (any, error) {
	err := invoke(ctx, "validate", r.Profile, nil)
	return c.Valid{Valid: err == nil}, err
}

var helper = "/usr/libexec/wellboard/profile"

func invoke(ctx context.Context, op string, in, out any) error {
	raw, e := json.Marshal(in)
	if e != nil {
		return e
	}
	cmd := exec.CommandContext(ctx, helper, op)
	cmd.Stdin = bytes.NewReader(raw)
	cmd.WaitDelay = time.Second
	// Never forward arbitrary stderr, even from a trusted local executable.
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	diagnostic := func(err error) error {
		if err != nil && stderr.String() == c.ErrUnsupportedProtocol.Error()+"\n" {
			return c.ErrUnsupportedProtocol
		}
		return err
	}
	if out == nil {
		return diagnostic(cmd.Run())
	}
	pipe, e := cmd.StdoutPipe()
	if e != nil {
		return e
	}
	if e = cmd.Start(); e != nil {
		return e
	}
	b, e := io.ReadAll(io.LimitReader(pipe, 8<<20+1))
	pipe.Close()
	if err := cmd.Wait(); err != nil || e != nil || len(b) > 8<<20 {
		return diagnostic(errors.New("profile helper failed"))
	}
	return json.Unmarshal(b, out)
}
func resolve(ctx context.Context, p model.Profile) (apply.Change, error) {
	var pins struct {
		Sources map[string]string `json:"sources"`
	}
	if e := p.Validate(); e != nil {
		return apply.Change{}, e
	}
	if e := invoke(ctx, "resolve", p, &pins); e != nil {
		return apply.Change{}, e
	}
	if pins.Sources == nil {
		return apply.Change{}, errors.New("missing source pins")
	}
	for _, src := range p.RuleSources {
		if pins.Sources[src.ID] == "" {
			return apply.Change{}, errors.New("unresolved source")
		}
	}
	return apply.Change{Plan: apply.Plan{Sources: pins.Sources}, Reason: "apply", Initiator: "rpcd"}, nil
}
func compile(ctx context.Context, p apply.Plan) ([]byte, []byte, error) {
	if _, err := cli.ReadProfile(bytes.NewReader(p.Profile)); err != nil {
		return nil, nil, err
	}
	var artifacts struct{ Core, Network json.RawMessage }
	if err := invoke(ctx, "compile", p, &artifacts); err != nil {
		return nil, nil, err
	}
	for _, b := range []json.RawMessage{artifacts.Core, artifacts.Network} {
		if len(b) == 0 || b[0] != '{' {
			return nil, nil, errors.New("invalid artifact")
		}
	}
	return artifacts.Core, artifacts.Network, nil
}
func probe(ctx context.Context, p apply.Plan) error { return invoke(ctx, "probe", p, nil) }
