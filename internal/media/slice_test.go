package media

import (
	"math"
	"strings"
	"testing"
)

func TestValidateSlicesAcceptsOrderedNonOverlappingTimeline(t *testing.T) {
	slices := []Slice{
		{StartSeconds: 0, EndSeconds: 1.25},
		{StartSeconds: 2, EndSeconds: 3.5},
	}
	if err := ValidateSlices(slices); err != nil {
		t.Fatalf("ValidateSlices() error = %v", err)
	}
	if got := TotalDurationSeconds(slices); got != 2.75 {
		t.Fatalf("TotalDurationSeconds() = %v, want 2.75", got)
	}
}

func TestValidateSlicesRejectsInvalidTimeline(t *testing.T) {
	tests := []struct {
		name   string
		slices []Slice
		want   string
	}{
		{name: "empty", want: "at least one"},
		{name: "negative", slices: []Slice{{StartSeconds: -1, EndSeconds: 1}}, want: "nonnegative"},
		{name: "zero duration", slices: []Slice{{StartSeconds: 1, EndSeconds: 1}}, want: "positive duration"},
		{name: "nan", slices: []Slice{{StartSeconds: math.NaN(), EndSeconds: 1}}, want: "finite"},
		{name: "infinite", slices: []Slice{{StartSeconds: 0, EndSeconds: math.Inf(1)}}, want: "finite"},
		{name: "overlap", slices: []Slice{{StartSeconds: 0, EndSeconds: 2}, {StartSeconds: 1, EndSeconds: 3}}, want: "ordered and non-overlapping"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateSlices(tt.slices)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("ValidateSlices() error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestSliceDurationSeconds(t *testing.T) {
	if got := (Slice{StartSeconds: 1.25, EndSeconds: 2.75}).DurationSeconds(); got != 1.5 {
		t.Fatalf("DurationSeconds() = %v, want 1.5", got)
	}
}
