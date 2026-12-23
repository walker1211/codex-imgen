//go:build unix

package backend

import (
	"context"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestRetentionNeverWaitsForDirectoryOrFile(t *testing.T) {
	dir := t.TempDir()
	raw := samplePNG(t)
	b := newDeliveryBatch()
	old, err := b.writeDeliveryImage(dir, 1, verifiedImage{data: raw, ext: ".png"})
	if err != nil {
		t.Fatal(err)
	}
	b.finish()
	folder, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	if err := unix.Flock(int(folder.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Skip("no directory lock support")
	}
	file, err := os.Open(old)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	newBatch := newDeliveryBatch()
	defer newBatch.finish()
	done := make(chan error, 1)
	go func() {
		_, err := newBatch.writeDeliveryImage(dir, 1, verifiedImage{data: raw, ext: ".png"})
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("cleaner blocked on lock")
	}
	if !matchesFile(old, raw) {
		t.Fatal("locked input lost")
	}
	go func() { done <- newBatch.protectReferences(ctx, "", []string{old}) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("reader ignored exclusive lock")
		}
	case <-ctx.Done():
		t.Fatal("reader blocked on lock")
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := pruneDeliveryDir(dir, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("released file still pinned")
	}
}
