package profilecmd

import (
	"bytes"
	"strings"
	"testing"

	"github.com/metacubex/mihomo/component/geodata/router"
	"github.com/wellboard/wellboard/internal/model"
	"google.golang.org/protobuf/proto"
)

func TestManualRuntimeArguments(t *testing.T) {
	id := strings.Repeat("d", 32)
	a := "--geoip-sha256=" + strings.Repeat("a", 64)
	b := "--geoip-sha256=" + strings.Repeat("b", 64)
	refs := manualGeoReferences([]string{id, a, b})
	if len(refs) != 2 || !strings.HasSuffix(a, refs[0]) || !strings.HasSuffix(b, refs[1]) {
		t.Fatal("lost references")
	}
	for _, args := range [][]string{nil, {id}, {id, a[:len(a)-1]}, {id, a, a}, {id[1:], a}, {id, strings.ToUpper(a)}, {id, a, "--force"}, {id, a, b, a, b, a}, {id, "--geoip-sha256=" + strings.Repeat("x", 64)}} {
		var out bytes.Buffer
		rc, handled := ManualRecoveryCommand(append([]string{"migrate-manual-inspect-runtime"}, args...), &out)
		if !handled || rc != 1 || !strings.Contains(out.String(), `"error":"invalid"`) || strings.Contains(out.String(), id) || strings.Contains(out.String(), "sha256") {
			t.Fatal("unsafe diagnostic arguments")
		}
	}
}

func TestManualRuntimeGeo(t *testing.T) {
	entry := &router.GeoIP{CountryCode: "NL", Cidr: []*router.CIDR{{Ip: []byte{192, 0, 2, 0}, Prefix: 24}}}
	data := func(items ...*router.GeoIP) []byte {
		b, err := proto.Marshal(&router.GeoIPList{Entry: items})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	var p model.Profile
	p.Rules = append(p.Rules, model.Rule{Enabled: true, Condition: &model.Condition{Op: "geoip", Value: "nl"}})
	if runtimeIPTags(data(entry), p) != 1 || runtimeIPTags(data(entry, entry), p) != 0 || runtimeIPTags(data(entry), model.Profile{}) != 0 || runtimeIPTags([]byte("corrupt"), p) != 0 {
		t.Fatal("wrong tag check")
	}
	entry.Cidr[0].Ip[3] = 1
	if runtimeIPTags(data(entry), p) != 0 {
		t.Fatal("accepted noncanonical network")
	}
}
