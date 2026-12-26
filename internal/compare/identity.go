package compare

import (
	"crypto/sha256"

	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

// Identities returns what identifies each step together with the downloads that
// it descends from. An ancestor fingerprint leaves out the ref of a Git source
// and what BuildKit found behind a URL, so alone it does not tell apart two
// steps that read two versions.
func Identities(steps []snapshot.Step) []snapshot.Fingerprint {
	out := make([]snapshot.Fingerprint, len(steps))
	var b []byte
	for i := range steps {
		s := &steps[i]
		b = append(b[:0], s.Fingerprints.Ancestor[:]...)
		if s.SourceKind == snapshot.SourceGit || s.SourceKind == snapshot.SourceHTTP {
			b = append(b, s.Fingerprints.Command[:]...)
			b = append(b, s.Material[:]...)
		}
		for _, in := range s.Inputs {
			b = append(b, out[in][:]...)
		}
		out[i] = sha256.Sum256(b)
	}
	return out
}
