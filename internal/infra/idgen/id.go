package idgen

import (
	"crypto/rand"
	"encoding/hex"
)

func NewID() string {
	var bytes [16]byte
	rand.Read(bytes[:])
	return hex.EncodeToString(bytes[:])
}
