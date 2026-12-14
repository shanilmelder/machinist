package runner

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/owainlewis/machinist/internal/protocol"
)

// Limits on what a checkpoint keeps of the control directory, unpacked. The
// packed archive also counts against protocol.MaxPatchBytes with the rest of
// the checkpoint.
const (
	maxKeptBytes = 32 << 20
	maxKeptFiles = 4096
)

// packKept packs the regular files under the kept paths of the control
// directory into a gzipped tar. A path that is not there is left out, and so
// is anything that is not a regular file or a directory: symlinks are never
// followed. It returns nil when there is nothing to keep, and
// errCheckpointTooLarge when the archive would pass protocol.MaxPatchBytes.
func packKept(control string, keep []string) ([]byte, error) {
	if len(keep) == 0 {
		return nil, nil
	}
	root, err := os.OpenRoot(control)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	out := &boundedBuffer{limit: protocol.MaxPatchBytes}
	zipped := gzip.NewWriter(out)
	archive := tar.NewWriter(zipped)
	var files int
	var total int64
	add := func(name string, entry fs.DirEntry) error {
		info, err := entry.Info()
		if err != nil {
			return err
		}
		files++
		total += info.Size()
		if files > maxKeptFiles {
			return fmt.Errorf("keep: more than %d files", maxKeptFiles)
		}
		if total > maxKeptBytes {
			return fmt.Errorf("%w: kept files are over %d MiB", errCheckpointTooLarge, maxKeptBytes>>20)
		}
		file, err := root.Open(name)
		if err != nil {
			return err
		}
		defer file.Close()
		header := &tar.Header{Typeflag: tar.TypeReg, Name: name, Size: info.Size(), Mode: int64(info.Mode().Perm()), ModTime: info.ModTime(), Format: tar.FormatPAX}
		if err := archive.WriteHeader(header); err != nil {
			return err
		}
		_, err = io.CopyN(archive, file, info.Size())
		return err
	}
	for _, kept := range keep {
		if err := checkKeptName(kept); err != nil {
			return nil, err
		}
		info, err := root.Lstat(kept)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			continue
		}
		err = fs.WalkDir(root.FS(), kept, func(name string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			return add(name, entry)
		})
		if err != nil {
			return nil, keptError(err)
		}
	}
	if err := archive.Close(); err != nil {
		return nil, keptError(err)
	}
	if err := zipped.Close(); err != nil {
		return nil, keptError(err)
	}
	if files == 0 {
		return nil, nil
	}
	return out.buf.Bytes(), nil
}

// keptError says a write that passed the size limit was too large.
func keptError(err error) error {
	if errors.Is(err, errCheckpointTooLarge) {
		return err
	}
	return fmt.Errorf("keep: %w", err)
}

// unpackKept puts back the files packKept saved, replacing files of the same
// name and leaving the rest of the control directory as it is. It refuses an
// archive with anything but regular files, or a name that is absolute, leaves
// the control directory, or is one the runner writes itself, and writes
// nothing through a symlink that leads out of the control directory. It
// returns how many files it wrote.
func unpackKept(control string, kept []byte) (int, error) {
	if len(kept) == 0 {
		return 0, nil
	}
	root, err := os.OpenRoot(control)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	zipped, err := gzip.NewReader(bytes.NewReader(kept))
	if err != nil {
		return 0, fmt.Errorf("read kept files: %w", err)
	}
	archive := tar.NewReader(zipped)
	var files int
	var total int64
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return files, fmt.Errorf("read kept files: %w", err)
		}
		if header.Typeflag != tar.TypeReg {
			return files, fmt.Errorf("kept %q is not a regular file", header.Name)
		}
		if err := checkKeptName(header.Name); err != nil {
			return files, err
		}
		files++
		total += header.Size
		if files > maxKeptFiles || header.Size < 0 || total > maxKeptBytes {
			return files, fmt.Errorf("kept files are over %d files or %d MiB", maxKeptFiles, maxKeptBytes>>20)
		}
		if dir := path.Dir(header.Name); dir != "." {
			if err := root.MkdirAll(dir, 0o700); err != nil {
				return files, fmt.Errorf("restore kept %s: %w", header.Name, err)
			}
		}
		// A symlink or other file in the way is replaced, never written
		// through.
		if info, err := root.Lstat(header.Name); err == nil && !info.Mode().IsRegular() {
			if err := root.Remove(header.Name); err != nil {
				return files, fmt.Errorf("restore kept %s: %w", header.Name, err)
			}
		}
		mode := os.FileMode(0o600)
		if header.Mode&0o100 != 0 {
			mode = 0o700
		}
		file, err := root.OpenFile(header.Name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
		if err != nil {
			return files, fmt.Errorf("restore kept %s: %w", header.Name, err)
		}
		_, err = io.CopyN(file, archive, header.Size)
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return files, fmt.Errorf("restore kept %s: %w", header.Name, err)
		}
	}
	return files, nil
}

// checkKeptName refuses a kept name that is not a plain relative path inside
// the control directory, or that the runner writes itself.
func checkKeptName(name string) error {
	if name == "" || strings.ContainsAny(name, "\\\x00") || path.IsAbs(name) || path.Clean(name) != name || !fs.ValidPath(name) {
		return fmt.Errorf("kept path %q must be a relative path inside the control directory", name)
	}
	if protocol.KeepPathReserved(name) {
		return fmt.Errorf("kept path %q is one the runner writes itself", name)
	}
	return nil
}
