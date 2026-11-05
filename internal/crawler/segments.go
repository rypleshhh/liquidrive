package crawler

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Segment — модель и регионы, в которых её собирать.
type Segment struct {
	Path    string  // марка/модель в адресе Drom: lada/vesta
	Regions []int16 // коды регионов Drom
}

// ParseSegments разбирает список сегментов: "lada/vesta@31,32;toyota/camry@77,50".
func ParseSegments(s string) ([]Segment, error) {
	var out []Segment
	seen := map[string]bool{}
	for part := range strings.SplitSeq(s, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		path, regions, ok := strings.Cut(part, "@")
		path = strings.TrimSpace(path)
		if !ok {
			return nil, fmt.Errorf("segment %q: want brand/model@regions", part)
		}
		if _, _, err := splitSegment(path); err != nil {
			return nil, err
		}
		if seen[path] {
			return nil, fmt.Errorf("segment %q is listed twice", path)
		}
		seen[path] = true
		seg := Segment{Path: path}
		for r := range strings.SplitSeq(regions, ",") {
			n, err := strconv.ParseInt(strings.TrimSpace(r), 10, 16)
			if err != nil || n <= 0 {
				return nil, fmt.Errorf("segment %q: bad region code %q", path, r)
			}
			// повтор удвоил бы задачи прохода и запросы к Drom
			if slices.Contains(seg.Regions, int16(n)) {
				return nil, fmt.Errorf("segment %q: region %d is listed twice", path, n)
			}
			seg.Regions = append(seg.Regions, int16(n))
		}
		out = append(out, seg)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no segments configured")
	}
	return out, nil
}

func splitSegment(segment string) (brand, model string, err error) {
	brand, model, ok := strings.Cut(segment, "/")
	if !ok || brand == "" || model == "" || strings.Contains(model, "/") {
		return "", "", fmt.Errorf("segment %q: want brand/model", segment)
	}
	return brand, model, nil
}
