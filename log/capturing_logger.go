package log

import (
	"context"
	"log/slog"
	"reflect"
	"sync"
)

// CapturingLogger is a capturing replacement for MetaLogger.
type CapturingLogger struct {
	mu      sync.Mutex
	entries []Entry
}

// Entry is a single logged line captured by CapturingLogger.
type Entry struct {
	Level  string
	Msg    string
	Fields []Field
}

func (e Entry) Empty() bool {
	return e.Level == "" && e.Msg == "" && len(e.Fields) == 0
}

// Field returns the field with the given key on this entry, if present.
func (e Entry) Field(key string) (Field, bool) {
	for _, f := range e.Fields {
		if f.Key == key {
			return f, true
		}
	}
	return Field{}, false
}

// HasField reports whether this entry has a field with the given key equal to value.
// It always returns false for an empty Entry.
func (e Entry) HasField(key string, value any) bool {
	if e.Empty() {
		return false
	}
	field, found := e.Field(key)
	if !found {
		return false
	}
	// bool, int and string are stored in a typed fields, we handle them explicitly.
	switch v := value.(type) {
	case bool:
		return field.Type == BoolType && (field.Integer > 0) == v
	case int:
		return field.Type == IntType && field.Integer == int64(v)
	case int8:
		return field.Type == IntType && field.Integer == int64(v)
	case int16:
		return field.Type == IntType && field.Integer == int64(v)
	case int32:
		return field.Type == IntType && field.Integer == int64(v)
	case int64:
		return field.Type == IntType && field.Integer == v
	case string:
		return field.Type == StringType && field.String == v
	default:
		return reflect.DeepEqual(field.Interface, value)
	}
}

func NewCapturingLogger() *CapturingLogger {
	return &CapturingLogger{}
}

func (l *CapturingLogger) record(level, msg string, fields []Field) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, Entry{Level: level, Msg: msg, Fields: fields})
}

func (l *CapturingLogger) Debug(msg string, fields ...Field) { l.record("debug", msg, fields) }
func (l *CapturingLogger) Info(msg string, fields ...Field)  { l.record("info", msg, fields) }
func (l *CapturingLogger) Warn(msg string, fields ...Field)  { l.record("warn", msg, fields) }
func (l *CapturingLogger) Error(msg string, fields ...Field) { l.record("error", msg, fields) }
func (l *CapturingLogger) With(_ ...Field) MetaLogger        { return l }
func (l *CapturingLogger) Verbose() MetaLogger               { return l }
func (l *CapturingLogger) Flush()                            {}
func (l *CapturingLogger) Sync() error                       { return nil }
func (l *CapturingLogger) Add(_ ...Field)                    {}
func (l *CapturingLogger) Panic(_ string, _ ...Field)        {}
func (l *CapturingLogger) DPanic(_ string, _ ...Field)       {}
func (l *CapturingLogger) Fatal(_ string, _ ...Field)        {}
func (l *CapturingLogger) Infof(_ string, _ ...any)          {}

func (l *CapturingLogger) SetContextLogger(ctx context.Context) context.Context { return ctx }
func (l *CapturingLogger) SlogHandler() slog.Handler                            { return nil }

// Count returns how many times msg was logged at the given level.
func (l *CapturingLogger) Count(level, msg string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, e := range l.entries {
		if e.Level == level && e.Msg == msg {
			n++
		}
	}
	return n
}

// Messages returns every message logged at the given level, in order.
func (l *CapturingLogger) Messages(level string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var msgs []string
	for _, e := range l.entries {
		if e.Level == level {
			msgs = append(msgs, e.Msg)
		}
	}
	return msgs
}

// Entries returns every entry logged at the given level, in order, including fields.
func (l *CapturingLogger) Entries(level string) []Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	var entries []Entry
	for _, e := range l.entries {
		if e.Level == level {
			entries = append(entries, e)
		}
	}
	return entries
}

// LastEntry returns the most recently logged entry matching level and msg.
// An empty level or msg acts as a wildcard, matching *any* level or message.
// If no logs were recorded, it returns the zero-value Entry (see Entry.Empty).
func (l *CapturingLogger) LastEntry(level, msg string) Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	var last Entry
	for _, e := range l.entries {
		if (level == "" || e.Level == level) && (msg == "" || e.Msg == msg) {
			last = e
		}
	}
	return last
}

// ContainsField scans every captured entry and reports whether any of them
// has a field with the given key and value.
func (l *CapturingLogger) ContainsField(key string, value any) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, e := range l.entries {
		if e.HasField(key, value) {
			return true
		}
	}
	return false
}
