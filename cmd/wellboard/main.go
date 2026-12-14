// Command wellboard serves the Manager on a private Unix socket and acts as an rpcd exec plugin.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/wellboard/wellboard/internal/api"
	"github.com/wellboard/wellboard/internal/auth"
	"github.com/wellboard/wellboard/internal/cli"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/model"
	"io"
	"net"
	"os"
	"syscall"
	"time"
)

var version = "dev"

const runtimeDir = "/var/run/wellboard"
const socket = runtimeDir + "/manager.sock"

// Read-only until the transactional store is linked. Never persist an unconfirmed profile.
type disk struct{}

func (disk) Active(ctx context.Context) (model.Profile, error) {
	var p model.Profile
	f, e := os.Open("/etc/wellboard/state.json")
	if e != nil {
		return p, e
	}
	defer f.Close()
	return cli.ReadProfile(f)
}
func (disk) Commit(context.Context, uint64, model.Profile) (model.ApplyTransaction, error) {
	return model.ApplyTransaction{}, errors.New("apply not linked")
}
func (disk) Rollback(context.Context, uint64) (model.ApplyTransaction, error) {
	return model.ApplyTransaction{}, errors.New("rollback not linked")
}

type health struct{ store c.Store }

func (h health) Run(ctx context.Context, name string, _ c.Request) (any, error) {
	p, e := h.store.Active(ctx)
	if name == "diagnostics.run" {
		return c.Diagnostics{Healthy: e == nil}, nil
	}
	return c.Status{Revision: p.Revision}, e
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
	m := api.NewManager(auth.RPCD{}, disk{})
	for _, name := range []string{"status", "diagnostics.run"} {
		if e = m.Register(name, health{disk{}}); e != nil {
			return e
		}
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
func main() {
	args := os.Args[1:]
	if len(args) == 0 || len(args) == 1 && args[0] == "serve" {
		if err := serve(); err != nil {
			fmt.Fprintln(os.Stderr, "manager unavailable")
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
