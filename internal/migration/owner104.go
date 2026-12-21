package migration

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/wellboard/wellboard/internal/store"
)

type factoryFile104 struct {
	path, digest string
	mode         os.FileMode
}

var factoryFiles104 = []factoryFile104{
	{"etc/config/wellboard", "c7adee975ed96808061150164ce773accffcdd1678f3629d8c4de3911ccb6f80", 0644},
	{"etc/init.d/wellboard", "56295927ded7e2c827f758688434797cfa873ec2164504f1b7d728e5f4bf5078", 0755},
	{"lib/upgrade/keep.d/wellboard", "319a2795e9db89fbc03cd7ea655b0df3dbb1c6430aa7345202ca04864d5add3e", 0644},
	{"usr/bin/wellboard", "4704231fc31ef06798744c5a2ae9ab60e24a9f32fc3307abfa9ef27820c9adf4", 0755},
	{"usr/share/luci/menu.d/luci-app-wellboard.json", "c02d5548cc8520d6dade27380008fe920b996292fe5564a90fea768039ba296a", 0644},
	{"usr/share/rpcd/acl.d/luci-app-wellboard.json", "73dae1183296cb369fac051fc7669415923c6ce76675713e7d14d119d43b6fec", 0644},
	{"usr/share/wellboard/templates/README.md", "2009c0bd1a7985f97577c4782ebc7124fcee756bd9d603138be119188834000f", 0644},
	{"usr/share/wellboard/templates/ads-block.yaml", "9e66479459cdc133eca4da8307d705ac2ff3fdf6d2a614b65ec783e76cefdcda", 0644},
	{"usr/share/wellboard/templates/ai.yaml", "eddea5d599b65ba16eb7922f25ef5c3b39e75fbb747f9ccc1bc9519a5442f69f", 0644},
	{"usr/share/wellboard/templates/all-vpn.yaml", "9444b58c7a92dd4722052b9dabf469f66fc8d895e273c8042e5ca9cc2baeea8d", 0644},
	{"usr/share/wellboard/templates/dev.yaml", "e4472c0cd081d122a2eebbbabfff91a8c9feaa65bb13a15e3e53c8e24ea8ff0c", 0644},
	{"usr/share/wellboard/templates/games.yaml", "fb7f50c73756a35d5998ce299cec59182c3faa8b6f6d986b82d61babdb0f4fad", 0644},
	{"usr/share/wellboard/templates/messengers.yaml", "95b722eb3f8e91a7675968a138765bd45752efc8059d3318ed641fe06374712b", 0644},
	{"usr/share/wellboard/templates/providers/ads.yaml", "bed304350d1ea8e1b8743ae342bf961fd2d4477aa23149d7dfcd954ea2561be5", 0644},
	{"usr/share/wellboard/templates/providers/ai.yaml", "8e27030316385ed9449fe16addac92c8a3d40ce1b97a2fe2b8531508d59f17b4", 0644},
	{"usr/share/wellboard/templates/providers/dev.yaml", "db3ae21beb454d21d3afd8bde9fe0c65d85aa579672ee9e1192e389301ec565c", 0644},
	{"usr/share/wellboard/templates/providers/messengers.yaml", "2a813059c9078dac52bf079d4ed9e30b770910304d936a3c4ac4f180b06ca08f", 0644},
	{"usr/share/wellboard/templates/providers/streaming.yaml", "f27edfd60553f82d772f53f7ecb4afcd8a42fc382aec9575a6d548b4f9ffe900", 0644},
	{"usr/share/wellboard/templates/ru-direct.yaml", "d0af9853c24d7af87f06418a0c701049c0e2e69f2501607f812e849ea6e3e3c3", 0644},
	{"usr/share/wellboard/templates/social.yaml", "ebaaff47b630a96d0f6d57367b41c6a8d9cdf7fb8c00aa95e91ccca314021fcf", 0644},
	{"usr/share/wellboard/templates/streaming.yaml", "7ad12328de822c44c0d46a2f40b87a609b23f932679f7e316ad7da6fd71efd0d", 0644},
	{"usr/share/wellboard/templates/torrents.yaml", "a12bf241facd51047b3241da67f24f34dbf76d22e8036b061c729077f537cc07", 0644},
	{"www/luci-static/resources/view/wellboard/redirect.js", "b18c105a241ede41f4400cc4c3663b7c9dae693aaf958395da121e71dfa797eb", 0644},
}

