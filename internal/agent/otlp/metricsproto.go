package otlp

import (
	"encoding/binary"
	"fmt"
	"math"

	"github.com/tuvo1106/ozymandias/internal/protowire"
)

const (
	keyMetricName        = 1<<3 | protowire.Bytes
	keyMetricGauge       = 5<<3 | protowire.Bytes
	keyMetricSum         = 7<<3 | protowire.Bytes
	keyMetricHistogram   = 9<<3 | protowire.Bytes
	keyMetricExponential = 10<<3 | protowire.Bytes
	keyMetricSummary     = 11<<3 | protowire.Bytes

	// The same in Gauge, Sum, Histogram, ExponentialHistogram and Summary.
	keyDataPoints  = 1<<3 | protowire.Bytes
	keyTemporality = 2<<3 | protowire.Varint
	keyMonotonic   = 3<<3 | protowire.Varint

	// The same in NumberDataPoint and HistogramDataPoint.
	keyPointStart = 2<<3 | protowire.Fixed64
	keyPointTime  = 3<<3 | protowire.Fixed64

	keyNumberDouble = 4<<3 | protowire.Fixed64
	keyNumberInt    = 6<<3 | protowire.Fixed64
	keyNumberAttrs  = 7<<3 | protowire.Bytes
	keyNumberFlags  = 8<<3 | protowire.Varint

	keyHistSum    = 5<<3 | protowire.Fixed64
	keyHistCounts = 6<<3 | protowire.Bytes // packed, as proto3 writes them
	keyHistBounds = 7<<3 | protowire.Bytes // packed
	keyHistAttrs  = 9<<3 | protowire.Bytes
	keyHistFlags  = 10<<3 | protowire.Varint

	// The same lists with a key before each number, which a reader has to take too.
	keyHistCount = 6<<3 | protowire.Fixed64
	keyHistBound = 7<<3 | protowire.Fixed64
)

func protoMetrics(body []byte) ([]batch[point], error) {
	return protoBatches(body, protoMetric)
}

// protoMetric reads a metric's own fields first: they may follow its data points on
// the wire, and each point needs them.
func protoMetric(msg []byte, from *scope, out []point, n *budget) ([]point, error) {
	if err := n.value(); err != nil {
		return nil, err
	}
	like := point{scope: from.id()}
	var data []byte
	for f, err := range protowire.Fields(msg) {
		if err != nil {
			return nil, err
		}
		switch f.Key {
		case keyMetricName:
			like.metric = text(f.Bytes)
		case keyMetricGauge:
			like.kind, data = gaugePoint, f.Bytes
		case keyMetricSum:
			like.kind, data = upDownPoint, f.Bytes
		case keyMetricHistogram:
			like.kind, data = histogramPoint, f.Bytes
		case keyMetricExponential, keyMetricSummary:
			like.kind, data = unsupportedPoint, f.Bytes
		}
	}
	monotonic := false
	for f, err := range protowire.Fields(data) {
		switch {
		case err != nil:
			return nil, err
		case f.Key == keyTemporality && (like.kind == upDownPoint || like.kind == histogramPoint):
			like.temporality = int(int32(f.Uint))
		case f.Key == keyMonotonic:
			monotonic = f.Uint != 0
		}
	}
	if like.kind == upDownPoint && monotonic {
		like.kind = counterPoint
	}
	for f := range protowire.Fields(data) {
		if f.Key != keyDataPoints {
			continue
		}
		if err := n.record(); err != nil {
			return nil, err
		}
		p, err := like, error(nil)
		switch like.kind {
		case unsupportedPoint:
		case histogramPoint:
			err = p.histogram(f.Bytes, n)
		default:
			err = p.number(f.Bytes, n)
		}
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func (p *point) number(msg []byte, n *budget) error {
	empty := true
	for f, err := range protowire.Fields(msg) {
		if err != nil {
			return err
		}
		switch f.Key {
		case keyPointStart:
			p.start = f.Uint
		case keyPointTime:
			p.time = f.Uint
		case keyNumberDouble:
			p.value, empty = math.Float64frombits(f.Uint), false
		case keyNumberInt:
			p.value, empty = float64(int64(f.Uint)), false
		case keyNumberFlags:
			p.noValue = f.Uint&flagNoValue != 0
		case keyNumberAttrs:
			if p.attrs, err = protoAttr(f.Bytes, p.attrs, 0, n); err != nil {
				return err
			}
		}
	}
	if empty && !p.noValue {
		p.value = math.NaN() // refused later, by itself
	}
	return nil
}

func (p *point) histogram(msg []byte, n *budget) error {
	for f, err := range protowire.Fields(msg) {
		if err != nil {
			return err
		}
		switch f.Key {
		case keyPointStart:
			p.start = f.Uint
		case keyPointTime:
			p.time = f.Uint
		case keyHistSum:
			p.sum, p.hasSum = math.Float64frombits(f.Uint), true
		case keyHistFlags:
			p.noValue = f.Uint&flagNoValue != 0
		case keyHistCount:
			p.counts = append(p.counts, float64(f.Uint))
		case keyHistBound:
			p.bounds = append(p.bounds, math.Float64frombits(f.Uint))
		case keyHistCounts:
			p.counts, err = packed(f.Bytes, p.counts, n, func(u uint64) float64 { return float64(u) })
		case keyHistBounds:
			p.bounds, err = packed(f.Bytes, p.bounds, n, math.Float64frombits)
		case keyHistAttrs:
			p.attrs, err = protoAttr(f.Bytes, p.attrs, 0, n)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// packed reads a list of 8-byte numbers with no keys between them.
func packed(b []byte, out []float64, n *budget, number func(uint64) float64) ([]float64, error) {
	if len(b)%8 != 0 {
		return nil, fmt.Errorf("a packed list of %d bytes is not made of 8-byte numbers", len(b))
	}
	for ; len(b) > 0; b = b[8:] {
		if err := n.value(); err != nil {
			return nil, err
		}
		out = append(out, number(binary.LittleEndian.Uint64(b)))
	}
	return out, nil
}
