// Package authclient provides a typed HTTP client for auth-go's /console/*
// management and OAuth2 vault endpoints, with its own DTO mirror (no runtime
// dependency on auth-go) and bounded response reads.
//
// Console endpoints return bare JSON (not the {"success":...} wrapper used
// by /auth/*); errors return {"error":"..."}.
package authclient
