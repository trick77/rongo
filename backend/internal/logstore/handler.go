package logstore

import (
	"context"
	"log/slog"
	"maps"
	"strings"

	"github.com/trick77/ship/kit/logging"

	"github.com/trick77/rongo/internal/redact"
)

// maxValue caps one attr value, and the message, as stored.
const maxValue = 4 << 10

// accessMsg is kit's access log message; its records are stored from warn up
// only, or every request would push the rest out.
const accessMsg = "http_request"

// tee passes every record to next unchanged (stderr stays as it was) and
// queues the ones worth keeping. It remembers WithAttrs and WithGroup so
// derived loggers store the same attrs they print.
type tee struct {
	s    *Store
	next slog.Handler
	// prefix is the open groups as "a.b." (empty at the top level).
	prefix string
	// attrs are the flattened attrs added through WithAttrs.
	attrs map[string]string
}

// Handler returns a handler that passes every record to next and queues the
// info-and-above ones for the database (Attach writes them). It never blocks.
// The writer's own failures go to next too, never into the queue.
func (s *Store) Handler(next slog.Handler) slog.Handler {
	s.setDirect(next)
	return &tee{s: s, next: next}
}

// Enabled is next's answer, and true from info up: those are stored whatever
// the stderr level.
func (t *tee) Enabled(ctx context.Context, l slog.Level) bool {
	return l >= slog.LevelInfo || t.next.Enabled(ctx, l)
}

func (t *tee) Handle(ctx context.Context, r slog.Record) error {
	var err error
	if t.next.Enabled(ctx, r.Level) {
		err = t.next.Handle(ctx, r)
	}
	if keep(r) {
		t.s.enqueue(t.record(ctx, r))
	}
	return err
}

// keep is whether r is stored: info and above, the access log from warn.
func keep(r slog.Record) bool {
	if r.Level < slog.LevelInfo {
		return false
	}
	return r.Message != accessMsg || r.Level >= slog.LevelWarn
}

func (t *tee) WithAttrs(as []slog.Attr) slog.Handler {
	c := t.clone()
	c.next = t.next.WithAttrs(as)
	for _, a := range as {
		t.s.flatten(c.attrs, c.prefix, a)
	}
	return c
}

func (t *tee) WithGroup(name string) slog.Handler {
	if name == "" {
		return t
	}
	c := t.clone()
	c.next = t.next.WithGroup(name)
	c.prefix += name + "."
	return c
}

func (t *tee) clone() *tee {
	c := *t
	c.attrs = maps.Clone(t.attrs)
	if c.attrs == nil {
		c.attrs = map[string]string{}
	}
	return &c
}

// flatten writes a into m under prefix: groups as a.b, empty attrs dropped, a
// group without a key inlined.
func (s *Store) flatten(m map[string]string, prefix string, a slog.Attr) {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return
	}
	if a.Value.Kind() == slog.KindGroup {
		p := prefix
		if a.Key != "" {
			p += a.Key + "."
		}
		for _, g := range a.Value.Group() {
			s.flatten(m, p, g)
		}
		return
	}
	key := prefix + a.Key
	if redact.SecretKey(key) {
		m[key] = redact.Marker
		return
	}
	m[key] = s.value(a.Value)
}

// value is v as stored: an error's text, otherwise slog's string form;
// redacted and capped.
func (s *Store) value(v slog.Value) string {
	var str string
	if e, ok := v.Any().(error); ok && v.Kind() == slog.KindAny && e != nil {
		str = errorText(e)
	} else {
		str = v.String()
	}
	return s.clean(str)
}

// errorText is e.Error(), or "<nil>" for a typed nil whose Error panics, as
// slog's own handlers print it: the stderr side survives that call, the tee
// must too.
func errorText(e error) (text string) {
	defer func() {
		if recover() != nil {
			text = "<nil>"
		}
	}()
	return e.Error()
}

// clean is str redacted (the process's own secrets, then credential shapes:
// a shape taking part of a secret would leave the rest unmatched) and capped
// at maxValue.
func (s *Store) clean(str string) string {
	str = redact.Text(s.mask(str))
	if len(str) <= maxValue {
		return str
	}
	return strings.ToValidUTF8(str[:maxValue], "")
}

// MaskSecrets returns the function that masks every one of secrets wherever it
// stands in a string: the stored copy and the stderr lines share it. Empty
// secrets and ones under minSecret bytes are ignored.
func MaskSecrets(secrets []string) func(string) string {
	var known []string
	for _, s := range secrets {
		if len(s) >= minSecret {
			known = append(known, s)
		}
	}
	return func(str string) string {
		for _, s := range known {
			str = strings.ReplaceAll(str, s, redact.Marker)
		}
		return str
	}
}

// levelName maps a slog level to the stored one; anything above error is
// ERROR.
func levelName(l slog.Level) string {
	switch {
	case l >= slog.LevelError:
		return "ERROR"
	case l >= slog.LevelWarn:
		return "WARN"
	}
	return "INFO"
}

// record is r as stored: the tee's attrs, over them the attrs bound to ctx at
// the top level (kit's logging.With, request_id among them; kit's own handler
// adds them on the stderr path only, after the tee), and over all r's own.
func (t *tee) record(ctx context.Context, r slog.Record) Record {
	bound := logging.Bound(ctx)
	attrs := make(map[string]string, len(t.attrs)+len(bound)+r.NumAttrs())
	maps.Copy(attrs, t.attrs)
	for _, a := range bound {
		t.s.flatten(attrs, "", a)
	}
	r.Attrs(func(a slog.Attr) bool {
		t.s.flatten(attrs, t.prefix, a)
		return true
	})
	at := r.Time
	if at.IsZero() {
		at = t.s.now()
	}
	return Record{At: at, Level: levelName(r.Level), Msg: t.s.clean(r.Message), Attrs: attrs}
}
