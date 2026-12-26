// Package authn holds canonical JWT claim constants, claim types, context
// helpers, and RFC 9728 bearer challenge helpers shared by auth-go and
// orcaagents. ParseUnverifiedClaims never verifies signatures; callers must
// only use it behind a signature-verifying gateway or load balancer.
package authn
