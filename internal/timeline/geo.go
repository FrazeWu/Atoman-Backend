package timeline

import (
	"encoding/json"
	"fmt"
	"math"
)

type GeoJSONGeometry struct {
	Type        string          `json:"type"`
	Coordinates json.RawMessage `json:"coordinates"`
}

// ValidateGeoJSONPolygonOrMulti checks basic Polygon/MultiPolygon structural & coordinate validity.
func ValidateGeoJSONPolygonOrMulti(raw string) (string, string, error) {
	var geom GeoJSONGeometry
	if err := json.Unmarshal([]byte(raw), &geom); err != nil {
		return "", "", fmt.Errorf("invalid geometry json: %w", err)
	}
	switch geom.Type {
	case "Polygon":
		var rings [][][]float64
		if err := json.Unmarshal(geom.Coordinates, &rings); err != nil {
			return "", "", fmt.Errorf("invalid Polygon coordinates: %w", err)
		}
		if len(rings) == 0 {
			return "", "", fmt.Errorf("Polygon must contain at least 1 ring")
		}
		for i, ring := range rings {
			normalized, err := validateRing(ring)
			if err != nil {
				return "", "", fmt.Errorf("ring %d: %w", i, err)
			}
			rings[i] = normalized
		}
		coordsBytes, _ := json.Marshal(rings)
		geom.Coordinates = coordsBytes
	case "MultiPolygon":
		var polys [][][][]float64
		if err := json.Unmarshal(geom.Coordinates, &polys); err != nil {
			return "", "", fmt.Errorf("invalid MultiPolygon coordinates: %w", err)
		}
		if len(polys) == 0 {
			return "", "", fmt.Errorf("MultiPolygon must contain at least 1 polygon")
		}
		for pIdx, poly := range polys {
			if len(poly) == 0 {
				return "", "", fmt.Errorf("polygon %d has no rings", pIdx)
			}
			for rIdx, ring := range poly {
				normalized, err := validateRing(ring)
				if err != nil {
					return "", "", fmt.Errorf("polygon %d ring %d: %w", pIdx, rIdx, err)
				}
				poly[rIdx] = normalized
			}
		}
		coordsBytes, _ := json.Marshal(polys)
		geom.Coordinates = coordsBytes
	default:
		return "", "", fmt.Errorf("unsupported boundary geometry type %q", geom.Type)
	}
	outBytes, err := json.Marshal(geom)
	if err != nil {
		return "", "", err
	}
	return geom.Type, string(outBytes), nil
}

func validateRing(ring [][]float64) ([][]float64, error) {
	if len(ring) < 3 {
		return nil, fmt.Errorf("ring must have at least 3 distinct vertices")
	}
	for idx, pt := range ring {
		if len(pt) < 2 {
			return nil, fmt.Errorf("vertex %d missing lng/lat", idx)
		}
		lng, lat := pt[0], pt[1]
		if math.IsNaN(lng) || math.IsInf(lng, 0) || lng < -180 || lng > 180 {
			return nil, fmt.Errorf("vertex %d longitude %v out of [-180,180]", idx, lng)
		}
		if math.IsNaN(lat) || math.IsInf(lat, 0) || lat < -90 || lat > 90 {
			return nil, fmt.Errorf("vertex %d latitude %v out of [-90,90]", idx, lat)
		}
	}
	first := ring[0]
	last := ring[len(ring)-1]
	if first[0] != last[0] || first[1] != last[1] {
		ring = append(ring, []float64{first[0], first[1]})
	}
	if len(ring) < 4 {
		return nil, fmt.Errorf("closed ring must have at least 4 coordinates")
	}
	if hasSelfIntersection(ring) {
		return nil, fmt.Errorf("polygon boundary has self-intersecting edges")
	}
	return ring, nil
}

func hasSelfIntersection(ring [][]float64) bool {
	n := len(ring) - 1
	if n < 4 {
		return false
	}
	for i := 0; i < n; i++ {
		a1, a2 := ring[i], ring[i+1]
		for j := i + 2; j < n; j++ {
			if i == 0 && j == n-1 {
				continue
			}
			b1, b2 := ring[j], ring[j+1]
			if segmentsIntersect(a1[0], a1[1], a2[0], a2[1], b1[0], b1[1], b2[0], b2[1]) {
				return true
			}
		}
	}
	return false
}

func segmentsIntersect(ax1, ay1, ax2, ay2, bx1, by1, bx2, by2 float64) bool {
	o1 := orient(ax1, ay1, ax2, ay2, bx1, by1)
	o2 := orient(ax1, ay1, ax2, ay2, bx2, by2)
	o3 := orient(bx1, by1, bx2, by2, ax1, ay1)
	o4 := orient(bx1, by1, bx2, by2, ax2, ay2)
	return (o1*o2 < 0) && (o3*o4 < 0)
}

func orient(ax, ay, bx, by, cx, cy float64) float64 {
	return (bx-ax)*(cy-ay) - (by-ay)*(cx-ax)
}

func PointInGeoJSON(lat, lng float64, raw string) bool {
	var geom GeoJSONGeometry
	if err := json.Unmarshal([]byte(raw), &geom); err != nil {
		return false
	}
	switch geom.Type {
	case "Polygon":
		var rings [][][]float64
		if err := json.Unmarshal(geom.Coordinates, &rings); err != nil {
			return false
		}
		return pointInPolygonRings(lng, lat, rings)
	case "MultiPolygon":
		var polys [][][][]float64
		if err := json.Unmarshal(geom.Coordinates, &polys); err != nil {
			return false
		}
		for _, rings := range polys {
			if pointInPolygonRings(lng, lat, rings) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func pointInPolygonRings(x, y float64, rings [][][]float64) bool {
	if len(rings) == 0 || !pointInRing(x, y, rings[0]) {
		return false
	}
	for _, hole := range rings[1:] {
		if pointInRing(x, y, hole) {
			return false
		}
	}
	return true
}

func pointInRing(x, y float64, ring [][]float64) bool {
	inside := false
	j := len(ring) - 1
	for i := 0; i < len(ring); i++ {
		xi, yi := ring[i][0], ring[i][1]
		xj, yj := ring[j][0], ring[j][1]
		if ((yi > y) != (yj > y)) && (x < (xj-xi)*(y-yi)/(yj-yi)+xi) {
			inside = !inside
		}
		j = i
	}
	return inside
}

func HaversineKm(lat1, lng1, lat2, lng2 float64) float64 {
	const earthRadiusKm = 6371.0
	rad := math.Pi / 180.0
	dLat := (lat2 - lat1) * rad
	dLng := (lng2 - lng1) * rad
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Sin(dLng/2)*math.Sin(dLng/2)
	c := 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
	return earthRadiusKm * c
}
