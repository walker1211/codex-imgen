package backend

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/walker1211/codex-imgen/internal/files"
)

type deliveryBatchKey struct{}

// Bound long-lived file descriptors independently of the worker queue.
// Never wait for another batch while holding a partial set of inputs.
var referenceSlots = make(chan struct{}, 128)
var ErrReferenceCapacity = errors.New("too many active image references")

type pinnedReference struct {
	file                  *os.File
	info                  os.FileInfo
	mu                    sync.Mutex
	digest                string
	snapshot, snapshotDir os.FileInfo
	tempDir               string
}

type deliveryBatch struct {
	mu          sync.Mutex
	outputs     map[string]deliveryTarget
	preserve    bool
	references  map[string]*pinnedReference
	localPaths  map[localReference]string
	frameInputs []string
}

// WithDeliveryBatch protects all images until the outermost caller finishes
// reporting results. A short-lived marker also protects against other CLI processes
// pruning the same directory. Leave an interrupted batch for manual review.
func WithDeliveryBatch(ctx context.Context) (context.Context, func()) {
	if _, ok := ctx.Value(deliveryBatchKey{}).(*deliveryBatch); ok {
		return ctx, func() {}
	}
	batch := newDeliveryBatch()
	return context.WithValue(ctx, deliveryBatchKey{}, batch), batch.finish
}

// ProtectBatchInputs registers the entire frame before any worker can prune
// a later item's reference. Only the Codex backend prunes deliveries.
func ProtectBatchInputs(ctx context.Context, generator Generator, images []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(images) == 0 {
		return nil
	}
	if g, ok := generator.(interface {
		protectInputs(context.Context, []string) error
	}); ok {
		return g.protectInputs(ctx, images)
	}
	// A custom generator can wrap Codex without exposing its delivery
	// directory. Carry the frame inputs to the first actual Codex call.
	if batch, ok := ctx.Value(deliveryBatchKey{}).(*deliveryBatch); ok {
		batch.frameInputs = images
	}
	return nil
}

func newDeliveryBatch() *deliveryBatch {
	return &deliveryBatch{outputs: make(map[string]deliveryTarget), references: make(map[string]*pinnedReference)}
}

// PreserveDeliveries leaves the batch marker for manual recovery if the
// caller could not report the paths. Input locks are always released.
func PreserveDeliveries(ctx context.Context) {
	if b, ok := ctx.Value(deliveryBatchKey{}).(*deliveryBatch); ok {
		b.mu.Lock()
		b.preserve = true
		b.mu.Unlock()
	}
}

func (b *deliveryBatch) finish() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for path, ref := range b.references {
		ref.close()
		<-referenceSlots
		delete(b.references, path)
	}
	for configured, target := range b.outputs {
		if target.prefix != "" && !b.preserve && target.valid() {
			files.RemoveFrom(target.dir, target.directory, target.marker, imageDigest(nil))
		}
		delete(b.outputs, configured)
	}
}

// Pin files by identity before dispatch, including references delivered by
// another CLI with a different output directory. No markers are written into
// input directories. An API service must use its confined opener here too.
func (b *deliveryBatch) pin(ctx context.Context, path string, root *os.Root) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	stat, open := os.Stat, os.Open
	if root != nil {
		stat, open = root.Stat, root.Open
	}
	info, err := stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxImageBytes {
		return errors.New("invalid reference")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if current, ok := b.references[path]; ok {
		if os.SameFile(current.info, info) {
			return nil
		}
		return errors.New("reference changed")
	}
	select {
	case referenceSlots <- struct{}{}:
	default:
		return ErrReferenceCapacity
	}
	f, err := openPinned(path, info, stat, open)
	if err != nil {
		<-referenceSlots
		return err
	}
	// The descriptor protects identity, but the same file can be rewritten
	// in place before the first worker runs. Record its content at admission.
	ref := &pinnedReference{file: f, info: info}
	n, digest, err := files.CopySnapshot(io.Discard, snapshotReader{ctx, io.NewSectionReader(f, 0, info.Size())})
	if err != nil || n != info.Size() || !ref.unchanged() || ctx.Err() != nil {
		_ = f.Close()
		<-referenceSlots
		return errors.New("cannot verify reference")
	}
	ref.digest = digest
	b.references[path] = ref
	return nil
}

