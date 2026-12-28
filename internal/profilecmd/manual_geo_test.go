package profilecmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	geo "github.com/metacubex/mihomo/component/geodata"
	"github.com/metacubex/mihomo/component/geodata/router"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/log"
	"github.com/sirupsen/logrus"
	"github.com/wellboard/wellboard/internal/model"
	"google.golang.org/protobuf/proto"
)

func TestManualGeoOutput(t *testing.T) {
	oldMode, oldLevel, oldOut := geo.GeodataMode(), log.Level(), logrus.StandardLogger().Out
	var output bytes.Buffer
	t.Cleanup(func() {
		geo.ClearGeoIPCache()
		geo.ClearGeoSiteCache()
		C.SetManagedGeoDir("")
		geo.SetGeodataMode(oldMode)
		log.SetLevel(oldLevel)
		logrus.SetOutput(oldOut)
	})
	C.SetManagedGeoDir("")
	geo.SetGeodataMode(false)
	log.SetLevel(log.INFO)
	logrus.SetOutput(&output)
	stage, dir := t.TempDir(), t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	site, err := proto.Marshal(&router.GeoSiteList{Entry: []*router.GeoSite{{CountryCode: "MEDIA", Domain: []*router.Domain{{Type: router.Domain_Full, Value: "test.invalid"}}}}})
	if err != nil || os.WriteFile(filepath.Join(dir, "GeoSite.dat"), site, 0600) != nil {
		t.Fatal("geo fixture")
	}
	var stats manualCompileStats
	n := manualNetwork{stats: &stats, inspect: func(context.Context) (setupPreview, error) {
		return setupPreview{LAN: "br-lan", WAN: "wan", Port: 7893, IPv6: true, tables: [2]int{11, 12}}, nil
	}}
	profile := model.Profile{ID: "initial", SchemaVersion: 1, Revision: 1, DefaultAction: model.RouteAction{Kind: "BLOCK"}, Rules: []model.Rule{{ID: "geo", Name: "Geo", Priority: 1, Enabled: true, Condition: &model.Condition{Op: "geosite", Value: "MEDIA"}, Action: model.RouteAction{Kind: "BLOCK"}, Failure: model.FailurePolicy{Kind: "BLOCK"}}}}
	if err := n.compile(stage, dir, profile); err != nil {
		t.Fatal(err)
	}
	if stats.Phase != "verified" || stats.TimedOut || stats.Rules != 2 || stats.Servers != 0 || stats.Subscriptions != 0 || stats.Elapsed < stats.Profile+stats.Categories {
		t.Fatal("bad compile summary", stats)
	}
	if output.Len() != 0 || !geo.GeodataMode() || !C.Path.ManagedGeo() || log.Level() != log.SILENT {
		t.Fatalf("manual compilation: geo_log=%t bytes=%d managed=%t dat=%t", bytes.Contains(output.Bytes(), []byte("Load GeoSite rule")), output.Len(), C.Path.ManagedGeo(), geo.GeodataMode())
	}
}
