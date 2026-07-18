package version

// These are overridden at build time via:
//
//	go build -ldflags "-X github.com/persys-dev/persys-ignite/internal/version.Version=v0.1.0 ..."
var (
	Version   = "dev"
	Commit    = "none"
	BuildDate = "unknown"
)

func String() string {
	return Version + " (commit " + Commit + ", built " + BuildDate + ")"
}
