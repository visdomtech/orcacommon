package configstoreclient

import "context"

// GetStrings returns the string values stored for keys in the tenant. Keys
// that do not exist are omitted from the returned map.
func (c *Client) GetStrings(ctx context.Context, tenant TenantRef, keys ...string) (map[string]string, error) {
	if err := validateKeys("GetStrings", keys...); err != nil {
		return nil, err
	}
	var response stringValuesResponse
	if err := c.post(ctx, "GetStrings", tenantPath(tenant, "/strings/get"), keysRequest{Keys: keys}, &response); err != nil {
		return nil, err
	}
	return response.Values, nil
}

// SetStrings stores values for the tenant atomically and returns the number of
// entries written. A nil ttlSeconds omits ttl_seconds and clears any existing
// expiration; the server rejects non-positive values.
func (c *Client) SetStrings(ctx context.Context, tenant TenantRef, values map[string]string, ttlSeconds *int64) (int, error) {
	if err := validateMapKeys("SetStrings", values); err != nil {
		return 0, err
	}
	var response countResponse
	request := stringSetRequest{Values: values, TTLSeconds: ttlSeconds}
	if err := c.post(ctx, "SetStrings", tenantPath(tenant, "/strings/set"), request, &response); err != nil {
		return 0, err
	}
	return response.Count, nil
}
