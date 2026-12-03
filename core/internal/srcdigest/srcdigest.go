// Package srcdigest fingerprints a package's own Go source, embedded with
// go:embed. Checkpoints use it to stamp the simulation code version, so a
// snapshot written by a different build of the simulation is rejected
// instead of silently restored into code that would interpret it
// differently.
package srcdigest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"sort"
	"strings"
)

// Digest hashes every non-test .go file in fsys, in name order. Line
// endings are normalized to LF, so a Windows checkout (CRLF) and a Linux
// build produce the same digest for the same code.
func Digest(fsys fs.FS) string {
	names, err := fs.Glob(fsys, "*.go")
	if err != nil {
		panic(err) // only for a malformed pattern
	}
	sort.Strings(names)
	h := sha256.New()
	for _, n := range names {
		if strings.HasSuffix(n, "_test.go") {
			continue
		}
		b, err := fs.ReadFile(fsys, n)
		if err != nil {
			panic(err) // embedded files are always readable
		}
		b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
		h.Write([]byte(n))
		h.Write([]byte{0})
		h.Write(b)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}
