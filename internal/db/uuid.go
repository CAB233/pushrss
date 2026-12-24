package db

import "uuid"

// NewUUID generates a random RFC 9562 version 4 UUID string.
func NewUUID() string {
	return uuid.NewV4().String()
}
