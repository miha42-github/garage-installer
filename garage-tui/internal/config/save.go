package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Per-cluster files (docs/plans/PHASE_3_GARAGE_INSTALLER.md §6.2). The legacy
// ~/.garage-installer/config.json holds a live cluster's only copy of its
// rpc_secret/admin_token on this machine, so the write path below is
// built so that no caller can reach it: every write goes through
// guardWritePath, which only accepts <BaseDir>/clusters/<name>.json.

var clusterNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// ErrClusterExists is returned by SaveNew when a cluster file with that
// name already exists. A new install must pick another name rather than
// replace another cluster's secrets.
var ErrClusterExists = errors.New("cluster file already exists")

// ValidateClusterName checks name is usable as a cluster file name.
func ValidateClusterName(name string) error {
	if !clusterNameRE.MatchString(name) {
		return fmt.Errorf("invalid cluster name %q: use 1-63 lowercase letters, digits or hyphens, starting with a letter or digit", name)
	}
	return nil
}

// ClustersDir returns ~/.garage-installer/clusters.
func ClustersDir() (string, error) {
	base, err := BaseDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "clusters"), nil
}

// ClusterPath returns ~/.garage-installer/clusters/<name>.json.
func ClusterPath(name string) (string, error) {
	if err := ValidateClusterName(name); err != nil {
		return "", err
	}
	dir, err := ClustersDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name+".json"), nil
}

// guardWritePath is the single gate every write passes. It refuses the
// legacy config.json outright, anything not directly inside clusters/,
// anything not named <valid-name>.json, and an existing symlink (which
// could point back at the legacy file).
func guardWritePath(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolving %s: %w", path, err)
	}
	legacy, err := DefaultPath()
	if err != nil {
		return err
	}
	if abs == legacy {
		return fmt.Errorf("refusing to write %s: it is the Deno wizard's cluster config and is read-only to garage-tui", legacy)
	}
	dir, err := ClustersDir()
	if err != nil {
		return err
	}
	if filepath.Dir(abs) != dir {
		return fmt.Errorf("refusing to write %s: cluster files may only be written inside %s", abs, dir)
	}
	name := strings.TrimSuffix(filepath.Base(abs), ".json")
	if !strings.HasSuffix(abs, ".json") || ValidateClusterName(name) != nil {
		return fmt.Errorf("refusing to write %s: not a <cluster-name>.json file", abs)
	}
	if fi, err := os.Lstat(abs); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to write %s: it is a symlink", abs)
	}
	return nil
}

func encode(cfg *GarageClusterFile) ([]byte, error) {
	if cfg == nil {
		return nil, errors.New("nil config")
	}
	if err := ValidateClusterName(cfg.ClusterName); err != nil {
		return nil, err
	}
	if len(cfg.Nodes) == 0 {
		return nil, errors.New("config has no nodes")
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encoding config: %w", err)
	}
	return append(data, '\n'), nil
}

func ensureClustersDir() (string, error) {
	dir, err := ClustersDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("creating %s: %w", dir, err)
	}
	return dir, nil
}

// SaveNew writes cfg to clusters/<cfg.ClusterName>.json, failing with
// ErrClusterExists if that file already exists (O_EXCL: no check-then-write
// race). Returns the path written.
func SaveNew(cfg *GarageClusterFile) (string, error) {
	data, err := encode(cfg)
	if err != nil {
		return "", err
	}
	if _, err := ensureClustersDir(); err != nil {
		return "", err
	}
	path, err := ClusterPath(cfg.ClusterName)
	if err != nil {
		return "", err
	}
	if err := guardWritePath(path); err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("%w: %s (choose a different cluster name)", ErrClusterExists, path)
		}
		return "", fmt.Errorf("creating %s: %w", path, err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return "", fmt.Errorf("writing %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("closing %s: %w", path, err)
	}
	return path, nil
}

// Update rewrites an existing cluster file atomically (temp file + rename,
// mode 0600). It refuses to create a file that doesn't exist yet: use
// SaveNew for that, so "update" can never silently become "create".
func Update(cfg *GarageClusterFile) (string, error) {
	data, err := encode(cfg)
	if err != nil {
		return "", err
	}
	path, err := ClusterPath(cfg.ClusterName)
	if err != nil {
		return "", err
	}
	if err := guardWritePath(path); err != nil {
		return "", err
	}
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("updating %s: %w", path, err)
	}
	return path, writeAtomic(path, data)
}

// RenameUninstalled moves clusters/<name>.json aside to
// clusters/<name>.json.uninstalled-<stamp> after an uninstall. It never
// deletes: that file may be the only copy of the cluster's secrets.
func RenameUninstalled(name, stamp string) (string, error) {
	path, err := ClusterPath(name)
	if err != nil {
		return "", err
	}
	if err := guardWritePath(path); err != nil {
		return "", err
	}
	dest := path + ".uninstalled-" + stamp
	if _, err := os.Stat(dest); err == nil {
		return "", fmt.Errorf("%s already exists", dest)
	}
	if err := os.Rename(path, dest); err != nil {
		return "", fmt.Errorf("renaming %s: %w", path, err)
	}
	return dest, nil
}

func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("creating temp file for %s: %w", path, err)
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		cleanup()
		return fmt.Errorf("writing %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return fmt.Errorf("replacing %s: %w", path, err)
	}
	return nil
}
