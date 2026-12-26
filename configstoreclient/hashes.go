package configstoreclient

import "context"

// GetHash returns all fields of the hash stored at key in the tenant.
func (c *Client) GetHash(ctx context.Context, tenant TenantRef, key string) (map[string]string, error) {
	if err := validateKey("GetHash", key); err != nil {
		return nil, err
	}
	var response hashResponse
	if err := c.post(ctx, "GetHash", tenantPath(tenant, "/hashes/get"), keyRequest{Key: key}, &response); err != nil {
		return nil, err
	}
	return response.Fields, nil
}

// GetHashField returns one field of the hash stored at key. Found reports
// whether the field exists.
func (c *Client) GetHashField(ctx context.Context, tenant TenantRef, key, field string) (string, bool, error) {
	if err := validateKey("GetHashField", key); err != nil {
		return "", false, err
	}
	var response hashFieldResponse
	request := hashFieldRequest{Key: key, Field: field}
	if err := c.post(ctx, "GetHashField", tenantPath(tenant, "/hashes/field/get"), request, &response); err != nil {
		return "", false, err
	}
	return response.Value, response.Found, nil
}

// SetHashFields sets fields of the hash stored at key atomically and returns
// the number of fields created. A nil ttlSeconds omits ttl_seconds and
// preserves any existing expiration; the server rejects non-positive values.
func (c *Client) SetHashFields(ctx context.Context, tenant TenantRef, key string, fields map[string]string, ttlSeconds *int64) (int, error) {
	if err := validateKey("SetHashFields", key); err != nil {
		return 0, err
	}
	var response createdResponse
	request := hashSetRequest{Key: key, Fields: fields, TTLSeconds: ttlSeconds}
	if err := c.post(ctx, "SetHashFields", tenantPath(tenant, "/hashes/set"), request, &response); err != nil {
		return 0, err
	}
	return response.Created, nil
}

// DeleteHashFields removes fields from the hash stored at key and returns the
// number of fields removed.
func (c *Client) DeleteHashFields(ctx context.Context, tenant TenantRef, key string, fields ...string) (int, error) {
	if err := validateKey("DeleteHashFields", key); err != nil {
		return 0, err
	}
	var response removedResponse
	request := hashFieldsRequest{Key: key, Fields: fields}
	if err := c.post(ctx, "DeleteHashFields", tenantPath(tenant, "/hashes/delete"), request, &response); err != nil {
		return 0, err
	}
	return response.Removed, nil
}
