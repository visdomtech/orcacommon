package configstoreclient

import "context"

// ListTypeKeys returns one page of keys across active tenants of tenantType.
// Each entry carries its source tenant ID; cursors are returned unchanged.
func (c *Client) ListTypeKeys(ctx context.Context, tenantType TenantType, pattern string, page PageOptions) (TypeKeysPage, error) {
	var result TypeKeysPage
	request := patternRequest{Pattern: pattern, Limit: page.Limit, Cursor: page.Cursor}
	if err := c.post(ctx, "ListTypeKeys", typePath(tenantType, "/keys/list"), request, &result); err != nil {
		return TypeKeysPage{}, err
	}
	return result, nil
}

// ExportTypeStrings returns one page of string entries across active tenants
// of tenantType.
func (c *Client) ExportTypeStrings(ctx context.Context, tenantType TenantType, page PageOptions) (TypeStringExportPage, error) {
	var result TypeStringExportPage
	request := exportRequest{Limit: page.Limit, Cursor: page.Cursor}
	if err := c.post(ctx, "ExportTypeStrings", typePath(tenantType, "/export/strings"), request, &result); err != nil {
		return TypeStringExportPage{}, err
	}
	return result, nil
}

// ExportTypeHashes returns one page of hash fields across active tenants of
// tenantType.
func (c *Client) ExportTypeHashes(ctx context.Context, tenantType TenantType, page PageOptions) (TypeHashExportPage, error) {
	var result TypeHashExportPage
	request := exportRequest{Limit: page.Limit, Cursor: page.Cursor}
	if err := c.post(ctx, "ExportTypeHashes", typePath(tenantType, "/export/hashes"), request, &result); err != nil {
		return TypeHashExportPage{}, err
	}
	return result, nil
}
