package base

import (
	"encoding/json"
	"errors"
	"reflect"
)

// ErrFederationNotStored is a write whose federation block the platform did
// not keep. A platform release from before agent federation accepts the block
// and drops it.
var ErrFederationNotStored = errors.New("the platform accepted the request without enabling agent federation, so it is a release from before agent federation")

// JSONEquivalent reports whether two JSON documents hold the same value. The
// platform stores some JSON strings as parsed JSON, so they come back with
// different formatting and key order. A side that does not parse makes the
// result plain string equality.
func JSONEquivalent(a, b string) bool {
	if a == b {
		return true
	}
	var av, bv any
	if json.Unmarshal([]byte(a), &av) != nil || json.Unmarshal([]byte(b), &bv) != nil {
		return false
	}
	return reflect.DeepEqual(av, bv)
}
