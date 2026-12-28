package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/migration"
	"github.com/wellboard/wellboard/internal/model"
	"io"
	"net"
	"os"
	"time"
)

type Call struct {
	Session string `json:"ubus_rpc_session"`
	Method  string `json:"method"`
	Payload string `json:"payload"`
}

func ReadProfile(in io.Reader) (model.Profile, error) {
	var p model.Profile
	b, e := io.ReadAll(io.LimitReader(in, 524289))
	if e != nil || len(b) > 524288 || !model.StrictJSON(b, &p) {
		return model.Profile{}, errors.New("invalid profile")
	}
	return p, p.Validate()
}
func Run(args []string, in io.Reader, out io.Writer, socket string) int {
	fail := func(code string) int { json.NewEncoder(out).Encode(c.Reply{Error: &c.Fault{Code: code}}); return 1 }
	if len(args) == 0 {
		return fail("invalid")
	}
	if args[0] == "migrate-manual-routes-stage" {
		if len(args) != 2 {
			return fail("invalid")
		}
		report, err := migration.StageManualRoutes(args[1])
		switch {
		case errors.Is(err, migration.ErrSnapshotPublished):
			return fail("snapshot_published_unconfirmed")
		case errors.Is(err, migration.ErrManualTreeChanged):
			return fail("snapshot_source_changed")
		case errors.Is(err, migration.ErrNikkiSources104):
			return fail("migration_nikki_sources_invalid")
		case err != nil:
			if reason, index, total := migration.NikkiRouteDiagnostic(err); reason != "" {
				_ = json.NewEncoder(out).Encode(struct {
					Error             c.Fault `json:"error"`
					Reason            string  `json:"reason"`
					Rule              int     `json:"rule,omitempty"`
					RuleCount         int     `json:"rule_count,omitempty"`
					InstallAuthorized bool    `json:"install_authorized"`
				}{Error: c.Fault{Code: "migration_nikki_rules_invalid"}, Reason: reason, Rule: index, RuleCount: total})
				return 1
			}
			return fail("migration_nikki_rules_invalid")
		}
		if json.NewEncoder(out).Encode(struct {
			Subscriptions     int  `json:"subscriptions"`
			Servers           int  `json:"servers"`
			Groups            int  `json:"groups"`
			Routes            int  `json:"routes"`
			StagedOnly        bool `json:"staged_only"`
			InstallAuthorized bool `json:"install_authorized"`
		}{report.Subscriptions, report.Servers, report.Groups, report.Routes, true, false}) != nil {
			return 1
		}
		return 0
	}
	if args[0] == "migrate-manual-inventory-stage" {
		if len(args) != 2 {
			return fail("invalid")
		}
		report, err := migration.StageManualInventory(args[1])
		switch {
		case errors.Is(err, migration.ErrSnapshotPublished):
			return fail("snapshot_published_unconfirmed")
		case errors.Is(err, migration.ErrManualTreeChanged):
			return fail("snapshot_source_changed")
		case err != nil:
			return fail("migration_nikki_cache_invalid")
		}
		if json.NewEncoder(out).Encode(struct {
			Subscriptions     int  `json:"subscriptions"`
			Servers           int  `json:"servers"`
			StagedOnly        bool `json:"staged_only"`
			FreshnessVerified bool `json:"freshness_verified"`
			InstallAuthorized bool `json:"install_authorized"`
		}{report.Subscriptions, report.Servers, true, false, false}) != nil {
			return 1
		}
		return 0
	}
	if args[0] == "migrate-manual-cache-inspect" {
		if len(args) != 2 {
			return fail("invalid")
		}
		report, err := migration.InspectManualCache(args[1])
		if err != nil {
			return fail("migration_nikki_cache_invalid")
		}
		if json.NewEncoder(out).Encode(report) != nil {
			return 1
		}
		return 0
	}
	if args[0] == "migrate-manual-sources-stage" {
		if len(args) != 2 {
			return fail("invalid")
		}
		report, err := migration.StageManualSources(args[1])
		switch {
		case errors.Is(err, migration.ErrSnapshotPublished):
			return fail("snapshot_published_unconfirmed")
		case errors.Is(err, migration.ErrManualTreeChanged):
			return fail("snapshot_source_changed")
		case errors.Is(err, migration.ErrNikkiSources104):
			return fail("migration_nikki_sources_invalid")
		case err != nil:
			return fail("snapshot_failed")
		}
		if json.NewEncoder(out).Encode(struct {
			Subscriptions     int  `json:"subscriptions"`
			StagedOnly        bool `json:"staged_only"`
			InstallAuthorized bool `json:"install_authorized"`
		}{report.Subscriptions, true, false}) != nil {
			return 1
		}
		return 0
	}
	if args[0] == "migrate-manual-sources-inspect" {
		if len(args) != 2 {
			return fail("invalid")
		}
		report, err := migration.InspectManualSources(args[1])
		if err != nil {
			return fail("migration_nikki_sources_invalid")
		}
		if json.NewEncoder(out).Encode(report) != nil {
			return 1
		}
		return 0
	}
	if args[0] == "migrate-manual-restore-offline" {
		if len(args) != 4 {
			return fail("invalid")
		}
		report, err := migration.RestoreManualOffline(args[1], args[2], args[3])
		switch {
		case errors.Is(err, migration.ErrSnapshotPublished):
			return fail("snapshot_published_unconfirmed")
		case errors.Is(err, migration.ErrUpgradeSpace104):
			return fail("migration_space_unavailable")
		case err != nil:
			return fail("snapshot_failed")
		}
		if json.NewEncoder(out).Encode(report) != nil {
			return 1
		}
		return 0
	}
	if args[0] == "migrate-manual-data-backup" || args[0] == "migrate-manual-data-verify" {
		if len(args) != 3 {
			return fail("invalid")
		}
		report, err := migration.ManualPair(args[1], args[2], args[0] == "migrate-manual-data-backup")
		switch {
		case errors.Is(err, migration.ErrSnapshotPublished):
			return fail("snapshot_published_unconfirmed")
		case errors.Is(err, migration.ErrManualTreeChanged), errors.Is(err, migration.ErrManualUCIChanged):
			return fail("snapshot_source_changed")
		case errors.Is(err, migration.ErrUpgradeSpace104):
			return fail("migration_space_unavailable")
		case err != nil:
			return fail("snapshot_failed")
		}
		if json.NewEncoder(out).Encode(report) != nil {
			return 1
		}
		return 0
	}
	if args[0] == "migrate-manual-uci-backup" || args[0] == "migrate-manual-uci-verify" {
		if len(args) != 3 {
			return fail("invalid")
		}
		report, err := migration.ManualUCI(args[1], args[2], args[0] == "migrate-manual-uci-backup")
		if errors.Is(err, migration.ErrManualUCIChanged) {
			return fail("snapshot_source_changed")
		}
		if errors.Is(err, migration.ErrSnapshotPublished) {
			return fail("snapshot_published_unconfirmed")
		}
		if err != nil {
			return fail("snapshot_failed")
		}
		if json.NewEncoder(out).Encode(report) != nil {
			return 1
		}
		return 0
	}
	if args[0] == "migrate-manual-data-inspect" {
		if len(args) != 1 {
			return fail("invalid")
		}
		report, err := migration.InspectManualData()
		if errors.Is(err, migration.ErrManualTreeChanged) {
			return fail("snapshot_source_changed")
		}
		if err != nil {
			return fail("snapshot_failed")
		}
		if json.NewEncoder(out).Encode(report) != nil {
			return 1
		}
		return 0
	}
	if args[0] == "migrate-manual-program-inspect" {
		if len(args) != 4 {
			return fail("invalid")
		}
		report, err := migration.InspectManualProgram(args[1], args[2], args[3])
		if errors.Is(err, migration.ErrAPKConfigConflict) {
			return fail("rollback_program_mismatch")
		}
		if err != nil {
			return fail("rollback_program_invalid")
		}
		if json.NewEncoder(out).Encode(report) != nil {
			return 1
		}
		return 0
	}
	if args[0] == "migrate-manual-inspect" {
		if len(args) != 2 {
			return fail("invalid")
		}
		report, err := migration.InspectManual(args[1])
		if err == migration.ErrAPKInventory {
			return fail("rollback_inventory_mismatch")
		}
		if err != nil {
			return fail("rollback_kit_invalid")
		}
		if json.NewEncoder(out).Encode(report) != nil {
			return 1
		}
		return 0
	}
	if args[0] == "migrate104-check-apks" {
		if len(args) != 2 {
			return fail("invalid")
		}
		report, err := migration.CheckAPK104(args[1])
		switch err {
		case migration.ErrAPKInventory:
			return fail("rollback_inventory_mismatch")
		case migration.ErrAPKConfigConflict:
			return fail("rollback_config_pending")
		case migration.ErrAPKRemoval:
			return fail("rollback_removal_unsafe")
		case migration.ErrAPKSolver:
			return fail("rollback_simulation_failed")
		case nil:
			if json.NewEncoder(out).Encode(report) != nil {
				return 1
			}
			return 0
		default:
			return fail("rollback_kit_invalid")
		}
	}
	var operation func(string, string, []byte) (migration.Inventory104, error)
	switch args[0] {
	case "migrate104-backup":
		operation = migration.Backup104
	case "migrate104-restore":
		operation = migration.Restore104
	case "migrate104-sources":
		operation = migration.StageSources104
	case "migrate104-inventory":
		operation = migration.StageInventory104
	case "migrate104-routes":
		operation = migration.StageRoutes104
	}
	if operation != nil {
		return RunMigration(args, in, out, operation)
	}
	if args[0] != "call" && len(args) != 1 {
		return fail("invalid")
	}
	methods := c.Methods()
	var method string
	switch args[0] {
	case "list":
		list := map[string]any{}
		for k := range methods {
			list[k] = map[string]string{"ubus_rpc_session": "", "payload": ""}
		}
		json.NewEncoder(out).Encode(list)
		return 0
	case "validate":
		p, e := ReadProfile(in)
		if e != nil {
			return fail("invalid")
		}
		fmt.Fprintf(out, "{\"revision\":%d}\n", p.Revision)
		return 0
	case "call":
		if len(args) != 2 {
			return fail("invalid")
		}
		method = args[1]
	case "transaction", "confirm", "abort", "diff", "cancel", "save", "get":
		method = "config." + args[0]
	case "export":
		method = "backup.export"
	case "diagnostics":
		method = "diagnostics.run"
	case "rollback":
		method = "config.rollback"
	case "restore":
		method = "backup.import"
	case "apply":
		method = "config.apply"
	case "task":
		method = "tasks.get"
	case "status":
		method = "status"
	default:
		return fail("unknown_method")
	}
	if _, ok := methods[method]; !ok {
		return fail("unknown_method")
	}
	var q Call
	b, e := io.ReadAll(io.LimitReader(in, 2<<20))
	if e != nil || len(b) >= 2<<20 || !model.StrictJSON(b, &q) || q.Method != "" {
		return fail("invalid")
	}
	q.Method = method
	if q.Payload == "" {
		q.Payload = "{}"
	}
	conn, e := net.DialTimeout("unix", socket, time.Second)
	if e != nil {
		return fail("unavailable")
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(6 * time.Second))
	if json.NewEncoder(conn).Encode(q) != nil {
		return fail("unavailable")
	}
	var reply json.RawMessage
	if json.NewDecoder(io.LimitReader(conn, 2<<20)).Decode(&reply) != nil {
		return fail("unavailable")
	}
	if method == "backup.export" || method == "tasks.get" {
		if !validExportReply(method, reply) {
			return fail("invalid")
		}
	}
	json.NewEncoder(out).Encode(reply)
	if args[0] != "call" && bytes.Contains(reply, []byte(`"error":`)) {
		return 1
	}
	return 0
}

