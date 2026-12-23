package files

import "regexp"

// Older names cannot reliably distinguish Codex deliveries from user files.
var codexDelivery = regexp.MustCompile(`^(codex-[A-Z2-7]{26,})-[A-Z2-7]{26,}-([a-f0-9]{64})\.(?:png|jpg|webp)$`)

// ParseCodexDelivery extracts the batch prefix and SHA-256 from a delivery basename.
func ParseCodexDelivery(name string) (prefix, digest string, ok bool) {
	match := codexDelivery.FindStringSubmatch(name)
	if match == nil {
		return "", "", false
	}
	return match[1], match[2], true
}
