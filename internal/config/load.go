package config

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"github.com/joho/godotenv"
	"gopkg.in/yaml.v3"
)

func DefaultPath() string {
	return filepath.Join("configs", "config.yaml")
}

func Load(path string) (Config, error) {
	// An environment override must supply both relay settings. Never send
	// a process key to an endpoint picked up from the working directory.
	values, _ := godotenv.Read()
	_, hasBase := os.LookupEnv("IMGEN_RELAY_BASE_URL")
	_, hasKey := os.LookupEnv("IMGEN_RELAY_API_KEY")
	if hasBase || hasKey {
		delete(values, "IMGEN_RELAY_BASE_URL")
		delete(values, "IMGEN_RELAY_API_KEY")
	}
	for name, value := range values {
		if _, set := os.LookupEnv(name); !set {
			if err := os.Setenv(name, value); err != nil {
				return Config{}, err
			}
		}
	}
	cfg := Default()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			applyEnv(&cfg)
			return cfg, nil
		}
		return Config{}, err
	}

	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, err
	}
	cfg.Storage.DataDir = expandHome(cfg.Storage.DataDir)
	cfg.Storage.SQLitePath = expandHome(cfg.Storage.SQLitePath)
	cfg.Storage.ImageInputDir = expandHome(cfg.Storage.ImageInputDir)
	cfg.Backend.CWD = expandHome(cfg.Backend.CWD)
	cfg.Backend.DeliveryDir = expandHome(cfg.Backend.DeliveryDir)
	applyEnv(&cfg)
	return cfg, nil
}

func applyEnv(cfg *Config) {
	if deliveryDir := os.Getenv("IMGEN_DELIVERY_DIR"); deliveryDir != "" {
		cfg.Backend.DeliveryDir = expandHome(deliveryDir)
	}
	cfg.Email.SMTPAuthCode = os.Getenv("EMAIL_SMTP_AUTH_CODE")
}

func expandHome(path string) string {
	if !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	// Preserve a symlink followed by ".." for filesystem resolution.
	// Cleaning it here can redirect delivery and pruning to another directory.
	return home + filepath.FromSlash(path[1:])
}
