package appconfig

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	secretmanager "cloud.google.com/go/secretmanager/apiv1"
	"cloud.google.com/go/secretmanager/apiv1/secretmanagerpb"
)

var (
	secretIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	versionPattern  = regexp.MustCompile(`^(latest|[vV]?[1-9][0-9]*)$`)
)

const (
	gcpProjectIDMinLen = 6
	gcpProjectIDMaxLen = 30
)

// newSecretManagerClient lazily creates the shared Secret Manager client.
// It is called only after GCP resolution is enabled and requested.
func (c *Config) newSecretManagerClient(ctx context.Context) (*secretmanager.Client, error) {
	if err := validateGCPProjectID(c.gcpProjectID); err != nil {
		return nil, err
	}
	client, err := secretmanager.NewClient(ctx)
	if err != nil {
		return nil, fmt.Errorf("appconfig: create Secret Manager client: %w", err)
	}
	return client, nil
}

// validateGCPProjectID checks the shape of a Google Cloud project ID before
// it is used in a Secret Manager resource name.
func validateGCPProjectID(projectID string) error {
	if projectID == "" {
		return errors.New("appconfig: GCPProjectID is required to resolve GCP secret references")
	}
	if len(projectID) < gcpProjectIDMinLen || len(projectID) > gcpProjectIDMaxLen {
		return fmt.Errorf("appconfig: invalid GCPProjectID %q: want 6 to 30 characters", projectID)
	}
	if projectID[0] < 'a' || projectID[0] > 'z' {
		return fmt.Errorf("appconfig: invalid GCPProjectID %q: must start with a lowercase letter", projectID)
	}
	for i := 0; i < len(projectID); i++ {
		char := projectID[i]
		if !isLowerAlphaNum(char) && char != '-' {
			return fmt.Errorf("appconfig: invalid GCPProjectID %q: want lowercase letters, digits, or hyphens", projectID)
		}
	}
	last := projectID[len(projectID)-1]
	if !isLowerAlphaNum(last) {
		return fmt.Errorf("appconfig: invalid GCPProjectID %q: must end with a letter or digit", projectID)
	}
	return nil
}

// isLowerAlphaNum reports whether char is a lowercase letter or digit.
func isLowerAlphaNum(char byte) bool {
	return char >= 'a' && char <= 'z' || char >= '0' && char <= '9'
}

// resolveGCP resolves GCPSECRET and GCPSECRETJSON references through Secret
// Manager. Disabled resolution returns the stored string unchanged and never
// creates a client.
func (c *Config) resolveGCP(ctx context.Context, kind resolverKind, reference, raw string) (string, error) {
	if c.disableGCPSecrets {
		return raw, nil
	}
	if err := validateGCPProjectID(c.gcpProjectID); err != nil {
		return "", err
	}

	secretID, version, field, err := parseGCPReference(kind, reference)
	if err != nil {
		return "", err
	}
	if c.secretClient == nil {
		return "", errors.New("appconfig: Secret Manager client is not initialized")
	}

	client, err := c.secretClient.Get(ctx)
	if err != nil {
		return "", err
	}

	resource := fmt.Sprintf("projects/%s/secrets/%s/versions/%s", c.gcpProjectID, secretID, version)
	response, err := client.AccessSecretVersion(ctx, &secretmanagerpb.AccessSecretVersionRequest{Name: resource})
	if err != nil {
		return "", fmt.Errorf("appconfig: access secret %s: %w", resource, err)
	}
	if response.GetPayload() == nil {
		return "", fmt.Errorf("%w: secret %s has no payload", ErrNotFound, resource)
	}

	payload := response.GetPayload().GetData()
	if kind == resolverGCPSecret {
		return string(payload), nil
	}
	return jsonSecretField(payload, field, resource)
}

// parseGCPReference validates a GCPSECRET or GCPSECRETJSON reference and
// splits it into secret id, version, and optional JSON field.
func parseGCPReference(kind resolverKind, reference string) (secretID, version, field string, err error) {
	parts := strings.Split(reference, "/")
	wantParts := 2
	if kind == resolverGCPSecretJSON {
		wantParts = 3
	}
	if len(parts) != wantParts {
		if kind == resolverGCPSecretJSON {
			return "", "", "", fmt.Errorf("appconfig: invalid GCPSECRETJSON reference %q: want secret/version/field", reference)
		}
		return "", "", "", fmt.Errorf("appconfig: invalid GCPSECRET reference %q: want secret/version", reference)
	}

	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
		if parts[i] == "" {
			return "", "", "", fmt.Errorf("appconfig: invalid GCP secret reference %q: empty path element", reference)
		}
	}

	secretID, version = parts[0], parts[1]
	if !secretIDPattern.MatchString(secretID) {
		return "", "", "", fmt.Errorf("appconfig: invalid GCP secret id %q: want letters, digits, hyphens, or underscores", secretID)
	}
	if !versionPattern.MatchString(version) {
		return "", "", "", fmt.Errorf("appconfig: invalid GCP secret version %q: want latest or a positive version number", version)
	}
	// Secret Manager resource names use numeric versions; accept the v1 form
	// found in existing dfconfig files and normalize it.
	version = strings.TrimPrefix(strings.TrimPrefix(version, "v"), "V")

	if kind == resolverGCPSecretJSON {
		field = parts[2]
		if err := validateJSONField(field); err != nil {
			return "", "", "", err
		}
	}
	return secretID, version, field, nil
}

// validateJSONField rejects field names that cannot be used as a plain JSON key.
func validateJSONField(field string) error {
	for _, r := range field {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("appconfig: invalid GCP secret JSON field %q: control characters are not allowed", field)
		}
	}
	return nil
}

// jsonSecretField extracts a scalar field from a JSON secret payload.
// Errors never include the payload.
func jsonSecretField(payload []byte, field, resource string) (string, error) {
	object, err := decodeObject(payload, "secret "+resource)
	if err != nil {
		return "", fmt.Errorf("%w: secret %s has invalid JSON", ErrType, resource)
	}

	value, ok := object[field]
	if !ok {
		return "", fmt.Errorf("%w: field %q is not present in secret %s", ErrNotFound, field, resource)
	}

	switch typed := value.(type) {
	case string:
		return typed, nil
	case json.Number:
		return typed.String(), nil
	case bool:
		return strconv.FormatBool(typed), nil
	case nil:
		return "", fmt.Errorf("%w: field %q in secret %s", ErrNull, field, resource)
	default:
		return "", fmt.Errorf("%w: field %q in secret %s is %s", ErrType, field, resource, jsonKind(value))
	}
}
