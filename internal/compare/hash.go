package compare

import (
	"crypto/sha256"
	"encoding/binary"
	"hash"

	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

// digest identifies a list. An attacker chooses the lists, so it is a hash whose
// collisions cannot be found.
type digest [sha256.Size]byte

type listHash struct{ sha hash.Hash }

func newListHash() listHash { return listHash{sha: sha256.New()} }

// add adds a value after its length, so that no two lists give the same input.
func (h listHash) add(v []byte) {
	_, _ = h.sha.Write(binary.AppendUvarint(nil, uint64(len(v))))
	_, _ = h.sha.Write(v)
}

func (h listHash) sum() digest { return digest(h.sha.Sum(nil)) }

func hashEnvironments(envs [][]snapshot.EnvVar) []digest {
	out := make([]digest, len(envs))
	for i, env := range envs {
		h := newListHash()
		for _, v := range env {
			h.add([]byte(v.Name))
			h.add(v.Value[:])
		}
		out[i] = h.sum()
	}
	return out
}

// buildContext is what a source step loads.
type buildContext struct {
	patterns digest
	withheld bool
}

// readContexts returns the build context that each source step loads.
func readContexts(p *snapshot.Platform) map[int]buildContext {
	m := map[int]buildContext{}
	for _, c := range p.Contexts {
		h := newListHash()
		for _, pattern := range c.IgnorePatterns {
			h.add([]byte(pattern))
		}
		b := buildContext{patterns: h.sum(), withheld: c.Withheld}
		for _, s := range c.Steps {
			m[s] = b
		}
	}
	return m
}
