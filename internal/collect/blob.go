package collect

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"path"
	"runtime"
	"slices"
	"strings"
)

// blobReader reads the blobs of one record as they arrive. index.json, which
// says what each blob is, comes after them, so it reads each blob as every
// kind it can be at once: as a status stream, and, while it can still be
// JSON, as a manifest, a history record and a provenance. Neither reader
// holds the blob: each keeps what its kinds need, and the JSON reader also
// holds the one value it is reading, which the JSON budget bounds. The
// limits are shared by all blobs, so that a record cannot multiply what it
// keeps by adding blobs.
type blobReader struct {
	lim limits
	// vertices is the number of vertices that the status streams read so
	// far keep.
	vertices int
	br       *bufio.Reader
	// scratch holds the start of one vertex name or one digest.
	scratch []byte
	// json reads each blob in a goroutine of its own, alongside the status
	// reader, so it shares no state with the rest of blobReader.
	json     *jsonBlobReader
	readJSON func(r io.Reader, size int64) (*jsonParts, error)
}

func newBlobReader(lim limits) *blobReader {
	json := &jsonBlobReader{lim: lim}
	return &blobReader{lim: lim, br: bufio.NewReaderSize(nil, 64<<10), json: json, readJSON: json.readJSON}
}

// jsonBlobReader reads blobs as JSON, and counts what the blobs read so far
// keep, against the limits.
type jsonBlobReader struct {
	lim           limits
	steps         int
	inputs        int
	mappings      int
	ranges        int
	sources       int
	materials     int
	materialBytes int
	layers        int
	attrs         int
	jsonBytes     int64
}

// fits reports whether n more bytes of JSON fit in the limit.
func (b *jsonBlobReader) fits(n int64) bool { return n <= b.lim.jsonBytes-b.jsonBytes }

// hold counts n more bytes of JSON against the limit.
func (b *jsonBlobReader) hold(n int64) error {
	if !b.fits(n) {
		return &LimitError{What: "bytes of JSON", Limit: b.lim.jsonBytes}
	}
	b.jsonBytes += n
	return nil
}

// blob is what one blob held, before index.json says which kind it is.
type blob struct {
	size int64
	// json is nil when the blob is not JSON that Ichnos reads, and jsonErr
	// says why.
	json    *jsonParts
	jsonErr error
	// statusErr is nil exactly when the blob is a status stream, and then
	// vertices holds its vertices, if it has any.
	vertices  []vertex
	statusErr error
}

// jsonParts holds the fields that a manifest, a history record and a
// provenance read from one JSON blob, and the first error that each kind's
// fields gave. The kinds use different top-level names, and a kind's error
// leaves the others' fields intact, so a field that only another kind reads
// cannot spoil a blob for its own kind.
type jsonParts struct {
	manifest    manifest
	manifestErr error
	history     historyRecord
	historyErr  error
	prov        rawProvenance
	provErr     error
}

// historyRecord holds the parts of a history record that Ichnos reads.
type historyRecord struct {
	attrs map[string]string
	// platforms holds the platform of each attestation, by its digest, when
	// the build was for several platforms. BuildKit keys the results of such a
	// build by platform. An attestation that several platforms share has an
	// empty one: giving its steps to each of them would let a small record grow
	// without a limit. BuildKit writes the time into each provenance, so
	// platforms do not share one in practice.
	platforms map[string]string
}

// readBlob reads one blob of size bytes from r as it arrives, through the
// status stream reader and, at the same time, through the JSON reader. It
// returns an error only when the archive cannot be read, a limit is exceeded
// or Ichnos itself fails; that the blob is not of some kind is recorded in the blob.
func (b *blobReader) readBlob(ctx context.Context, r io.Reader, size int64) (*blob, error) {
	out := &blob{size: size}
	// A blob that does not fit in what is left of the JSON budget is not
	// read as JSON: if it holds fields, it would exceed the budget anyway,
	// and if it does not, nothing needs it. So what is kept and the value
	// the reader holds stay within the budget together. A blob of at most
	// pipeChunk bytes is gathered and read in place once it has arrived,
	// because for one that small a goroutine costs more time than it saves
	// memory.
	var pipe *jsonPipe
	var small *bytes.Buffer
	switch {
	case !b.json.fits(size):
		out.jsonErr = &LimitError{What: "bytes of JSON", Limit: b.lim.jsonBytes}
	case size <= pipeChunk:
		small = bytes.NewBuffer(make([]byte, 0, size))
		r = io.TeeReader(r, small)
	default:
		pipe = b.startJSON(size)
		r = io.TeeReader(r, pipe)
	}
	b.br.Reset(r)
	out.vertices, out.statusErr = b.readStatus(ctx, b.br, size)
	// The status reader may stop early, and may have met a read error,
	// which it reports as a malformed stream. The tar and gzip readers and
	// stopWriter fail again, so draining tells a damaged archive or a
	// cancelled read from a blob of another kind.
	err := drain(ctx, b.br)
	b.br.Reset(nil)
	var jsonErr error
	switch {
	case pipe != nil:
		out.json, jsonErr = pipe.wait(err)
		out.jsonErr = jsonErr
	case small != nil && err == nil:
		out.json, jsonErr = b.readJSON(small, size)
		out.jsonErr = jsonErr
	}
	switch {
	case err != nil:
		return nil, err
	case errors.Is(jsonErr, ErrInternal):
		return nil, jsonErr
	case out.statusErr != nil && !errors.Is(out.statusErr, ErrMalformedRecord):
		return nil, out.statusErr
	}
	if _, ok := errors.AsType[*LimitError](jsonErr); ok {
		return nil, jsonErr
	}
	return out, nil
}

