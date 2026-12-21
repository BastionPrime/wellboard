package migration

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

var initScripts104 = map[string]string{
	"wellboard": "56295927ded7e2c827f758688434797cfa873ec2164504f1b7d728e5f4bf5078",
	"nikki":     "e2716e7212ad1f94d8c3e858875d58877641db0a3d29ee462372919841a5fc38",
}
var bootOrder104 = []string{"S99nikki", "S99wellboard", "K10nikki", "K10wellboard"}

type bootLinks104 map[string]string

func bootDir104(dir string) bool {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || resolved != dir || !filepath.IsAbs(dir) {
		return false
	}
	st, err := os.Lstat(dir)
	return err == nil && st.IsDir() && st.Mode().Perm()&0022 == 0 && st.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid())
}

func originalInit104(etc string) bool {
	dir := filepath.Join(etc, "init.d")
	if !bootDir104(dir) {
		return false
	}
	for name, want := range initScripts104 {
		path := filepath.Join(dir, name)
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0100 == 0 {
			return false
		}
		data, err := readLegacy(path, 65536, false)
		if err != nil || store.Digest(data) != want {
			return false
		}
	}
	_, err := os.Lstat(filepath.Join(dir, "wellboard-core"))
	return errors.Is(err, os.ErrNotExist)
}

func bootTarget104(key, target string) bool {
	for _, k := range bootOrder104 {
		if key == k {
			return target == "../init.d/"+k[3:] || target == "/etc/init.d/"+k[3:]
		}
	}
	return false
}

func bootScan104(dir string) (bootLinks104, error) {
	if !bootDir104(dir) {
		return nil, ErrSnapshot
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, ErrSnapshot
	}
	links := bootLinks104{}
	for _, entry := range entries {
		key := entry.Name()
		target, _ := os.Readlink(filepath.Join(dir, key))
		if !strings.Contains(key, "nikki") && !strings.Contains(key, "wellboard") && !strings.Contains(target, "/init.d/nikki") && !strings.Contains(target, "/init.d/wellboard") {
			continue
		}
		if !bootTarget104(key, target) {
			return nil, ErrAPKConfigConflict
		}
		links[key] = target
	}
	return links, nil
}

func bootManifest104(slot string) (bootLinks104, error) {
	if !privateDir(slot) {
		return nil, ErrSnapshot
	}
	raw, err := readLegacy(filepath.Join(slot, "boot.json"), 512, true)
	var links bootLinks104
	if err != nil || !model.StrictJSON(raw, &links) || links == nil {
		return nil, ErrSnapshot
	}
	decoded := bootLinks104{}
	for _, key := range bootOrder104 {
		if target, ok := links[strings.ToLower(key)]; ok && bootTarget104(key, target) {
			decoded[key] = target
		}
	}
	if len(decoded) != len(links) {
		return nil, ErrSnapshot
	}
	return decoded, nil
}

func bootPair104(etc, slot string) (bootLinks104, bootLinks104, error) {
	want, err := bootManifest104(slot)
	if err != nil {
		return nil, nil, err
	}
	live, err := bootScan104(filepath.Join(etc, "rc.d"))
	if err != nil {
		return nil, nil, err
	}
	held, err := bootScan104(filepath.Join(slot, "boot"))
	if err != nil {
		return nil, nil, err
	}
	if len(live)+len(held) != len(want) {
		return nil, nil, ErrAPKConfigConflict
	}
	for key, target := range want {
		if (live[key] == "") == (held[key] == "") || live[key]+held[key] != target {
			return nil, nil, ErrAPKConfigConflict
		}
	}
	return live, held, nil
}

func parked104(etc, slot string) bool {
	live, _, err := bootPair104(etc, slot)
	return err == nil && len(live) == 0
}

func moveBoot104(etc, slot string, restore bool, off func() error) error {
	if off == nil || !originalInit104(etc) {
		return ErrSnapshot
	}
	from, to := filepath.Join(etc, "rc.d"), filepath.Join(slot, "boot")
	if restore {
		from, to = to, from
	}
	for i := range bootOrder104 {
		live, held, err := bootPair104(etc, slot)
		if err != nil {
			return err
		}
		key, links := bootOrder104[i], live
		if restore {
			key, links = bootOrder104[len(bootOrder104)-1-i], held
		}
		if links[key] == "" {
			continue
		}
		if off() != nil || !originalInit104(etc) {
			return ErrSnapshot
		}
		src := filepath.Join(from, key)
		target, err := os.Readlink(src)
		if err != nil || target != links[key] {
			return ErrAPKConfigConflict
		}
		if unix.Renameat2(unix.AT_FDCWD, src, unix.AT_FDCWD, filepath.Join(to, key), unix.RENAME_NOREPLACE) != nil {
			return ErrAPKConfigConflict
		}
		if errors.Join(sync104(from), sync104(to)) != nil {
			return ErrSnapshotPublished
		}
	}
	live, held, err := bootPair104(etc, slot)
	if err != nil || restore && len(held) != 0 || !restore && len(live) != 0 {
		return ErrAPKConfigConflict
	}
	return nil
}

func prepareBoot104(etc, tmp string) error {
	if !clearDefaults104(etc) {
		return ErrAPKConfigConflict
	}
	if err := saveDataState104(etc, tmp); err != nil {
		return err
	}
	defaults := filepath.Join(tmp, "defaults")
	if os.Mkdir(defaults, 0700) != nil || sync104(defaults) != nil {
		return ErrSnapshot
	}
	if !originalInit104(etc) {
		return ErrSnapshot
	}
	links, err := bootScan104(filepath.Join(etc, "rc.d"))
	if err != nil {
		return err
	}
	encoded := bootLinks104{}
	for key, target := range links {
		encoded[strings.ToLower(key)] = target
	}
	data, err := json.Marshal(encoded)
	if err != nil || write104(filepath.Join(tmp, "boot.json"), data) != nil {
		return ErrSnapshot
	}
	dir := filepath.Join(tmp, "boot")
	if os.Mkdir(dir, 0700) != nil || sync104(dir) != nil {
		return ErrSnapshot
	}
	return nil
}

func SaveWithBoot104(etc string, off func() error) error { return saveUCI104(etc, off, true, nil, nil) }

func RestoreWithBoot104(etc string, off func() error) error {
	if started, err := defaultsStarted104(etc); err != nil || started && ensureOwners104(filepath.Dir(etc), nil, false) != nil {
		return ErrAPKConfigConflict
	}
	if err := checkDataState104(etc, false); err != nil {
		return err
	}
	if !defaultsReady104(etc) {
		return ErrAPKConfigConflict
	}
	u, err := uciPaths104(etc)
	if err != nil {
		return err
	}
	if _, _, err := bootPair104(etc, u.slot); err != nil {
		return err
	}
	if !originalInit104(etc) {
		return ErrSnapshot
	}
	sums, err := u.manifest()
	if err != nil {
		return err
	}
	restored := func() bool {
		for _, name := range uciNames104 {
			if state, err := configState104(filepath.Join(u.dir, name)); err != nil || state != sums[name] {
				return false
			}
		}
		return true
	}
	if !restored() && !parked104(etc, u.slot) {
		return ErrAPKConfigConflict
	}
	if err := RestoreUCI104(etc, off); err != nil {
		return err
	}
	return moveBoot104(etc, u.slot, true, func() error {
		if off() != nil || !restored() || checkDataState104(etc, false) != nil {
			return ErrSnapshot
		}
		return nil
	})
}
