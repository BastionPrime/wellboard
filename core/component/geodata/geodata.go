package geodata

import (
	"fmt"
	"strings"

	"github.com/metacubex/mihomo/component/geodata/router"
	C "github.com/metacubex/mihomo/constant"
	"google.golang.org/protobuf/proto"
)

type loader struct {
	LoaderImplementation
}

func (l *loader) LoadGeoSite(list string) ([]*router.Domain, error) {
	if snap := currentSnapshot.Load(); snap != nil {
		entry := snap.site[strings.ToLower(list)]
		if entry == nil || !strings.EqualFold(entry.CountryCode, list) {
			return nil, fmt.Errorf("list %s not found", list)
		}
		return proto.Clone(entry).(*router.GeoSite).Domain, nil
	}
	return l.LoadSiteByPath(C.GeositeName, list)
}

func (l *loader) LoadGeoIP(country string) ([]*router.CIDR, error) {
	if snap := currentSnapshot.Load(); snap != nil {
		entry := snap.ip[strings.ToLower(country)]
		if entry == nil || !strings.EqualFold(entry.CountryCode, country) {
			return nil, fmt.Errorf("country %s not found", country)
		}
		return proto.Clone(entry).(*router.GeoIP).Cidr, nil
	}
	return l.LoadIPByPath(C.GeoipName, country)
}

var loaders map[string]func() LoaderImplementation

func RegisterGeoDataLoaderImplementationCreator(name string, loader func() LoaderImplementation) {
	if loaders == nil {
		loaders = map[string]func() LoaderImplementation{}
	}
	loaders[name] = loader
}

func getGeoDataLoaderImplementation(name string) (LoaderImplementation, error) {
	if geoLoader, ok := loaders[name]; ok {
		return geoLoader(), nil
	}
	return nil, fmt.Errorf("unable to locate GeoData loader %s", name)
}

func GetGeoDataLoader(name string) (Loader, error) {
	loadImpl, err := getGeoDataLoaderImplementation(name)
	if err == nil {
		return &loader{loadImpl}, nil
	}
	return nil, err
}
