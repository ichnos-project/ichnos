package collect

// Redactor removes credentials from text that does not come from a build
// record, such as the name of a file. It is not safe for concurrent use.
type Redactor struct{ scrubber scrubber }

// NewRedactor returns a Redactor that knows the credentials of all the records. It
// returns a *LimitError when they are too large to search for.
func NewRedactor(records ...*Record) (*Redactor, error) {
	s, err := newScrubber(records...)
	if err != nil {
		return nil, err
	}
	return &Redactor{scrubber: s}, nil
}

// Text returns text without the credentials of the records and what else the
// redaction rules take for one, and with each run of invalid UTF-8 replaced.
func (r *Redactor) Text(text string) string {
	var ignored bool
	return validText(r.scrubber.str(text, &ignored))
}
