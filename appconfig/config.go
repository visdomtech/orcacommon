package appconfig

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"unicode/utf8"

	secretmanager "cloud.google.com/go/secretmanager/apiv1"

	"github.com/visdomtech/orcacommon/lazy"
)

// Options configures Load.
type Options struct {
	// Environment selects the optional app.<Environment>.json overlay.
	// Leave it empty to load only app.default.json.
	Environment string

	// Substitutions supplies values for ${name} references found in every
	// JSON source. Each value is inserted verbatim and must be valid JSON
	// text for the position where the reference appears.
	Substitutions map[string]string

	// GCPProjectID is the Google Cloud project used to build Secret Manager
	// resource names. It is required only when an enabled GCP resolver
	// reference is looked up.
	GCPProjectID string

	// DisableGCPSecrets leaves GCP resolver references as raw strings and
	// never creates a Secret Manager client.
	DisableGCPSecrets bool

	// GCPProjectIDPath optionally names a scalar config path (e.g.
	// "gcp_project_id") used to populate GCPProjectID from the merged tree
	// when GCPProjectID is empty and DisableGCPSecrets is false. Only plain
	// literals and ENV references are accepted (never GCPSECRET references).
	GCPProjectIDPath string
}

// Sentinel errors returned by Config lookups. Use errors.Is to classify them.
var (
	// ErrNotFound reports a missing configuration path, an unset ENV
	// variable, or a missing field in a JSON secret.
	ErrNotFound = errors.New("appconfig: not found")
	// ErrNull reports a path that resolves to a JSON null value.
	ErrNull = errors.New("appconfig: null value")
	// ErrType reports a value that cannot be converted to the requested shape.
	ErrType = errors.New("appconfig: unexpected value type")
	// ErrClosed reports a lookup on a closed Config.
	ErrClosed = errors.New("appconfig: config is closed")
)

// Config is a loaded, immutable configuration tree.
//
// A Config must not be copied after first use. Callers own the lifecycle and
// must call Close when finished.
type Config struct {
	root map[string]any

	gcpProjectID      string
	disableGCPSecrets bool
	secretClient      *lazy.Lazy[secretmanager.Client]

	mu     sync.RWMutex
	closed bool
}

// Load reads app.default.json from fsys and, when opts.Environment is
// non-empty, merges app.<Environment>.json over it.
//
// Substitution is applied to each file before JSON decoding. Loading performs
// no environment or secret resolution; that happens in Lookup and LookupList.
func Load(fsys fs.FS, opts Options) (*Config, error) {
	if fsys == nil {
		return nil, errors.New("appconfig: nil filesystem")
	}
	if opts.Environment != "" {
		if err := validateEnvironment(opts.Environment); err != nil {
			return nil, err
		}
	}
	if opts.GCPProjectID != "" && !opts.DisableGCPSecrets {
		if err := validateGCPProjectID(opts.GCPProjectID); err != nil {
			return nil, err
		}
	}

	base, err := loadFile(fsys, "app.default.json", opts.Substitutions)
	if err != nil {
		return nil, err
	}

	if opts.Environment != "" {
		overlay, err := loadFile(fsys, "app."+opts.Environment+".json", opts.Substitutions)
		if err != nil {
			return nil, err
		}
		mergeInto(base, overlay)
	}

	cfg := &Config{
		root:              base,
		gcpProjectID:      opts.GCPProjectID,
		disableGCPSecrets: opts.DisableGCPSecrets,
	}
	if cfg.gcpProjectID == "" && opts.GCPProjectIDPath != "" && !opts.DisableGCPSecrets {
		projectID, err := cfg.lookupProjectIDFromTree(opts.GCPProjectIDPath)
		if err != nil {
			return nil, err
		}
		if projectID != "" {
			if err := validateGCPProjectID(projectID); err != nil {
				return nil, err
			}
			cfg.gcpProjectID = projectID
		}
	}
	cfg.secretClient = lazy.New(cfg.newSecretManagerClient)
	return cfg, nil
}

// lookupProjectIDFromTree resolves path using non-GCP scalar resolution only so
// resolving the project ID can never recurse into Secret Manager.
func (c *Config) lookupProjectIDFromTree(path string) (string, error) {
	value, err := c.value(path)
	if err != nil {
		return "", err
	}
	raw, err := scalarString(value, path)
	if err != nil {
		return "", err
	}
	ref := parseReference(raw)
	switch ref.kind {
	case resolverEnv:
		resolved, err := resolveEnv(ref)
		if err != nil {
			return "", fmt.Errorf("%s: %w", path, err)
		}
		return resolved, nil
	case resolverGCPSecret, resolverGCPSecretJSON:
		return "", fmt.Errorf("appconfig: %s must use a literal or ENV value, not a GCP secret reference", path)
	default:
		return raw, nil
	}
}

// loadFile reads, substitutes, and decodes one configuration source.
func loadFile(fsys fs.FS, name string, params map[string]string) (map[string]any, error) {
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		return nil, fmt.Errorf("appconfig: read %s: %w", name, err)
	}

	substituted, err := substituteParams(string(data), name, params)
	if err != nil {
		return nil, fmt.Errorf("appconfig: %w", err)
	}

	object, err := decodeObject([]byte(substituted), name)
	if err != nil {
		return nil, fmt.Errorf("appconfig: %w", err)
	}
	return object, nil
}

// validateEnvironment rejects environment names that cannot safely form the
// single path element app.<environment>.json.
func validateEnvironment(environment string) error {
	if !utf8.ValidString(environment) {
		return fmt.Errorf("appconfig: environment name is not valid UTF-8")
	}
	if strings.ContainsAny(environment, `/\`) {
		return fmt.Errorf("appconfig: environment name %q must not contain path separators", environment)
	}
	if environment == "." || environment == ".." {
		return fmt.Errorf("appconfig: environment name %q is not a valid path element", environment)
	}
	for _, r := range environment {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("appconfig: environment name %q contains control characters", environment)
		}
	}
	if name := "app." + environment + ".json"; !fs.ValidPath(name) {
		return fmt.Errorf("appconfig: environment name %q produces invalid file name %q", environment, name)
	}
	return nil
}

// Close releases resources owned by the Config. It is idempotent; later
// lookups return ErrClosed. If a client close fails, Close returns the error
// and leaves the Config open so the caller can retry.
func (c *Config) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}

	if c.secretClient == nil || !c.secretClient.Loaded() {
		c.closed = true
		return nil
	}
	client, err := c.secretClient.Get(context.Background())
	if err != nil {
		return fmt.Errorf("appconfig: close Secret Manager client: %w", err)
	}
	if err := client.Close(); err != nil {
		return fmt.Errorf("appconfig: close Secret Manager client: %w", err)
	}
	c.closed = true
	return nil
}
