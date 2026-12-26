package configstoreclient

// Event is one committed config-store mutation notification. Fields is
// present for hash events and omitted for other operations.
type Event struct {
	Op     string   `json:"op"`
	Key    string   `json:"key"`
	Fields []string `json:"fields,omitempty"`
}

// TenantType classifies who owns a config-store tenant. The values match the
// tenant types accepted by the server on typed tenant routes and type-wide
// scans.
type TenantType string

const (
	// TenantTypeWorkspace identifies a workspace tenant.
	TenantTypeWorkspace TenantType = "workspace"
	// TenantTypeUser identifies a user tenant.
	TenantTypeUser TenantType = "user"
	// TenantTypeCustomer identifies a customer tenant.
	TenantTypeCustomer TenantType = "customer"
	// TenantTypeInstance identifies an instance tenant.
	TenantTypeInstance TenantType = "instance"
	// TenantTypeService identifies a service tenant.
	TenantTypeService TenantType = "service"
	// TenantTypeApp identifies an app tenant.
	TenantTypeApp TenantType = "app"
)

// TenantRef identifies a config-store tenant by type and raw ID within that
// type. Equal raw IDs under different types are distinct tenants.
type TenantRef struct {
	Type TenantType
	ID   string
}

// PageOptions controls one page of a list or export call. Limit zero uses the
// server default of 1000; negatives are rejected by the server. Cursor is the
// opaque next_cursor returned by a previous page.
type PageOptions struct {
	Limit  int
	Cursor string
}

// TTLResult is the result of KeyTTL. Found reports whether the key exists.
// TTLSeconds is the remaining lifetime rounded up to a whole second, or nil
// for persistent or absent keys.
type TTLResult struct {
	Found      bool   `json:"found"`
	TTLSeconds *int64 `json:"ttl_seconds"`
}

// KeysPage is one page of key names from a tenant key listing.
type KeysPage struct {
	Keys       []string `json:"keys"`
	Truncated  bool     `json:"truncated"`
	NextCursor string   `json:"next_cursor,omitempty"`
}

// StringExportEntry is one string key/value pair in a per-tenant export page.
type StringExportEntry struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// HashExportEntry is one hash field in a per-tenant export page.
type HashExportEntry struct {
	Key   string `json:"key"`
	Field string `json:"field"`
	Value string `json:"value"`
}

// TypeKeyEntry is one key in a tenant-type-wide key scan. TenantID is the raw
// source tenant ID; the tenant type is implied by the call.
type TypeKeyEntry struct {
	TenantID string `json:"tenant_id"`
	Key      string `json:"key"`
}

// TypeStringEntry is one string entry in a tenant-type-wide export. TenantID
// is the raw source tenant ID.
type TypeStringEntry struct {
	TenantID string `json:"tenant_id"`
	Key      string `json:"key"`
	Value    string `json:"value"`
}

// TypeHashEntry is one hash field in a tenant-type-wide export. TenantID is
// the raw source tenant ID.
type TypeHashEntry struct {
	TenantID string `json:"tenant_id"`
	Key      string `json:"key"`
	Field    string `json:"field"`
	Value    string `json:"value"`
}

// StringExportPage is one page of string entries in a tenant.
type StringExportPage struct {
	Entries    []StringExportEntry `json:"entries"`
	Truncated  bool                `json:"truncated"`
	NextCursor string              `json:"next_cursor,omitempty"`
}

// HashExportPage is one page of hash fields in a tenant.
type HashExportPage struct {
	Entries    []HashExportEntry `json:"entries"`
	Truncated  bool              `json:"truncated"`
	NextCursor string            `json:"next_cursor,omitempty"`
}

// TypeKeysPage is one page of keys across active tenants of a type.
type TypeKeysPage struct {
	Entries    []TypeKeyEntry `json:"entries"`
	Truncated  bool           `json:"truncated"`
	NextCursor string         `json:"next_cursor,omitempty"`
}

// TypeStringExportPage is one page of string entries across active tenants of
// a type.
type TypeStringExportPage struct {
	Entries    []TypeStringEntry `json:"entries"`
	Truncated  bool              `json:"truncated"`
	NextCursor string            `json:"next_cursor,omitempty"`
}

// TypeHashExportPage is one page of hash fields across active tenants of a
// type.
type TypeHashExportPage struct {
	Entries    []TypeHashEntry `json:"entries"`
	Truncated  bool            `json:"truncated"`
	NextCursor string          `json:"next_cursor,omitempty"`
}
