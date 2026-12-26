package authapi

// SearchAccountsRequest is the body for POST /console/useraccounts/search.
type SearchAccountsRequest struct {
	Filters       []SearchFilter `json:"filters"`
	Size          int            `json:"size"`
	PageKey       string         `json:"pageKey"`
	IncludeSystem bool           `json:"includeSystem"`
}

// SearchFilter defines a single filter for the search endpoint.
type SearchFilter struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}
