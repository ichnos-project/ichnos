package compare

import (
	"cmp"
	"slices"

	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

// envDiff is what differs between two environments.
type envDiff struct {
	// changed are the names of the variables that were added, removed or given
	// another value, sorted, up to the limit, and omitted how many more there are.
	changed []string
	omitted int
	// namesDiffer is also true when notExamined is, so that a difference in
	// the names is not taken for another field's.
	namesDiffer bool
	// notExamined is true when the limit did not allow a comparison.
	notExamined bool
}

// environments compares the environments of two platforms. It compares each
// pair once, and by name only when their hashes differ.
type environments struct {
	base, pr             [][]snapshot.EnvVar
	baseHashes, prHashes []digest
	diffs                map[[2]int]envDiff
	// lim.Compared is how many more variables can be compared.
	lim *Limits
}

func newEnvironments(base, pr *snapshot.Platform, lim *Limits) *environments {
	return &environments{
		base: base.Environments, pr: pr.Environments,
		baseHashes: hashEnvironments(base.Environments), prHashes: hashEnvironments(pr.Environments),
		diffs: map[[2]int]envDiff{}, lim: lim,
	}
}

// compare compares two environments by their indexes, where -1 is an empty one.
func (e *environments) compare(base, pr int) envDiff {
	if base < 0 && pr < 0 || base >= 0 && pr >= 0 && e.baseHashes[base] == e.prHashes[pr] {
		return envDiff{}
	}
	key := [2]int{base, pr}
	d, ok := e.diffs[key]
	if ok {
		return d
	}
	var from, to []snapshot.EnvVar
	if base >= 0 {
		from = e.base[base]
	}
	if pr >= 0 {
		to = e.pr[pr]
	}
	d = envDiff{namesDiffer: true, notExamined: true}
	if n := len(from) + len(to); n <= e.lim.Compared {
		e.lim.Compared -= n
		d = diffEnvironments(from, to, e.lim.Variables)
	}
	e.diffs[key] = d
	return d
}

// diffEnvironments compares two environments, each sorted by name. It leaves
// out a variable whose value either build withheld, and one that is missing
// where redaction changed a name, because the missing one can be that name.
func diffEnvironments(base, pr []snapshot.EnvVar, limit int) envDiff {
	var d envDiff
	baseRedacted, prRedacted := slices.ContainsFunc(base, nameRedacted), slices.ContainsFunc(pr, nameRedacted)
	add := func(name string) {
		if len(d.changed) == limit {
			d.omitted++
			return
		}
		d.changed = append(d.changed, name)
	}
	for len(base) > 0 || len(pr) > 0 {
		order := 0
		switch {
		case len(base) == 0:
			order = 1
		case len(pr) == 0:
			order = -1
		default:
			order = cmp.Compare(base[0].Name, pr[0].Name)
		}
		switch {
		case order < 0:
			d.namesDiffer = true
			if !prRedacted && !nameRedacted(base[0]) {
				add(base[0].Name)
			}
			base = base[1:]
		case order > 0:
			d.namesDiffer = true
			if !baseRedacted && !nameRedacted(pr[0]) {
				add(pr[0].Name)
			}
			pr = pr[1:]
		default:
			if !base[0].Withheld && !pr[0].Withheld && base[0].Value != pr[0].Value {
				add(pr[0].Name)
			}
			base, pr = base[1:], pr[1:]
		}
	}
	return d
}
