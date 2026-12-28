package authlog

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestWindowSkipsDamagedLinesAndPreservesOffsets(t *testing.T) {
	s := NewStore(t.TempDir())
	now := time.Now().UTC()
	day := DayStart(now.Unix())
	path := filepath.Join(s.dir, now.Format("2006-01-02")+".jsonl")
	var data bytes.Buffer
	offsets := map[string]uint64{}
	add := func(id string, n int) {
		e := testEvent(id, now.Unix())
		e.Username = strings.Repeat("x", n)
		require.NoError(t, json.NewEncoder(&data).Encode(e))
		offsets[id] = day + uint64(data.Len())
	}
	add("first", 10)
	add("boundary", 96<<10)
	data.WriteString(strings.Repeat("y", 2<<20) + "\n")
	add("third", 80)
	add("last", 12)
	data.WriteString(strings.Repeat("x", 128<<10))
	require.NoError(t, os.WriteFile(path, data.Bytes(), 0600))
	for _, reverse := range []bool{false, true} {
		var ids []string
		status, err := s.Visit(t.Context(), 0, ^uint64(0), reverse, func(pos uint64, e Event) bool {
			require.Equal(t, offsets[e.ID], pos)
			ids = append(ids, e.ID)
			return true
		})
		require.NoError(t, err)
		require.True(t, status.Partial)
		if reverse {
			require.Equal(t, []string{"last", "third", "boundary", "first"}, ids)
		} else {
			require.Equal(t, []string{"first", "boundary", "third", "last"}, ids)
		}
	}
	// An earlier torn tail must not hide the remaining, older page.
	var next []string
	status, err := s.Visit(t.Context(), offsets["first"], offsets["third"], true, func(pos uint64, e Event) bool {
		next = append(next, e.ID)
		return true
	})
	require.NoError(t, err)
	require.True(t, status.Partial)
	require.Equal(t, []string{"third", "boundary"}, next)
}

func TestWindowGenerationAndBoundedDetails(t *testing.T) {
	s := NewStore(t.TempDir())
	generation := s.Generation()
	now := time.Now().UTC()
	old := testEvent("older", now.AddDate(0, 0, -10).Unix())
	require.NoError(t, s.Append(old))
	s.Remember(old.ID, s.Tail())
	current := testEvent("today", now.Unix())
	require.NoError(t, s.Append(current))
	require.Equal(t, generation, s.Generation())
	found, err := s.ByID(t.Context(), old.ID)
	require.NoError(t, err)
	require.Equal(t, old, found)
	_, err = s.ByID(t.Context(), "missing")
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NoError(t, s.SetRetention(7))
	require.Greater(t, s.Generation(), generation)
	_, err = s.ByID(t.Context(), old.ID)
	require.ErrorIs(t, err, os.ErrNotExist)
	found, err = s.ByID(t.Context(), current.ID)
	require.NoError(t, err)
	require.Equal(t, current, found)
	generation = s.Generation()
	require.NoError(t, s.SetRetention(7))
	require.Equal(t, generation, s.Generation())
	s.mu.Lock()
	s.observeCutoffLocked(now.AddDate(0, 0, 1))
	next := s.generation
	s.mu.Unlock()
	require.Greater(t, next, generation)
}
