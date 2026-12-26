package appconfig

import "strings"

// Canonical environment names used for layered config overlays and environment checks.
const (
	EnvLocal = "local"
	EnvDev   = "dev"
	EnvProd  = "prod"
)

// NormalizeEnvironment maps a raw environment string to an environment name.
// Only dev and prod are recognized, case-insensitively; the empty string and
// every other value normalize to local. It never reads process environment
// variables itself.
func NormalizeEnvironment(raw string) string {
	switch {
	case strings.EqualFold(raw, EnvProd):
		return EnvProd
	case strings.EqualFold(raw, EnvDev):
		return EnvDev
	default:
		return EnvLocal
	}
}
