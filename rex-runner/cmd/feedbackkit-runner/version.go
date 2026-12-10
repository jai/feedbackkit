package main

import "fmt"

// Set by `make build` through -ldflags. A plain `go build` leaves them empty.
var (
	buildSHA   string
	buildTime  string // RFC 3339, UTC
	buildDirty string // "true" when the source had uncommitted changes, "false" when it had none
)

// versionInfo says which source the binary was built from. Dirty is nil when that is not known.
type versionInfo struct {
	SHA       string `json:"sha"`
	BuildTime string `json:"build_time"`
	Dirty     *bool  `json:"dirty"`
}

func currentVersion() versionInfo {
	v := versionInfo{SHA: buildSHA, BuildTime: buildTime}
	if v.SHA == "" {
		v.SHA = "unknown"
	}
	if v.BuildTime == "" {
		v.BuildTime = "unknown"
	}
	if buildDirty == "true" || buildDirty == "false" {
		dirty := buildDirty == "true"
		v.Dirty = &dirty
	}
	return v
}

func (v versionInfo) String() string {
	dirty := "unknown"
	if v.Dirty != nil {
		dirty = fmt.Sprint(*v.Dirty)
	}
	return fmt.Sprintf("%s built=%s dirty=%s", v.SHA, v.BuildTime, dirty)
}
