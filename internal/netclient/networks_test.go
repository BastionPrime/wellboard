package netclient

import (
	"slices"
	"testing"
)

func TestNetworkNames(t *testing.T) {
	m := networkNames([]byte(`{"interface":[{"interface":"wan6","l3_device":"eth1","up":true},{"interface":"wan","l3_device":"eth1","up":true},{"interface":"wan","l3_device":"eth1","up":true},{"interface":"lan","l3_device":"eth1","up":false},{"interface":"wanb","l3_device":"pppoe-wanb","up":true},{"interface":"loopback","l3_device":"lo","up":true}]}`))
	if len(m) != 2 || !slices.Equal(m["eth1"], []string{"wan", "wan6"}) || !slices.Equal(m["pppoe-wanb"], []string{"wanb"}) {
		t.Fatal(m)
	}
	for _, bad := range []string{`{}`, `{"interface":[{"interface":"bad name","l3_device":"eth1","up":true}]}`, `{"interface":null}`, `{"interface":[]}{}`} {
		if networkNames([]byte(bad)) != nil {
			t.Fatal("malformed inventory accepted")
		}
	}
}
