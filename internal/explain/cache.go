package explain

import (
	"slices"
	"time"

	"github.com/ichnos-project/ichnos/pkg/report"
	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

// readCache says whether a build received a cache, and whether it asked for one
// and every import failed.
func readCache(s *snapshot.Snapshot) (c report.Cache, allFailed bool) {
	c = report.Cache{
		Imports:       make([]report.CacheImport, len(s.Cache.Imports)),
		NoCacheStages: []string{},
	}
	for i, im := range s.Cache.Imports {
		c.Imports[i] = report.CacheImport{Type: im.Type}
	}
	if n := s.Cache.NoCache; n != nil {
		c.NoCache = len(n.Stages) == 0
		c.NoCacheStages = append(c.NoCacheStages, n.Stages...)
	}
	steps := stepVertices(s)
	hit, ran := false, 0
	var imports, exports []interval
	for i, v := range s.Vertices {
		switch v.Kind {
		case snapshot.VertexStep:
			hit = hit || v.Cached && (len(s.Platforms) == 0 || steps[i])
		case snapshot.VertexCacheImport:
			ran++
			if v.Errored {
				c.FailedImports++
			}
			imports = append(imports, interval{v.Started, v.Completed})
		case snapshot.VertexCacheExport:
			exports = append(exports, interval{v.Started, v.Completed})
		case snapshot.VertexInternal:
		}
	}
	c.ImportMillis, c.ExportMillis = covered(imports), covered(exports)
	asked := max(ran, len(c.Imports))
	allFailed = asked > 0 && c.FailedImports == asked
	switch {
	case hit:
		c.State = report.CacheUsed
	case asked == 0:
		c.State = report.CacheNoImport
	case allFailed:
		c.State = report.CacheAllFailed
	default:
		c.State = report.CacheNotUsed
	}
	return c, allFailed
}

// stepVertices reports which vertices are steps other than sources. A builder
// that is kept between builds can report others as cached, which does not show
// that a step used the cache: a source, or the image that a "# syntax=" line
// names, which is in no platform.
func stepVertices(s *snapshot.Snapshot) map[int]bool {
	out := map[int]bool{}
	for i := range s.Platforms {
		for _, st := range s.Platforms[i].Steps {
			if st.Op != snapshot.OpSource && st.Vertex >= 0 {
				out[st.Vertex] = true
			}
		}
	}
	return out
}

type interval struct {
	from, to time.Time
}

// covered returns how many milliseconds at least one of the intervals covers.
// It leaves out an interval without both times.
func covered(intervals []interval) int64 {
	intervals = slices.DeleteFunc(intervals, func(i interval) bool { return i.from.IsZero() || !i.to.After(i.from) })
	slices.SortFunc(intervals, func(a, b interval) int { return a.from.Compare(b.from) })
	// In microseconds, because a time.Duration holds only about 292 years, and a
	// record can have any times.
	var total int64
	for len(intervals) > 0 {
		run := intervals[0]
		intervals = intervals[1:]
		for len(intervals) > 0 && !intervals[0].from.After(run.to) {
			if intervals[0].to.After(run.to) {
				run.to = intervals[0].to
			}
			intervals = intervals[1:]
		}
		total += run.to.UnixMicro() - run.from.UnixMicro()
	}
	return total / 1000
}
