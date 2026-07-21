package media

import (
	"fmt"
	"math"

	"github.com/emiliopalmerini/podscribe/internal/apperr"
)

type Slice struct {
	StartSeconds float64 `json:"start_seconds"`
	EndSeconds   float64 `json:"end_seconds"`
}

func (s Slice) DurationSeconds() float64 {
	return s.EndSeconds - s.StartSeconds
}

func ValidateSlices(slices []Slice) error {
	if len(slices) == 0 {
		return apperr.New(apperr.CodeInvalidInput, "provide at least one media slice")
	}
	for i, slice := range slices {
		if math.IsNaN(slice.StartSeconds) || math.IsNaN(slice.EndSeconds) || math.IsInf(slice.StartSeconds, 0) || math.IsInf(slice.EndSeconds, 0) {
			return apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("media slice %d boundaries must be finite", i+1))
		}
		if slice.StartSeconds < 0 {
			return apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("media slice %d start must be nonnegative", i+1))
		}
		if slice.EndSeconds <= slice.StartSeconds {
			return apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("media slice %d must have a positive duration", i+1))
		}
		if i > 0 && slice.StartSeconds < slices[i-1].EndSeconds {
			return apperr.New(apperr.CodeInvalidInput, "media slices must be ordered and non-overlapping")
		}
	}
	return nil
}

func TotalDurationSeconds(slices []Slice) float64 {
	var total float64
	for _, slice := range slices {
		total += slice.DurationSeconds()
	}
	return total
}
