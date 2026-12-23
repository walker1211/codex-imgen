package backend

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"

	"github.com/walker1211/codex-imgen/internal/files"
)

// Keep the directory and file open while waiting for a billable response.
// Another process may move, replace or edit the reservation in the meantime.
type reservedOutput struct {
	target    deliveryTarget
	dir       *os.Root
	file      *os.File
	initial   os.FileInfo
	data      []byte
	published os.FileInfo
}

var errOutputChanged = errors.New("output changed during delivery")

func (t deliveryTarget) reserveOutput() (*reservedOutput, error) {
	dir, err := os.OpenRoot(t.dir)
	if err != nil {
		return nil, err
	}
	if info, err := dir.Stat("."); err != nil || !os.SameFile(info, t.directory) || !t.valid() {
		_ = dir.Close()
		return nil, errOutputChanged
	}
	prefix := ".imgen-"
	if t.prefix != "" {
		prefix = ".codex-"
	}
	name := prefix + rand.Text() + ".part"
	f, err := dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		_ = dir.Close()
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		_ = dir.Close()
		return nil, err
	}
	return &reservedOutput{target: t, dir: dir, file: f, initial: info}, nil
}

// Never adopt a replacement, including an unrelated file written in place.
func (p *reservedOutput) ownsReservation() bool {
	info, err := p.dir.Lstat(p.initial.Name())
	if err != nil || !os.SameFile(p.initial, info) || info.Size() != int64(len(p.data)) {
		return false
	}
	if len(p.data) == 0 {
		return info.ModTime().Equal(p.initial.ModTime())
	}
	return matchesContents(p.file, p.data)
}

func (p *reservedOutput) release() {
	// If publication failed after writing, leave the only copy for recovery.
	remove := (len(p.data) == 0 || p.published != nil) && p.ownsReservation()
	info, err := p.file.Stat()
	if p.file.Close() == nil && err == nil && remove {
		_ = files.RemoveVerified(p.dir, info, imageDigest(p.data), p.stillPublished)
	}
	_ = p.dir.Close()
}

// A public entry can disappear after publication. Leave the reservation
// intact if it may be the only copy left. A hard link shares the digest
// just verified on the locked reservation.
func (p *reservedOutput) stillPublished() bool {
	if len(p.data) == 0 {
		return true
	}
	current, err := p.dir.Lstat(p.published.Name())
	if err != nil || !os.SameFile(current, p.published) || !p.target.valid() {
		return false
	}
	return os.SameFile(current, p.initial) || matchesFile(filepath.Join(p.target.dir, current.Name()), p.data)
}

func (p *reservedOutput) publish(name string, data []byte) (string, error) {
	if !p.ownsReservation() {
		// Keep the validated response. Only replace the local reservation.
		fresh, err := p.target.reserveOutput()
		if err != nil {
			return "", err
		}
		defer fresh.release()
		p = fresh
		if !p.ownsReservation() {
			return "", errOutputChanged
		}
	}
	p.data = data
	if _, err := p.file.Write(data); err != nil {
		return "", err
	}
	if err := p.file.Sync(); err != nil {
		return "", err
	}
	if !p.target.valid() || !p.ownsReservation() {
		return "", errOutputChanged
	}
	// Publish atomically without replacing an existing destination.
	published := p.initial
	if err := p.dir.Link(p.initial.Name(), name); err != nil {
		if os.IsExist(err) {
			return "", err
		}
		published, err = p.copyExclusive(name)
		if err != nil {
			return "", err
		}
	}
	path := filepath.Join(p.target.dir, name)
	if !p.target.valid() || !matchesFile(path, data) {
		return "", errOutputChanged
	}
	info, err := p.dir.Lstat(name)
	if err != nil || !os.SameFile(info, published) || !p.target.valid() {
		return "", errOutputChanged
	}
	p.published = info
	return path, nil
}

// Volumes without hard links still require exclusive creation. No path is
// reported until the copy has been synced, closed and verified.
func (p *reservedOutput) copyExclusive(name string) (os.FileInfo, error) {
	out, err := p.dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	_, writeErr := out.Write(p.data)
	info, statErr := out.Stat()
	return info, errors.Join(writeErr, statErr, out.Sync(), out.Close())
}
