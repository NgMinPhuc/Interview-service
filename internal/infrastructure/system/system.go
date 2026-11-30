// Package system provides the production Clock and IDGenerator.
package system

import (
	"math/rand/v2"
	"time"

	"github.com/google/uuid"
)

// Clock is the wall clock in UTC.
type Clock struct{}

// Now returns the current UTC time.
func (Clock) Now() time.Time { return time.Now().UTC() }

// UUIDGenerator yields time-ordered random UUIDs (v7).
type UUIDGenerator struct{}

// NewID returns a new UUID string. v7 never fails except on RNG failure, which panics in uuid.Must;
// fall back to v4 semantics through NewString in that case.
func (UUIDGenerator) NewID() string {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.NewString()
	}
	return id.String()
}

// Rand is the process-wide random source for retry jitter.
type Rand struct{}

// Float64 returns a uniform float in [0,1).
func (Rand) Float64() float64 { return rand.Float64() }
