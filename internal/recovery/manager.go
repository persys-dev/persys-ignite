// Package recovery implements the "Recovery Manager" component: periodic
// backups of Ignite's own state plus any operator-declared data paths
// (etcd/Vault data directories), and a restore workflow for disaster
// recovery.
//
// If the `backupeer` binary (github.com/persys-dev/backupeer) is present in
// PATH, it is used for backup/restore so Ignite stays consistent with the
// rest of the Persys Cloud toolchain. Otherwise this package falls back to
// a built-in tar+gzip implementation using only the standard library, so
// Recovery works out of the box with zero extra installs.
package recovery

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

type Manager struct {
	// BackupDir is where snapshot archives are written.
	BackupDir string
	// Paths are additional directories to include in each backup (e.g.
	// etcd data-dir, Vault storage). Ignite's own state dir is always
	// included automatically.
	Paths []string
	// StateDir is Ignite's own state directory (always backed up).
	StateDir string
}

func NewManager(backupDir, stateDir string, extraPaths []string) *Manager {
	return &Manager{BackupDir: backupDir, StateDir: stateDir, Paths: extraPaths}
}

// Backup produces a timestamped snapshot archive and returns its path.
func (m *Manager) Backup(ctx context.Context) (string, error) {
	if err := os.MkdirAll(m.BackupDir, 0o750); err != nil {
		return "", fmt.Errorf("creating backup dir: %w", err)
	}
	name := fmt.Sprintf("ignite-backup-%s.tar.gz", time.Now().UTC().Format("20060102-150405"))
	dest := filepath.Join(m.BackupDir, name)

	paths := append([]string{m.StateDir}, m.Paths...)

	if bp, err := exec.LookPath("backupeer"); err == nil {
		args := append([]string{"create", "--output", dest}, paths...)
		out, err := exec.CommandContext(ctx, bp, args...).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("backupeer create failed: %w: %s", err, out)
		}
		return dest, nil
	}

	if err := tarGzPaths(dest, paths); err != nil {
		return "", fmt.Errorf("built-in backup failed: %w", err)
	}
	return dest, nil
}

// Restore extracts a backup archive, restoring Ignite state (and any extra
// paths captured in that archive) in place. Target RTO from the design doc
// is < 15 minutes; a local tar-based restore of typical state sizes
// (megabytes) completes in seconds, so the RTO budget is dominated by
// re-provisioning infrastructure (handled by `ignite bootstrap`/`ignite
// restore`'s reconciliation pass), not by this extraction step.
func (m *Manager) Restore(ctx context.Context, archivePath string) error {
	if bp, err := exec.LookPath("backupeer"); err == nil {
		out, err := exec.CommandContext(ctx, bp, "restore", "--input", archivePath, "--target", "/").CombinedOutput()
		if err != nil {
			return fmt.Errorf("backupeer restore failed: %w: %s", err, out)
		}
		return nil
	}
	return untarGz(archivePath, "/")
}

func tarGzPaths(dest string, paths []string) error {
	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer f.Close()
	gw := gzip.NewWriter(f)
	defer gw.Close()
	tw := tar.NewWriter(gw)
	defer tw.Close()

	for _, root := range paths {
		info, err := os.Stat(root)
		if err != nil {
			if os.IsNotExist(err) {
				continue // optional path (e.g. etcd dir not configured yet)
			}
			return err
		}
		if !info.IsDir() {
			continue
		}
		err = filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			hdr, err := tar.FileInfoHeader(fi, "")
			if err != nil {
				return err
			}
			hdr.Name = p // store absolute path so restore can reproduce layout
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			if fi.IsDir() {
				return nil
			}
			file, err := os.Open(p)
			if err != nil {
				return err
			}
			defer file.Close()
			_, err = io.Copy(tw, file)
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func untarGz(archivePath, targetRoot string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gr.Close()
	tr := tar.NewReader(gr)

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		target := filepath.Join(targetRoot, hdr.Name)
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, os.FileMode(hdr.Mode)); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, os.FileMode(hdr.Mode))
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return err
			}
			out.Close()
		}
	}
}