// OpenReference keeps a local submit input pinned until the caller closes it.
// Copy from this handle so a path replacement cannot switch the staged file.
func OpenReference(path string) (*os.File, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil, errors.New("image path not found")
	}
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("image path must be a regular file")
	}
	return openPinned(path, info, os.Stat, os.Open)
}

func openPinned(path string, info os.FileInfo, stat func(string) (os.FileInfo, error), open func(string) (*os.File, error)) (*os.File, error) {
	f, err := open(path)
	if err != nil {
		return nil, err
	}
	if err := pinReference(f); err != nil {
		_ = f.Close()
		return nil, err
	}
	opened, openErr := f.Stat()
	current, statErr := stat(path)
	if openErr != nil || statErr != nil || !os.SameFile(info, opened) || !os.SameFile(current, opened) {
		_ = f.Close()
		return nil, errors.New("reference changed")
	}
	return f, nil
}

type localReference struct{ cwd, path string }

// Choose between the invoking shell and the configured working directory
// only once. Creating or removing a namesake must not switch a later edit.
func (b *deliveryBatch) localInput(cwd, path string) string {
	if cwd == "" || filepath.IsAbs(path) {
		return path
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	key := localReference{cwd, path}
	if selected, ok := b.localPaths[key]; ok {
		return selected
	}
	if b.localPaths == nil {
		b.localPaths = make(map[localReference]string)
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		path = cwd + string(os.PathSeparator) + path
	}
	b.localPaths[key] = path
	return path
}

func (b *deliveryBatch) protectReferences(ctx context.Context, cwd string, images []string) error {
	for _, path := range images {
		if err := b.pin(ctx, b.localInput(cwd, path), nil); err != nil {
			return err
		}
	}
	return nil
}

func (b *deliveryBatch) reference(path string) *pinnedReference {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.references[path]
}

func (ref *pinnedReference) unchanged() bool {
	now, err := ref.file.Stat()
	return err == nil && now.Size() == ref.info.Size() && now.ModTime().Equal(ref.info.ModTime())
}

// The child accepts a path, not a descriptor. Freeze one private copy per
// reference for the batch so a replacement cannot change a later edit.
func (ref *pinnedReference) codexInput(ctx context.Context) (string, error) {
	if ref == nil {
		return "", errors.New("unregistered reference")
	}
	ref.mu.Lock()
	defer ref.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if ref.info.Size() > maxImageBytes {
		return "", errors.New("oversized reference")
	}
	if ref.snapshot != nil {
		path := filepath.Join(ref.tempDir, ref.snapshot.Name())
		if !sameDirectory(ref.tempDir, ref.snapshotDir) || !files.MatchesSnapshot(path, ref.snapshot, ref.digest) {
			return "", errors.New("input snapshot changed")
		}
		return path, nil
	}
	if !ref.unchanged() {
		return "", errors.New("reference changed")
	}
	dir, err := os.MkdirTemp("", "imgen-input-*")
	if err != nil {
		return "", err
	}
	dirInfo, err := files.DirectoryIdentity(dir)
	if err != nil {
		return "", errors.New("reference directory unavailable")
	}
	path := filepath.Join(dir, "reference"+filepath.Ext(ref.file.Name()))
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		removeSnapshotDir(dir, dirInfo)
		return "", err
	}
	n, digest, copyErr := files.CopySnapshot(f, snapshotReader{ctx, io.NewSectionReader(ref.file, 0, ref.info.Size())})
	info, statErr := f.Stat()
	if err := errors.Join(copyErr, statErr, f.Close(), ctx.Err()); err != nil || n != ref.info.Size() || digest != ref.digest || !ref.unchanged() {
		files.RemoveFrom(dir, dirInfo, info, digest)
		removeSnapshotDir(dir, dirInfo)
		return "", errors.New("reference copy failed")
	}
	ref.tempDir, ref.snapshotDir, ref.snapshot = dir, dirInfo, info
	return path, nil
}

type snapshotReader struct {
	ctx context.Context
	r   io.Reader
}

