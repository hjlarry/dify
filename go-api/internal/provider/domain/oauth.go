package domain

// OAuthGrant is returned by a pinned plugin package. Only display metadata
// known to the caller is copied to the stored credential.
type OAuthGrant struct {
	Credentials Credentials `json:"credentials"`
	Metadata    Object      `json:"metadata"`
	ExpiresAt   int64       `json:"expires_at"`
}
