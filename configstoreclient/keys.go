package configstoreclient

import "context"

// DeleteKeys removes keys from the tenant and returns the number of keys
// removed.
func (c *Client) DeleteKeys(ctx context.Context, tenant TenantRef, keys ...string) (int, error) {
	if err := validateKeys("DeleteKeys", keys...); err != nil {
		return 0, err
	}
	var response removedResponse
	if err := c.post(ctx, "DeleteKeys", tenantPath(tenant, "/keys/delete"), keysRequest{Keys: keys}, &response); err != nil {
		return 0, err
	}
	return response.Removed, nil
}

// ExpireKey sets the lifetime of key to ttlSeconds and reports whether the key
// exists. ttl_seconds is always sent; the server rejects non-positive values.
func (c *Client) ExpireKey(ctx context.Context, tenant TenantRef, key string, ttlSeconds int64) (bool, error) {
	if err := validateKey("ExpireKey", key); err != nil {
		return false, err
	}
	var response keyFoundResponse
	request := expireKeyRequest{Key: key, TTLSeconds: ttlSeconds}
	if err := c.post(ctx, "ExpireKey", tenantPath(tenant, "/keys/expire"), request, &response); err != nil {
		return false, err
	}
	return response.Found, nil
}

// KeyTTL returns the remaining lifetime of key. Found reports whether the key
// exists; TTLSeconds is nil for persistent or absent keys.
func (c *Client) KeyTTL(ctx context.Context, tenant TenantRef, key string) (TTLResult, error) {
	if err := validateKey("KeyTTL", key); err != nil {
		return TTLResult{}, err
	}
	var result TTLResult
	if err := c.post(ctx, "KeyTTL", tenantPath(tenant, "/keys/ttl"), keyRequest{Key: key}, &result); err != nil {
		return TTLResult{}, err
	}
	return result, nil
}

// PersistKey removes the expiration of key and reports whether the key exists.
func (c *Client) PersistKey(ctx context.Context, tenant TenantRef, key string) (bool, error) {
	if err := validateKey("PersistKey", key); err != nil {
		return false, err
	}
	var response keyFoundResponse
	if err := c.post(ctx, "PersistKey", tenantPath(tenant, "/keys/persist"), keyRequest{Key: key}, &response); err != nil {
		return false, err
	}
	return response.Found, nil
}

// Exists returns how many of keys currently exist in the tenant.
func (c *Client) Exists(ctx context.Context, tenant TenantRef, keys ...string) (int, error) {
	if err := validateKeys("Exists", keys...); err != nil {
		return 0, err
	}
	var response countResponse
	if err := c.post(ctx, "Exists", tenantPath(tenant, "/keys/exists"), keysRequest{Keys: keys}, &response); err != nil {
		return 0, err
	}
	return response.Count, nil
}

// KeyType returns the value type of key as reported by the server.
func (c *Client) KeyType(ctx context.Context, tenant TenantRef, key string) (string, error) {
	if err := validateKey("KeyType", key); err != nil {
		return "", err
	}
	var response keyTypeResponse
	if err := c.post(ctx, "KeyType", tenantPath(tenant, "/keys/type"), keyRequest{Key: key}, &response); err != nil {
		return "", err
	}
	return response.Type, nil
}

// ListKeys returns one page of keys in the tenant matching pattern. Cursors
// are opaque server values and are returned unchanged.
func (c *Client) ListKeys(ctx context.Context, tenant TenantRef, pattern string, page PageOptions) (KeysPage, error) {
	var result KeysPage
	request := patternRequest{Pattern: pattern, Limit: page.Limit, Cursor: page.Cursor}
	if err := c.post(ctx, "ListKeys", tenantPath(tenant, "/keys/list"), request, &result); err != nil {
		return KeysPage{}, err
	}
	return result, nil
}

// ExportStrings returns one page of string entries in the tenant.
func (c *Client) ExportStrings(ctx context.Context, tenant TenantRef, page PageOptions) (StringExportPage, error) {
	var result StringExportPage
	request := exportRequest{Limit: page.Limit, Cursor: page.Cursor}
	if err := c.post(ctx, "ExportStrings", tenantPath(tenant, "/export/strings"), request, &result); err != nil {
		return StringExportPage{}, err
	}
	return result, nil
}

// ExportHashes returns one page of hash fields in the tenant.
func (c *Client) ExportHashes(ctx context.Context, tenant TenantRef, page PageOptions) (HashExportPage, error) {
	var result HashExportPage
	request := exportRequest{Limit: page.Limit, Cursor: page.Cursor}
	if err := c.post(ctx, "ExportHashes", tenantPath(tenant, "/export/hashes"), request, &result); err != nil {
		return HashExportPage{}, err
	}
	return result, nil
}