func (r snapshotReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func (ref *pinnedReference) close() {
	_ = ref.file.Close()
	if ref.snapshot != nil {
		files.RemoveFrom(ref.tempDir, ref.snapshotDir, ref.snapshot, ref.digest)
		removeSnapshotDir(ref.tempDir, ref.snapshotDir)
	}
}

func removeSnapshotDir(path string, info os.FileInfo) {
	parent, err := os.OpenRoot(filepath.Dir(path))
	if err == nil {
		defer parent.Close()
		files.RemoveEmptyDir(parent, info)
	}
}

func batchMarker(dir, prefix string) string {
	return filepath.Join(dir, "."+prefix+".active")
}

type deliveryTarget struct {
	dir, prefix       string
	directory, marker os.FileInfo
}

func (t deliveryTarget) valid() bool {
	dir, err := os.Lstat(t.dir)
	if err != nil || !os.SameFile(t.directory, dir) {
		return false
	}
	if t.prefix == "" {
		return true
	}
	marker, err := os.Lstat(batchMarker(t.dir, t.prefix))
	return err == nil && os.SameFile(t.marker, marker)
}

// Resolve the configured alias once. A switch between images must neither
// redirect returned paths nor reuse a marker from another directory.
func (b *deliveryBatch) protect(configured string, codex bool) (deliveryTarget, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if target, ok := b.outputs[configured]; ok {
		if codex != (target.prefix != "") {
			return deliveryTarget{}, errors.New("delivery backend changed")
		}
		if !target.valid() {
			return deliveryTarget{}, errors.New("delivery directory or marker changed")
		}
		return target, nil
	}
	var none deliveryTarget
	mode := os.FileMode(0700)
	if codex {
		mode = 0755
	}
	if err := os.MkdirAll(configured, mode); err != nil {
		return none, err
	}
	dir, err := files.ResolveDirectory(configured)
	if err != nil {
		return none, err
	}
	info, err := files.DirectoryIdentity(dir)
	if err != nil {
		return none, errors.New("invalid delivery directory")
	}
	if !codex {
		target := deliveryTarget{dir: dir, directory: info}
		b.outputs[configured] = target
		return target, nil
	}
	prefix := "codex-" + rand.Text()
	f, err := os.OpenFile(batchMarker(dir, prefix), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return none, err
	}
	marker, err := f.Stat()
	if err := errors.Join(err, f.Close()); err != nil {
		return none, err
	}
	target := deliveryTarget{dir, prefix, info, marker}
	if !target.valid() {
		return none, errors.New("delivery directory changed")
	}
	b.outputs[configured] = target
	return target, nil
}

func imageDigest(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }

func (b *deliveryBatch) writeDeliveryImage(configured string, maxFiles int, image verifiedImage) (string, error) {
	target, err := b.protect(configured, true)
	if err != nil {
		return "", err
	}
	output, err := target.reserveOutput()
	if err != nil {
		return "", err
	}
	defer output.release()
	name := target.prefix + "-" + rand.Text() + "-" + imageDigest(image.data) + image.ext
	path, err := output.publish(name, image.data)
	if err != nil {
		return "", err
	}
	if err := pruneDeliveries(output.dir, maxFiles); err != nil {
		return "", err
	}
	return path, nil
}

// A user can edit or replace an old delivery in place. Verify only candidates
// over quota, and leave anything unreadable or changed for manual review.
func removeDelivery(dir *os.Root, name string, info os.FileInfo, digest string) error {
	if info.Name() != name || info.Size() <= 0 || info.Size() > maxImageBytes {
		return nil
	}
	return files.RemoveVerified(dir, info, digest, nil)
}

func pruneDeliveries(dir *os.Root, maxFiles int) error {
	if maxFiles <= 0 {
		return nil
	}
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return err
	}
	type deliveryFile struct {
		name   string
		info   os.FileInfo
		digest string
	}
	var candidates []deliveryFile
	for _, entry := range entries {
		prefix, digest, managed := files.ParseCodexDelivery(entry.Name())
		if !managed {
			continue
		}
		info, err := dir.Lstat(entry.Name())
		if os.IsNotExist(err) {
			continue // another delivery pruned it
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if _, err := dir.Lstat(batchMarker("", prefix)); !os.IsNotExist(err) {
			maxFiles--
			continue
		}
		candidates = append(candidates, deliveryFile{entry.Name(), info, digest})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].info.ModTime().Equal(candidates[j].info.ModTime()) {
			return candidates[i].name > candidates[j].name
		}
		return candidates[i].info.ModTime().After(candidates[j].info.ModTime())
	})
	for _, file := range candidates[min(max(maxFiles, 0), len(candidates)):] {
		if err := removeDelivery(dir, file.name, file.info, file.digest); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