// jsonPipe passes the bytes of one blob to a JSON reader in another
// goroutine. Once the reader stops, as it does at the first byte that is
// not part of one JSON value, the pipe drops the rest, so it never fails the
// read it is teed into.
type jsonPipe struct {
	w *io.PipeWriter
	// buf gathers small writes, so that the goroutines hand over fewer,
	// larger chunks.
	buf    *bufio.Writer
	closed bool
	done   <-chan jsonResult
}

type jsonResult struct {
	parts *jsonParts
	err   error
}

// startJSON reads a blob of size bytes as JSON, in a new goroutine, from what
// is written to the returned pipe.
func (b *blobReader) startJSON(size int64) *jsonPipe {
	chunk := int(min(size, pipeChunk))
	r, w := io.Pipe()
	done := make(chan jsonResult, 1)
	read := b.readJSON
	go func() {
		var res jsonResult
		defer func() {
			// The program's own handler does not see a panic in this
			// goroutine.
			if v := recover(); v != nil {
				res = jsonResult{err: panicError(v)}
			}
			// A write that the reader no longer wants returns at once.
			_ = r.CloseWithError(errNotValid)
			done <- res
		}()
		res.parts, res.err = read(bufio.NewReaderSize(r, chunk), size)
	}()
	return &jsonPipe{w: w, buf: bufio.NewWriterSize(w, chunk), done: done}
}

// panicError returns an ErrInternal for a panic that the caller recovered, with
// the line that caused it. It gives only the type of a value that is not the Go
// runtime's, because it can hold text from a build record.
func panicError(v any) error {
	what := fmt.Sprintf("%T", v)
	if err, ok := v.(runtime.Error); ok {
		what = err.Error()
	}
	pcs := make([]uintptr, 32)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(1, pcs)])
	for panicking := false; ; {
		f, more := frames.Next()
		if panicking && !strings.HasPrefix(f.Function, "runtime.") {
			return fmt.Errorf("%w: %s at %s:%d", ErrInternal, what, path.Base(f.File), f.Line)
		}
		panicking = panicking || f.Function == "runtime.gopanic"
		if !more {
			return fmt.Errorf("%w: %s", ErrInternal, what)
		}
	}
}

// pipeChunk is the size of the buffers on each side of a jsonPipe.
const pipeChunk = 64 << 10

func (p *jsonPipe) Write(b []byte) (int, error) {
	if !p.closed {
		if _, err := p.buf.Write(b); err != nil {
			p.closed = true
		}
	}
	return len(b), nil
}

// wait ends the blob for the reader with err, or with io.EOF when err is
// nil, and returns what the reader made of it.
func (p *jsonPipe) wait(err error) (*jsonParts, error) {
	if !p.closed && err == nil {
		// A failed flush means that the reader has stopped reading.
		_ = p.buf.Flush()
	}
	p.w.CloseWithError(err)
	res := <-p.done
	return res.parts, res.err
}

