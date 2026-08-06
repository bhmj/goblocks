package log

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestCapturingLogger(t *testing.T) {
	logger := NewCapturingLogger()

	logger.Info("hello", String("text", "dummy"))
	logger.Info("hello", String("text", "dummy"))
	logger.Warn("careful")
	logger.Error("boom")

	assert.Equal(t, 2, logger.Count("info", "hello"))
	assert.Equal(t, 1, logger.Count("warn", "careful"))
	assert.Equal(t, 1, logger.Count("error", "boom"))
	assert.Equal(t, 0, logger.Count("error", "missing"))

	assert.Equal(t, []string{"hello", "hello"}, logger.Messages("info"))
	assert.Equal(t, []string{"careful"}, logger.Messages("warn"))
	assert.Nil(t, logger.Messages("debug"))
}

func TestCapturingLoggerFields(t *testing.T) {
	logger := NewCapturingLogger()

	logger.Info("cache.lookup", Bool("is_cached", false), String("key", "abc"))
	logger.Info("cache.lookup", Bool("is_cached", true), String("key", "abc"))

	entry := logger.LastEntry("info", "cache.lookup")
	assert.False(t, entry.Empty())

	field, found := entry.Field("is_cached")
	assert.True(t, found)
	assert.Equal(t, BoolType, field.Type)
	assert.True(t, entry.HasField("is_cached", true))

	keyField, found := entry.Field("key")
	assert.True(t, found)
	assert.Equal(t, "abc", keyField.String)

	_, found = entry.Field("missing")
	assert.False(t, found)

	entries := logger.Entries("info")
	assert.Len(t, entries, 2)
	assert.True(t, entries[0].HasField("is_cached", false))
	assert.True(t, entries[1].HasField("is_cached", true))

	missing := logger.LastEntry("info", "missing message")
	assert.True(t, missing.Empty())
	assert.False(t, missing.HasField("is_cached", true))
	assert.False(t, missing.HasField("is_cached", false))
}

func TestCapturingLoggerLastEntryWildcards(t *testing.T) {
	logger := NewCapturingLogger()

	logger.Info("cache.lookup", Bool("is_cached", false))
	logger.Warn("achtung", String("key", "abc"))
	logger.Info("cache.lookup", Bool("is_cached", true))
	logger.Error("achtung", String("key", "def"))

	// exact match: last entry with this level+msg
	assert.True(t, logger.LastEntry("info", "cache.lookup").HasField("is_cached", true))

	// empty msg: last entry at this level, regardless of message
	assert.True(t, logger.LastEntry("info", "").HasField("is_cached", true))

	// empty level: last entry with this message, regardless of level
	assert.True(t, logger.LastEntry("", "achtung").HasField("key", "def"))

	// empty level and msg: the very last entry logged, of any kind
	last := logger.LastEntry("", "")
	assert.False(t, last.Empty())
	assert.Equal(t, "error", last.Level)
	assert.Equal(t, "achtung", last.Msg)
	assert.True(t, last.HasField("key", "def"))

	// on an empty logger, LastEntry("", "") still yields the zero-value Entry
	assert.True(t, NewCapturingLogger().LastEntry("", "").Empty())
}

func TestEntryEmpty(t *testing.T) {
	assert.True(t, Entry{}.Empty())
	assert.False(t, Entry{}.HasField("anything", true))

	nonEmpty := Entry{Level: "info", Msg: "cache.lookup"}
	assert.False(t, nonEmpty.Empty())
}

func TestEntryHasField(t *testing.T) {
	entry := Entry{
		Level: "info",
		Msg:   "cache.lookup",
		Fields: []Field{
			Bool("is_cached", true),
			Int("attempt", 3),
			Int64("counter", 123),
			String("key", "abc"),
			Duration("latency", 5*time.Minute),
			Any("pi", 3.141592653589793238),
		},
	}

	assert.False(t, entry.Empty())
	assert.True(t, entry.HasField("is_cached", true))
	assert.False(t, entry.HasField("is_cached", false))
	assert.False(t, entry.HasField("key", true)) // wrong field type

	assert.True(t, entry.HasField("attempt", 3))
	assert.False(t, entry.HasField("attempt", 4))
	assert.False(t, entry.HasField("key", 3)) // wrong field type

	assert.True(t, entry.HasField("counter", int64(123))) // all int types are comparable
	assert.True(t, entry.HasField("counter", int32(123)))
	assert.True(t, entry.HasField("counter", int16(123)))
	assert.True(t, entry.HasField("counter", int8(123)))
	assert.True(t, entry.HasField("counter", int(123)))

	assert.True(t, entry.HasField("pi", 3.141592653589793238))
	assert.False(t, entry.HasField("pi", 3)) // wrong field type

	assert.True(t, entry.HasField("key", "abc"))
	assert.False(t, entry.HasField("key", "xyz"))
	assert.False(t, entry.HasField("attempt", "3")) // wrong field type

	assert.False(t, entry.HasField("missing", true))
	assert.False(t, entry.HasField("missing", 3))
	assert.False(t, entry.HasField("missing", "abc"))

	// falls back to comparing the underlying value for types without a dedicated case
	assert.True(t, entry.HasField("latency", 5*time.Minute))
	assert.False(t, entry.HasField("latency", time.Minute))
}

func TestCapturingLoggerContainsField(t *testing.T) {
	logger := NewCapturingLogger()

	logger.Info("userdek.getUserDEK", Bool("is_cached", false))
	logger.Info("userdek.getUserDEK", Bool("is_cached", true))
	logger.Warn("something else", String("key", "abc"))

	assert.True(t, logger.ContainsField("is_cached", true))
	assert.True(t, logger.ContainsField("is_cached", false))
	assert.True(t, logger.ContainsField("key", "abc"))

	assert.False(t, logger.ContainsField("is_cached", "maybe"))
	assert.False(t, logger.ContainsField("missing", "abc"))

	emptyLogger := NewCapturingLogger()
	assert.False(t, emptyLogger.ContainsField("is_cached", true))
}
