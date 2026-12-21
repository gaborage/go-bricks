package testutil

import (
	"errors"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestMetricPointTextsWalksEveryAggregation(t *testing.T) {
	set := attribute.NewSet(attribute.String("k", "v"))
	aggs := []metricdata.Aggregation{
		metricdata.Sum[int64]{DataPoints: []metricdata.DataPoint[int64]{{Attributes: set}}},
		metricdata.Sum[float64]{DataPoints: []metricdata.DataPoint[float64]{{Attributes: set}}},
		metricdata.Gauge[int64]{DataPoints: []metricdata.DataPoint[int64]{{Attributes: set}}},
		metricdata.Gauge[float64]{DataPoints: []metricdata.DataPoint[float64]{{Attributes: set}}},
		metricdata.Histogram[int64]{DataPoints: []metricdata.HistogramDataPoint[int64]{{Attributes: set}}},
		metricdata.Histogram[float64]{DataPoints: []metricdata.HistogramDataPoint[float64]{{Attributes: set}}},
	}
	metrics := make([]metricdata.Metrics, 0, len(aggs))
	for _, agg := range aggs {
		metrics = append(metrics, metricdata.Metrics{Name: "m", Data: agg})
	}
	rm := metricdata.ResourceMetrics{ScopeMetrics: []metricdata.ScopeMetrics{{Metrics: metrics}}}

	texts, err := MetricPointTexts(&rm)

	require.NoError(t, err)
	assert.Equal(t, []string{"k=v", "k=v", "k=v", "k=v", "k=v", "k=v"}, texts)
}

func TestMetricPointTextsRefusesAnUnwalkedAggregation(t *testing.T) {
	rm := metricdata.ResourceMetrics{ScopeMetrics: []metricdata.ScopeMetrics{{Metrics: []metricdata.Metrics{
		{Name: "exp", Data: metricdata.ExponentialHistogram[float64]{}},
	}}}}

	_, err := MetricPointTexts(&rm)

	require.ErrorContains(t, err, "metric exp: unwalked aggregation")
}

func TestFindNeedlesLabelsEachHit(t *testing.T) {
	hits := FindNeedles("span", []string{"a-needle-b", "clean", "two needle and pin"}, []string{"needle", "pin"})
	assert.Equal(t, []string{"span: needle", "span: needle", "span: pin"}, hits)
}

func TestLogValueTextRendersWhatALoggerWrites(t *testing.T) {
	u, err := url.Parse("https://x.example/a/needle?q=1")
	require.NoError(t, err)
	tests := []struct {
		name string
		v    any
		want string
	}{
		{name: "string", v: "needle", want: "needle"},
		{name: "bytes", v: []byte("needle"), want: "needle"},
		{name: "error", v: errors.New("needle"), want: "needle"},
		{name: "error_field_outside_text", v: &scanFieldError{Path: "/a/needle"}, want: "/a/needle"},
		{name: "nil_error_receiver", v: (*scanFieldError)(nil), want: "null"},
		{name: "pointer_in_struct", v: struct{ U *url.URL }{u}, want: `"Path":"/a/needle"`},
		{name: "named_bytes", v: scanBlob("needle"), want: "needle"},
		{name: "bytes_in_struct", v: struct{ Raw []byte }{[]byte("needle")}, want: "needle"},
		{name: "bytes_in_map", v: map[string][]byte{"k": []byte("needle")}, want: "needle"},
		{name: "unmarshalable", v: make(chan int), want: "0x"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Contains(t, LogValueText(tc.v), tc.want)
		})
	}
}

type scanBlob []byte

type scanFieldError struct{ Path string }

func (e *scanFieldError) Error() string { return "route not found" }
