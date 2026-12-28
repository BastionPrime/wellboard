package profilecmd

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/wellboard/wellboard/internal/geodata"
	"github.com/wellboard/wellboard/internal/migration"
	"github.com/wellboard/wellboard/internal/model"
)

type geoSnapshot104 struct{ ip, site []byte }

func migrationGeo104(feeds *migration.NikkiSources104, active bool) (*geoSnapshot104, error) {
	var profile model.Profile
	var err error
	if active {
		profile, err = feeds.CaptureRules104()
	} else {
		profile, err = migration.LegacyCategoryRules104()
	}
	if err != nil {
		return nil, err
	}
	snap, err := captureGeo104("/etc/nikki/run", profile)
	if err != nil {
		return nil, migration.ErrGeo104
	}
	return snap, nil
}

func captureGeo104(dir string, p model.Profile) (*geoSnapshot104, error) {
	ips, sites := categoryTags(p)
	snap := &geoSnapshot104{}
	if len(ips)+len(sites) == 0 {
		return snap, nil
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || !filepath.IsAbs(dir) || resolved != dir {
		return nil, model.ErrProfile
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0022 != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, model.ErrProfile
	}
	if snap.ip, err = readTags104(dir, "GeoIP.dat", ips); err != nil {
		return nil, err
	}
	if snap.site, err = readTags104(dir, "GeoSite.dat", sites); err != nil {
		return nil, err
	}
	if err = snap.validate(p); err != nil {
		return nil, err
	}
	return snap, nil
}

func readTags104[T any](dir, name string, tags map[string]T) ([]byte, error) {
	if len(tags) == 0 {
		return nil, nil
	}
	var source string
	for _, candidate := range []string{name, strings.ToLower(name)} {
		path := filepath.Join(dir, candidate)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || source != "" || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
			return nil, model.ErrProfile
		}
		source = path
	}
	if source == "" {
		return nil, model.ErrProfile
	}
	return selectTags(source, tags)
}

func (s *geoSnapshot104) validate(p model.Profile) error {
	ips, sites := categoryTags(p)
	if (len(ips) > 0) != (len(s.ip) > 0) || (len(sites) > 0) != (len(s.site) > 0) {
		return model.ErrProfile
	}
	if len(ips) > 0 {
		if err := geodata.VisitIPMatchers(s.ip, categoryNames(ips), nil); err != nil {
			return err
		}
	}
	if len(sites) > 0 {
		return geodata.VisitSiteMatchers(s.site, categoryNames(sites), nil)
	}
	return nil
}

func stageCategories104(dir, dest string, p model.Profile) error {
	snap, err := captureGeo104(dir, p)
	if err != nil {
		return err
	}
	return snap.write(dest)
}

func (s *geoSnapshot104) write(dest string) error {
	if len(s.ip)+len(s.site) == 0 {
		return nil
	}
	if err := os.MkdirAll(dest, 0700); err != nil {
		return err
	}
	for name, data := range map[string][]byte{"GeoIP.dat": s.ip, "GeoSite.dat": s.site} {
		if len(data) > 0 {
			if err := writeCategory104(dest, name, data); err != nil {
				return err
			}
		}
	}
	d, err := os.Open(dest)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func writeCategory104(dest, name string, snapshot []byte) error {
	f, err := os.OpenFile(filepath.Join(dest, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(snapshot)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}
