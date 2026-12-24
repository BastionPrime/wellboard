package profilecmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strconv"
)

var errManualFirewallPair = errors.New("candidate input rules remain loaded")

func manualInputExpression(comment string, raw json.RawMessage) bool {
	var expr []map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&expr) != nil || len(expr) != 4 || len(expr[2]) != 1 {
		return false
	}
	count, ok := expr[2]["counter"].(map[string]any)
	if !ok || len(count) != 2 {
		return false
	}
	for _, name := range []string{"packets", "bytes"} {
		n, ok := count[name].(json.Number)
		if !ok {
			return false
		}
		if _, err := strconv.ParseUint(string(n), 10, 64); err != nil {
			return false
		}
	}
	delete(expr[2], "counter")
	normalized, err := json.Marshal(expr)
	if err != nil {
		return false
	}
	switch comment {
	case "wellboard:tproxy":
		return string(normalized) == `[{"match":{"left":{"\u0026":[{"meta":{"key":"mark"}},983040]},"op":"==","right":65536}},{"match":{"left":{"socket":{"key":"transparent"}},"op":"==","right":1}},{},{"accept":null}]`
	case "wellboard:redirect":
		return string(normalized) == `[{"match":{"left":{"\u0026":[{"meta":{"key":"mark"}},983040]},"op":"==","right":196608}},{"match":{"left":{"ct":{"key":"status"}},"op":"in","right":"dnat"}},{},{"accept":null}]`
	}
	return false
}

func manualFirewallReady(run firewallRun104) error {
	err := inspectFirewall104(run, false, true)
	if err == errManualFirewallPair {
		return nil
	}
	return err
}

func restoreManualFirewall(run firewallRun104, absent, check func() error) error {
	if run == nil || absent == nil || check == nil {
		return errSetupConflict
	}
	guard := func() error {
		if err := check(); err != nil {
			return err
		}
		return absent()
	}
	if err := guard(); err != nil {
		return err
	}
	if err := inspectFirewall104(run, false, true); err != errManualFirewallPair {
		return err
	}
	if changes, err := run("/sbin/uci", "-q", "changes"); err != nil || len(changes) != 0 {
		return errSetupConflict
	}
	if _, err := run("/sbin/fw4", "check"); err != nil {
		return errSetupConflict
	}
	if err := guard(); err != nil {
		return err
	}
	if _, err := run("/etc/init.d/firewall", "reload"); err != nil {
		return errSetupConflict
	}
	if err := guard(); err != nil {
		return err
	}
	return manualFirewallIdle(run)
}

func manualIncludeAbsent() error {
	if _, err := os.Lstat("/usr/share/nftables.d/chain-pre/input/95-wellboard.nft"); !errors.Is(err, os.ErrNotExist) {
		return errSetupConflict
	}
	return nil
}

func manualPackageStopped() error {
	if err := manualProcessesStopped(); err != nil {
		return err
	}
	return checkFirewallSystem104(manualFirewallReady)
}

func manualFirewallTransition(check func() error) error {
	return checkFirewallSystem104(func(run firewallRun104) error { return restoreManualFirewall(run, manualIncludeAbsent, check) })
}
