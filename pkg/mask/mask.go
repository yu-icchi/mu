// Package mask hides sensitive values in text, such as Terraform output, by replacing them
// with "***".
package mask

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Replacement replaces each masked value.
const Replacement = "***"

// maxBufferedLine is the longest line that Writer holds back while it waits for the newline.
// A longer line is masked and written as it is, so that output without newlines still shows up.
const maxBufferedLine = 64 * 1024

var errInvalidMask = errors.New("invalid mask")

type Masker struct {
	// values are masked first, the longest first, so that a value that contains another one
	// is masked whole.
	values []string
	// patterns are masked after values, in the order given.
	patterns []*regexp.Regexp
	// emptyEnvs are the environment variables given with env: that were empty or not set.
	emptyEnvs []string
}

// Parse parses masks in the format of tfcmt's TFCMT_MASKS. spec is a list of masks separated
// by sep, or by "," when sep is empty:
//
//   - env:NAME masks the value of the environment variable NAME, which getenv returns.
//     An empty or unset variable masks nothing.
//   - regexp:EXPR masks what the regular expression EXPR (RE2 syntax) matches.
//
// Whitespace around each mask is ignored, and so are empty masks, so that a list can span
// several lines. Parse returns nil when spec has no masks.
func Parse(spec, sep string, getenv func(string) string) (*Masker, error) {
	if sep == "" {
		sep = ","
	}
	m := &Masker{}
	for entry := range strings.SplitSeq(spec, sep) {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		kind, value, ok := strings.Cut(entry, ":")
		if !ok {
			return nil, fmt.Errorf("%w: %q: want env:NAME or regexp:EXPR", errInvalidMask, entry)
		}
		switch kind {
		case "env":
			if value == "" {
				return nil, fmt.Errorf("%w: %q: the environment variable name is empty", errInvalidMask, entry)
			}
			if v := getenv(value); v != "" {
				m.values = append(m.values, v)
			} else {
				m.emptyEnvs = append(m.emptyEnvs, value)
			}
		case "regexp":
			re, err := regexp.Compile(value)
			if err != nil {
				return nil, fmt.Errorf("%w: %q: %w", errInvalidMask, entry, err)
			}
			// A pattern that matches the empty string would put "***" between every character.
			if re.MatchString("") {
				return nil, fmt.Errorf("%w: %q: the regular expression matches the empty string", errInvalidMask, entry)
			}
			m.patterns = append(m.patterns, re)
		default:
			return nil, fmt.Errorf("%w: %q: unknown type %q, want env or regexp", errInvalidMask, entry, kind)
		}
	}
	if len(m.values) == 0 && len(m.patterns) == 0 && len(m.emptyEnvs) == 0 {
		return nil, nil
	}
	slices.SortStableFunc(m.values, func(a, b string) int {
		return cmp.Compare(len(b), len(a))
	})
	m.values = slices.Compact(m.values)
	return m, nil
}

// EmptyEnvs returns the environment variables given with env: that were empty or not set,
// and so mask nothing.
func (m *Masker) EmptyEnvs() []string {
	if m == nil {
		return nil
	}
	return m.emptyEnvs
}

// Counts returns the number of values from environment variables and of regular expressions
// that are masked.
func (m *Masker) Counts() (values, patterns int) {
	if m == nil {
		return 0, 0
	}
	return len(m.values), len(m.patterns)
}

// Mask returns s with the masked values replaced. A nil Masker returns s as it is.
func (m *Masker) Mask(s string) string {
	if m == nil {
		return s
	}
	for _, v := range m.values {
		s = strings.ReplaceAll(s, v, Replacement)
	}
	for _, re := range m.patterns {
		s = re.ReplaceAllLiteralString(s, Replacement)
	}
	return s
}

// MaskError returns err with the masked values replaced in its message. The returned error
// still wraps err, so errors.Is and errors.As see through it.
func (m *Masker) MaskError(err error) error {
	if m == nil || err == nil {
		return err
	}
	msg := err.Error()
	masked := m.Mask(msg)
	if masked == msg {
		return err
	}
	return &maskedError{msg: masked, err: err}
}

type maskedError struct {
	msg string
	err error
}

func (e *maskedError) Error() string { return e.msg }

func (e *maskedError) Unwrap() error { return e.err }

// Writer returns a writer that writes what it is given to w with the masked values replaced.
// It writes whole lines, so that a value is masked even when it arrives in several writes;
// a value that spans lines may not be. Close writes the rest that has no newline yet.
// The writer is safe for concurrent use, so that the stdout and stderr of a command can
// share it.
func (m *Masker) Writer(w io.Writer) io.WriteCloser {
	return &writer{masker: m, w: w}
}

type writer struct {
	masker *Masker
	w      io.Writer
	mu     sync.Mutex
	buf    []byte
}

func (w *writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	end := bytes.LastIndexByte(w.buf, '\n') + 1
	if end == 0 && len(w.buf) > maxBufferedLine {
		end = len(w.buf)
	}
	if end == 0 {
		return len(p), nil
	}
	if err := w.flush(end); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (w *writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.flush(len(w.buf))
}

// flush writes the first n bytes of the buffer masked and keeps the rest.
func (w *writer) flush(n int) error {
	if n == 0 {
		return nil
	}
	chunk := w.masker.Mask(string(w.buf[:n]))
	w.buf = append(w.buf[:0], w.buf[n:]...)
	_, err := io.WriteString(w.w, chunk)
	return err
}
