package timeline

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseDateTimeSupportsBCEAndExistingPrecision(t *testing.T) {
	bce, err := ParseDateTime("-0044-03-15")
	require.NoError(t, err)
	require.Equal(t, -44, bce.Year())
	require.Equal(t, 3, int(bce.Month()))
	require.Equal(t, 15, bce.Day())

	slashBCE, err := ParseDateTime("-0632/04/--")
	require.NoError(t, err)
	require.Equal(t, -632, slashBCE.Year())
	require.Equal(t, 4, int(slashBCE.Month()))
	require.Equal(t, 1, slashBCE.Day())

	slashCE, err := ParseDateTime("2024/05/01")
	require.NoError(t, err)
	require.Equal(t, 2024, slashCE.Year())
	require.Equal(t, 5, int(slashCE.Month()))

	minute, err := ParseDateTime("2024-05-01T12:34")
	require.NoError(t, err)
	require.Equal(t, 34, minute.Minute())

	_, err = ParseDateTime("0000-01-01")
	require.Error(t, err)
}
