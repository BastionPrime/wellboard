package migration

import (
	"context"
	"encoding/hex"
	"os"
	"path/filepath"
	"syscall"

	"gopkg.in/yaml.v3"
)

type candidateMetadata104 struct {
	Info struct {
		Name, Version, Arch string
		Installed           int64 `yaml:"installed-size"`
	}
	Paths []struct {
		Name  string
		Files []struct {
			Name, Hash, Target string
			Size               int64
			ACL                struct {
				Mode        uint32
				User, Group string
			}
		}
	}
}

func checkCandidateFiles104(ctx context.Context, root, dir string, active bool) error {
	return checkPackageFiles104(ctx, root, dir, candidatePackages104, candidatePaths104, active, false)
}

func checkPackageFiles104(ctx context.Context, root, dir string, packages []package104, paths map[string]string, active, factoryOnly bool) error {
	if !bootDir104(root) {
		return ErrAPKConfigConflict
	}
	seen := map[string]bool{}
	for _, pkg := range packages {
		path := filepath.Join(dir, pkg.filename())
		raw, err := runAPK104(ctx, []string{"adbdump", path})
		if err != nil || len(raw) > 1<<20 {
			return ErrAPKKit
		}
		var metadata candidateMetadata104
		if yaml.Unmarshal(raw, &metadata) != nil || metadata.Info.Name != pkg.name || metadata.Info.Version != pkg.version || metadata.Info.Arch != pkg.arch {
			return ErrAPKKit
		}
		for _, folder := range metadata.Paths {
			if len(folder.Files) == 0 {
				continue
			}
			if !filepath.IsLocal(folder.Name) || filepath.Clean(folder.Name) != folder.Name {
				return ErrAPKKit
			}
			for parent := folder.Name; parent != "."; parent = filepath.Dir(parent) {
				if !bootDir104(filepath.Join(root, parent)) {
					return ErrAPKConfigConflict
				}
			}
			for _, file := range folder.Files {
				if !filepath.IsLocal(file.Name) || file.Name == "." || filepath.Base(file.Name) != file.Name || file.ACL.User != "root" || file.ACL.Group != "root" {
					return ErrAPKKit
				}
				rel := filepath.Join(folder.Name, file.Name)
				if seen[rel] || paths[rel] != pkg.name {
					return ErrAPKKit
				}
				seen[rel] = true
				target := filepath.Join(root, rel)
				st, err := os.Lstat(target)
				if err != nil {
					return ErrAPKConfigConflict
				}
				if !factoryOnly && rel == "etc/config/wellboard" && file.Hash == factoryClient104 && file.Size == 478 && st.Size() == 286 {
					file.Size = 286
					file.Hash = committedClient104
					if active {
						file.Hash = activeClient104
					}
				}
				if st.Size() != file.Size || st.Mode().Perm() != os.FileMode(file.ACL.Mode) {
					return ErrAPKConfigConflict
				}
				stat := st.Sys().(*syscall.Stat_t)
				if stat.Uid != uint32(os.Geteuid()) || stat.Gid != uint32(os.Getegid()) || stat.Nlink != 1 {
					return ErrAPKConfigConflict
				}
				if rel == "usr/bin/wellboard" {
					link, err := os.Readlink(target)
					if err != nil || link != "../libexec/wellboard/profile" || file.Target != "00a0"+hex.EncodeToString([]byte(link)) {
						return ErrAPKConfigConflict
					}
					continue
				}
				if file.Target != "" || len(file.Hash) != 64 || st.Mode() != os.FileMode(file.ACL.Mode) {
					return ErrAPKConfigConflict
				}
				if _, err := checkAPK104(target, file.Hash); err != nil {
					return ErrAPKConfigConflict
				}
			}
		}
	}
	if len(seen) != len(paths) || !seen["usr/bin/wellboard"] {
		return ErrAPKKit
	}
	return nil
}