func restoreDirectory104(root, dir string) bool {
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return false
	}
	switch rel {
	case "etc/init.d", "lib/upgrade", "lib/upgrade/keep.d", "usr/bin", "usr/share", "usr/share/luci", "usr/share/luci/menu.d", "usr/share/rpcd", "usr/share/rpcd/acl.d", "usr/share/wellboard", "usr/share/wellboard/templates", "usr/share/wellboard/templates/providers", "www", "www/luci-static", "www/luci-static/resources", "www/luci-static/resources/view", "www/luci-static/resources/view/wellboard":
		return true
	}
	return false
}

func ownerParents104(root string, create bool) error {
	if !bootDir104(root) {
		return ErrAPKConfigConflict
	}
	seen := make(map[string]bool)
	for _, item := range factoryFiles104 {
		dir := root
		for _, part := range strings.Split(filepath.Dir(item.path), "/") {
			parent := dir
			dir = filepath.Join(dir, part)
			if seen[dir] {
				continue
			}
			if create && restoreDirectory104(root, dir) {
				if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
					if os.Mkdir(dir, 0755) != nil || sync104(parent) != nil {
						return ErrAPKConfigConflict
					}
				}
			}
			if !bootDir104(dir) {
				return ErrAPKConfigConflict
			}
			seen[dir] = true
		}
	}
	return nil
}

func (item factoryFile104) read(root string) ([]byte, os.FileInfo, bool, error) {
	path := filepath.Join(root, item.path)
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, false, ErrAPKConfigConflict
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode() != st.Mode().Perm() || st.Size() < 1 || st.Size() > 9<<20 {
		return nil, nil, false, ErrAPKConfigConflict
	}
	stat := st.Sys().(*syscall.Stat_t)
	trusted := stat.Uid == uint32(os.Geteuid()) && stat.Gid == uint32(os.Getegid())
	if stat.Nlink != 1 || !trusted && (stat.Uid != 65534 || stat.Gid != 65534) {
		return nil, nil, false, ErrAPKConfigConflict
	}
	data, err := io.ReadAll(io.LimitReader(f, st.Size()+1))
	if err != nil || int64(len(data)) != st.Size() {
		return nil, nil, false, ErrAPKConfigConflict
	}
	if item.path == "etc/config/wellboard" && trusted && (st.Mode() == 0600 || st.Mode() == 0644) {
		return nil, st, true, nil
	}
	if store.Digest(data) != item.digest {
		return nil, nil, false, ErrAPKConfigConflict
	}
	return data, st, trusted && st.Mode() == item.mode, nil
}

func (item factoryFile104) replace(root string, st os.FileInfo, data []byte) error {
	path := filepath.Join(root, item.path)
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".wb104-*")
	if err != nil {
		return ErrAPKRestore104
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(item.mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err != nil || closeErr != nil {
		return ErrAPKRestore104
	}
	now, err := os.Lstat(path)
	if err != nil || !os.SameFile(st, now) || st.Mode() != now.Mode() || st.Sys().(*syscall.Stat_t).Ctim != now.Sys().(*syscall.Stat_t).Ctim || now.Sys().(*syscall.Stat_t).Nlink != 1 {
		return ErrAPKConfigConflict
	}
	if os.Rename(tmp.Name(), path) != nil || sync104(dir) != nil {
		return ErrAPKRestore104
	}
	return nil
}

// Replace verified bytes rather than changing the owner of an inode that may still have writable handles.
func ensureOwners104(root string, off func() error, repair bool) error {
	if err := ownerParents104(root, false); err != nil {
		return err
	}
	var pending []factoryFile104
	for _, item := range factoryFiles104 {
		_, _, ok, err := item.read(root)
		if err != nil {
			return err
		}
		if !ok {
			pending = append(pending, item)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	if !repair || off == nil || off() != nil {
		return ErrAPKConfigConflict
	}
	for _, item := range pending {
		data, st, ok, err := item.read(root)
		if err != nil {
			return err
		}
		if ok {
			continue
		}
		if err := item.replace(root, st, data); err != nil {
			return err
		}
	}
	return ensureOwners104(root, nil, false)
}