// readJSON reads one JSON blob of size bytes from r as a manifest, a
// history record and a provenance at once. A blob that holds any of their
// fields counts against the limit on bytes of JSON, since what it keeps
// grows with its size.
func (b *jsonBlobReader) readJSON(r io.Reader, size int64) (*jsonParts, error) {
	j := newJSONStreamReader(r, jsontext.AllowInvalidUTF8(true))
	p := &jsonParts{}
	held := false
	names := []string{"buildDefinition", "runDetails", "config", "layers", "FrontendAttrs", "Results"}
	kinds := []*error{&p.provErr, &p.provErr, &p.manifestErr, &p.manifestErr, &p.historyErr, &p.historyErr}
	var seen uint64
	err := j.entries(func(name []byte) error {
		field := slices.Index(names, string(name))
		if field < 0 {
			return j.skip()
		}
		held = true
		kind := kinds[field]
		if seen&(1<<field) != 0 {
			// A field that appears twice could give two readers different
			// values, so its kind is not valid.
			if *kind == nil {
				*kind = errNotValid
			}
			return j.skip()
		}
		seen |= 1 << field
		read := j.read()
		var err error
		switch field {
		case 0:
			err = b.readBuildDefinition(j, &p.prov)
		case 1:
			err = b.readRunDetails(j, &p.prov)
		case 2:
			p.manifest.Config, err = readDescriptor(j)
		case 3:
			err = b.readLayers(j, &p.manifest)
		case 4:
			err = b.readAttrs(j, &p.history)
		default:
			err = b.readResults(j, &p.history)
		}
		var le *LimitError
		var se *jsontext.SyntacticError
		if err == nil || errors.As(err, &le) || errors.As(err, &se) {
			return err
		}
		if *kind == nil {
			*kind = err
		}
		return j.skipRest(read)
	})
	if err == nil {
		err = j.end()
	}
	var le *LimitError
	switch {
	case errors.As(err, &le):
		return nil, err
	case err != nil:
		return nil, errNotValid
	case held:
		if err := b.hold(size); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// readLayers reads a manifest's layers, and checks their number against the
// limit before it keeps another.
func (b *jsonBlobReader) readLayers(j *jsonReader, m *manifest) error {
	return j.elements(func() error {
		if b.layers == b.lim.layers {
			return &LimitError{What: "manifest layers", Limit: int64(b.lim.layers)}
		}
		b.layers++
		layer, err := readDescriptor(j)
		m.Layers = append(m.Layers, layer)
		return err
	})
}

// readAttrs reads the frontend attributes of a history record, and checks
// their number against the limit before it keeps another.
func (b *jsonBlobReader) readAttrs(j *jsonReader, h *historyRecord) error {
	return j.entries(func(rawName []byte) error {
		if b.attrs == b.lim.attrs {
			return &LimitError{What: "frontend attributes", Limit: int64(b.lim.attrs)}
		}
		b.attrs++
		name := string(rawName)
		value, err := j.str()
		if err != nil {
			return err
		}
		if h.attrs == nil {
			h.attrs = map[string]string{}
		}
		h.attrs[name] = value
		return nil
	})
}

// maxPlatformBytes caps a platform name. The name of a result is checked before
// it is kept, because it is compared once for each attestation that several
// platforms share.
const maxPlatformBytes = 1024

// readResults reads the platform of each attestation in a history record. The
// manifest lists every attestation as a layer, so they share the limit on
// layers.
func (b *jsonBlobReader) readResults(j *jsonReader, h *historyRecord) error {
	return j.entries(func(rawPlatform []byte) error {
		if len(rawPlatform) > maxPlatformBytes {
			return &LimitError{What: "bytes in a platform name", Limit: maxPlatformBytes}
		}
		platform := string(rawPlatform)
		return j.fields([]string{"Attestations"}, func(int) error {
			return j.elements(func() error {
				if b.layers == b.lim.layers {
					return &LimitError{What: "manifest layers", Limit: int64(b.lim.layers)}
				}
				b.layers++
				return j.fields([]string{"digest"}, func(int) error {
					digest, err := j.str()
					if err != nil {
						return err
					}
					if h.platforms == nil {
						h.platforms = map[string]string{}
					}
					if other, ok := h.platforms[digest]; ok && other != platform {
						h.platforms[digest] = ""
						return nil
					}
					h.platforms[digest] = platform
					return nil
				})
			})
		})
	})
}

// readDescriptor reads an OCI descriptor. Of its annotations it keeps only
// the predicate type, so an object of many annotations costs nothing.
func readDescriptor(j *jsonReader) (descriptor, error) {
	var d descriptor
	err := j.fields([]string{"mediaType", "digest", "size", "annotations"}, func(field int) error {
		var err error
		switch field {
		case 0:
			d.MediaType, err = j.str()
		case 1:
			d.Digest, err = j.str()
		case 2:
			var size int
			size, err = j.integer()
			d.Size = int64(size)
		default:
			err = j.entries(func(name []byte) error {
				if string(name) != annotationPredicateType {
					return j.skip()
				}
				value, valueErr := j.str()
				d.Annotations = map[string]string{annotationPredicateType: value}
				return valueErr
			})
		}
		return err
	})
	return d, err
}

// errStopped is what stopWriter returns once its context is done.
// readArchive then reports the context's own error.
var errStopped = errors.New("reading stopped")

// stopWriter fails once done is closed. Teed into the reads of an archive,
// it stops them within one read of a cancelled context.
type stopWriter <-chan struct{}

func (s stopWriter) Write(p []byte) (int, error) {
	select {
	case <-s:
		return 0, errStopped
	default:
		return len(p), nil
	}
}

// drain reads r to its end, and checks ctx after each MiB.
func drain(ctx context.Context, r *bufio.Reader) error {
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("reading build record: %w", err)
		}
		_, err := r.Discard(1 << 20)
		switch {
		case errors.Is(err, io.EOF):
			return nil
		case err != nil:
			return archiveError(err)
		}
	}
}
