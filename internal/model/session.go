package model

import "time"

// Session is one sign-in: a chain of refresh tokens that replace each other.
//
// Every refresh token is stored as one row. Using a token marks its row used and
// adds a new row to the same family, so a family is the history of one sign-in.
// Only a SHA-256 hash of the token is stored: a copy of the database can't be
// used to sign in.
type Session struct {
	ID        string
	FamilyID  string // all tokens from the same sign-in
	UserID    string
	TokenHash string // hex SHA-256 of the refresh token
	CreatedAt time.Time
	ExpiresAt time.Time
	UsedAt    *time.Time // when this token was swapped for a new one; nil while it's current
	RevokedAt *time.Time // set on sign-out or when reuse is detected (for the whole family)
}
