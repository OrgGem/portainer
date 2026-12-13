package logexport

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestCollectorAcknowledgement(t *testing.T) {
	stale := []byte("2 other reloaded_total 8\n1 op reloaded_total 9\n2 op started_total 1\n2 op reloaded_total 2\n2 op reloaded_total 3")
	_, ok := AckCounter(stale, 2, "op", true, 2)
	require.False(t, ok)
	n, ok := AckCounter(append(stale, '\n'), 2, "op", true, 2)
	require.True(t, ok)
	require.EqualValues(t, 3, n)
	_, ok = AckCounter(stale, 2, "op", false, 0)
	require.True(t, ok)
	_, ok = AckCounter(stale, 3, "op", false, 0)
	require.False(t, ok)
}
