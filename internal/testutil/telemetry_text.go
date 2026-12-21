package testutil

import (
	"fmt"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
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

// SpanTexts renders, for a needle scan, each span's name, every attribute, its status
// description, and each event's name and attributes.
func SpanTexts(spans tracetest.SpanStubs) []string {
	var out []string
	for i := range spans {
		s := &spans[i]
		out = append(out, s.Name, s.Status.Description)
		out = appendAttrs(out, s.Attributes)
		for _, ev := range s.Events {
			out = appendAttrs(append(out, ev.Name), ev.Attributes)
		}
	}
	return out
}

// MetricPointTexts renders, for a needle scan, the attributes of every data point in rm. It
// returns an error naming an aggregation it does not walk, so a new one cannot pass unread.
func MetricPointTexts(rm *metricdata.ResourceMetrics) ([]string, error) {
	var out []string
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			sets, err := pointSets(m.Data)
			if err != nil {
				return nil, fmt.Errorf("metric %s: %w", m.Name, err)
			}
			for _, set := range sets {
				out = appendAttrs(out, set.ToSlice())
			}
		}
	}
	return out, nil
}

func pointSets(agg metricdata.Aggregation) ([]attribute.Set, error) {
	switch d := agg.(type) {
	case metricdata.Sum[int64]:
		return setsOf(d.DataPoints, func(p metricdata.DataPoint[int64]) attribute.Set { return p.Attributes }), nil
	case metricdata.Sum[float64]:
		return setsOf(d.DataPoints, func(p metricdata.DataPoint[float64]) attribute.Set { return p.Attributes }), nil
	case metricdata.Gauge[int64]:
		return setsOf(d.DataPoints, func(p metricdata.DataPoint[int64]) attribute.Set { return p.Attributes }), nil
	case metricdata.Gauge[float64]:
		return setsOf(d.DataPoints, func(p metricdata.DataPoint[float64]) attribute.Set { return p.Attributes }), nil
	case metricdata.Histogram[int64]:
		return setsOf(d.DataPoints, func(p metricdata.HistogramDataPoint[int64]) attribute.Set { return p.Attributes }), nil
	case metricdata.Histogram[float64]:
		return setsOf(d.DataPoints, func(p metricdata.HistogramDataPoint[float64]) attribute.Set { return p.Attributes }), nil
	default:
		return nil, fmt.Errorf("unwalked aggregation %T", agg)
	}
}

func setsOf[P any](points []P, attrs func(P) attribute.Set) []attribute.Set {
	sets := make([]attribute.Set, len(points))
	for i, p := range points {
		sets[i] = attrs(p)
	}
	return sets
}

func appendAttrs(out []string, kvs []attribute.KeyValue) []string {
	for _, kv := range kvs {
		out = append(out, string(kv.Key)+"="+kv.Value.String())
	}
	return out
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
