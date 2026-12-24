package scene

import (
	"encoding/json"
	"math"
)

const (
	MaxFill       = 25_000
	MaxBoardFill  = 100_000
	transparent   = "transparent"
	defaultStroke = 2
	leastGap      = 0.1
	scanLines     = 400
	drawnPixels   = 4000
	solidTurns    = 64
)

func fillOf(kind string, fields map[string]json.RawMessage) float64 {
	background := stringOf(fields["backgroundColor"])
	if background == "" || background == transparent {
		return 0
	}
	style := stringOf(fields["fillStyle"])
	solid := style == "" || style == "solid"
	var length, width, height, turns, detail float64
	switch kind {
	case "rectangle", "diamond", "ellipse":
		if solid {
			return 0
		}
		width, height = math.Abs(numberOf(fields["width"], 0)), math.Abs(numberOf(fields["height"], 0))
		length = 2 * (width + height)
		detail = math.Min(math.Max(width, height), drawnPixels) / drawnPixels
	case "line", "freedraw":
		var points [][2]float64
		if json.Unmarshal(fields["points"], &points) != nil || len(points) == 0 {
			return 0
		}
		length, width, height = outline(points)
		detail = 1
		turns = float64(len(points)) * length / math.Max(width+height, 1)
	default:
		return 0
	}
	if solid {
		return turns / solidTurns
	}
	gap := math.Max(4*numberOf(fields["strokeWidth"], defaultStroke), leastGap)
	lines := length / gap
	if style != "hachure" {
		lines *= 2
	}
	return (lines + length/scanLines) * detail * math.Min(math.Max(width, height), drawnPixels) / drawnPixels
}

func outline(points [][2]float64) (length, width, height float64) {
	low, high, last := points[0], points[0], points[len(points)-1]
	for _, p := range points {
		dx, dy := p[0]-last[0], p[1]-last[1]
		length += math.Sqrt(dx*dx + dy*dy)
		last = p
		for axis := range p {
			low[axis], high[axis] = math.Min(low[axis], p[axis]), math.Max(high[axis], p[axis])
		}
	}
	return length, high[0] - low[0], high[1] - low[1]
}

func numberOf(raw json.RawMessage, missing float64) float64 {
	n := missing
	if raw == nil || json.Unmarshal(raw, &n) != nil {
		return missing
	}
	return n
}
