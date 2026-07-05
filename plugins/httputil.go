package plugins

import (
	"fmt"
	"io"
)

// MaxAPIResponse caps how many bytes a plugin will buffer from a releases API.
// The largest real payload — Go's `?mode=json&include=all` index — is a few MB;
// 32 MB leaves generous headroom while bounding memory against a runaway or
// hostile response. Plugins can't use fetch.Bytes (its 1 MB cap is sized for
// checksum files), so they share this helper instead of an unbounded io.ReadAll.
const MaxAPIResponse = 32 << 20

// ReadAPIBody reads r up to MaxAPIResponse bytes, returning an error if the
// source exceeds that cap rather than silently truncating (which would corrupt
// the JSON/feed parse downstream).
func ReadAPIBody(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxAPIResponse+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxAPIResponse {
		return nil, fmt.Errorf("API response exceeds %d bytes — refusing to buffer", MaxAPIResponse)
	}
	return data, nil
}
