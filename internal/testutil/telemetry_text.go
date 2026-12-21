package testutil

import (
	"encoding/json"
	"fmt"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// A sink scan plants ScanHead+ScanTail in a request path and ScanQuery in its query. Every
// spelling in ScanSpellings carries ScanHead[1:] and ScanTail, decoded or not, so those and
// ScanQuery's halves are ScanNeedles. ScanTenant is a path tenant the tenant-id grammar
// accepts and no checker holds. Letters mixed with digits: no PAN mask can hide a hit and no
// hex id can fake one.
const (
	ScanHead   = "Kq7Zv3Wn"
	ScanTail   = "Jx5Lp9Ry"
	ScanQuery  = "Hb4Td8McGs2Fw6Nk"
	ScanTenant = "tq8mr4xbvd6hy2kc"
)

// ScanNeedles are the byte runs a sink scan must never find.
var ScanNeedles = []string{ScanHead[1:], ScanTail, ScanQuery[:8], ScanQuery[8:], ScanTenant[:8], ScanTenant[8:]}

// ScanSpellings spell the planted path value plain, percent-encoded, double-encoded and with an
// encoded slash.
var ScanSpellings = []struct{ Name, Value string }{
	{Name: "plain", Value: ScanHead + ScanTail},
	{Name: "percent_encoded", Value: "%4B" + ScanHead[1:] + ScanTail},
	{Name: "double_encoded", Value: "%254B" + ScanHead[1:] + ScanTail},
	{Name: "encoded_slash", Value: ScanHead + "%2F" + ScanTail},
}

// MetricPointTexts renders, for a needle scan, the attributes of every data point in rm. It
// returns an error naming an aggregation it does not walk, so a new one cannot pass unread.
func MetricPointTexts(rm *metricdata.ResourceMetrics) ([]string, error) {
	var out []string
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			var err error
			if out, err = appendPointTexts(out, m.Data); err != nil {
				return nil, fmt.Errorf("metric %s: %w", m.Name, err)
			}
		}
	}
	return out, nil
}

func appendPointTexts(out []string, agg metricdata.Aggregation) ([]string, error) {
	switch d := agg.(type) {
	case metricdata.Sum[int64]:
		return appendPoints(out, d.DataPoints, func(p metricdata.DataPoint[int64]) attribute.Set { return p.Attributes }), nil
	case metricdata.Sum[float64]:
		return appendPoints(out, d.DataPoints, func(p metricdata.DataPoint[float64]) attribute.Set { return p.Attributes }), nil
	case metricdata.Gauge[int64]:
		return appendPoints(out, d.DataPoints, func(p metricdata.DataPoint[int64]) attribute.Set { return p.Attributes }), nil
	case metricdata.Gauge[float64]:
		return appendPoints(out, d.DataPoints, func(p metricdata.DataPoint[float64]) attribute.Set { return p.Attributes }), nil
	case metricdata.Histogram[int64]:
		return appendPoints(out, d.DataPoints, func(p metricdata.HistogramDataPoint[int64]) attribute.Set { return p.Attributes }), nil
	case metricdata.Histogram[float64]:
		return appendPoints(out, d.DataPoints, func(p metricdata.HistogramDataPoint[float64]) attribute.Set { return p.Attributes }), nil
	default:
		return nil, fmt.Errorf("unwalked aggregation %T", agg)
	}
}

func appendPoints[P any](out []string, points []P, attrs func(P) attribute.Set) []string {
	for _, p := range points {
		set := attrs(p)
		for it := set.Iter(); it.Next(); {
			kv := it.Attribute()
			out = append(out, string(kv.Key)+"="+kv.Value.String())
		}
	}
	return out
}

// LogValueText renders one log field value for a needle scan: strings and byte slices as their
// text, anything else (errors included) as both the JSON a structured logger writes and its %s
// form, so a value behind a pointer, outside an Error() text, or in bytes nested in a struct or
// map (which the JSON carries as base64) is still read.
func LogValueText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	}
	text := fmt.Sprintf("%s", v)
	if b, err := json.Marshal(v); err == nil {
		text = string(b) + " " + text
	}
	return text
}

// FindNeedles returns, for each text holding one of needles, "<label>: <needle>". It never
// echoes the text itself, which can be a megabyte long.
func FindNeedles(label string, texts, needles []string) []string {
	var hits []string
	for _, text := range texts {
		for _, n := range needles {
			if strings.Contains(text, n) {
				hits = append(hits, label+": "+n)
			}
		}
	}
	return hits
}
