// Package model defines the data structures used throughout the application.
// In Go, we use structs to represent our data — similar to classes in other languages,
// but without inheritance. Go favours composition over inheritance.
package model

import "time"

// Snippet represents a saved code snippet.
// The `json:"..."` tags tell Go's encoding/json package how to serialize/deserialize
// this struct to/from JSON. This is called a "struct tag" — metadata attached to fields.
//
// For example, when we marshal a Snippet to JSON:
//
//	snippet := Snippet{ID: "abc", Name: "hello"}
//	json.Marshal(snippet) → {"id":"abc","name":"hello",...}
type Snippet struct {
	ID          string    `json:"id"          db:"id"`
	Name        string    `json:"name"        db:"name"`
	Code        string    `json:"code"        db:"code"`
	Description string    `json:"description" db:"description"`
	UserID      *string   `json:"-"           db:"user_id"`        // owner, or nil if saved without an account; never sent to clients
	ShareID     *string   `json:"shareId,omitempty" db:"share_id"` // public link slug, or nil when not shared; only owners see snippets with one
	CreatedAt   time.Time `json:"createdAt"   db:"created_at"`
	UpdatedAt   time.Time `json:"updatedAt"   db:"updated_at"`
}

// SharedSnippet is the public view of a shared snippet, served at /s/{shareId}.
// It deliberately leaves out the internal ID and the owner's user ID.
type SharedSnippet struct {
	ShareID     string    `json:"shareId"`
	Name        string    `json:"name"`
	Code        string    `json:"code"`
	Description string    `json:"description"`
	Author      *Author   `json:"author,omitempty"` // nil if the owner's account is gone
	UpdatedAt   time.Time `json:"updatedAt"`
}

// Author is the public part of a user: what a shared snippet shows as its byline.
type Author struct {
	Login     string `json:"login"`
	AvatarURL string `json:"avatarUrl"`
}
