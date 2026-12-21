package testutil

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestSpanTextsRendersEveryScannedPart(t *testing.T) {
	spans := tracetest.SpanStubs{{
		Name:       "GET /a",
		Attributes: []attribute.KeyValue{attribute.String("url.path", "/a/x")},
		Status:     sdktrace.Status{Code: codes.Error, Description: "boom"},
		Events: []sdktrace.Event{{
			Name:       "exception",
			Attributes: []attribute.KeyValue{attribute.Int("n", 7)},
		}},
	}}
	assert.Equal(t, []string{"GET /a", "boom", "url.path=/a/x", "exception", "n=7"}, SpanTexts(spans))
}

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
