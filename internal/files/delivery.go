package files

import (
	"os"
	"path/filepath"
	"regexp"
)

// Older names cannot reliably distinguish Codex deliveries from user files.
var codexDelivery = regexp.MustCompile(`^(codex-[A-Z2-7]{26,})-[A-Z2-7]{26,}-([a-f0-9]{64})\.(?:png|jpg|webp)$`)
var apiDelivery = regexp.MustCompile(`^imgen-[A-Z2-7]{26,}-([a-f0-9]{64})\.(?:png|jpg|webp)$`)

// Only verification recognizes both formats. Retention must never use
// API receipts as evidence that a file belongs to Codex.
func deliveryDigest(name string) string {
	if match := apiDelivery.FindStringSubmatch(name); match != nil {
		return match[1]
	}
	_, digest, _ := ParseCodexDelivery(name)
	return digest
}

// DeliveryChanged checks a previously verified publication without decoding
// the image again. Legacy and custom generators have no digest to compare.
func DeliveryChanged(path string) bool {
	digest := deliveryDigest(filepath.Base(path))
	if digest == "" {
		return false
	}
	if !filepath.IsAbs(path) {
		return true
	}
	info, err := os.Lstat(path)
	return err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > MaxImageBytes || !MatchesSnapshot(path, info, digest)
}

// ParseCodexDelivery extracts the batch prefix and SHA-256 from a delivery basename.
func ParseCodexDelivery(name string) (prefix, digest string, ok bool) {
	match := codexDelivery.FindStringSubmatch(name)
	if match == nil {
		return "", "", false
	}
	return match[1], match[2], true
}