func validExportReply(method string, reply []byte) bool {
	var envelope struct {
		Data  json.RawMessage `json:"data"`
		Error *c.Fault        `json:"error,omitempty"`
	}
	if !model.StrictJSON(reply, &envelope) {
		return false
	}
	if envelope.Error != nil {
		return len(envelope.Data) == 0
	}
	var task struct {
		Method string          `json:"method"`
		ID     string          `json:"id"`
		State  string          `json:"state"`
		Result json.RawMessage `json:"result,omitempty"`
		Error  *c.Fault        `json:"error,omitempty"`
	}
	if !model.StrictJSON(envelope.Data, &task) {
		if method != "backup.export" {
			return false
		}
		_, err := ReadProfile(bytes.NewReader(envelope.Data))
		return err == nil
	}
	if !model.ValidID(task.ID) || task.Method == "" {
		return false
	}
	if task.Method != "backup.export" {
		return method == "tasks.get"
	}
	switch task.State {
	case "running":
		return task.Error == nil && len(task.Result) == 0
	case "failed":
		return method == "tasks.get" && task.Error != nil && len(task.Result) == 0
	case "done":
		if method != "tasks.get" || task.Error != nil {
			return false
		}
		_, err := ReadProfile(bytes.NewReader(task.Result))
		return err == nil
	}
	return false
}

