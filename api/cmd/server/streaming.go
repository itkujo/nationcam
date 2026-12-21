package main

import (
	"log/slog"

	"github.com/brandon-relentnet/nationcam/api/internal/seal"
)

// streamSecrets is the key the streaming tables' secrets are sealed with
// (DAN-642), or nil without a usable one: the tables are then not used, and
// nothing else changes. The key is never logged.
func streamSecrets(key string) *seal.Sealer {
	if key == "" {
		slog.Info("STREAM_SECRETS_KEY not set: the streaming server tables are not used")
		return nil
	}
	s, err := seal.New(key)
	if err != nil {
		slog.Error("STREAM_SECRETS_KEY is not usable: the streaming server tables are not used", "error", err)
		return nil
	}
	slog.Info("STREAM_SECRETS_KEY is set: streaming secrets can be stored")
	return s
}
