package city

import (
	"embed"
	"sync"

	"nexuscity/internal/srcdigest"
)

//go:embed *.go
var sourceFS embed.FS

var sourceDigest = sync.OnceValue(func() string { return srcdigest.Digest(sourceFS) })

// SourceDigest fingerprints this package's code. It is part of the
// simulation code version stamped on checkpoints.
func SourceDigest() string { return sourceDigest() }
