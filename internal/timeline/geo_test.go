package timeline

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateGeoJSONAndPointInPolygon(t *testing.T) {
	square := `{"type":"Polygon","coordinates":[[[110,34],[116,34],[116,38],[110,38]]]}`
	typ, canonical, err := ValidateGeoJSONPolygonOrMulti(square)
	require.NoError(t, err)
	require.Equal(t, "Polygon", typ)
	require.True(t, PointInGeoJSON(36, 113, canonical))
	require.False(t, PointInGeoJSON(32, 113, canonical))

	bowtie := `{"type":"Polygon","coordinates":[[[110,34],[116,38],[116,34],[110,38],[110,34]]]}`
	_, _, err = ValidateGeoJSONPolygonOrMulti(bowtie)
	require.Error(t, err)

	dist := HaversineKm(34.62, 112.45, 35.62, 111.35) // Luoyang to Houma ~149km
	require.InDelta(t, 149.0, dist, 15.0)
}
