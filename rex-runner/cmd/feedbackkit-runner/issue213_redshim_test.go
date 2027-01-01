package main

import (
	"fmt"
	"strings"
)

// A shim for the red-first run of the review-2 tests on c5c1d6a (not for main): that implementation reads releases
// and compares through ghAPI, which the review-2 tests no longer stub. Here no release has any commit.
func init() {
	ghAPI = func(repo, path string) ([]byte, error) {
		switch {
		case strings.Contains(path, "/releases"):
			return []byte("[]"), nil
		case strings.Contains(path, "/compare/"):
			return []byte(`{"status":"ahead","total_commits":0,"commits":[]}`), nil
		}
		return nil, fmt.Errorf("unexpected GitHub read %s", path)
	}
}