func RunMigration(args []string, in io.Reader, out io.Writer, operation func(string, string, []byte) (migration.Inventory104, error)) int {
	fail := func(code string) int { json.NewEncoder(out).Encode(c.Reply{Error: &c.Fault{Code: code}}); return 1 }

	if len(args) != 3 {
		return fail("invalid")
	}
	if file, ok := in.(*os.File); ok {
		st, err := file.Stat()
		if err != nil || st.Mode()&os.ModeCharDevice != 0 {
			return fail("invalid")
		}
	}
	raw, err := io.ReadAll(io.LimitReader(in, 1027))
	defer clear(raw)
	pass := bytes.TrimSuffix(bytes.TrimSuffix(raw, []byte("\n")), []byte("\r"))
	if err != nil || len(pass) > 1024 || len(bytes.TrimSpace(pass)) < 12 || bytes.ContainsAny(pass, "\r\n\x00") {
		return fail("invalid")
	}
	report, err := operation(args[1], args[2], pass)
	if errors.Is(err, migration.ErrRollbackFailed104) {
		return fail("rollback_incomplete")
	}
	if errors.Is(err, migration.ErrReverted104) {
		return fail("migration_failed_rolled_back")
	}
	if errors.Is(err, migration.ErrNikkiRules104) {
		return fail("migration_nikki_rules_invalid")
	}
	if errors.Is(err, migration.ErrGeo104) {
		return fail("migration_geo_unavailable")
	}
	if errors.Is(err, migration.ErrNikkiFetch104) {
		return fail("migration_nikki_fetch_failed")
	}
	if errors.Is(err, migration.ErrNikkiSources104) {
		return fail("migration_nikki_sources_invalid")
	}
	if errors.Is(err, migration.ErrUpgradeSpace104) {
		return fail("migration_space_unavailable")
	}
	if errors.Is(err, migration.ErrRollbackExists) {
		return fail("migration_copy_retained")
	}
	if errors.Is(err, migration.ErrSnapshotPublished) {
		return fail("snapshot_published_unconfirmed")
	}
	if err != nil {
		return fail("snapshot_failed")
	}
	if json.NewEncoder(out).Encode(report) != nil {
		return 1
	}
	return 0
}
