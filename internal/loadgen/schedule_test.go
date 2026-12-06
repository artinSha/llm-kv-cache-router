package loadgen

import (
	"slices"
	"testing"
	"time"
)

func TestPoissonArrivalsRateAndOrder(t *testing.T) {
	const n, rate = 20000, 50.0
	a := PoissonArrivals(n, rate, 1)
	if len(a) != n || a[0] != 0 {
		t.Fatalf("len %d, first %v", len(a), a[0])
	}
	if !slices.IsSorted(a) {
		t.Fatal("arrivals not in order")
	}
	// Observed rate should be within a few percent of the target.
	got := float64(n-1) / a[n-1].Seconds()
	if got < rate*0.97 || got > rate*1.03 {
		t.Errorf("observed rate %.2f, want ~%.0f", got, rate)
	}
	// Exponential gaps: coefficient of variation ~1. A fixed-interval
	// schedule would have 0.
	var sum, sumSq float64
	for i := 1; i < n; i++ {
		g := (a[i] - a[i-1]).Seconds()
		sum += g
		sumSq += g * g
	}
	mean := sum / (n - 1)
	cv2 := (sumSq/(n-1) - mean*mean) / (mean * mean)
	if cv2 < 0.9 || cv2 > 1.1 {
		t.Errorf("squared coefficient of variation %.2f, want ~1", cv2)
	}
}

func TestPoissonArrivalsDeterministic(t *testing.T) {
	if !slices.Equal(PoissonArrivals(100, 10, 7), PoissonArrivals(100, 10, 7)) {
		t.Fatal("same seed gave different schedules")
	}
	if slices.Equal(PoissonArrivals(100, 10, 7), PoissonArrivals(100, 10, 8)) {
		t.Fatal("different seeds gave the same schedule")
	}
}

func TestPoissonArrivalsEdgeCases(t *testing.T) {
	if PoissonArrivals(0, 10, 1) != nil || PoissonArrivals(10, 0, 1) != nil {
		t.Fatal("expected nil for n=0 or rate=0")
	}
	if a := PoissonArrivals(1, 10, 1); len(a) != 1 || a[0] != time.Duration(0) {
		t.Fatalf("got %v", a)
	}
}
